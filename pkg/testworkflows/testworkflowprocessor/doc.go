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
// # Service account token and pull secrets
//
// The processor runs in the agent for the pod of an execution and in the toolkit for the pods of parallel steps and
// services, with the same worker config, so both follow the same rules (clusteraccess.go).
//
// The pod gets the token of its service account only when it needs one (`mountsToken`). That is one decision for the
// whole pod, made on the resolved actions, so steps from templates count and steps that never run do not:
//
//   - a step calls the Kubernetes API: `parallel`, `services`, and the step that stops the services. `execute`,
//     `artifacts` and the content steps do not;
//   - the workflow names a service account other than the default one;
//   - `AllowStepServiceAccountToken` gives the token to every pod.
//
// Every container of a pod with the token can use it, user steps too, within the role of the service account.
//
// The job service account has no right on Secrets, so the pull secrets named in the workflow are mounted as files, only in
// the containers that start parallel workers or services. `action.Group` keeps such a step out of the containers of all
// other steps. A workflow without pull secrets keeps its containers as they were.
//
// The processor does not restrict which service account, volumes or privileges a workflow asks for, except for the host
// namespaces (`AllowLowSecurityFields`). That is the job of the cluster: Pod Security Standards, or a policy engine.
package testworkflowprocessor
