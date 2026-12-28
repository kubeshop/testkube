package expressions

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	math2 "math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/itchyny/gojq"
	"github.com/kballard/go-shellquote"
	"github.com/pkg/errors"
	"gopkg.in/yaml.v3"
)

const (
	RFC3339Millis = "2006-01-02T15:04:05.000Z07:00"

	// wildcardMapFn is the internal function name used by the wildcard accessor
	// compiler (e.g., services.slave.*.ip → _wc(services.slave,"_.value.ip")).
	// It behaves identically to "map" but has a distinct name so that
	// IsWildcardAccessorOnly can unambiguously recognize compiler-generated
	// expressions without false-positiving on user-written map() calls.
	wildcardMapFn = "_wc"
)

type BasicFunctionHandler func(...StaticValue) (Expression, error)
type StdFunctionHandler func([]CallArgument) (Expression, bool, error)
type StdFunction struct {
	ReturnType Type
	Handler    StdFunctionHandler
}

type stdMachine struct{}

var StdLibMachine = &stdMachine{}

func ToStdFunctionHandler(fn BasicFunctionHandler) StdFunctionHandler {
	return func(args []CallArgument) (Expression, bool, error) {
		if !areArgsResolved(args) {
			return nil, false, nil
		}
		res, err := resolveArgs(args)
		if err != nil {
			return nil, true, err
		}
		expr, err := fn(res...)
		return expr, true, err
	}
}

// mapHandler returns the shared implementation for both "map" and "_wc" stdlib
// functions. fnName is used only for error messages.
func mapHandler(fnName string) BasicFunctionHandler {
	return func(value ...StaticValue) (Expression, error) {
		if len(value) != 2 {
			return nil, fmt.Errorf(`"%s" function expects 2 arguments, %d provided`, fnName, len(value))
		}
		list, err := value[0].SliceValue()
		if err != nil {
			return nil, fmt.Errorf(`"%s" function expects 1st argument to be a list, %v provided: %v`, fnName, value[0], err)
		}
		exprStr, _ := value[1].StringValue()
		expr, err := Compile(exprStr)
		if err != nil {
			return nil, fmt.Errorf(`"%s" function expects 2nd argument to be valid expression, '%v' provided: %v`, fnName, value[1], err)
		}
		result := make([]string, len(list))
		for i := 0; i < len(list); i++ {
			ex, _ := Compile(expr.String())
			v, err := ex.Resolve(NewMachine().Register("_.value", list[i]).Register("_.index", i).Register("_.key", i))
			if err != nil {
				return nil, fmt.Errorf(`"%s" function: error while mapping %d index (%v): %v`, fnName, i, list[i], err)
			}
			result[i] = v.String()
		}
		return Compile(fmt.Sprintf("list(%s)", strings.Join(result, ",")))
	}
}

