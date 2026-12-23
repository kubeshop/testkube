package constants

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
