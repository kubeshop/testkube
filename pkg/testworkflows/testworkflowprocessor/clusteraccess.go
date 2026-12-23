package testworkflowprocessor

import (
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/imageinspector"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/action"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/action/actiontypes"
)

const (
	// PullSecretVolumePrefix names the volumes with the pull secrets that the processor mounts for the toolkit.
	PullSecretVolumePrefix = "tktw-pull-secret-"

	// kubernetesDefaultServiceAccount is what Kubernetes uses for a pod that names no service account.
	kubernetesDefaultServiceAccount = "default"
)

// mountsToken reports whether the pod gets the token of its service account: a step calls the Kubernetes API, the
// workflow names a service account other than the default one, or the runner gives the token to every pod.
func mountsToken(worker testworkflowconfig.WorkerConfig, serviceAccount string, actionGroups actiontypes.ActionGroups) bool {
	defaultServiceAccount := worker.DefaultServiceAccount
	if defaultServiceAccount == "" {
		defaultServiceAccount = kubernetesDefaultServiceAccount
	}
	named := serviceAccount != "" && serviceAccount != defaultServiceAccount
	return worker.AllowStepServiceAccountToken || named || action.NeedsKubernetes(actionGroups)
}

// collectPullSecretNames returns the static names of every imagePullSecrets in the workflow spec (the pod, and the
// pods of parallel steps and services at any depth), so the toolkit can read them from files instead of the API.
func collectPullSecretNames(spec any) []string {
	raw, err := json.Marshal(spec)
	if err != nil {
		return nil
	}
	var tree any
	if err := json.Unmarshal(raw, &tree); err != nil {
		return nil
	}
	names := pullSecretNamesIn(tree)
	slices.Sort(names)
	return slices.Compact(names)
}

func pullSecretNamesIn(node any) []string {
	var names []string
	switch v := node.(type) {
	case map[string]any:
		for key, child := range v {
			if key == "imagePullSecrets" {
				names = append(names, pullSecretRefNames(child)...)
			} else {
				names = append(names, pullSecretNamesIn(child)...)
			}
		}
	case []any:
		for _, child := range v {
			names = append(names, pullSecretNamesIn(child)...)
		}
	}
	return names
}

func pullSecretRefNames(refs any) []string {
	list, _ := refs.([]any)
	var names []string
	for _, ref := range list {
		m, _ := ref.(map[string]any)
		name, _ := m["name"].(string)
		if name != "" && !strings.Contains(name, "{{") {
			names = append(names, name)
		}
	}
	return names
}

// mountPullSecrets mounts the pull secrets, read-only, at imageinspector.PullSecretsMountPath/<name> in the containers
// that start parallel workers and services. The toolkit reads them there to inspect images, so the job service account
// needs no right on Secrets. A missing secret does not block the pod.
func mountPullSecrets(spec *corev1.PodSpec, containers []*corev1.Container, names []string) {
	if len(containers) == 0 {
		return
	}
	for i, name := range names {
		volume := fmt.Sprintf("%s%d", PullSecretVolumePrefix, i)
		spec.Volumes = append(spec.Volumes, corev1.Volume{
			Name: volume,
			VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
				SecretName: name,
				Optional:   common.Ptr(true),
				// Only the docker config keys, which the image inspector reads.
				Items: []corev1.KeyToPath{
					{Key: corev1.DockerConfigJsonKey, Path: corev1.DockerConfigJsonKey},
					{Key: corev1.DockerConfigKey, Path: corev1.DockerConfigKey},
				},
			}},
		})
		for _, c := range containers {
			c.VolumeMounts = append(c.VolumeMounts, corev1.VolumeMount{
				Name:      volume,
				MountPath: path.Join(imageinspector.PullSecretsMountPath, name),
				ReadOnly:  true,
			})
		}
	}
}

// pullSecretContainers returns the containers that start parallel workers or services. actionGroups holds one group per
// container, in the order of initContainers followed by containers.
func pullSecretContainers(spec *corev1.PodSpec, actionGroups actiontypes.ActionGroups) []*corev1.Container {
	all := make([]*corev1.Container, 0, len(actionGroups))
	for i := range spec.InitContainers {
		all = append(all, &spec.InitContainers[i])
	}
	for i := range spec.Containers {
		all = append(all, &spec.Containers[i])
	}
	var result []*corev1.Container
	for i := range actionGroups {
		if i < len(all) && action.ReadsPullSecrets(actionGroups[i]) {
			result = append(result, all[i])
		}
	}
	return result
}

// limitClusterAccess leaves the service account token out of a pod that does not need it, and gives the pull secrets to
// the containers that start parallel workers and services.
func limitClusterAccess(worker testworkflowconfig.WorkerConfig, spec *corev1.PodSpec, actionGroups actiontypes.ActionGroups, workflow testworkflowsv1.TestWorkflowSpec) {
	if !mountsToken(worker, spec.ServiceAccountName, actionGroups) {
		spec.AutomountServiceAccountToken = common.Ptr(false)
	}
	mountPullSecrets(spec, pullSecretContainers(spec, actionGroups), workflowPullSecrets(spec.ImagePullSecrets, workflow))
}

// workflowPullSecrets returns the names of the pull secrets of the pod and of the workflow spec.
func workflowPullSecrets(pod []corev1.LocalObjectReference, workflow testworkflowsv1.TestWorkflowSpec) []string {
	return collectPullSecretNames(struct {
		Secrets []corev1.LocalObjectReference `json:"imagePullSecrets"`
		Spec    testworkflowsv1.TestWorkflowSpec
	}{pod, workflow})
}
