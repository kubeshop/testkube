package expressions

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	math2 "math"
	"reflect"
	"strconv"
	"strings"
)

func toString(s interface{}) (string, error) {
	// Fast track
	v, ok := s.(string)
	if ok {
		return v, nil
	}
	if isNone(s) {
		return "", nil
	}
	// Convert
	if isNumber(s) {
		switch v := s.(type) {
		case float64:
			return formatFloat(v, 64), nil
		case float32:
			return formatFloat(float64(v), 32), nil
		}
		return fmt.Sprintf("%v", s), nil
	}
	if isSlice(s) {
		var err error
		value := reflect.ValueOf(s)
		results := make([]string, value.Len())
		for i := 0; i < value.Len(); i++ {
			results[i], err = toString(value.Index(i).Interface())
			if err != nil {
				err = fmt.Errorf("error while converting '%v' slice item: %v", value.Index(i), err)
				return "", err
			}
		}
		return strings.Join(results, ","), nil
	}
	b, err := json.Marshal(s)
	if err != nil {
		return "", fmt.Errorf("error while converting '%v' map to JSON: %v", s, err)
	}
	r := string(b)
	if isMap(s) && r == "null" {
		return "{}", nil
	}
	return r, nil
}

// formatFloat prints a number in plain digits, like JSON does, and only falls back
// to the exponent form for very large or very small values. %v printed 1000000 as
// 1e+06, and numbers come out of the parser and math operations as float64.
func formatFloat(f float64, bitSize int) string {
	abs := math2.Abs(f)
	if abs != 0 && (abs < 1e-6 || abs >= 1e21) {
		return strconv.FormatFloat(f, 'g', -1, bitSize)
	}
	return strconv.FormatFloat(f, 'f', -1, bitSize)
}

func toFloat(s interface{}) (float64, error) {
	// Fast track
	if v, ok := s.(float64); ok {
		return v, nil
	}
	if isNone(s) {
		return 0, nil
	}
	// Convert
	str, err := toString(s)
	if err != nil {
		return 0, err
	}
	v, err := strconv.ParseFloat(str, 64)
	if err != nil {
		// The error of strconv repeats the value, so only its cause is kept.
		var numErr *strconv.NumError
		if errors.As(err, &numErr) {
			err = numErr.Err
		}
		return 0, fmt.Errorf("error while converting value to number: %q: %v", str, err)
	}
	return v, nil
}

func toInt(s interface{}) (int64, error) {
	// Fast track
	if v, ok := s.(int64); ok {
		return v, nil
	}
	if v, ok := s.(int); ok {
		return int64(v), nil
	}
	if v, ok := s.(float64); ok {
		return floatToInt(v)
	}
	if isNone(s) {
		return 0, nil
	}
	// Whole numbers are parsed as they are. A float64 holds only 53 bits, so going
	// through it rounded anything above 2^53, like a timestamp in nanoseconds.
	if str, err := toString(s); err == nil {
		if v, err := strconv.ParseInt(str, 10, 64); err == nil {
			return v, nil
		}
	}
	// Convert
	v, err := toFloat(s)
	if err != nil {
		return 0, err
	}
	return floatToInt(v)
}

// floatToInt truncates f to an int64. Go leaves the conversion of NaN, infinity or a
// number outside the int64 range undefined (on amd64 it gives -9223372036854775808),
// so those are reported as an error instead.
func floatToInt(f float64) (int64, error) {
	// -2^63 is exact in a float64, 2^63 is the first value above math.MaxInt64.
	if math2.IsNaN(f) || f < -(1<<63) || f >= 1<<63 {
		return 0, fmt.Errorf("error while converting value to integer: %s does not fit in an integer", formatFloat(f, 64))
	}
	return int64(f), nil
}

func toBool(s interface{}) (bool, error) {
	// Fast track
	if v, ok := s.(bool); ok {
		return v, nil
	}
	if isNone(s) {
		return false, nil
	}
	if isMap(s) || isSlice(s) {
		return reflect.ValueOf(s).Len() > 0, nil
	}
	// Convert
	value, err := toString(s)
	if err != nil {
		return false, fmt.Errorf("error while converting value to bool: %v", err)
	}
	return value != "" && value != "false" && value != "0" && value != "off", nil
}

func toMap(s interface{}) (map[string]interface{}, error) {
	// Fast track
	if v, ok := s.(map[string]interface{}); ok {
		return v, nil
	}
	if isNone(s) {
		return nil, nil
	}
	// Convert
	if isStruct(s) {
		v, err := json.Marshal(s)
		if err != nil {
			return nil, fmt.Errorf("error while marshaling value: %v: %v", s, err)
		}
		// Use the same number types as literals so MapEntry values keep large integers exact.
		decoder := json.NewDecoder(bytes.NewReader(v))
		decoder.UseNumber()
		if err = decoder.Decode(&s); err == nil {
			s, err = decodeLiteralNumbers(s)
		}
		if err != nil {
			return nil, fmt.Errorf("error while unmarshaling value: %v: %v", s, err)
		}
	}
	if isMap(s) {
		value := reflect.ValueOf(s)
		res := make(map[string]interface{}, value.Len())
		for _, k := range value.MapKeys() {
			kk, err := toString(k.Interface())
			if err != nil {
				return nil, fmt.Errorf("error while converting map key to string: %v: %v", k, err)
			}
			res[kk] = value.MapIndex(k).Interface()
		}
		return res, nil
	}
	if isSlice(s) {
		value := reflect.ValueOf(s)
		res := make(map[string]interface{}, value.Len())
		for i := 0; i < value.Len(); i++ {
			res[strconv.Itoa(i)] = value.Index(i).Interface()
		}
		return res, nil
	}
	return nil, fmt.Errorf("error while converting value to map: %v", s)
}

func toSlice(s interface{}) ([]interface{}, error) {
	// Fast track
	if v, ok := s.([]interface{}); ok {
		return v, nil
	}
	if isNone(s) {
		return nil, nil
	}
	// Convert
	if isSlice(s) {
		value := reflect.ValueOf(s)
		res := make([]interface{}, value.Len())
		for i := 0; i < value.Len(); i++ {
			res[i] = value.Index(i).Interface()
		}
		return res, nil
	}
	if isMap(s) {
		return nil, fmt.Errorf("error while converting map to slice: %v", s)
	}
	return nil, fmt.Errorf("error while converting value to slice: %v", s)
}
