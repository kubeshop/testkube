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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
)

func TestNames(t *testing.T) {
	tests := []struct {
		name    string
		schemas map[string]testworkflowsv1.ParameterSchema
		want    []string
	}{
		{name: "sorts the names", schemas: map[string]testworkflowsv1.ParameterSchema{"verdict": {}, "blocked": {}}, want: []string{"blocked", "verdict"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Names(tt.schemas))
		})
	}
}

func TestCheckSchemas(t *testing.T) {
	tests := []struct {
		name    string
		schemas map[string]testworkflowsv1.ParameterSchema
		wantErr string
	}{
		{name: "accepts no outputs"},
		{
			name: "accepts each type, and a schema with no type",
			schemas: map[string]testworkflowsv1.ParameterSchema{
				"verdict": {Type: testworkflowsv1.ParameterTypeString, Enum: []string{"go", "no-go"}},
				"count":   {Type: testworkflowsv1.ParameterTypeInteger},
				"score":   {Type: testworkflowsv1.ParameterTypeNumber},
				"flaky":   {Type: testworkflowsv1.ParameterTypeBoolean},
				"cause_1": {},
			},
		},
		{
			name:    "refuses a name with a minus, because an expression reads it as a subtraction",
			schemas: map[string]testworkflowsv1.ParameterSchema{"go-live": {}},
			wantErr: `the output name "go-live" is not valid: use only letters, digits and '_'`,
		},
		{
			name:    "refuses a name that the control plane reserves",
			schemas: map[string]testworkflowsv1.ParameterSchema{"__proto__": {}},
			wantErr: `the output name "__proto__" is not valid: the names __proto__, constructor, prototype are reserved`,
		},
		{
			name:    "refuses constructor as a name",
			schemas: map[string]testworkflowsv1.ParameterSchema{"constructor": {}},
			wantErr: `the output name "constructor" is not valid`,
		},
		{
			name:    "refuses prototype as a name",
			schemas: map[string]testworkflowsv1.ParameterSchema{"prototype": {}},
			wantErr: `the output name "prototype" is not valid`,
		},
		{
			name:    "refuses a name with a path",
			schemas: map[string]testworkflowsv1.ParameterSchema{"../verdict": {}},
			wantErr: `the output name "../verdict" is not valid`,
		},
		{
			name:    "refuses a type that an output cannot have",
			schemas: map[string]testworkflowsv1.ParameterSchema{"list": {Type: "array"}},
			wantErr: `the output "list" has the type "array"`,
		},
		{
			name:    "refuses a sensitive output, because the step does not hide its value",
			schemas: map[string]testworkflowsv1.ParameterSchema{"token": {Sensitive: true}},
			wantErr: `the output "token" is sensitive, and an output cannot be`,
		},
		{
			name:    "refuses a format, because the step does not check it",
			schemas: map[string]testworkflowsv1.ParameterSchema{"mail": {ParameterStringSchema: testworkflowsv1.ParameterStringSchema{Format: "email"}}},
			wantErr: `the output "mail" has a format, and the step does not check one`,
		},
		{
			name:    "refuses more outputs than the limit",
			schemas: manySchemas(MaxOutputs + 1),
			wantErr: "the step declares 33 outputs, and the maximum is 32",
		},
		{
			name:    "accepts the limit",
			schemas: manySchemas(MaxOutputs),
		},
		{
			name: "refuses a literal default that its own schema does not accept",
			schemas: map[string]testworkflowsv1.ParameterSchema{
				"verdict": {Enum: []string{"go", "no-go"}, Default: testworkflowsv1.NewConfigValue("maybe")},
			},
			wantErr: `the default of the output "verdict" is not valid: the value "maybe" is not one of go, no-go`,
		},
		{
			name: "refuses a default with an expression that remains after the config values resolve",
			schemas: map[string]testworkflowsv1.ParameterSchema{
				"verdict": {Enum: []string{"go", "no-go"}, Default: testworkflowsv1.NewConfigValue("{{ step.a.outputs.verdict }}")},
			},
			wantErr: `the default of the output "verdict" accepts a literal or a config value only`,
		},
		{
			name: "refuses a default that a step output cannot hold",
			schemas: map[string]testworkflowsv1.ParameterSchema{
				"cause": {Default: testworkflowsv1.NewConfigValue(strings.Repeat("a", 4097))},
			},
			wantErr: `the default of the output "cause" is not valid: the value has 4097 bytes, and a step output holds 4096`,
		},
		{
			name: "refuses a string rule on an output of another type",
			schemas: map[string]testworkflowsv1.ParameterSchema{
				"count": {Type: testworkflowsv1.ParameterTypeInteger, ParameterStringSchema: testworkflowsv1.ParameterStringSchema{MaxLength: int64Ptr(3)}},
			},
			wantErr: `the output "count" of type integer has pattern, minLength or maxLength, which apply to a string only`,
		},
		{
			name: "refuses a numeric enum value that is not in its published form",
			schemas: map[string]testworkflowsv1.ParameterSchema{
				"count": {Type: testworkflowsv1.ParameterTypeInteger, Enum: []string{"7.0"}},
			},
			wantErr: `the enum value "7.0" of the output "count" is not in its short form: write 7`,
		},
		{
			name: "refuses a numeric enum value that is not a number of its type",
			schemas: map[string]testworkflowsv1.ParameterSchema{
				"count": {Type: testworkflowsv1.ParameterTypeInteger, Enum: []string{"seven"}},
			},
			wantErr: `the enum value "seven" of the output "count" is not valid: the value "seven" is not an integer`,
		},
		{
			name: "refuses a number limit on an output of another type",
			schemas: map[string]testworkflowsv1.ParameterSchema{
				"verdict": {Type: testworkflowsv1.ParameterTypeString, ParameterNumberSchema: testworkflowsv1.ParameterNumberSchema{Maximum: int64Ptr(5)}},
			},
			wantErr: `the output "verdict" has a number limit, which applies to an integer or a number only`,
		},
		{
			name: "refuses a schema above the size that the control plane accepts",
			schemas: map[string]testworkflowsv1.ParameterSchema{
				"verdict": {Description: strings.Repeat("a", MaxSchemaBytes)},
			},
			wantErr: "the outputs schema has 65566 bytes in JSON, and the maximum is 65536",
		},
		{
			name: "accepts a schema at the size limit",
			schemas: map[string]testworkflowsv1.ParameterSchema{
				"verdict": {Description: strings.Repeat("a", MaxSchemaBytes-len(`{"verdict":{"description":""}}`))},
			},
		},
		{
			name:    "refuses a pattern that does not compile",
			schemas: map[string]testworkflowsv1.ParameterSchema{"id": {ParameterStringSchema: testworkflowsv1.ParameterStringSchema{Pattern: "("}}},
			wantErr: `the output "id" has a pattern that is not a regular expression`,
		},
		{
			name:    "refuses a pattern that is not valid alone, also when anchors around it would make it valid",
			schemas: map[string]testworkflowsv1.ParameterSchema{"id": {ParameterStringSchema: testworkflowsv1.ParameterStringSchema{Pattern: "go)|(?:no-go"}}},
			wantErr: "the output \"id\" has a pattern that is not a regular expression: error parsing regexp: unexpected ): `go)|(?:no-go`",
		},
		{
			name:    "accepts a pattern with a quote that has no end",
			schemas: map[string]testworkflowsv1.ParameterSchema{"id": {ParameterStringSchema: testworkflowsv1.ParameterStringSchema{Pattern: `\Qgo`}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckSchemas(tt.schemas)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func manySchemas(n int) map[string]testworkflowsv1.ParameterSchema {
	schemas := make(map[string]testworkflowsv1.ParameterSchema, n)
	for i := range n {
		schemas[fmt.Sprintf("out%d", i)] = testworkflowsv1.ParameterSchema{}
	}
	return schemas
}
