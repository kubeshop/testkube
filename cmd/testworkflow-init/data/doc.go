// Package data holds the state of the init process and the expressions that read it.
//
// The init process keeps one state for the pod. The state holds the steps, their results, and the values that the
// steps publish. It writes the state to a file, so each step container of the pod reads what the steps before it did.
//
// # Step expressions
//
// A workflow reads the state of an earlier step through the step machine. The machine resolves these names:
//
//   - step.results, the results directory of the current step
//   - step.<id>.results, the results directory of an earlier step
//   - step.<id>.outputs.<key>, a value that an earlier step published
//   - step.<id>.status, the status of an earlier step
//   - step.<id>.exitCode, the exit code of an earlier step: the exit code of its first part that
//     failed, or 0
//   - step.<id>.agent.responseFile, the path of the file with the answer of an earlier agent step,
//     which has a value only when the turn gave an answer
//
// The <id> is the stable id of the step, and not the reference that Testkube generates for the execution.
//
// # Steps and parts
//
// An id names one entry of the state. A step can run in more than one stage: its delay, the clone of its content,
// its operation and the upload of its artifacts are each a stage. These stages are the parts of the step. A part has
// no id. It names the step that it belongs to, and it reads and writes the results directory, the outputs and the
// exit code of that step. So step.results is the same directory in each part, a part adds its outputs to the outputs
// of the step, and the status of the id is the status of the step and not of one part. A nested step is a step
// itself, with its own id.
//
// The processor names the step of a part in the Declare action. A processor from before that field gives the id of
// a step to its first stage too, and then two entries have that id, as before.
//
// A step output is text that the step writes, and it can come from outside the workflow, for example from a response
// or from an AI Agent. So the state keeps step outputs apart from the outputs of instructions. The output accessor
// compiles each value of an instruction output as an expression, because an instruction stores its value as JSON.
// It cannot reach a step output, so output.step.<id>.<key> has no value. step.<id>.outputs.<key> is the only name of
// a step output, and it gives the text as a value that no expression runs.
//
// An accessor that has no value leaves the expression unresolved. A step that did not end has no status. A step that
// a condition skipped has the status skipped but no exit code, because it ran no command. Without this rule the
// skipped step reports the exit code 0, which reads as a success.
//
// # Sensitive values
//
// A value that credential() or identity_token() resolves is known to be sensitive only in the process that resolved
// it, while a step output holding it is kept in the state. So the state keeps those values too, next to the outputs
// in the same file, and each container marks them sensitive again when it loads the state. Without that, a later
// container that reads such an output would print it, or publish it, unmasked.
//
// # Shared directories
//
// The step containers of a pod share their volumes, and each container can run as a different user. The removal of
// a directory needs a permission on its parent. When the parent has the sticky bit, as the root of an emptyDir has
// under gVisor, only the owner of the directory, the owner of the parent, or a process with CAP_FOWNER can remove it.
// Code that prepares a shared directory keeps the behaviour that works today, and when the removal is refused, it
// empties the directory in place and checks that the step can write it. It needs no root user and no capability, so
// it works under every pod security policy.
package data
