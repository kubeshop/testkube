// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//     https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

// Package agentoutputs holds the rules for the outputs that an agent step declares, and the check
// of one value against its schema (CheckValue).
//
// The processor applies them when it processes the workflow, so a wrong declaration fails before
// a pod starts. A default is a literal or a config value, and the processor checks it with
// CheckValue. The toolkit writes the defaults before it resolves the spec of the step, so a spec
// that does not resolve still leaves them. The toolkit applies the rules again in the pod,
// because a Runner can be older than the control plane that processed the workflow, and it
// checks each value of the AI Agent with CheckValue. The rules that need the
// answer stay in the toolkit: cmd/tcl/testworkflow-toolkit/commands/agent_outputs.go.
package agentoutputs
