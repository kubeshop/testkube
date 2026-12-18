// Package data holds the state of the init process and the expressions that read it.
//
// The init process keeps one state for the pod. The state holds the steps, their results, and the values that the
// steps publish. It writes the state to a file, so each step container of the pod reads what the steps before it did.
//
// # Step expressions
//
// A workflow reads the state of an earlier step through the step machine. The machine resolves these names:
//
//   - step.results, the results directory of the current step; in the artifacts of a step, the
//     processor changes it to step.<id>.results of the stage that runs the operation of that
//     step, because the upload is its own stage
//   - step.<id>.results, the results directory of an earlier step
//   - step.<id>.outputs.<key>, a value that an earlier step published
//   - step.<id>.status, the status of an earlier step
//   - step.<id>.exitCode, the exit code of an earlier step
//   - step.<id>.agent.<key>, a value of the turn of an earlier agent step: session, the session of
//     the AI Agent; name, the name of the AI Agent; and responseFile, the path of the file with
//     its answer, which has a value only when the turn gave an answer
//
// The <id> is the stable id of the step, and not the reference that Testkube generates for the execution.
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
