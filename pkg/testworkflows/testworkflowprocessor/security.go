package testworkflowprocessor

import (
	"fmt"
	"slices"

	"github.com/pkg/errors"
	corev1 "k8s.io/api/core/v1"

	"github.com/kubeshop/testkube/internal/common"
)

const (
	// ServiceAccountTokenVolumeName is the volume with the service account token of the pod. The processor mounts it
	// only in the containers that run toolkit steps calling the Kubernetes API, never in a container with a user step.
	ServiceAccountTokenVolumeName = "tktw-kube-api-access"
	// ServiceAccountTokenMountPath is where client-go looks for the in-cluster credentials.
	ServiceAccountTokenMountPath = "/var/run/secrets/kubernetes.io/serviceaccount"

	// anyServiceAccount in the allow list lets a workflow use any service account of the namespace.
	anyServiceAccount = "*"

	// serviceAccountTokenExpirationSeconds matches the token of the default kube-api-access volume,
	// which the kubelet refreshes before it expires.
	serviceAccountTokenExpirationSeconds = int64(3607)
	serviceAccountTokenFileMode          = int32(0o644)
)

// securityGate holds what a workflow may ask for in its pod and containers. The settings come from the worker
// config, which the toolkit carries too, so the pods of parallel steps and services pass the same gate.
type securityGate struct {
	allowLowSecurityFields       bool
	allowPrivilegedContainers    bool
	allowHostPathVolumes         bool
	allowStepServiceAccountToken bool
	allowedServiceAccounts       []string
	defaultServiceAccount        string
	namespace                    string
}

func newSecurityGate(options BundleOptions) securityGate {
	worker := options.Config.Worker
	return securityGate{
		allowLowSecurityFields:       options.AllowLowSecurityFields,
		allowPrivilegedContainers:    options.AllowLowSecurityFields || worker.AllowPrivilegedContainers,
		allowHostPathVolumes:         options.AllowLowSecurityFields || worker.AllowHostPathVolumes,
		allowStepServiceAccountToken: worker.AllowStepServiceAccountToken,
		allowedServiceAccounts:       worker.AllowedServiceAccounts,
		defaultServiceAccount:        worker.DefaultServiceAccount,
		namespace:                    worker.Namespace,
	}
}

// explicitServiceAccount reports whether the workflow runs as a service account the administrator allowed
// besides the default one of the namespace.
func (g securityGate) explicitServiceAccount(name string) bool {
	return name != "" && name != g.defaultServiceAccount
}

// checkServiceAccount refuses a service account outside the allow list of the namespace.
func (g securityGate) checkServiceAccount(name string) error {
	if !g.explicitServiceAccount(name) {
		return nil
	}
	if slices.Contains(g.allowedServiceAccounts, anyServiceAccount) || slices.Contains(g.allowedServiceAccounts, name) {
		return nil
	}
	return fmt.Errorf("pod.serviceAccountName: service account %q is not allowed in namespace %q; "+
		"an administrator allows it in the runner settings (JOB_ALLOWED_SERVICE_ACCOUNTS or TESTKUBE_EXECUTION_ALLOWED_SERVICE_ACCOUNTS)",
		name, g.namespace)
}

// checkVolumes refuses hostPath volumes and service account token projections the workflow may not use,
// and the volume name the processor keeps for itself.
func (g securityGate) checkVolumes(volumes []corev1.Volume, serviceAccountName string) error {
	for _, v := range volumes {
		if v.Name == ServiceAccountTokenVolumeName {
			return fmt.Errorf("pod.volumes: the volume name %q is reserved for Testkube", v.Name)
		}
		if v.HostPath != nil && !g.allowHostPathVolumes {
			return fmt.Errorf("pod.volumes[%s]: hostPath volumes are not allowed; an administrator allows them with ALLOW_HOST_PATH_VOLUMES", v.Name)
		}
		if v.Projected == nil {
			continue
		}
		for _, source := range v.Projected.Sources {
			if source.ServiceAccountToken == nil {
				continue
			}
			// The token of an allowed, explicitly chosen service account is the opt-in for steps that call the
			// Kubernetes API. The token of the default job service account carries the rights of the toolkit.
			if !g.allowStepServiceAccountToken && !g.allowLowSecurityFields && !g.explicitServiceAccount(serviceAccountName) {
				return fmt.Errorf("pod.volumes[%s]: a service account token is only allowed with an explicit pod.serviceAccountName "+
					"that the runner allows, not with the default service account", v.Name)
			}
		}
	}
	return nil
}

