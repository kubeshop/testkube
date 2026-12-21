// Package cloud contains the generated Control Plane gRPC contract.
//
// GetGitAccess requests temporary GitLab relay credentials for an execution's
// repository URL and exact revision. The server derives organization, environment,
// Runner and execution identity from authentication metadata; request fields do
// not grant access. The corresponding authorization lives in testkube-cloud-api's
// internal/agentserver package. Deploy both ends before using authType: gitlab.
//
// StartAgentTurn, GetAgentTurn and CancelAgentTurn run one turn of an AI Agent for
// the agent step of a Test Workflow. The server takes the organization, the
// environment and the execution from the execution token, and no request field
// grants access. A start call with a known request ID returns the turn of the
// first call. A control plane that implements the three calls publishes the
// capability "tw-agent-step" (pkg/capabilities), and a caller checks it first.
//
// A step can declare outputs. StartAgentTurnRequest.outputs_schema holds them as a JSON object
// of output name to parameter schema, and AgentTurn.outputs holds the values that the AI Agent
// gave with its outputs tool, as a JSON object of output name to value. A control plane that has
// the tool publishes the capability "tw-agent-step-outputs". The caller checks every value
// against its own schemas, because the control plane does not.
//
// A step that sets StartAgentTurnRequest.accepts_files writes the files of a completed turn to
// its working directory, so the control plane may give the AI Agent a tool that writes files.
// AgentTurn.files holds them, each with a relative name that uses "/" and a text content.
// pkg/tcl/testworkflowstcl/agentfiles holds the rules for the names and the limits. The control
// plane applies them when the AI Agent writes a file, and the step applies them again. A
// control plane that does not know the field ignores it and returns no files, so the field
// needs no capability.
//
// StartAgentTurnRequest.model, thinking and auto_approve carry the settings of the step for one
// turn. Empty fields keep the settings of the AI Agent. thinking holds one of the reasoning
// efforts in pkg/tcl/testworkflowstcl/agentsettings. auto_approve holds exact tool names. A
// control plane that applies the fields publishes the capability "tw-agent-step-settings". A
// control plane without the capability ignores them, so a step that sets one fails then.
// The control plane compares the fields with the agent step of the stored workflow, as it does
// the name, and it refuses a Testkube tool that changes or runs a workflow in auto_approve.
package cloud
