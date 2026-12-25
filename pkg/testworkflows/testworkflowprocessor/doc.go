// Package testworkflowprocessor turns a test workflow into the Kubernetes resources of one
// execution, and deploys them.
//
// # Error messages
//
// An error of this package becomes the message of an execution that could not start. The start
// reason code names the part that failed, so the message names only the cause:
//
//   - When Kubernetes refuses the job, the message reads its structured causes, not its text. It
//     lists each cause one time, without the generated job ID. It also drops the container part of
//     the field path, because Kubernetes repeats a cause for each container of the pod. For
//     example: `the job is invalid: volumeMounts[4].name: Not found: "missing-volume"`.
//   - Without structured causes, the message keeps the text of Kubernetes.
//
// # Pod-level resources
//
// The `pod.resources` of a workflow becomes the `resources` of the pod spec. It sets the requests
// and limits of the whole pod, including the init and sidecar containers of Testkube. It is
// independent of the resources of each container and of the default runner resources, which keep
// applying to the containers. The cluster needs the `PodLevelResources` feature gate. An API
// server without the gate drops the field silently, and the pod runs without pod-level resources.
//
// # Step ids
//
// Each stage has one id, and no two stages have the same id. A step with a name or an `id` keeps
// that id. A step that runs in more than one stage keeps it on its group, and each stage that an
// operation of the step adds (the delay, the clone, the operation, the upload) is a part of the
// step with an id of its own, `<step id>_<category>`. The init process gets the step of each part
// in the Declare action, and keeps the results directory, the outputs and the exit code of the
// part under the id of the step. A nested step is a step itself.
//
// `step.results` in a stage is a static path: the results directory of the step of that stage. So
// it works in each part of a step and in a working directory, for example in
// `artifacts.workingDir`, which makes the names of the artifacts relative to that directory.
//
// An init process from before the step field keys the outputs by the id of a stage. For it, the
// Declare action of the first part of a step still has the id of the step.
package testworkflowprocessor