// checkPrivileged refuses privileged containers.
func (g securityGate) checkPrivileged(containers []corev1.Container) error {
	if g.allowPrivilegedContainers {
		return nil
	}
	for _, c := range containers {
		if c.SecurityContext != nil && c.SecurityContext.Privileged != nil && *c.SecurityContext.Privileged {
			return errors.New("securityContext.privileged: privileged containers are not allowed; an administrator allows them with ALLOW_PRIVILEGED_CONTAINERS")
		}
	}
	return nil
}

// checkReservedMounts refuses a mount of the token volume that the processor did not add. A user step may mount its
// own token at the in-cluster path (the opt-in); a container with the processor's token drops such an inherited mount,
// so the toolkit always uses the token of the pod.
func checkReservedMounts(containers []corev1.Container, kubernetesAccess []bool) error {
	for i := range containers {
		mounts := containers[i].VolumeMounts[:0]
		for _, m := range containers[i].VolumeMounts {
			if m.Name == ServiceAccountTokenVolumeName {
				return fmt.Errorf("volumeMounts: the volume %q is reserved for Testkube", ServiceAccountTokenVolumeName)
			}
			if i < len(kubernetesAccess) && kubernetesAccess[i] && m.MountPath == ServiceAccountTokenMountPath {
				continue
			}
			mounts = append(mounts, m)
		}
		containers[i].VolumeMounts = mounts
	}
	return nil
}

// serviceAccountTokenVolume is the same projection as the kube-api-access volume of Kubernetes.
func serviceAccountTokenVolume() corev1.Volume {
	return corev1.Volume{
		Name: ServiceAccountTokenVolumeName,
		VolumeSource: corev1.VolumeSource{
			Projected: &corev1.ProjectedVolumeSource{
				DefaultMode: common.Ptr(serviceAccountTokenFileMode),
				Sources: []corev1.VolumeProjection{
					{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
						Path:              "token",
						ExpirationSeconds: common.Ptr(serviceAccountTokenExpirationSeconds),
					}},
					{ConfigMap: &corev1.ConfigMapProjection{
						LocalObjectReference: corev1.LocalObjectReference{Name: "kube-root-ca.crt"},
						Items:                []corev1.KeyToPath{{Key: "ca.crt", Path: "ca.crt"}},
					}},
					{DownwardAPI: &corev1.DownwardAPIProjection{
						Items: []corev1.DownwardAPIVolumeFile{{
							Path:     "namespace",
							FieldRef: &corev1.ObjectFieldSelector{APIVersion: "v1", FieldPath: "metadata.namespace"},
						}},
					}},
				},
			},
		},
	}
}

// applyServiceAccountToken turns off the automatic token of the pod and mounts the token only in the containers
// that run toolkit steps calling the Kubernetes API. kubernetesAccess holds one flag per container, in the order
// of initContainers followed by containers.
func (g securityGate) applyServiceAccountToken(spec *corev1.PodSpec, kubernetesAccess []bool) {
	if g.allowStepServiceAccountToken {
		return
	}
	spec.AutomountServiceAccountToken = common.Ptr(false)
	mounted := false
	mount := func(c *corev1.Container) {
		c.VolumeMounts = append(c.VolumeMounts, corev1.VolumeMount{
			Name:      ServiceAccountTokenVolumeName,
			MountPath: ServiceAccountTokenMountPath,
			ReadOnly:  true,
		})
		mounted = true
	}
	for i := range spec.InitContainers {
		if i < len(kubernetesAccess) && kubernetesAccess[i] {
			mount(&spec.InitContainers[i])
		}
	}
	for i := range spec.Containers {
		j := len(spec.InitContainers) + i
		if j < len(kubernetesAccess) && kubernetesAccess[j] {
			mount(&spec.Containers[i])
		}
	}
	if mounted {
		spec.Volumes = append(spec.Volumes, serviceAccountTokenVolume())
	}
}
