// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//	https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

// Package testworkflowprocessor builds the stages of the Testkube Pro operations of a Test
// Workflow: execute, agent, parallel, and the start and stop of services.
//
// # Agent steps
//
// ProcessAgent builds the stage of an agent step. Before it does, checkAgentStep applies the rules
// that need only the step itself:
//
//   - The step names an AI Agent. The name, the model and the reasoning effort are each a literal
//     or a config value. Config values resolve before the processor runs, so an expression that
//     remains has a value only in the pod. The control plane compares these values with the
//     stored workflow, which keeps the expression, and refuses the turn.
//   - The reasoning effort is one of agentsettings.ReasoningEfforts, and each tool approval is an
//     exact tool name that the list has once.
//   - The outputs follow agentoutputs.CheckSchemas.
//   - The step runs no other operation before the AI Agent.
//
// A worker of a parallel step processes its own spec only after it starts, when the matrix and
// the other values of the worker resolve. So ProcessParallel applies checkAgentStep to each step
// that a worker runs, nested steps and nested parallel steps included, before a worker starts. A
// failed check fails the execution before its first step.
package testworkflowprocessor
