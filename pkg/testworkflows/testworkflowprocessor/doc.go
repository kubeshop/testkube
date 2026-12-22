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
// # Security gate
//
// The processor runs in the agent for the pod of an execution and in the toolkit for the pods of parallel steps and
// services, with the same worker config, so both apply the same gate (security.go):
//
//   - `pod.serviceAccountName` is empty, the default service account of the namespace, or in `AllowedServiceAccounts`.
//     `*` allows any but `ProtectedServiceAccount`, the agent's own. Otherwise the bundle fails.
//   - A privileged container, an added capability outside the baseline Pod Security Standard set or another field that
//     standard restricts needs `AllowPrivilegedContainers`, a hostPath volume `AllowHostPathVolumes`;
//     `AllowLowSecurityFields` allows both, besides the host namespaces.
//   - The job service account has no right on Secrets, so the pull secrets named in the workflow are mounted as files,
//     only in the containers that start parallel workers or services. `action.Group` keeps such a step out of the
//     containers of all other steps. A workflow without pull secrets keeps its containers as they were.
//
// Every container of the pod still holds the service account token, user steps too. With it a step can do what the role
// of that account allows, such as creating a Job. The ValidatingAdmissionPolicy of the Helm charts applies the gate to
// those Jobs too (Kubernetes 1.30+), but a Job may still mount a Secret of the namespace that is not the release's own.
package testworkflowprocessor
