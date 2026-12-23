package testworkflowprocessor

import (
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/pkg/errors"
	corev1 "k8s.io/api/core/v1"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/imageinspector"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/action"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/action/actiontypes"
)

const (
	// PullSecretVolumePrefix names the volumes with the pull secrets that the processor mounts for the toolkit.
	PullSecretVolumePrefix = "tktw-pull-secret-"

	// anyServiceAccount in the allow list lets a workflow use any service account of the namespace but the agent's.
	anyServiceAccount = "*"

	// KubernetesDefaultServiceAccount is what Kubernetes uses for a pod that names no service account.
	KubernetesDefaultServiceAccount = "default"
)

// securityGate holds what a workflow may ask for in its pod and containers. The settings come from the worker
// config, which the toolkit carries too, so the pods of parallel steps and services pass the same gate.
type securityGate struct {
	allowPrivilegedContainers bool
	allowHostPathVolumes      bool
	allowStepToken            bool
	apiServerAudiences        []string
	allowedServiceAccounts    []string
	protectedServiceAccount   string
	defaultServiceAccount     string
	namespace                 string
}

func newSecurityGate(options BundleOptions) securityGate {
	worker := options.Config.Worker
	defaultServiceAccount := worker.DefaultServiceAccount
	if defaultServiceAccount == "" {
		defaultServiceAccount = KubernetesDefaultServiceAccount
	}
	return securityGate{
		allowPrivilegedContainers: options.AllowLowSecurityFields || worker.AllowPrivilegedContainers,
		allowHostPathVolumes:      options.AllowLowSecurityFields || worker.AllowHostPathVolumes,
		allowStepToken:            worker.AllowStepServiceAccountToken,
		apiServerAudiences:        worker.APIServerAudiences,
		allowedServiceAccounts:    worker.AllowedServiceAccounts,
		protectedServiceAccount:   worker.ProtectedServiceAccount,
		defaultServiceAccount:     defaultServiceAccount,
		namespace:                 worker.Namespace,
	}
}

