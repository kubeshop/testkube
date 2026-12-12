// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//     https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package agentoutputs

import (
	"fmt"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/data"
)

// CheckValue checks the text of one output against its schema. It returns the value that the
// step publishes. The processor uses it for a literal default, and the toolkit for each value.
func CheckValue(schema testworkflowsv1.ParameterSchema, text string) (string, error) {
	// The init process trims an output.
	text = strings.TrimSpace(text)

	switch schema.Type {
	case testworkflowsv1.ParameterTypeBoolean:
		if text != "true" && text != "false" {
			return "", fmt.Errorf("the value %q is not true or false", text)
		}
	case testworkflowsv1.ParameterTypeInteger:
		number, ok := parseInteger(text)
		if !ok {
			return "", fmt.Errorf("the value %q is not an integer", text)
		}
		if err := checkInteger(schema.ParameterNumberSchema, number); err != nil {
			return "", err
		}
		// A later step compares the text, so "+7" and "7.0" publish as "7".
		text = strconv.FormatInt(number, 10)
	case testworkflowsv1.ParameterTypeNumber:
		number, ok := parseNumber(text)
		if !ok {
			return "", fmt.Errorf("the value %q is not a number", text)
		}
		if err := checkNumber(schema.ParameterNumberSchema, number); err != nil {
			return "", err
		}
		// A later step compares the text, so 1000000 must not publish as 1e+06.
		text = strconv.FormatFloat(number, 'f', -1, 64)
	default:
		if err := checkString(schema.ParameterStringSchema, text); err != nil {
			return "", err
		}
	}
	// The enum check reads the published form, so "7.0" matches an integer enum value "7".
	// CheckSchemas keeps numeric enum values in that form.
	if len(schema.Enum) > 0 && !slices.Contains(schema.Enum, text) {
		return "", fmt.Errorf("the value %q is not one of %s", text, strings.Join(schema.Enum, ", "))
	}
	if len(text) > data.MaxOutputSize {
		return "", fmt.Errorf("the value has %d bytes, and a step output holds %d", len(text), data.MaxOutputSize)
	}
	return text, nil
}

// decimal accepts a number in decimal form, as JSON writes it, with an optional "+". Go also parses
// hexadecimal forms, "_" between digits, NaN and Inf, and an expression cannot compare these.
var decimal = regexp.MustCompile(`^[+-]?([0-9]+(\.[0-9]*)?|\.[0-9]+)([eE][+-]?[0-9]+)?$`)

// parseNumber returns the value of a finite number in decimal form.
func parseNumber(text string) (float64, bool) {
	if !decimal.MatchString(text) {
		return 0, false
	}
	number, err := strconv.ParseFloat(text, 64)
	return number, err == nil
}

// parseInteger returns the value of an integer in decimal form. It accepts a number with no
// fraction, such as 3.0 or 1e2, because JSON has one number type and a model can write either.
func parseInteger(text string) (int64, bool) {
	if !decimal.MatchString(text) {
		return 0, false
	}
	if number, err := strconv.ParseInt(text, 10, 64); err == nil {
		return number, true
	}
	// A float64 rounds a long integer, so the exact value comes from a rational number. A large
	// exponent makes that number very large, and no int64 needs one.
	if i := strings.IndexAny(text, "eE"); i >= 0 {
		exponent, err := strconv.Atoi(text[i+1:])
		if err != nil || exponent < -maxIntegerExponent || exponent > maxIntegerExponent {
			return 0, false
		}
	}
	value, ok := new(big.Rat).SetString(strings.TrimPrefix(text, "+"))
	if !ok || !value.IsInt() || !value.Num().IsInt64() {
		return 0, false
	}
	return value.Num().Int64(), true
}

// maxIntegerExponent limits the exponent of an integer in decimal form.
const maxIntegerExponent = 400

