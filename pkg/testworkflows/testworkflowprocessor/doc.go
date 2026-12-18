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
// # Helper stages
//
// Some parts of a step run as their own stage with their own id, for example the upload of the
// `artifacts`. At runtime, `step.results` is the results directory of the stage that runs. So the
// processor marks such a stage as a helper and resolves `step.results` in it to
// `step.<id>.results` of the stage that runs the operation of the step (`shell`, `run`,
// `execute`, `agent` or `parallel`). A stage before the operation, from `delay`, `content` or
// `setup`, can own the id of the step, so the id of the step is not always the directory that the
// operation writes. A step with no operation uses its own id. A step with more than one operation
// has no single directory, so `step.results` in the paths or the working directory of its helper
// stage fails the processing. A step that
// has only `artifacts` is the stage that uploads, so it is not a helper and `step.results` keeps
// its meaning.
package testworkflowprocessor