// checkServiceAccount refuses a service account outside the allow list of the namespace.
func (g securityGate) checkServiceAccount(name string) error {
	if name == "" || name == g.defaultServiceAccount {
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

// mountsToken reports whether the pod gets the token of its service account: a step calls the Kubernetes API, the
// workflow names a service account other than the default one, or the runner gives the token to every pod.
func (g securityGate) mountsToken(serviceAccount string, actionGroups actiontypes.ActionGroups) bool {
	named := serviceAccount != "" && serviceAccount != g.defaultServiceAccount
	return g.allowStepToken || named || action.NeedsKubernetes(actionGroups)
}

// checkTokenVolumes refuses a volume that would mount a token for the Kubernetes API in a pod that gets none: one without
// an audience, or for an audience of the API server. A token for another audience, such as a cloud provider or Vault, is
// fine, unless the audiences of the API server are unknown.
func (g securityGate) checkTokenVolumes(volumes []corev1.Volume) error {
	for _, v := range volumes {
		if v.Projected == nil {
			continue
		}
		for _, source := range v.Projected.Sources {
			if err := g.checkTokenSource(v.Name, source.ServiceAccountToken); err != nil {
				return err
			}
		}
	}
	return nil
}

func (g securityGate) checkTokenSource(volume string, token *corev1.ServiceAccountTokenProjection) error {
	if token == nil {
		return nil
	}
	if token.Audience != "" && len(g.apiServerAudiences) == 0 {
		return fmt.Errorf("pod.volumes[%s]: the runner does not know the audiences of the Kubernetes API server, so a service account "+
			"token for %q needs pod.serviceAccountName with an allowed service account, or ALLOW_STEP_SERVICE_ACCOUNT_TOKEN on the runner", volume, token.Audience)
	}
	if token.Audience == "" || slices.Contains(g.apiServerAudiences, token.Audience) {
		return fmt.Errorf("pod.volumes[%s]: a service account token for the Kubernetes API needs pod.serviceAccountName "+
			"with an allowed service account, or ALLOW_STEP_SERVICE_ACCOUNT_TOKEN on the runner", volume)
	}
	return nil
}

// checkVolumes refuses hostPath volumes, unless they are allowed, and the volume names the processor keeps for itself.
func (g securityGate) checkVolumes(volumes []corev1.Volume) error {
	for _, v := range volumes {
		if strings.HasPrefix(v.Name, PullSecretVolumePrefix) {
			return fmt.Errorf("pod.volumes: the volume name %q is reserved for Testkube", v.Name)
		}
		if v.HostPath != nil && !g.allowHostPathVolumes {
			return fmt.Errorf("pod.volumes[%s]: hostPath volumes are not allowed; an administrator allows them with ALLOW_HOST_PATH_VOLUMES", v.Name)
		}
	}
	return nil
}

// baselineCapabilities are the capabilities that the baseline Pod Security Standard allows a container to add.
var baselineCapabilities = map[corev1.Capability]struct{}{
	"AUDIT_WRITE": {}, "CHOWN": {}, "DAC_OVERRIDE": {}, "FOWNER": {}, "FSETID": {}, "KILL": {}, "MKNOD": {},
	"NET_BIND_SERVICE": {}, "SETFCAP": {}, "SETGID": {}, "SETPCAP": {}, "SETUID": {}, "SYS_CHROOT": {},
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

// privilegedHint is the end of every message of the privileged checks.
const privilegedHint = "; an administrator allows it with ALLOW_PRIVILEGED_CONTAINERS"

// checkPrivileged refuses privileged containers and what comes close to them: capabilities outside the baseline set
// (SYS_ADMIN, NET_ADMIN, SYS_PTRACE, ...), an unmasked /proc, SELinux types or users outside the baseline set,
// Unconfined seccomp or AppArmor profiles and unsafe sysctls. Running as root or with privilege escalation stays
// allowed, as in the baseline Pod Security Standard.
func (g securityGate) checkPrivileged(pod *corev1.PodTemplateSpec) error {
	if g.allowPrivilegedContainers {
		return nil
	}
	// Kubernetes copies the deprecated annotation to the AppArmor profile of the container.
	for key, profile := range pod.Annotations {
		if strings.HasPrefix(key, corev1.DeprecatedAppArmorBetaContainerAnnotationKeyPrefix) &&
			profile == corev1.DeprecatedAppArmorBetaProfileNameUnconfined {
			return fmt.Errorf("pod.annotations[%s]: %s is not allowed%s", key, profile, privilegedHint)
		}
	}
	spec := &pod.Spec
	if err := checkPodSecurityContext(spec.SecurityContext); err != nil {
		return err
	}
	for _, c := range append(slices.Clone(spec.InitContainers), spec.Containers...) {
		if err := checkContainerSecurityContext(c.SecurityContext); err != nil {
			return err
		}
	}
	return nil
}

func checkContainerSecurityContext(sc *corev1.SecurityContext) error {
	if sc == nil {
		return nil
	}
	if sc.Privileged != nil && *sc.Privileged {
		return errors.New("securityContext.privileged: privileged containers are not allowed" + privilegedHint)
	}
	if err := checkCapabilities(sc.Capabilities); err != nil {
		return err
	}
	if sc.ProcMount != nil && *sc.ProcMount == corev1.UnmaskedProcMount {
		return errors.New("securityContext.procMount: Unmasked is not allowed" + privilegedHint)
	}
	if err := checkSELinux("securityContext", sc.SELinuxOptions); err != nil {
		return err
	}
	return checkConfinement("securityContext", sc.SeccompProfile, sc.AppArmorProfile)
}

func checkCapabilities(c *corev1.Capabilities) error {
	if c == nil {
		return nil
	}
	for _, capability := range c.Add {
		name := corev1.Capability(strings.TrimPrefix(strings.ToUpper(string(capability)), "CAP_"))
		if _, ok := baselineCapabilities[name]; !ok {
			return fmt.Errorf("securityContext.capabilities.add: %s is not allowed%s", capability, privilegedHint)
		}
	}
	return nil
}

func checkPodSecurityContext(psc *corev1.PodSecurityContext) error {
	if psc == nil {
		return nil
	}
	if err := checkSELinux("pod.securityContext", psc.SELinuxOptions); err != nil {
		return err
	}
	if err := checkConfinement("pod.securityContext", psc.SeccompProfile, psc.AppArmorProfile); err != nil {
		return err
	}
	for _, s := range psc.Sysctls {
		if _, ok := baselineSysctls[s.Name]; !ok {
			return fmt.Errorf("pod.securityContext.sysctls: %s is not allowed%s", s.Name, privilegedHint)
		}
	}
	return nil
}

func checkSELinux(field string, o *corev1.SELinuxOptions) error {
	if o == nil {
		return nil
	}
	if _, ok := baselineSELinuxTypes[o.Type]; !ok || o.User != "" || o.Role != "" {
		return fmt.Errorf("%s.seLinuxOptions: only the baseline types without user or role are allowed%s", field, privilegedHint)
	}
	return nil
}

func checkConfinement(field string, seccomp *corev1.SeccompProfile, apparmor *corev1.AppArmorProfile) error {
	if seccomp != nil && seccomp.Type == corev1.SeccompProfileTypeUnconfined {
		return fmt.Errorf("%s.seccompProfile: Unconfined is not allowed%s", field, privilegedHint)
	}
	if apparmor != nil && apparmor.Type == corev1.AppArmorProfileTypeUnconfined {
		return fmt.Errorf("%s.appArmorProfile: Unconfined is not allowed%s", field, privilegedHint)
	}
	return nil
}

// checkReservedMounts refuses a mount of a pull secret volume that the processor did not add.
func checkReservedMounts(spec *corev1.PodSpec) error {
	for _, c := range append(slices.Clone(spec.InitContainers), spec.Containers...) {
		for _, m := range c.VolumeMounts {
			if strings.HasPrefix(m.Name, PullSecretVolumePrefix) {
				return fmt.Errorf("volumeMounts: the volume %q is reserved for Testkube", m.Name)
			}
		}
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

// secureBundle applies the security gate to the pod of a bundle: it checks the service account, the volumes and the
// privileges the workflow asks for, leaves out the token when no step needs it, and gives the pull secrets to the
// containers that start parallel workers and services.
func secureBundle(options BundleOptions, pod *corev1.PodTemplateSpec, actionGroups actiontypes.ActionGroups, workflow testworkflowsv1.TestWorkflowSpec) error {
	gate := newSecurityGate(options)
	spec := &pod.Spec
	if err := gate.checkServiceAccount(spec.ServiceAccountName); err != nil {
		return err
	}
	if err := gate.checkVolumes(spec.Volumes); err != nil {
		return err
	}
	if err := gate.checkPrivileged(pod); err != nil {
		return err
	}
	if err := checkReservedMounts(spec); err != nil {
		return err
	}
	if !gate.mountsToken(spec.ServiceAccountName, actionGroups) {
		if err := gate.checkTokenVolumes(spec.Volumes); err != nil {
			return err
		}
		spec.AutomountServiceAccountToken = common.Ptr(false)
	}
	mountPullSecrets(spec, pullSecretContainers(spec, actionGroups), workflowPullSecrets(spec.ImagePullSecrets, workflow))
	return nil
}

// workflowPullSecrets returns the names of the pull secrets of the pod and of the workflow spec.
func workflowPullSecrets(pod []corev1.LocalObjectReference, workflow testworkflowsv1.TestWorkflowSpec) []string {
	return collectPullSecretNames(struct {
		Secrets []corev1.LocalObjectReference `json:"imagePullSecrets"`
		Spec    testworkflowsv1.TestWorkflowSpec
	}{pod, workflow})
}
