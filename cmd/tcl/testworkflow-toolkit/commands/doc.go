// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//	https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

// Package commands holds the commercial testworkflow-toolkit commands.
//
// # Services cleanup retries
//
// kill.go runs the services cleanup of the kill step - worker.List, each getServiceHealth pod
// read, and worker.DestroyGroup - through the retryTransient helper and the classifiers in
// retry.go, bounded by cleanupRetryCount and cleanupRetryDelay. Only a failure whose every branch
// is transient is downgraded to a warning: the test steps already have their result, so a
// teardown blip is not the test's verdict. Anything else still fails the step. retry.go documents
// which error classes count as transient and why.
//
// # Agent step
//
// agent.go runs the `agent` step: one turn of an AI Agent that runs in the control plane. The
// command starts the turn, reads it until its end, prints its tool calls and text to the step
// log, and writes the answer to a file. The log has blocks, so a reader sees which lines the
// model wrote: a [SYSTEM] block holds the lines of the step (the start, each tool call, each file
// and the warnings), and an [AGENT] block holds the text of the AI Agent, as it is. A separator
// line starts a block when the source changes. The text of the AI Agent can come from an
// attacker, so only the step can start a block. Each line of the log, the text of a tool call and
// the error that ends the step included, loses its control characters, because they can move the
// cursor over a line. Each entry of a [SYSTEM] block stays on one line: a line break in text of the
// model there shows as the two characters \n or \r. In an [AGENT] block, a carriage return becomes
// a line break. Then a line that starts like a separator, after any space, combining mark or blank
// filler letter, gets a backslash. All other text stays as the model wrote it, so a reader can copy it.
// A look-alike letter can still draw a false separator; the chat of the step is the true record. The log has no line for the answer file or for the outputs. A later step reads
// those through expressions. The command also writes the file agent.json in the results directory of the
// step, with the session and the name of the AI Agent. The init process reads it for
// step.<id>.agent.session and step.<id>.agent.name. The command writes it when the control plane
// first gives the session ID, so a failed turn has it too. The session is not a step output: the
// outputs of all steps make one set of names for the workflow, so the session of a second agent
// step would replace the first.
//
//   - The processor gives the spec as base64 JSON, so the command resolves the expressions of
//     the name and the prompt. It resolves them one time: an expression in the value of a step
//     output stays text. The prompt reads the same values as a step of the init process, and
//     also the data of the executions that an earlier step started.
//   - The command fails before the first call when the control plane does not publish the
//     capability of the step, and when it cannot read the capabilities. A failed read does not
//     show that the capability is missing, so that error does not ask for an upgrade. In both
//     cases the command writes the default outputs first, as for a turn that fails.
//   - Text from the AI Agent and its tools loses each byte 0x01 before the command prints it or
//     writes it. With that byte the text can start an instruction for the init process.
//   - The answer is the file response.md in the results directory of the step, and it is not a
//     step output. The init process skips an output file above data.MaxOutputSize, and an
//     answer has no size limit. A later step reads the path of the file at
//     step.<id>.agent.responseFile, so the author sets the id or the name of the step.
//   - A retry of the step uses the same results directory, and the init process clears only the
//     step outputs. So the command removes response.md and agent.json before it starts a turn,
//     and a later step never reads the answer or the session of an earlier attempt.
//   - agent_outputs.go gives the outputs that the step declares under `outputs`. Each one has
//     the schema of a config parameter. The command adds a contract to the prompt: the answer
//     ends with a fenced block with the language testkube-outputs that holds one JSON object.
//     The command reads the last block only when no text follows it, because an earlier block
//     can be a quote from a tool. It checks each field against its schema, and writes each
//     value as a step output, so a later step reads step.<id>.outputs.<name>. A value is text,
//     a number or a boolean; a list and an object fail. A number goes out in its short decimal
//     form, so "+7" and "7.0" give "7" for an integer. A field that the answer does not have,
//     or that is null, takes its default.
//   - A control plane with the capability tw-agent-step-outputs gives the AI Agent a tool for the
//     outputs. The command sends it the schemas, adds no contract to the prompt, and takes the
//     fields that the turn returns. It checks them the same way, because it trusts no other check.
//     It then reads no block from the answer: the prompt asks for none, so a block there can
//     only be text that the AI Agent quoted from a tool, and that text can come from an
//     attacker. A turn with no call of the tool gives no outputs.
//   - The command writes the default of each output that has one before it starts the turn, and
//     the valid values of the AI Agent replace them at the end. A timeout kills the step with no
//     warning, so the defaults must exist before the turn. An answer with no valid outputs, and a
//     spec that does not resolve, fail the step, and the command writes the defaults then too. A condition on an output that does
//     not exist aborts the execution, and with a default it reads a known value, such as
//     "no-go". An output with no default has no value then. So a default is the value for "the
//     AI Agent said nothing", and a later step acts on it. It must be the value that is safe to
//     act on: "no-go" for a gate, "unknown" for a category. The command prints a warning with
//     the defaults that it used, because in an expression a default looks the same as a value
//     from the AI Agent.
//   - The command fails before the first call for an output name with a character other than
//     a letter, a digit or '_', for __proto__, constructor and prototype, which the control
//     plane reserves, and for a default that its schema refuses. The processor refuses the same
//     names and defaults when it processes the workflow, and also a default with an expression,
//     more than agentoutputs.MaxOutputs outputs, a schema above agentoutputs.MaxSchemaBytes in
//     JSON, a rule that the type of the output does not use, a numeric enum value that is not in
//     its published form, such as 7.0, and sensitive or format on an output, because neither has
//     an effect on an output.
//   - The command tells the control plane that it accepts files, and the control plane can then
//     give the AI Agent a tool that writes files. The author asks for the files in the prompt,
//     and keeps them with the artifacts of the step, as for any other step. The command writes
//     the files of a completed turn to the working directory of the step, after it checks the
//     outputs and before it writes them. So a turn with outputs that are not valid writes no
//     file. The artifacts of the step read their paths from the same directory. A turn that does
//     not complete writes no file.
//   - The command checks all files with pkg/tcl/testworkflowstcl/agentfiles before it writes
//     one. A name that is not a relative path in the working directory, a path through a
//     symbolic link, or a breach of a limit, fails the step, and the step then writes no file.
//     When a write fails, the command removes the files that it wrote, so a failed step leaves
//     no part of the files. A file replaces a file with the same name. The command prints the
//     name and the size of each file, because the author matches the names in the artifact
//     paths. With no workingDir the step runs in the default directory of the container image,
//     which the step often cannot write, so the author sets workingDir, for example to /data.
//   - The processor gives an ID to each step, so each agent step has a results directory. When
//     the step has no results directory, the command fails before it starts a turn.
//   - The ID goes to the first stage of a step only, and the init process collects the outputs
//     from the stage with the ID. So the processor refuses an agent step with an
//     operation that makes an earlier stage, such as a delay.
//   - The command sends the model, the reasoning effort and the tool approvals of the step with
//     the start call. It fails before the first call when a step sets one of them and the
//     control plane does not publish tw-agent-step-settings, because that control plane ignores
//     them and the turn runs with the settings of the AI Agent. The processor accepts only a
//     literal or a config value in each one, because the control plane compares them with the
//     stored workflow.
//   - The command makes one request ID for the process and sends it with the start call, so a
//     retry of that call returns the same turn.
//   - When the step stops before the turn ends, the command asks the control plane one time to
//     cancel the turn. The call has its own short deadline, because the context of the step is
//     done by then. A timeout is different: the init process kills the step with SIGKILL, so the
//     command cannot cancel the turn. The turn then runs until the control plane finds that no
//     step reads it and cancels it.
//   - The command does not mask the prompt. It cannot read the list of secret values.
package commands