var stdFunctions = map[string]StdFunction{
	"string": {
		ReturnType: TypeString,
		Handler: func(args []CallArgument) (Expression, bool, error) {
			if len(args) == 1 && !args[0].Spread && args[0].Type() == TypeString {
				return args[0].Expression, true, nil
			}
			if !areArgsResolved(args) {
				return nil, false, nil
			}
			value, err := resolveArgs(args)
			if err != nil {
				return nil, true, err
			}
			str := ""
			for i := range value {
				next, _ := value[i].StringValue()
				str += next
			}
			return NewValue(str), true, nil
		},
	},
	"list": {
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			v := make([]interface{}, len(value))
			for i := range value {
				v[i] = value[i].Value()
			}
			return NewValue(v), nil
		}),
	},
	"join": {
		ReturnType: TypeString,
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) == 0 || len(value) > 2 {
				return nil, fmt.Errorf(`"join" function expects 1-2 arguments, %d provided`, len(value))
			}
			if value[0].IsNone() {
				return value[0], nil
			}
			if !value[0].IsSlice() {
				return nil, fmt.Errorf(`"join" function expects a slice as 1st argument: %v provided`, value[0].Value())
			}
			slice, err := value[0].SliceValue()
			if err != nil {
				return nil, fmt.Errorf(`"join" function error: reading slice: %w`, err)
			}
			v := make([]string, len(slice))
			for i := range slice {
				v[i], _ = toString(slice[i])
			}
			separator := ","
			if len(value) == 2 {
				separator, _ = value[1].StringValue()
			}
			return NewValue(strings.Join(v, separator)), nil
		}),
	},
	"split": {
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) == 0 || len(value) > 2 {
				return nil, fmt.Errorf(`"split" function expects 1-2 arguments, %d provided`, len(value))
			}
			str, _ := value[0].StringValue()
			separator := ","
			if len(value) == 2 {
				separator, _ = value[1].StringValue()
			}
			return NewValue(strings.Split(str, separator)), nil
		}),
	},
	"int": {
		ReturnType: TypeInt64,
		Handler: func(args []CallArgument) (Expression, bool, error) {
			if len(args) == 1 && !args[0].Spread && args[0].Type() == TypeInt64 {
				return args[0].Expression, true, nil
			}
			if !areArgsResolved(args) {
				return nil, false, nil
			}
			value, err := resolveArgs(args)
			if err != nil {
				return nil, true, err
			}
			if len(value) != 1 {
				return nil, true, fmt.Errorf(`"int" function expects 1 argument, %d provided`, len(value))
			}
			v, err := value[0].IntValue()
			if err != nil {
				return nil, true, err
			}
			return NewValue(v), true, nil
		},
	},
	"bool": {
		ReturnType: TypeBool,
		Handler: func(args []CallArgument) (Expression, bool, error) {
			if len(args) == 1 && !args[0].Spread && args[0].Type() == TypeBool {
				return args[0].Expression, true, nil
			}
			if !areArgsResolved(args) {
				return nil, false, nil
			}
			value, err := resolveArgs(args)
			if err != nil {
				return nil, true, err
			}
			if len(value) != 1 {
				return nil, true, fmt.Errorf(`"bool" function expects 1 argument, %d provided`, len(value))
			}
			v, err := value[0].BoolValue()
			if err != nil {
				return nil, true, err
			}
			return NewValue(v), true, nil
		},
	},
	"float": {
		ReturnType: TypeFloat64,
		Handler: func(args []CallArgument) (Expression, bool, error) {
			if len(args) == 1 && !args[0].Spread && args[0].Type() == TypeFloat64 {
				return args[0].Expression, true, nil
			}
			if !areArgsResolved(args) {
				return nil, false, nil
			}
			value, err := resolveArgs(args)
			if err != nil {
				return nil, true, err
			}
			if len(value) != 1 {
				return nil, true, fmt.Errorf(`"float" function expects 1 argument, %d provided`, len(value))
			}
			v, err := value[0].FloatValue()
			if err != nil {
				return nil, true, err
			}
			return NewValue(v), true, nil
		},
	},
	"tojson": {
		ReturnType: TypeString,
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 1 {
				return nil, fmt.Errorf(`"tojson" function expects 1 argument, %d provided`, len(value))
			}
			b, err := json.Marshal(value[0].Value())
			if err != nil {
				return nil, fmt.Errorf(`"tojson" function had problem marshalling: %w`, err)
			}
			return NewValue(string(b)), nil
		}),
	},
	"json": {
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 1 {
				return nil, fmt.Errorf(`"json" function expects 1 argument, %d provided`, len(value))
			}
			if !value[0].IsString() {
				return nil, fmt.Errorf(`"json" function argument should be a string`)
			}
			var v interface{}
			decoder := json.NewDecoder(strings.NewReader(value[0].Value().(string)))
			decoder.UseNumber()
			err := decoder.Decode(&v)
			if err == nil {
				// Anything after the value is an error, like json.Unmarshal reports it.
				var extra interface{}
				if err = decoder.Decode(&extra); err == io.EOF {
					err = nil
				} else if err == nil {
					err = errors.New("invalid character after top-level value")
				}
			}
			if err == nil {
				v, err = decodeJSONNumbers(v)
			}
			if err != nil {
				return nil, fmt.Errorf(`"json" function had problem unmarshalling: %w`, err)
			}
			return NewValue(v), nil
		}),
	},
	"toyaml": {
		ReturnType: TypeString,
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 1 {
				return nil, fmt.Errorf(`"toyaml" function expects 1 argument, %d provided`, len(value))
			}
			b, err := yaml.Marshal(value[0].Value())
			if err != nil {
				return nil, fmt.Errorf(`"toyaml" function had problem marshalling: %w`, err)
			}
			return NewValue(string(b)), nil
		}),
	},
	"yaml": {
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 1 {
				return nil, fmt.Errorf(`"yaml" function expects 1 argument, %d provided`, len(value))
			}
			if !value[0].IsString() {
				return nil, fmt.Errorf(`"yaml" function argument should be a string`)
			}
			var v interface{}
			err := yaml.Unmarshal([]byte(value[0].Value().(string)), &v)
			if err != nil {
				return nil, fmt.Errorf(`"yaml" function had problem unmarshalling: %w`, err)
			}
			v, err = stringifyYAMLKeys(v)
			if err != nil {
				return nil, fmt.Errorf(`"yaml" function had problem reading the keys: %w`, err)
			}
			return NewValue(v), nil
		}),
	},
	"shellquote": {
		ReturnType: TypeString,
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			args := make([]string, len(value))
			for i := range value {
				args[i], _ = value[i].StringValue()
			}
			return NewValue(shellquote.Join(args...)), nil
		}),
	},
	"shellparse": {
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 1 {
				return nil, fmt.Errorf(`"shellparse" function expects 1 arguments, %d provided`, len(value))
			}
			v, _ := value[0].StringValue()
			words, err := shellquote.Split(v)
			return NewValue(words), err
		}),
	},
	"hash": {
		ReturnType: TypeString,
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) == 0 {
				return nil, fmt.Errorf(`"hash" function expects at least 1 argument, 0 provided`)
			}
			h := sha256.New()
			for i := range value {
				// A string contributes its own bytes, so hash(file("x")) is the hash of
				// the file's contents. Anything else contributes its canonical JSON,
				// which sorts map keys and so stays stable between runs - the
				// expression serialiser makes no such guarantee.
				var encoded []byte
				kind := byte('s')
				if value[i].IsString() {
					str, _ := value[i].StringValue()
					encoded = []byte(str)
				} else {
					var err error
					encoded, err = json.Marshal(value[i].Value())
					if err != nil {
						return nil, fmt.Errorf(`"hash" function: argument %d: %w`, i+1, err)
					}
					kind = 'j'
				}

				// Framed by length, not by a separator. A separator only works if it
				// cannot occur inside an argument, and a string here can be the bytes of
				// a file, so it can contain anything - with a NUL between them,
				// hash("a", "b") and hash("a\x00b") both came to a\x00b\x00, and two
				// different dependency sets shared a cache key.
				//
				// The kind is folded in as well, so a string is never confused with the
				// JSON that happens to spell it.
				var frame [9]byte
				frame[0] = kind
				binary.BigEndian.PutUint64(frame[1:], uint64(len(encoded)))
				_, _ = h.Write(frame[:])
				_, _ = h.Write(encoded)
			}
			return NewValue(hex.EncodeToString(h.Sum(nil))), nil
		}),
	},
	"trim": {
		ReturnType: TypeString,
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 1 {
				return nil, fmt.Errorf(`"trim" function expects 1 argument, %d provided`, len(value))
			}
			if !value[0].IsString() {
				return nil, fmt.Errorf(`"trim" function argument should be a string`)
			}
			str, _ := value[0].StringValue()
			return NewValue(strings.TrimSpace(str)), nil
		}),
	},
	"len": {
		ReturnType: TypeInt64,
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 1 {
				return nil, fmt.Errorf(`"len" function expects 1 argument, %d provided`, len(value))
			}
			if value[0].IsSlice() {
				v, err := value[0].SliceValue()
				return NewValue(int64(len(v))), err
			}
			if value[0].IsString() {
				// Count characters, not bytes, so it matches the indexes at() takes.
				v, err := value[0].StringValue()
				return NewValue(int64(utf8.RuneCountInString(v))), err
			}
			if value[0].IsMap() {
				v, err := value[0].MapValue()
				return NewValue(int64(len(v))), err
			}
			return nil, fmt.Errorf(`"len" function expects string, slice or map, %v provided`, value[0])
		}),
	},
	"floor": {
		ReturnType: TypeInt64,
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 1 {
				return nil, fmt.Errorf(`"floor" function expects 1 argument, %d provided`, len(value))
			}
			if i, ok := wholeNumber(value[0]); ok {
				return NewValue(i), nil
			}
			f, err := value[0].FloatValue()
			if err != nil {
				return nil, fmt.Errorf(`"floor" function expects a number, %s provided: %v`, value[0], err)
			}
			i, err := floatToInt(math2.Floor(f))
			if err != nil {
				return nil, fmt.Errorf(`"floor" function: %v`, err)
			}
			return NewValue(i), nil
		}),
	},
	"ceil": {
		ReturnType: TypeInt64,
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 1 {
				return nil, fmt.Errorf(`"ceil" function expects 1 argument, %d provided`, len(value))
			}
			if i, ok := wholeNumber(value[0]); ok {
				return NewValue(i), nil
			}
			f, err := value[0].FloatValue()
			if err != nil {
				return nil, fmt.Errorf(`"ceil" function expects a number, %s provided: %v`, value[0], err)
			}
			i, err := floatToInt(math2.Ceil(f))
			if err != nil {
				return nil, fmt.Errorf(`"ceil" function: %v`, err)
			}
			return NewValue(i), nil
		}),
	},
	"round": {
		ReturnType: TypeInt64,
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 1 {
				return nil, fmt.Errorf(`"round" function expects 1 argument, %d provided`, len(value))
			}
			if i, ok := wholeNumber(value[0]); ok {
				return NewValue(i), nil
			}
			f, err := value[0].FloatValue()
			if err != nil {
				return nil, fmt.Errorf(`"round" function expects a number, %s provided: %v`, value[0], err)
			}
			i, err := floatToInt(math2.Round(f))
			if err != nil {
				return nil, fmt.Errorf(`"round" function: %v`, err)
			}
			return NewValue(i), nil
		}),
	},
	"chunk": {
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 2 {
				return nil, fmt.Errorf(`"chunk" function expects 2 arguments, %d provided`, len(value))
			}
			list, err := value[0].SliceValue()
			if err != nil {
				return nil, fmt.Errorf(`"chunk" function expects 1st argument to be a list, %s provided: %v`, value[0], err)
			}
			size, err := value[1].IntValue()
			if err != nil {
				return nil, fmt.Errorf(`"chunk" function expects 2nd argument to be integer, %s provided: %v`, value[1], err)
			}
			if size <= 0 {
				return nil, fmt.Errorf(`"chunk" function expects 2nd argument to be >= 1, %s provided: %v`, value[1], err)
			}
			chunks := make([][]interface{}, 0)
			l := int64(len(list))
			for i := int64(0); i < l; i += size {
				end := i + size
				if end > l {
					end = l
				}
				chunks = append(chunks, list[i:end])
			}
			return NewValue(chunks), nil
		}),
	},
	"at": {
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 2 {
				return nil, fmt.Errorf(`"at" function expects 2 arguments, %d provided`, len(value))
			}
			if value[0].IsSlice() {
				v, _ := value[0].SliceValue()
				k, err := value[1].IntValue()
				if err != nil {
					return nil, fmt.Errorf(`"at" function expects 2nd argument to be number for list, %s provided`, value[1])
				}
				if k >= 0 && k < int64(len(v)) {
					return NewValue(v[int(k)]), nil
				}
				return nil, fmt.Errorf(`"at" function: error: out of bounds (length=%d, index=%d)`, len(v), k)
			}
			if value[0].IsMap() {
				v, _ := value[0].MapValue()
				k, _ := value[1].StringValue()
				item, ok := v[k]
				if ok {
					return NewValue(item), nil
				}
				return None, nil
			}
			if value[0].IsString() {
				v, _ := value[0].StringValue()
				k, err := value[1].IntValue()
				if err != nil {
					return nil, fmt.Errorf(`"at" function expects 2nd argument to be number for string, %s provided`, value[1])
				}
				// Index by rune, so multibyte characters come back whole. Indexing the
				// string directly would yield a byte, which serializes as a number, and
				// slicing a single byte would split multibyte characters into invalid UTF-8.
				runes := []rune(v)
				if k >= 0 && k < int64(len(runes)) {
					return NewValue(string(runes[int(k)])), nil
				}
				return nil, fmt.Errorf(`"at" function: error: out of bounds (length=%d, index=%d)`, len(runes), k)
			}
			return nil, fmt.Errorf(`"at" function can be performed only on lists, maps and strings: %s provided`, value[0])
		}),
	},
	"map": {
		Handler: ToStdFunctionHandler(mapHandler("map")),
	},
	// _wc is the internal wildcard-map function used by the wildcard accessor
	// compiler. It has the same semantics as "map" but a distinct name so that
	// IsWildcardAccessorOnly can identify compiler-generated expressions.
	wildcardMapFn: {
		Handler: ToStdFunctionHandler(mapHandler(wildcardMapFn)),
	},
	"entries": {
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 1 {
				return nil, fmt.Errorf(`"entries" function expects 1 argument, %d provided`, len(value))
			}
			dict, err := value[0].MapValue()
			if err != nil {
				return nil, fmt.Errorf(`"entries" function expects 1st argument to be a map, %s provided: %v`, value[0], err)
			}
			// Sorted by key, so the order is the same on every run, like in tojson().
			list := make([]MapEntry, 0, len(dict))
			for _, k := range slices.Sorted(maps.Keys(dict)) {
				list = append(list, MapEntry{Key: k, Value: dict[k]})
			}
			return NewValue(list), nil
		}),
	},
	"filter": {
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 2 {
				return nil, fmt.Errorf(`"filter" function expects 2 arguments, %d provided`, len(value))
			}
			list, err := value[0].SliceValue()
			if err != nil {
				return nil, fmt.Errorf(`"filter" function expects 1st argument to be a list, %s provided: %v`, value[0], err)
			}
			exprStr, _ := value[1].StringValue()
			expr, err := Compile(exprStr)
			if err != nil {
				return nil, fmt.Errorf(`"filter" function expects 2nd argument to be valid expression, '%s' provided: %v`, value[1], err)
			}
			result := make([]interface{}, 0)
			for i := 0; i < len(list); i++ {
				ex, _ := Compile(expr.String())
				v, err := ex.Resolve(NewMachine().Register("_.value", list[i]).Register("_.index", i).Register("_.key", i))
				if err != nil {
					return nil, fmt.Errorf(`"filter" function: error while filtering %d index (%v): %v`, i, list[i], err)
				}
				if v.Static() == nil {
					// TODO: It shouldn't fail then
					return nil, fmt.Errorf(`"filter" function: could not resolve filter for %d index (%v): %s`, i, list[i], v)
				}
				b, err := v.Static().BoolValue()
				if err != nil {
					return nil, fmt.Errorf(`"filter" function: could not resolve filter for %d index (%v) as boolean: %s`, i, list[i], err)
				}
				if b {
					result = append(result, list[i])
				}
			}
			return NewValue(result), nil
		}),
	},
	"eval": {
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 1 {
				return nil, fmt.Errorf(`"eval" function expects 1 argument, %d provided`, len(value))
			}
			exprStr, _ := value[0].StringValue()
			expr, err := Compile(exprStr)
			if err != nil {
				return nil, fmt.Errorf(`"eval" function: %s: error: %v`, value[0], err)
			}
			return expr, nil
		}),
	},
	"jq": {
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 2 {
				return nil, fmt.Errorf(`"jq" function expects 2 arguments, %d provided`, len(value))
			}
			queryStr, _ := value[1].StringValue()
			query, err := gojq.Parse(queryStr)
			if err != nil {
				return nil, fmt.Errorf(`"jq" error: could not parse the query: %s: %v`, queryStr, err)
			}

			// Marshal data to basic types
			bytes, err := json.Marshal(value[0].Value())
			if err != nil {
				return nil, fmt.Errorf(`"jq" error: could not marshal the value: %v: %v`, value[0].Value(), err)
			}
			// Decode numbers as json.Number, which gojq reads exactly. Decoding them into
			// float64 rounded every integer above 2^53, like IDs and timestamps in nanoseconds.
			var v interface{}
			decoder := json.NewDecoder(strings.NewReader(string(bytes)))
			decoder.UseNumber()
			_ = decoder.Decode(&v)

			// Run query against the value
			ctx, ctxCancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer ctxCancel()
			iter := query.RunWithContext(ctx, v)
			result := make([]interface{}, 0)
			for {
				v, ok := iter.Next()
				if !ok {
					break
				}
				if err, ok := v.(error); ok {
					return nil, errors.Wrapf(err, `"jq" error: executing: %s`, queryStr)
				}
				// The values the query passes through are still json.Number.
				v, err := decodeJSONNumbers(v)
				if err != nil {
					return nil, errors.Wrapf(err, `"jq" error: reading the result: %s`, queryStr)
				}
				result = append(result, v)
			}
			return NewValue(result), nil
		}),
	},
	"relpath": {
		ReturnType: TypeString,
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 1 && len(value) != 2 {
				return nil, fmt.Errorf(`"relpath" function expects 1-2 arguments, %d provided`, len(value))
			}
			destinationPath, _ := value[0].StringValue()
			sourcePath := "/"
			if len(value) == 2 {
				sourcePath, _ = value[1].StringValue()
			} else {
				cwd, err := os.Getwd()
				if err == nil {
					sourcePath = cwd
				}
			}
			destinationPath, err := filepath.Abs(destinationPath)
			if err != nil {
				return nil, err
			}
			sourcePath, err = filepath.Abs(sourcePath)
			if err != nil {
				return nil, err
			}
			v, err := filepath.Rel(sourcePath, destinationPath)
			return NewValue(v), err
		}),
	},
	"abspath": {
		ReturnType: TypeString,
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 1 && len(value) != 2 {
				return nil, fmt.Errorf(`"abspath" function expects 1-2 arguments, %d provided`, len(value))
			}
			destinationPath, _ := value[0].StringValue()
			if filepath.IsAbs(destinationPath) {
				return NewValue(filepath.Clean(destinationPath)), nil
			}

			sourcePath := "/"
			if len(value) == 2 {
				sourcePath, _ = value[1].StringValue()
			} else {
				cwd, err := os.Getwd()
				if err == nil {
					sourcePath = cwd
				}
			}
			sourcePath, err := filepath.Abs(sourcePath)
			if err != nil {
				return nil, err
			}
			return NewValue(filepath.Join(sourcePath, destinationPath)), err
		}),
	},
	"range": {
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 1 && len(value) != 2 {
				return nil, fmt.Errorf(`"range" function expects 1-2 arguments, %d provided`, len(value))
			}

			// Compute start value
			start, err := value[0].IntValue()
			if err != nil {
				return nil, fmt.Errorf(`"range" function expects integer arguments, %s provided`, value[0].String())
			}

			// Compute end value
			var end int64
			if len(value) == 1 {
				end = start
				start = 0
			} else {
				end, err = value[1].IntValue()
				if err != nil {
					return nil, fmt.Errorf(`"range" function expects integer arguments, %s provided`, value[1].String())
				}
			}

			// Build a range (inclusive start, exclusive end)
			items := int64(math2.Max(0, float64(end-start)))
			result := make([]int64, items)
			for i := int64(0); i < items; i++ {
				result[i] = start + i
			}
			return NewValue(result), nil
		}),
	},
	"date": {
		ReturnType: TypeString,
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) == 0 {
				return NewValue(time.Now().UTC().Format(RFC3339Millis)), nil
			} else if len(value) == 1 {
				format, _ := value[0].StringValue()
				return NewValue(time.Now().UTC().Format(format)), nil
			}
			return nil, fmt.Errorf(`"date" function expects 0-1 arguments, %d provided`, len(value))
		}),
	},
	"any": {
		Handler: func(args []CallArgument) (Expression, bool, error) {
			// A literal null is noneValue; a null read from data, like json(), is nil.
			isNull := func(v interface{}) bool { return v == nil || isNone(v) }
			resolved := true
			for i := range args {
				value := args[i].Static()
				if value == nil {
					resolved = false
					continue
				}
				if !args[i].Spread {
					if isNull(value.Value()) {
						continue
					}
					return value, true, nil
				}
				items, err := value.SliceValue()
				if err != nil {
					return nil, true, fmt.Errorf("spread operator (...) used against non-list parameter: %s", value)
				}
				for _, item := range items {
					if !isNull(item) {
						return NewValue(item), true, nil
					}
				}
			}
			if resolved {
				return None, true, nil
			}
			return nil, false, nil
		},
	},
	"makepath": {
		ReturnType: TypeString,
		Handler: ToStdFunctionHandler(func(value ...StaticValue) (Expression, error) {
			if len(value) != 2 {
				return nil, fmt.Errorf(`"makePath" function expects 2 argument, %d provided`, len(value))
			}
			parentPathStr, err := value[0].StringValue()
			if err != nil {
				return nil, fmt.Errorf(`"makePath" function: %s: error: %v`, value[0], err)
			}
			pathStr, err := value[1].StringValue()
			if err != nil {
				return nil, fmt.Errorf(`"makePath" function: %s: error: %v`, value[1], err)
			}
			if filepath.IsAbs(pathStr) {
				return NewValue(pathStr), nil
			}
			if parentPathStr == "" {
				return NewValue(pathStr), nil
			}
			return NewValue(filepath.Join(parentPathStr, pathStr)), nil
		}),
	},
}