// checkInteger applies the limits of the schema with integer arithmetic, because a float64 cannot
// tell two large integers apart.
func checkInteger(schema testworkflowsv1.ParameterNumberSchema, number int64) error {
	if schema.Minimum != nil && number < *schema.Minimum {
		return fmt.Errorf("the value %d is below the minimum %d", number, *schema.Minimum)
	}
	if schema.Maximum != nil && number > *schema.Maximum {
		return fmt.Errorf("the value %d is above the maximum %d", number, *schema.Maximum)
	}
	if schema.ExclusiveMinimum != nil && number <= *schema.ExclusiveMinimum {
		return fmt.Errorf("the value %d is not above %d", number, *schema.ExclusiveMinimum)
	}
	if schema.ExclusiveMaximum != nil && number >= *schema.ExclusiveMaximum {
		return fmt.Errorf("the value %d is not below %d", number, *schema.ExclusiveMaximum)
	}
	if schema.MultipleOf != nil && *schema.MultipleOf != 0 && number%*schema.MultipleOf != 0 {
		return fmt.Errorf("the value %d is not a multiple of %d", number, *schema.MultipleOf)
	}
	return nil
}

func checkString(schema testworkflowsv1.ParameterStringSchema, text string) error {
	length := int64(utf8.RuneCountInString(text))
	if schema.MinLength != nil && length < *schema.MinLength {
		return fmt.Errorf("the value has %d characters, and the minimum is %d", length, *schema.MinLength)
	}
	if schema.MaxLength != nil && length > *schema.MaxLength {
		return fmt.Errorf("the value has %d characters, and the maximum is %d", length, *schema.MaxLength)
	}
	if schema.Pattern != "" {
		pattern, err := compilePattern(schema.Pattern)
		if err != nil {
			return fmt.Errorf("the pattern is not a regular expression: %w", err)
		}
		if !matchesWhole(pattern, text) {
			return fmt.Errorf("the value %q does not match the pattern %s", text, schema.Pattern)
		}
	}
	return nil
}

// compilePattern compiles the pattern as the author wrote it, so the error is the error of that
// pattern. Text around the pattern, such as ^(?: and )$, can make a pattern that is not valid
// compile with other alternatives, or make a valid pattern such as \Qgo fail.
func compilePattern(pattern string) (*regexp.Regexp, error) {
	compiled, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	// The leftmost-longest match starts at 0 and ends at the end of the text when a match of the
	// whole text exists.
	compiled.Longest()
	return compiled, nil
}

// matchesWhole reports whether the pattern matches the whole text. A pattern such as go|no-go
// would otherwise accept a value with more text, and a later step can give that text to a shell.
func matchesWhole(pattern *regexp.Regexp, text string) bool {
	match := pattern.FindStringIndex(text)
	return match != nil && match[0] == 0 && match[1] == len(text)
}

func checkNumber(schema testworkflowsv1.ParameterNumberSchema, number float64) error {
	if schema.Minimum != nil && number < float64(*schema.Minimum) {
		return fmt.Errorf("the value %v is below the minimum %d", number, *schema.Minimum)
	}
	if schema.Maximum != nil && number > float64(*schema.Maximum) {
		return fmt.Errorf("the value %v is above the maximum %d", number, *schema.Maximum)
	}
	if schema.ExclusiveMinimum != nil && number <= float64(*schema.ExclusiveMinimum) {
		return fmt.Errorf("the value %v is not above %d", number, *schema.ExclusiveMinimum)
	}
	if schema.ExclusiveMaximum != nil && number >= float64(*schema.ExclusiveMaximum) {
		return fmt.Errorf("the value %v is not below %d", number, *schema.ExclusiveMaximum)
	}
	if schema.MultipleOf != nil && *schema.MultipleOf != 0 && math.Mod(number, float64(*schema.MultipleOf)) != 0 {
		return fmt.Errorf("the value %v is not a multiple of %d", number, *schema.MultipleOf)
	}
	return nil
}
