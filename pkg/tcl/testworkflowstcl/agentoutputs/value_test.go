// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//     https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package agentoutputs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
)

func int64Ptr(v int64) *int64 { return &v }

func numberSchema(typ testworkflowsv1.ParameterType, number testworkflowsv1.ParameterNumberSchema) testworkflowsv1.ParameterSchema {
	return testworkflowsv1.ParameterSchema{Type: typ, ParameterNumberSchema: number}
}

func stringSchema(str testworkflowsv1.ParameterStringSchema) testworkflowsv1.ParameterSchema {
	return testworkflowsv1.ParameterSchema{ParameterStringSchema: str}
}

func TestCheckValue(t *testing.T) {
	integer := testworkflowsv1.ParameterTypeInteger
	number := testworkflowsv1.ParameterTypeNumber

	tests := []struct {
		name    string
		schema  testworkflowsv1.ParameterSchema
		text    string
		want    string
		wantErr string
	}{
		{name: "trims the value, because the init process trims an output", text: "  go \n", want: "go"},
		{name: "accepts a value of the enum", schema: testworkflowsv1.ParameterSchema{Enum: []string{"go", "no-go"}}, text: "no-go", want: "no-go"},
		{name: "refuses a value that is not in the enum", schema: testworkflowsv1.ParameterSchema{Enum: []string{"go", "no-go"}}, text: "maybe", wantErr: `the value "maybe" is not one of go, no-go`},
		{name: "accepts true as a boolean", schema: testworkflowsv1.ParameterSchema{Type: testworkflowsv1.ParameterTypeBoolean}, text: "true", want: "true"},
		{name: "refuses a boolean that is not true or false", schema: testworkflowsv1.ParameterSchema{Type: testworkflowsv1.ParameterTypeBoolean}, text: "yes", wantErr: `the value "yes" is not true or false`},
		{name: "refuses an integer with a fraction", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{}), text: "1.5", wantErr: `the value "1.5" is not an integer`},
		{name: "refuses NaN as a number", schema: numberSchema(number, testworkflowsv1.ParameterNumberSchema{}), text: "NaN", wantErr: `the value "NaN" is not a number`},
		{name: "publishes an integer with a plus sign in its short form", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{}), text: "+7", want: "7"},
		{name: "accepts an integer with a zero fraction and publishes it in its short form", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{}), text: "3.0", want: "3"},
		{name: "accepts an integer with an exponent", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{}), text: "1e2", want: "100"},
		{name: "keeps the precision of a large integer", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{}), text: "9007199254740993", want: "9007199254740993"},
		{name: "matches an integer enum value in the published form", schema: testworkflowsv1.ParameterSchema{Type: testworkflowsv1.ParameterTypeInteger, Enum: []string{"7", "8"}}, text: "7.0", want: "7"},
		{name: "keeps the precision of a large integer with a zero fraction", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{}), text: "9007199254740993.0", want: "9007199254740993"},
		{name: "refuses a large integer with a small fraction", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{}), text: "9007199254740993.5", wantErr: `the value "9007199254740993.5" is not an integer`},
		{name: "refuses an integer one above a large maximum", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{Maximum: int64Ptr(9007199254740992)}), text: "9007199254740993", wantErr: "the value 9007199254740993 is above the maximum 9007199254740992"},
		{name: "refuses an integer with an exponent that no integer needs", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{}), text: "1e-999999999", wantErr: `the value "1e-999999999" is not an integer`},
		{name: "refuses an integer above the int64 range", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{}), text: "1e19", wantErr: `the value "1e19" is not an integer`},
		{name: "refuses a hexadecimal integer", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{}), text: "0x1p4", wantErr: `the value "0x1p4" is not an integer`},
		{name: "refuses an integer with an underscore", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{}), text: "1_0", wantErr: `the value "1_0" is not an integer`},
		{name: "publishes a number in its short form", schema: numberSchema(number, testworkflowsv1.ParameterNumberSchema{}), text: "+0.50", want: "0.5"},
		{name: "publishes a large number with no exponent", schema: numberSchema(number, testworkflowsv1.ParameterNumberSchema{}), text: "1e6", want: "1000000"},
		{name: "publishes a small number with no exponent", schema: numberSchema(number, testworkflowsv1.ParameterNumberSchema{}), text: "0.00001", want: "0.00001"},
		{name: "refuses a hexadecimal number", schema: numberSchema(number, testworkflowsv1.ParameterNumberSchema{}), text: "0x1p4", wantErr: `the value "0x1p4" is not a number`},
		{name: "refuses a number above the float64 range", schema: numberSchema(number, testworkflowsv1.ParameterNumberSchema{}), text: "1e400", wantErr: `the value "1e400" is not a number`},
		{name: "refuses a value below the minimum", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{Minimum: int64Ptr(0)}), text: "-1", wantErr: "the value -1 is below the minimum 0"},
		{name: "accepts the minimum", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{Minimum: int64Ptr(0)}), text: "0", want: "0"},
		{name: "refuses a value above the maximum", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{Maximum: int64Ptr(100)}), text: "101", wantErr: "the value 101 is above the maximum 100"},
		{name: "accepts the maximum", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{Maximum: int64Ptr(100)}), text: "100", want: "100"},
		{name: "refuses the exclusive minimum", schema: numberSchema(number, testworkflowsv1.ParameterNumberSchema{ExclusiveMinimum: int64Ptr(0)}), text: "0", wantErr: "the value 0 is not above 0"},
		{name: "accepts a value above the exclusive minimum", schema: numberSchema(number, testworkflowsv1.ParameterNumberSchema{ExclusiveMinimum: int64Ptr(0)}), text: "0.5", want: "0.5"},
		{name: "refuses the exclusive maximum", schema: numberSchema(number, testworkflowsv1.ParameterNumberSchema{ExclusiveMaximum: int64Ptr(1)}), text: "1", wantErr: "the value 1 is not below 1"},
		{name: "accepts a value below the exclusive maximum", schema: numberSchema(number, testworkflowsv1.ParameterNumberSchema{ExclusiveMaximum: int64Ptr(1)}), text: "0.5", want: "0.5"},
		{name: "refuses a value that is not a multiple", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{MultipleOf: int64Ptr(5)}), text: "12", wantErr: "the value 12 is not a multiple of 5"},
		{name: "accepts a multiple", schema: numberSchema(integer, testworkflowsv1.ParameterNumberSchema{MultipleOf: int64Ptr(5)}), text: "15", want: "15"},
		{name: "refuses a string below the minimum length in characters", schema: stringSchema(testworkflowsv1.ParameterStringSchema{MinLength: int64Ptr(3)}), text: "éé", wantErr: "the value has 2 characters, and the minimum is 3"},
		{name: "counts characters and not bytes for the minimum length", schema: stringSchema(testworkflowsv1.ParameterStringSchema{MinLength: int64Ptr(2)}), text: "éé", want: "éé"},
		{name: "refuses a string above the maximum length", schema: stringSchema(testworkflowsv1.ParameterStringSchema{MaxLength: int64Ptr(3)}), text: "long", wantErr: "the value has 4 characters, and the maximum is 3"},
		{name: "refuses a string that does not match the pattern", schema: stringSchema(testworkflowsv1.ParameterStringSchema{Pattern: "^shop-[a-z]+$"}), text: "rm -rf", wantErr: `the value "rm -rf" does not match the pattern ^shop-[a-z]+$`},
		{name: "refuses a value that has more text than an unanchored pattern matches", schema: stringSchema(testworkflowsv1.ParameterStringSchema{Pattern: "go|no-go"}), text: "no-go; rm -rf /", wantErr: `the value "no-go; rm -rf /" does not match the pattern go|no-go`},
		{name: "accepts each alternative of an unanchored pattern", schema: stringSchema(testworkflowsv1.ParameterStringSchema{Pattern: "go|no-go"}), text: "no-go", want: "no-go"},
		{name: "accepts a string that matches the pattern", schema: stringSchema(testworkflowsv1.ParameterStringSchema{Pattern: "^shop-[a-z]+$"}), text: "shop-cart", want: "shop-cart"},
		{name: "refuses a pattern that is not valid alone, also when anchors around it would make it valid", schema: stringSchema(testworkflowsv1.ParameterStringSchema{Pattern: "go)|(?:no-go"}), text: "go; rm -rf /", wantErr: "the pattern is not a regular expression: error parsing regexp: unexpected ): `go)|(?:no-go`"},
		{name: "accepts a value for a pattern with a quote that has no end", schema: stringSchema(testworkflowsv1.ParameterStringSchema{Pattern: `\Qgo`}), text: "go", want: "go"},
		{name: "refuses more text for a pattern with a quote that has no end", schema: stringSchema(testworkflowsv1.ParameterStringSchema{Pattern: `\Qgo`}), text: "go; rm", wantErr: `the value "go; rm" does not match the pattern \Qgo`},
		{name: "refuses a second line for a pattern in multi-line mode", schema: stringSchema(testworkflowsv1.ParameterStringSchema{Pattern: "(?m)^go$"}), text: "go\nrm -rf /", wantErr: "does not match the pattern"},
		{name: "refuses more text for a pattern that ignores case", schema: stringSchema(testworkflowsv1.ParameterStringSchema{Pattern: "(?i)go|no-go"}), text: "GO; rm", wantErr: "does not match the pattern"},
		{name: "accepts the longer alternative when a shorter one matches first", schema: stringSchema(testworkflowsv1.ParameterStringSchema{Pattern: "go|go-ahead"}), text: "go-ahead", want: "go-ahead"},
		{name: "accepts the whole value for a lazy pattern", schema: stringSchema(testworkflowsv1.ParameterStringSchema{Pattern: "a+?"}), text: "aaa", want: "aaa"},
		{name: "refuses a second line that matches an alternative", schema: stringSchema(testworkflowsv1.ParameterStringSchema{Pattern: "go|no-go"}), text: "go\nno-go", wantErr: "does not match the pattern"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := CheckValue(tt.schema, tt.text)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