const (
	stringCastStdFn = "string"
	boolCastStdFn   = "bool"
	intCastStdFn    = "int"
	floatCastStdFn  = "float"
)

// decodeJSONNumbers turns the json.Number values of a decoded document into int64 when
// they are whole numbers that fit, and into float64 otherwise. Decoding straight into
// float64 rounded every integer above 2^53, like IDs and timestamps in nanoseconds,
// while yaml() kept them exact.
func decodeJSONNumbers(v interface{}) (interface{}, error) {
	var err error
	switch t := v.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i, nil
		}
		// Out of range for a float64 too, like 1e400, which json.Unmarshal rejected.
		f, err := t.Float64()
		if err != nil {
			return nil, err
		}
		return f, nil
	case map[string]interface{}:
		for k := range t {
			if t[k], err = decodeJSONNumbers(t[k]); err != nil {
				return nil, err
			}
		}
		return t, nil
	case []interface{}:
		for i := range t {
			if t[i], err = decodeJSONNumbers(t[i]); err != nil {
				return nil, err
			}
		}
		return t, nil
	}
	return v, nil
}

// wholeNumber returns the value of an integer as it is. floor(), ceil() and round()
// went through float64 for them too, which holds only 53 bits, so a large one like a
// timestamp in nanoseconds came back changed.
func wholeNumber(v StaticValue) (int64, bool) {
	switch v.Value().(type) {
	case int, int8, int16, int32, int64, uint8, uint16, uint32:
		i, err := v.IntValue()
		return i, err == nil
	}
	return 0, false
}

