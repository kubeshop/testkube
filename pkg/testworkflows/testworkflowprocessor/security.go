package testworkflowprocessor

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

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

// baselineCapabilities are the capabilities that the baseline Pod Security Standard allows a container to add.
var baselineCapabilities = map[corev1.Capability]struct{}{
	"AUDIT_WRITE": {}, "CHOWN": {}, "DAC_OVERRIDE": {}, "FOWNER": {}, "FSETID": {}, "KILL": {}, "MKNOD": {},
	"NET_BIND_SERVICE": {}, "SETFCAP": {}, "SETGID": {}, "SETPCAP": {}, "SETUID": {}, "SYS_CHROOT": {},
}

// checkPrivileged refuses privileged containers and what comes close to them: capabilities outside the baseline set
// (SYS_ADMIN, NET_ADMIN, SYS_PTRACE, ...) and an unmasked /proc. Running as root or with privilege escalation stays
// allowed, as in the baseline Pod Security Standard.
func (g securityGate) checkPrivileged(containers []corev1.Container) error {
	if g.allowPrivilegedContainers {
		return nil
	}
	const hint = "an administrator allows them with ALLOW_PRIVILEGED_CONTAINERS"
	for _, c := range containers {
		sc := c.SecurityContext
		if sc == nil {
			continue
		}
		if sc.Privileged != nil && *sc.Privileged {
			return errors.New("securityContext.privileged: privileged containers are not allowed; " + hint)
		}
		if sc.Capabilities != nil {
			for _, capability := range sc.Capabilities.Add {
				name := corev1.Capability(strings.TrimPrefix(strings.ToUpper(string(capability)), "CAP_"))
				if _, ok := baselineCapabilities[name]; !ok {
					return fmt.Errorf("securityContext.capabilities.add: %s is not allowed; %s", capability, hint)
				}
			}
		}
		if sc.ProcMount != nil && *sc.ProcMount == corev1.UnmaskedProcMount {
			return errors.New("securityContext.procMount: Unmasked is not allowed; " + hint)
		}
	}
	return nil
}

// scopedEnvName matches the env of a step (the container config index, flags, the name). The internal groups of the
// init process use two-digit indexes (00 to 05) and are kept.
var scopedEnvName = regexp.MustCompile(`^_(\d+)C?S?_(.*)$`)

// internalEnvGroups are the env groups of the init process.
var internalEnvGroups = map[string]struct{}{"00": {}, "01": {}, "02": {}, "03": {}, "04": {}, "05": {}}

// deniedEnvPrefixes and deniedEnvNames are workflow env that a container with the token never gets: they can point
// the toolkit at another API server, CA, binary or control plane. Runner-wide env (TRANSFER_ENV_VARS) is not scoped
// to a step and stays.
var (
	deniedEnvPrefixes = []string{"KUBERNETES_", "TK_", "TKI_", "TESTKUBE_", "LD_", "SSL_CERT_"}
	deniedEnvNames    = map[string]struct{}{
		"PATH": {}, "HOME": {}, "HTTP_PROXY": {}, "HTTPS_PROXY": {}, "NO_PROXY": {}, "ALL_PROXY": {},
		"http_proxy": {}, "https_proxy": {}, "no_proxy": {}, "all_proxy": {},
	}
)

// systemPaths are the paths of the toolkit image that a workflow volume may not cover in a container with the token.
var systemPaths = []string{"/toolkit", "/init", "/.tktw-bin", "/etc", "/usr", "/bin", "/sbin", "/lib", "/lib64",
	"/proc", "/sys", "/dev", "/var/run/secrets"}

// processorEnvNames are the env that the processor itself gives to the toolkit steps. The processor appends them after
// the workflow env, so its values win over a workflow env with the same name.
var processorEnvNames = map[string]struct{}{"TK_IP": {}, "TK_REF": {}, "TK_SVC_REF": {}, "TK_TC_SECURITY": {}, "TK_TC_PURE": {}}

func deniedEnv(name string) bool {
	if _, ok := processorEnvNames[name]; ok {
		return false
	}
	if _, ok := deniedEnvNames[name]; ok {
		return true
	}
	for _, prefix := range deniedEnvPrefixes {
		if strings.HasPrefix(strings.ToUpper(name), prefix) {
			return true
		}
	}
	return false
}

// overlapsSystemPath reports whether a mount at p hides or replaces a path of the toolkit image.
func overlapsSystemPath(p string) bool {
	p = path.Clean(p)
	if p == "/" {
		return true
	}
	for _, sp := range systemPaths {
		if p == sp || strings.HasPrefix(p, sp+"/") || strings.HasPrefix(sp, p+"/") {
			return true
		}
	}
	return false
}

// isolateKubernetesContainers refuses a mount of the token volume that the processor did not add, and keeps from a
// container with the token only what the workflow cannot use against the toolkit: it drops the step env with a denied
// name, every envFrom of a step, and every mount over a path of the toolkit image or the in-cluster token path. A user
// step may still mount its own token at that path (the opt-in).
func isolateKubernetesContainers(containers []corev1.Container, kubernetesAccess []bool) error {
	for i := range containers {
		for _, m := range containers[i].VolumeMounts {
			if m.Name == ServiceAccountTokenVolumeName {
				return fmt.Errorf("volumeMounts: the volume %q is reserved for Testkube", ServiceAccountTokenVolumeName)
			}
		}
		if i >= len(kubernetesAccess) || !kubernetesAccess[i] {
			continue
		}
		c := &containers[i]

		env := c.Env[:0]
		for _, e := range c.Env {
			if m := scopedEnvName.FindStringSubmatch(e.Name); m != nil {
				if _, internal := internalEnvGroups[m[1]]; !internal && deniedEnv(m[2]) {
					continue
				}
			}
			env = append(env, e)
		}
		c.Env = env

		envFrom := c.EnvFrom[:0]
		for _, e := range c.EnvFrom {
			if m := scopedEnvName.FindStringSubmatch(e.Prefix); m != nil {
				if _, internal := internalEnvGroups[m[1]]; !internal {
					continue
				}
			}
			envFrom = append(envFrom, e)
		}
		c.EnvFrom = envFrom

		mounts := c.VolumeMounts[:0]
		for _, m := range c.VolumeMounts {
			if overlapsSystemPath(m.MountPath) {
				continue
			}
			mounts = append(mounts, m)
		}
		c.VolumeMounts = mounts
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
