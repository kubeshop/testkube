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
//   - `pod.serviceAccountName` is empty, the default service account of the namespace (`default` when the runner sets
//     none), or in `AllowedServiceAccounts`.
//     `*` allows any but `ProtectedServiceAccount`, the agent's own. Otherwise the bundle fails.
//   - A privileged container, an added capability outside the baseline Pod Security Standard set or another field that
//     standard restricts needs `AllowPrivilegedContainers`, a hostPath volume `AllowHostPathVolumes`;
//     `AllowLowSecurityFields` allows both, besides the host namespaces.
//   - The job service account has no right on Secrets, so the pull secrets named in the workflow are mounted as files,
//     only in the containers that start parallel workers or services. `action.Group` keeps such a step out of the
//     containers of all other steps. A workflow without pull secrets keeps its containers as they were.
//
// The pod gets the token of its service account only when it needs one (`mountsToken`). That is one decision for the
// whole pod, made on the resolved actions, so steps from templates count and steps that never run do not:
//
//   - a step calls the Kubernetes API: `parallel`, `services`, and the step that stops the services. `execute`,
//     `artifacts` and the content steps do not;
//   - the workflow names an allowed service account other than the default one;
//   - `AllowStepServiceAccountToken` gives the token to every pod.
//
// A pod without the token may not mount one through a projected volume either: not without an audience, and not for one
// of `APIServerAudiences`, which the agent reads from its own token. Other audiences work, unless that list is unknown.
//
// The pods of parallel workers and services follow the same rule for their own spec. Every container of a pod with the
// token can use it, user steps too, within the role of the service account. The ValidatingAdmissionPolicy of the Helm
// charts (Kubernetes 1.30+) applies the gate to the Jobs created with it.
package testworkflowprocessor
