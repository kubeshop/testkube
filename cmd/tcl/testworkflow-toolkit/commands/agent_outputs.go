// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//     https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/pkg/tcl/testworkflowstcl/agentoutputs"
)

// agentOutputsBlock is the language of the fenced block that holds the outputs in the answer.
const agentOutputsBlock = "testkube-outputs"

// agentOutputsFence finds each outputs block in an answer. The closing fence starts a line, so
// backticks inside a JSON string do not end the block: a JSON string holds no raw line break.
var agentOutputsFence = regexp.MustCompile("(?s)```" + agentOutputsBlock + "[ \t]*\r?\n(.*?)\r?\n[ \t]*```")

// agentOutputsContract is the text that the step adds to the prompt. It tells the AI Agent how
// to give the declared outputs.
func agentOutputsContract(schemas map[string]testworkflowsv1.ParameterSchema) string {
	if len(schemas) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\nEnd your answer with one fenced code block that has the language `" + agentOutputsBlock + "`. ")
	b.WriteString("The block holds one JSON object with these fields, and nothing else:\n")
	for _, name := range agentoutputs.Names(schemas) {
		schema := schemas[name]
		typ := string(schema.Type)
		if typ == "" {
			typ = string(testworkflowsv1.ParameterTypeString)
		}
		fmt.Fprintf(&b, "- %q: %s", name, typ)
		if len(schema.Enum) > 0 {
			fmt.Fprintf(&b, ", one of %s", strings.Join(schema.Enum, ", "))
		}
		if schema.Pattern != "" {
			fmt.Fprintf(&b, ", the whole value matches the regular expression %s", schema.Pattern)
		}
		for _, limit := range agentOutputLimits(schema) {
			fmt.Fprintf(&b, ", %s", limit)
		}
		if schema.Default != nil {
			b.WriteString(", optional")
		}
		if schema.Description != "" {
			fmt.Fprintf(&b, ". %s", schema.Description)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// agentOutputLimits describes the length and number limits of a schema. The step refuses a value
// that breaks one, so the AI Agent must know each limit before it answers.
func agentOutputLimits(schema testworkflowsv1.ParameterSchema) []string {
	var limits []string
	add := func(value *int64, format string) {
		if value != nil {
			limits = append(limits, fmt.Sprintf(format, *value))
		}
	}
	add(schema.MinLength, "at least %d characters")
	add(schema.MaxLength, "at most %d characters")
	add(schema.Minimum, "at least %d")
	add(schema.Maximum, "at most %d")
	add(schema.ExclusiveMinimum, "above %d")
	add(schema.ExclusiveMaximum, "below %d")
	add(schema.MultipleOf, "a multiple of %d")
	return limits
}

// parseAgentOutputs reads the fields of the outputs block that ends the answer. The answer can
// quote text from a tool, such as a test log, so a block with text after it does not count.
func parseAgentOutputs(answer string) (map[string]json.RawMessage, error) {
	blocks := agentOutputsFence.FindAllStringSubmatchIndex(answer, -1)
	if len(blocks) == 0 {
		return nil, fmt.Errorf("the answer has no `%s` block", agentOutputsBlock)
	}
	last := blocks[len(blocks)-1]
	if strings.TrimSpace(answer[last[1]:]) != "" {
		return nil, fmt.Errorf("the answer has text after its last `%s` block", agentOutputsBlock)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(answer[last[2]:last[3]]), &fields); err != nil {
		return nil, fmt.Errorf("the `%s` block is not one JSON object: %w", agentOutputsBlock, err)
	}
	return fields, nil
}

// agentOutputText returns the text of a JSON value. An output is text, so a string, a number
// and a boolean have one. An object and a list have none. resolveAgentOutputs reads null as a
// missing value before it calls this function.
func agentOutputText(raw json.RawMessage) (string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return "", err
	}
	switch v := value.(type) {
	case string:
		return v, nil
	case json.Number:
		return v.String(), nil
	case bool:
		return strconv.FormatBool(v), nil
	default:
		return "", errors.New("the value is an object or a list. Give text, a number or a boolean")
	}
}

// checkAgentOutputValue checks the text of one output from the AI Agent. It returns the value that
// the step writes.
func checkAgentOutputValue(schema testworkflowsv1.ParameterSchema, text string) (string, error) {
	// The text can come from a tool.
	return agentoutputs.CheckValue(schema, plainText(text))
}

// agentOutputFields returns the fields that the AI Agent gave. With the tool, the fields come
// only from the tool. The prompt then asks for no block, so a block in the answer can only be
// text that the AI Agent quoted from a tool or a file, and that text can come from an attacker.
// With no tool, the fields come from the block in the answer.
func agentOutputFields(withTool bool, fromTool, answer string) (map[string]json.RawMessage, error) {
	if !withTool {
		return parseAgentOutputs(answer)
	}
	if strings.TrimSpace(fromTool) == "" {
		return nil, errors.New("the AI Agent did not give the outputs with its tool. In the prompt, tell the AI Agent to give the outputs with the tool before it ends its answer")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(fromTool), &fields); err != nil {
		return nil, fmt.Errorf("the outputs from the tool of the AI Agent are not one JSON object: %w", err)
	}
	return fields, nil
}

// resolveAgentOutputs returns the value of each declared output from the fields. A field that
// the answer does not have, or that is null, takes its default. A model often writes null for a
// value that it does not know. The error names each output that has no valid value, so the
// author corrects the prompt or the schema in one pass.
func resolveAgentOutputs(schemas map[string]testworkflowsv1.ParameterSchema, fields map[string]json.RawMessage) (map[string]string, error) {
	values := make(map[string]string, len(schemas))
	var problems []string
	for _, name := range agentoutputs.Names(schemas) {
		schema := schemas[name]
		raw, ok := fields[name]
		if !ok || isJSONNull(raw) {
			if schema.Default == nil {
				problems = append(problems, fmt.Sprintf("%q: the answer has no value", name))
				continue
			}
			raw, _ = json.Marshal(schema.Default.String())
		}
		text, err := agentOutputText(raw)
		if err == nil {
			text, err = checkAgentOutputValue(schema, text)
		}
		if err != nil {
			problems = append(problems, fmt.Sprintf("%q: %s", name, err.Error()))
			continue
		}
		values[name] = text
	}
	if len(problems) > 0 {
		return nil, errors.New(strings.Join(problems, "; "))
	}
	return values, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// agentOutputDefaults returns the default of each declared output that has one. The step writes
// them when the turn gives no valid outputs. A condition on an output that does not exist
// aborts the execution, and with a default a later step gets a known value, such as "no-go".
func agentOutputDefaults(schemas map[string]testworkflowsv1.ParameterSchema) map[string]string {
	values := make(map[string]string)
	for name, schema := range schemas {
		if schema.Default == nil {
			continue
		}
		if text, err := agentoutputs.CheckValue(schema, schema.Default.String()); err == nil {
			values[name] = text
		}
	}
	return values
}