// stringifyYAMLKeys turns the maps with non-string keys, which YAML decodes for keys
// like 200 or true, into maps with string keys. JSON can't encode the former, so the
// value printed as null and tojson() failed on it.
func stringifyYAMLKeys(v interface{}) (interface{}, error) {
	switch t := v.(type) {
	case map[string]interface{}:
		for k := range t {
			item, err := stringifyYAMLKeys(t[k])
			if err != nil {
				return nil, err
			}
			t[k] = item
		}
		return t, nil
	case map[interface{}]interface{}:
		res := make(map[string]interface{}, len(t))
		for k := range t {
			key, err := toString(k)
			if err != nil {
				return nil, err
			}
			if _, ok := res[key]; ok {
				return nil, fmt.Errorf("duplicate key %q after converting the keys to strings", key)
			}
			item, err := stringifyYAMLKeys(t[k])
			if err != nil {
				return nil, err
			}
			res[key] = item
		}
		return res, nil
	case []interface{}:
		for i := range t {
			item, err := stringifyYAMLKeys(t[i])
			if err != nil {
				return nil, err
			}
			t[i] = item
		}
		return t, nil
	}
	return v, nil
}

type MapEntry struct {
	Key   string      `json:"key"`
	Value interface{} `json:"value"`
}

func CastToString(v Expression) Expression {
	if v.Static() != nil {
		return NewStringValue(v.Static().Value())
	} else if v.Type() == TypeString {
		return v
	}
	return newCall(stringCastStdFn, []CallArgument{{Expression: v}})
}

