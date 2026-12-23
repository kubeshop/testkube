package constants

import (
	"strings"
	"unicode"
)

const (
	InitStepName = "tktw-init"
	// StepAgentResponseName is the name of the file with the answer of an agent step in its
	// results folder. A file of the AI Agent cannot have this name.
	StepAgentResponseName = "response.md"
	// AgentTextPrefix starts each log line of an agent step with text of the AI Agent. A line of the
	// step has no prefix, so the AI Agent cannot write a line that looks like a line of the step. The
	// init process also masks a multiline sensitive value in the form with this prefix.
	AgentTextPrefix = "│ "
)

// IsHidden reports whether r is a control character, a format character, a line separator or a
// paragraph separator. In a log, such a character can start a new line, move the cursor or change
// the text direction, so the text that a reader sees is not the text that the step got.
func IsHidden(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
}

// RemoveHidden removes each character that IsHidden reports, other than a line break and a tab.
// The agent step prints text of the AI Agent in this form, so a character cannot hide the prefix
// of a line or start an instruction with 0x01. The init process also masks a sensitive value in
// this form, because the masking matches exact bytes.
func RemoveHidden(text string) string {
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && IsHidden(r) {
			return -1
		}
		return r
	}, text)
}
