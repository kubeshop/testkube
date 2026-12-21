package testworkflowprocessor

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/pkg/errors"
	corev1 "k8s.io/api/core/v1"

	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/imageinspector"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/constants"
)

const (
	// ServiceAccountTokenVolumeName is the volume with the service account token of the pod. The processor mounts it
	// only in the containers that run toolkit steps calling the Kubernetes API, never in a container with a user step.
	ServiceAccountTokenVolumeName = "tktw-kube-api-access"
	// ServiceAccountTokenMountPath is where client-go looks for the in-cluster credentials.
	ServiceAccountTokenMountPath = "/var/run/secrets/kubernetes.io/serviceaccount"

	// PullSecretsMountPath is where the containers with the token find the pull secrets of the workflow.
	PullSecretsMountPath = imageinspector.PullSecretsMountPath
	// PullSecretVolumePrefix names the pull secret volumes of the processor.
	PullSecretVolumePrefix = "tktw-pull-secret-"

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
	protectedServiceAccount      string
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
		protectedServiceAccount:      worker.ProtectedServiceAccount,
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
	if slices.Contains(g.allowedServiceAccounts, name) {
		return nil
	}
	// "*" never covers the agent service account: its rights are those of the whole runner.
	if slices.Contains(g.allowedServiceAccounts, anyServiceAccount) && name != g.protectedServiceAccount {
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
		if v.Name == ServiceAccountTokenVolumeName || strings.HasPrefix(v.Name, PullSecretVolumePrefix) {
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

// baselineSELinuxTypes and baselineSysctls are what the baseline Pod Security Standard allows.
var (
	baselineSELinuxTypes = map[string]struct{}{"": {}, "container_t": {}, "container_init_t": {}, "container_kvm_t": {}, "container_engine_t": {}}
	baselineSysctls      = map[string]struct{}{
		"kernel.shm_rmid_forced": {}, "net.ipv4.ip_local_port_range": {}, "net.ipv4.ip_unprivileged_port_start": {},
		"net.ipv4.tcp_syncookies": {}, "net.ipv4.ping_group_range": {}, "net.ipv4.ip_local_reserved_ports": {},
		"net.ipv4.tcp_keepalive_time": {}, "net.ipv4.tcp_fin_timeout": {}, "net.ipv4.tcp_keepalive_intvl": {},
		"net.ipv4.tcp_keepalive_probes": {},
	}
)

func checkSELinux(field string, o *corev1.SELinuxOptions) error {
	if o == nil {
		return nil
	}
	if _, ok := baselineSELinuxTypes[o.Type]; !ok || o.User != "" || o.Role != "" {
		return fmt.Errorf("%s.seLinuxOptions: only the baseline types without user or role are allowed", field)
	}
	return nil
}

func checkConfinement(field string, seccomp *corev1.SeccompProfile, apparmor *corev1.AppArmorProfile) error {
	if seccomp != nil && seccomp.Type == corev1.SeccompProfileTypeUnconfined {
		return fmt.Errorf("%s.seccompProfile: Unconfined is not allowed", field)
	}
	if apparmor != nil && apparmor.Type == corev1.AppArmorProfileTypeUnconfined {
		return fmt.Errorf("%s.appArmorProfile: Unconfined is not allowed", field)
	}
	return nil
}

// checkPodSecurity refuses, on the final pod, the other fields that the baseline Pod Security Standard forbids:
// SELinux types and users, Unconfined seccomp and AppArmor, and unsafe sysctls.
func (g securityGate) checkPodSecurity(spec *corev1.PodSpec) error {
	if g.allowPrivilegedContainers {
		return nil
	}
	const hint = "; an administrator allows it with ALLOW_PRIVILEGED_CONTAINERS"
	if psc := spec.SecurityContext; psc != nil {
		if err := checkSELinux("pod.securityContext", psc.SELinuxOptions); err != nil {
			return errors.New(err.Error() + hint)
		}
		if err := checkConfinement("pod.securityContext", psc.SeccompProfile, psc.AppArmorProfile); err != nil {
			return errors.New(err.Error() + hint)
		}
		for _, s := range psc.Sysctls {
			if _, ok := baselineSysctls[s.Name]; !ok {
				return fmt.Errorf("pod.securityContext.sysctls: %s is not allowed%s", s.Name, hint)
			}
		}
	}
	for _, c := range append(slices.Clone(spec.InitContainers), spec.Containers...) {
		if sc := c.SecurityContext; sc != nil {
			if err := checkSELinux("securityContext", sc.SELinuxOptions); err != nil {
				return errors.New(err.Error() + hint)
			}
			if err := checkConfinement("securityContext", sc.SeccompProfile, sc.AppArmorProfile); err != nil {
				return errors.New(err.Error() + hint)
			}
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
// the toolkit at another API server, CA, binary or control plane, or make it log its requests (GODEBUG=http2debug=1
// prints the Authorization header). This list is only the first layer: init gives a toolkit step with the token the
// remaining workflow env as data only (TK_WORKFLOW_ENV), never in its process environment. Runner-wide env (TRANSFER_ENV_VARS) is not scoped
// to a step and stays.
var (
	deniedEnvPrefixes = []string{"KUBERNETES_", "TK_", "TKI_", "TESTKUBE_", "LD_", "SSL_CERT_"}
	deniedEnvNames    = map[string]struct{}{
		"GODEBUG": {}, "GOTRACEBACK": {}, "GOMAXPROCS": {}, "DISABLE_HTTP2": {}, "KUBECONFIG": {}, "DEBUG": {}, "TMPDIR": {},
		"PATH": {}, "HOME": {}, "HTTP_PROXY": {}, "HTTPS_PROXY": {}, "NO_PROXY": {}, "ALL_PROXY": {},
		"http_proxy": {}, "https_proxy": {}, "no_proxy": {}, "all_proxy": {},
	}
)

// systemPaths are the paths of the toolkit image that a workflow volume may not cover in a container with the token.
var systemPaths = []string{"/toolkit", "/init", "/.tktw-bin", imageinspector.PullSecretsMountPath, "/etc", "/usr", "/bin", "/sbin", "/lib", "/lib64",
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
func isolateKubernetesContainers(containers []corev1.Container, kubernetesAccess []bool, internalVolumes map[string]struct{}) error {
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
			// The shared /.tktw tree holds the state and the binaries: only the processor's own volumes go there.
			if p := path.Clean(m.MountPath); p == constants.DefaultInternalPath || strings.HasPrefix(p, constants.DefaultInternalPath+"/") {
				if _, ok := internalVolumes[m.Name]; !ok {
					continue
				}
			}
			mounts = append(mounts, m)
		}
		c.VolumeMounts = mounts
	}
	return nil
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
	var names []string
	var walk func(node any)
	walk = func(node any) {
		switch v := node.(type) {
		case map[string]any:
			for key, child := range v {
				if key == "imagePullSecrets" {
					if refs, ok := child.([]any); ok {
						for _, ref := range refs {
							if m, ok := ref.(map[string]any); ok {
								if name, ok := m["name"].(string); ok && name != "" && !strings.Contains(name, "{{") && !slices.Contains(names, name) {
									names = append(names, name)
								}
							}
						}
					}
					continue
				}
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(tree)
	slices.Sort(names)
	return names
}

// mountPullSecrets mounts the pull secrets into the containers with the token, read-only, at
// PullSecretsMountPath/<name>. The toolkit reads them there to inspect the images of parallel workers and services,
// so the execution service account needs no right on Secrets. Missing secrets do not block the pod.
func mountPullSecrets(spec *corev1.PodSpec, kubernetesAccess []bool, names []string) {
	if len(names) == 0 || !slices.Contains(kubernetesAccess, true) {
		return
	}
	mounts := make([]corev1.VolumeMount, 0, len(names))
	for i, name := range names {
		volume := fmt.Sprintf("%s%d", PullSecretVolumePrefix, i)
		spec.Volumes = append(spec.Volumes, corev1.Volume{
			Name: volume,
			VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
				SecretName: name,
				Optional:   common.Ptr(true),
			}},
		})
		mounts = append(mounts, corev1.VolumeMount{Name: volume, MountPath: path.Join(PullSecretsMountPath, name), ReadOnly: true})
	}
	for i := range spec.InitContainers {
		if i < len(kubernetesAccess) && kubernetesAccess[i] {
			spec.InitContainers[i].VolumeMounts = append(spec.InitContainers[i].VolumeMounts, mounts...)
		}
	}
	for i := range spec.Containers {
		if j := len(spec.InitContainers) + i; j < len(kubernetesAccess) && kubernetesAccess[j] {
			spec.Containers[i].VolumeMounts = append(spec.Containers[i].VolumeMounts, mounts...)
		}
	}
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