func CastToBool(v Expression) Expression {
	if v.Type() == TypeBool {
		return v
	}
	return newCall(boolCastStdFn, []CallArgument{{Expression: v}})
}

func CastToInt(v Expression) Expression {
	if v.Type() == TypeInt64 {
		return v
	}
	return newCall(intCastStdFn, []CallArgument{{Expression: v}})
}

func CastToFloat(v Expression) Expression {
	if v.Type() == TypeFloat64 {
		return v
	}
	return newCall(floatCastStdFn, []CallArgument{{Expression: v}})
}

func IsStdFunction(name string) bool {
	_, ok := stdFunctions[name]
	return ok
}

func GetStdFunctionReturnType(name string) Type {
	return stdFunctions[name].ReturnType
}

func CallStdFunction(name string, value ...interface{}) (Expression, error) {
	fn, ok := stdFunctions[name]
	if !ok {
		return nil, fmt.Errorf("function '%s' doesn't exists in standard library", name)
	}
	r := make([]CallArgument, 0, len(value))
	for i := 0; i < len(value); i++ {
		if v, ok := value[i].(StaticValue); ok {
			r = append(r, CallArgument{Expression: v})
		} else if v, ok := value[i].(Expression); ok {
			return nil, fmt.Errorf("expression functions can be called only with static values: %s provided", v)
		} else {
			r = append(r, CallArgument{Expression: NewValue(value[i])})
		}
	}
	v, _, err := fn.Handler(r)
	return v, err
}

func (*stdMachine) Get(name string) (Expression, bool, error) {
	return nil, false, nil
}

func (*stdMachine) Call(name string, args []CallArgument) (Expression, bool, error) {
	fn, ok := stdFunctions[name]
	if !ok {
		return nil, false, nil
	}
	return fn.Handler(args)
}
