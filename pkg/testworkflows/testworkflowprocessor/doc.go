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
// # Security gate and the service account token
//
// The processor runs in the agent for the pod of an execution and in the toolkit for the pods of parallel steps and
// services, with the same worker config, so both apply the same gate (TKC-8236):
//
//   - The pod gets `automountServiceAccountToken: false`. Only the containers that run a toolkit step calling the
//     Kubernetes API (parallel, services start, services stop) mount the projected volume `tktw-kube-api-access` at
//     the in-cluster path. Such a step is marked `Kubernetes` in its execute action, and `action.Group` never puts it
//     in a container with any other step, pure or not. Its container runs `/init` and `/toolkit` of the toolkit image,
//     not the copies in the shared `/.tktw` volume, and reads its actions (`_01_TKI_K`) and the internal config
//     (`_03_TKI_C`) from the pod annotation, not from the state file, because an earlier user step can write both.
//     It drops the step env that could point the toolkit elsewhere (`KUBERNETES_*`, `TK_*` except the processor's
//     own, `TESTKUBE_*`, proxies, `PATH`, `LD_*`, `SSL_CERT_*`), every step `envFrom`, and every mount over a path of
//     the toolkit image (`/toolkit`, `/init`, `/etc`, `/usr`, ...) or the in-cluster token path. `AllowStepServiceAccountToken` turns this off and
//     the token is mounted in every container again.
//   - `pod.serviceAccountName` is either empty, the default service account of the namespace, or in
//     `AllowedServiceAccounts` (`*` allows any). Otherwise the bundle fails.
//   - A privileged container, an added capability outside the baseline Pod Security Standard set or
//     `procMount: Unmasked` needs `AllowPrivilegedContainers`, a hostPath volume `AllowHostPathVolumes`;
//     `AllowLowSecurityFields` allows both, besides the host namespaces.
//   - A `serviceAccountToken` projection in `pod.volumes` is the opt-in for a step that calls the Kubernetes API. It is
//     allowed only with an explicit, allowed `pod.serviceAccountName` other than the default one, or with
//     `AllowStepServiceAccountToken` or `AllowLowSecurityFields`. The name of the processor's token volume is reserved,
//     and a container with that token drops an inherited mount at the in-cluster path.
package testworkflowprocessor
