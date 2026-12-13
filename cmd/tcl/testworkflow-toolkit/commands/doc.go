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
// log, and writes the answer to a file. The log shows what the AI Agent returned, as it is: the
// command adds one line for the start, one for each tool call and one for each file of the AI
// Agent, and no line for the answer file or for the outputs. A later step reads those through
// expressions. The step keeps no other data of the turn: the start line of the log shows the
// session of the AI Agent.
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
//     writes it. With that byte the text can start an instruction for the init process. The
//     content of a file keeps each byte, so agentfiles.Check refuses a file with that byte.
//   - Each log line with text of the AI Agent starts with "│ ", and a line of the step has no
//     prefix. So a reader sees which lines the AI Agent wrote, and the text of the AI Agent, which
//     can come from an attacker, cannot look like a line of the step. A carriage return and the
//     Unicode line and paragraph separators start a new line with the prefix. A line of the step
//     keeps text of the AI Agent, such as the arguments of a tool call, on one line: a line break
//     there shows as the two characters \n. Each line loses its control and format characters,
//     because they can move the cursor or the text direction over the prefix.
//   - The answer is the file response.md in the results folder of the step, next to the files
//     of the AI Agent, and it is not a step output. The init process skips an output file above
//     data.MaxOutputSize, and an answer has no size limit. A later step reads the path of the
//     file at step.<id>.agent.responseFile. A file of the AI Agent with the name response.md, in
//     upper or lower case, fails the step, because a turn with no answer text would otherwise
//     give that file as the answer.
//   - A retry of the step uses the same results folder, and the init process clears only the
//     step outputs. So the command empties the results folder before it starts a turn, and a
//     later step never reads the answer or the files of an earlier attempt.
//   - An earlier step can write in the folder of all step results, so it can replace that folder
//     or the results folder of this step with a symbolic link, for example to the repository.
//     The command opens each level through a root at the level above it, and fails when either
//     one is a symbolic link or not a folder, also when a link replaces it during the open. It
//     removes and writes each file through a root at the results folder, so no write leaves that
//     folder. It creates each file with O_EXCL, so it writes through no link that another process
//     puts in the folder during the turn.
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
//     give the AI Agent a tool that writes files. The author asks for the files in the prompt.
//     The command writes the files of a completed turn to the results folder of the step, after
//     it checks the outputs and before it writes them. So a turn with outputs that are not valid
//     writes no file, and a turn that does not complete writes no file. A later step reads the
//     files at step.<id>.results, as it reads the files of any step. The AI Agent reads text
//     that an attacker can control, so it writes only to this folder: it cannot change a file of
//     the repository or of an earlier step, which a later step can run.
//   - The command checks all files with pkg/tcl/testworkflowstcl/agentfiles before it writes
//     one. A name fails the step when it is not a relative path in the folder, or when it has a
//     control or format character, a combining mark or a line separator. A name also fails when
//     a part starts with "-", ends with a space or ".", or is ".git", or when its first part is
//     the name of the answer file. A breach of a limit also fails the step. The step then writes
//     no file.
//     When a write fails, the command removes the files of the turn, so a failed step leaves no
//     part of the files. The command prints the name and the size of each file.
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
