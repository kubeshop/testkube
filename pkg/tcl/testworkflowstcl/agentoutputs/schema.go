// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//     https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package agentoutputs

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/pkg/expressions"
)

// name accepts the names that an expression can read as step.<id>.outputs.<name>. An expression
// reads "-" as a minus, so a name with "-" has a value that no expression can read.
var name = regexp.MustCompile(`^[A-Za-z0-9_]+$`)

// objectKeys are the output names that the control plane reserves.
var objectKeys = []string{"__proto__", "constructor", "prototype"}

// Names returns the names of the declared outputs in a stable order.
func Names(schemas map[string]testworkflowsv1.ParameterSchema) []string {
	names := make([]string, 0, len(schemas))
	for n := range schemas {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// MaxOutputs limits the number of outputs of an agent step. Each schema goes into the definition
// of a tool, so each call of the model reads all of them. The control plane has the same limit.
const MaxOutputs = 32

// MaxSchemaBytes limits the size of the outputs schema in JSON. The control plane refuses a
// larger schema, so the processor refuses it before the pod starts.
const MaxSchemaBytes = 64 << 10

// SchemaJSON returns the outputs schema in JSON, as the step sends it to the control plane, or
// an empty string for no outputs.
func SchemaJSON(schemas map[string]testworkflowsv1.ParameterSchema) (string, error) {
	if len(schemas) == 0 {
		return "", nil
	}
	encoded, err := json.Marshal(schemas)
	if err != nil {
		return "", fmt.Errorf("cannot encode the outputs of the step: %w", err)
	}
	return string(encoded), nil
}

// CheckSchemas returns an error for a declaration that an agent step cannot keep. It refuses a
// setting that has no effect on an output, so an author does not trust it: sensitive does not
// hide a value, and format does not check one.
func CheckSchemas(schemas map[string]testworkflowsv1.ParameterSchema) error {
	if len(schemas) > MaxOutputs {
		return fmt.Errorf("the step declares %d outputs, and the maximum is %d", len(schemas), MaxOutputs)
	}
	encoded, err := SchemaJSON(schemas)
	if err != nil {
		return err
	}
	if len(encoded) > MaxSchemaBytes {
		return fmt.Errorf("the outputs schema has %d bytes in JSON, and the maximum is %d: use shorter descriptions, patterns or enums", len(encoded), MaxSchemaBytes)
	}
	for _, n := range Names(schemas) {
		schema := schemas[n]
		if !name.MatchString(n) {
			return fmt.Errorf("the output name %q is not valid: use only letters, digits and '_'", n)
		}
		if slices.Contains(objectKeys, n) {
			return fmt.Errorf("the output name %q is not valid: the names %s are reserved", n, strings.Join(objectKeys, ", "))
		}
		switch schema.Type {
		case "", testworkflowsv1.ParameterTypeString, testworkflowsv1.ParameterTypeInteger,
			testworkflowsv1.ParameterTypeNumber, testworkflowsv1.ParameterTypeBoolean:
		default:
			return fmt.Errorf("the output %q has the type %q: use string, integer, number or boolean", n, schema.Type)
		}
		if schema.Sensitive {
			return fmt.Errorf("the output %q is sensitive, and an output cannot be: its value is plain text that each later step and the execution show", n)
		}
		if schema.Format != "" {
			return fmt.Errorf("the output %q has a format, and the step does not check one: use a pattern", n)
		}
		if err := checkRulesOfType(n, schema); err != nil {
			return err
		}
		if err := checkEnumForm(n, schema); err != nil {
			return err
		}
		if schema.Pattern != "" {
			if _, err := compilePattern(schema.Pattern); err != nil {
				return fmt.Errorf("the output %q has a pattern that is not a regular expression: %w", n, err)
			}
		}
		if schema.Default != nil {
			// The step writes the defaults before it resolves its spec, so a failed resolve
			// also leaves them. A default is therefore a literal or a config value.
			if !expressions.IsTemplateStringWithoutExpressions(schema.Default.String()) {
				return fmt.Errorf("the default of the output %q accepts a literal or a config value only", n)
			}
			if _, err := CheckValue(schema, schema.Default.String()); err != nil {
				return fmt.Errorf("the default of the output %q is not valid: %w", n, err)
			}
		}
	}
	return nil
}

// checkEnumForm refuses a numeric enum value that is not in the form that the step publishes,
// such as 7.0 for an integer. CheckValue compares the published form, so a later condition on
// the declared value then matches the value of the AI Agent.
func checkEnumForm(n string, schema testworkflowsv1.ParameterSchema) error {
	if schema.Type != testworkflowsv1.ParameterTypeInteger && schema.Type != testworkflowsv1.ParameterTypeNumber {
		return nil
	}
	plain := schema
	plain.Enum = nil
	plain.ParameterNumberSchema = testworkflowsv1.ParameterNumberSchema{}
	for _, value := range schema.Enum {
		published, err := CheckValue(plain, value)
		if err != nil {
			return fmt.Errorf("the enum value %q of the output %q is not valid: %w", value, n, err)
		}
		if published != value {
			return fmt.Errorf("the enum value %q of the output %q is not in its short form: write %s", value, n, published)
		}
	}
	return nil
}

// checkRulesOfType refuses a rule that the type of the output does not use. CheckValue ignores
// such a rule, but the prompt names it, so the author would trust a rule that has no effect.
func checkRulesOfType(n string, schema testworkflowsv1.ParameterSchema) error {
	text := schema.Type == "" || schema.Type == testworkflowsv1.ParameterTypeString
	number := schema.Type == testworkflowsv1.ParameterTypeInteger || schema.Type == testworkflowsv1.ParameterTypeNumber
	rules := schema.ParameterStringSchema
	if !text && (rules.Pattern != "" || rules.MinLength != nil || rules.MaxLength != nil) {
		return fmt.Errorf("the output %q of type %s has pattern, minLength or maxLength, which apply to a string only", n, schema.Type)
	}
	limits := schema.ParameterNumberSchema
	if !number && (limits.Minimum != nil || limits.Maximum != nil || limits.ExclusiveMinimum != nil ||
		limits.ExclusiveMaximum != nil || limits.MultipleOf != nil) {
		return fmt.Errorf("the output %q has a number limit, which applies to an integer or a number only", n)
	}
	return nil
}
