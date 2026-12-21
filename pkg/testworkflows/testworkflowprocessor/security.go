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

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/imageinspector"
	"github.com/kubeshop/testkube/pkg/testworkflows/protectedpaths"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/action"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/action/actiontypes"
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
// and the volume names the processor keeps for itself.
func (g securityGate) checkVolumes(volumes []corev1.Volume, serviceAccountName string) error {
	for _, v := range volumes {
		if err := g.checkVolume(v, serviceAccountName); err != nil {
			return err
		}
	}
	return nil
}

func (g securityGate) checkVolume(v corev1.Volume, serviceAccountName string) error {
	if v.Name == ServiceAccountTokenVolumeName || strings.HasPrefix(v.Name, PullSecretVolumePrefix) {
		return fmt.Errorf("pod.volumes: the volume name %q is reserved for Testkube", v.Name)
	}
	if v.HostPath != nil && !g.allowHostPathVolumes {
		return fmt.Errorf("pod.volumes[%s]: hostPath volumes are not allowed; an administrator allows them with ALLOW_HOST_PATH_VOLUMES", v.Name)
	}
	// The token of an allowed, explicitly chosen service account is the opt-in for steps that call the Kubernetes API.
	// The token of the default job service account carries the rights of the toolkit.
	tokenAllowed := g.allowStepServiceAccountToken || g.allowLowSecurityFields || g.explicitServiceAccount(serviceAccountName)
	if !tokenAllowed && projectsServiceAccountToken(v) {
		return fmt.Errorf("pod.volumes[%s]: a service account token is only allowed with an explicit pod.serviceAccountName "+
			"that the runner allows, not with the default service account", v.Name)
	}
	return nil
}

func projectsServiceAccountToken(v corev1.Volume) bool {
	if v.Projected == nil {
		return false
	}
	return slices.ContainsFunc(v.Projected.Sources, func(s corev1.VolumeProjection) bool { return s.ServiceAccountToken != nil })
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
func (g securityGate) checkPrivileged(spec *corev1.PodSpec) error {
	if g.allowPrivilegedContainers {
		return nil
	}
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

// scopedEnvName matches the env of a step (the container config index, flags, the name). The internal groups of the
// init process use two-digit indexes (00 to 05) and are kept.
var scopedEnvName = regexp.MustCompile(`^_(\d+)C?S?_(.*)$`)

// internalEnvGroups are the env groups of the init process.
var internalEnvGroups = map[string]struct{}{"00": {}, "01": {}, "02": {}, "03": {}, "04": {}, "05": {}}

// deniedEnvPrefixes and deniedEnvNames are workflow env that a container with the token never gets: they can point
// the toolkit at another API server, CA, binary or control plane, or make it log its requests (GODEBUG=http2debug=1
// prints the Authorization header). This list is only the first layer: init gives a toolkit step with the token the
// remaining workflow env as data only (TK_WORKFLOW_ENV), never in its process environment. Runner-wide env
// (TRANSFER_ENV_VARS) is not scoped to a step and stays.
var (
	deniedEnvPrefixes = []string{"KUBERNETES_", "TK_", "TKI_", "TESTKUBE_", "LD_", "SSL_CERT_"}
	deniedEnvNames    = map[string]struct{}{
		"GODEBUG": {}, "GOTRACEBACK": {}, "GOMAXPROCS": {}, "DISABLE_HTTP2": {}, "KUBECONFIG": {}, "DEBUG": {}, "TMPDIR": {},
		"PATH": {}, "HOME": {}, "HTTP_PROXY": {}, "HTTPS_PROXY": {}, "NO_PROXY": {}, "ALL_PROXY": {},
		"http_proxy": {}, "https_proxy": {}, "no_proxy": {}, "all_proxy": {},
	}
)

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
	return slices.ContainsFunc(deniedEnvPrefixes, func(prefix string) bool { return strings.HasPrefix(strings.ToUpper(name), prefix) })
}

// stepScoped reports whether an env name (or envFrom prefix) belongs to a step, and returns the name it gets.
func stepScoped(name string) (string, bool) {
	m := scopedEnvName.FindStringSubmatch(name)
	if m == nil {
		return "", false
	}
	_, internal := internalEnvGroups[m[1]]
	return m[2], !internal
}

// overlapsSystemPath reports whether a mount at p hides or replaces a path of the toolkit image.
func overlapsSystemPath(p string) bool {
	return protectedpaths.Overlaps(p, protectedpaths.System)
}

// insideInternalPath reports whether a mount at p is in the shared /.tktw tree, which holds the state and the binaries.
func insideInternalPath(p string) bool {
	p = path.Clean(p)
	return p == constants.DefaultInternalPath || strings.HasPrefix(p, constants.DefaultInternalPath+"/")
}

// kubernetesContainers returns the containers that run a toolkit step with the token, in the order of initContainers
// followed by containers, as kubernetesAccess flags them.
func kubernetesContainers(spec *corev1.PodSpec, kubernetesAccess []bool) []*corev1.Container {
	var result []*corev1.Container
	for i := range spec.InitContainers {
		if i < len(kubernetesAccess) && kubernetesAccess[i] {
			result = append(result, &spec.InitContainers[i])
		}
	}
	for i := range spec.Containers {
		if j := len(spec.InitContainers) + i; j < len(kubernetesAccess) && kubernetesAccess[j] {
			result = append(result, &spec.Containers[i])
		}
	}
	return result
}

// checkReservedMounts refuses a mount of the token volume that the processor did not add.
func checkReservedMounts(spec *corev1.PodSpec) error {
	for _, c := range append(slices.Clone(spec.InitContainers), spec.Containers...) {
		if i := slices.IndexFunc(c.VolumeMounts, func(m corev1.VolumeMount) bool {
			return m.Name == ServiceAccountTokenVolumeName || strings.HasPrefix(m.Name, PullSecretVolumePrefix)
		}); i >= 0 {
			return fmt.Errorf("volumeMounts: the volume %q is reserved for Testkube", c.VolumeMounts[i].Name)
		}
	}
	return nil
}

// isolateKubernetesContainer keeps from a container with the token only what the workflow cannot use against the
// toolkit: it drops the step env with a denied name, every envFrom of a step, every mount over a path of the toolkit
// image or the in-cluster token path, and every workflow volume inside /.tktw. A user step may still mount its own token
// at the in-cluster path (the opt-in).
func isolateKubernetesContainer(c *corev1.Container, internalVolumes map[string]struct{}) {
	c.Env = slices.DeleteFunc(c.Env, func(e corev1.EnvVar) bool {
		name, step := stepScoped(e.Name)
		return step && deniedEnv(name)
	})
	c.EnvFrom = slices.DeleteFunc(c.EnvFrom, func(e corev1.EnvFromSource) bool {
		_, step := stepScoped(e.Prefix)
		return step
	})
	c.VolumeMounts = slices.DeleteFunc(c.VolumeMounts, func(m corev1.VolumeMount) bool {
		_, internal := internalVolumes[m.Name]
		return overlapsSystemPath(m.MountPath) || (insideInternalPath(m.MountPath) && !internal)
	})
}

// toolkitUser is the user of the toolkit image.
const toolkitUser = int64(1001)

// hardenKubernetesContainer gives a container with the token a fixed security context, whatever the workflow asks
// for: not root (the toolkit user when the workflow asks for root), no privilege escalation, no capabilities and a
// read-only root filesystem, so neither a fetched file nor the workflow can replace the binaries that use the token.
// The toolkit writes only to its emptyDir volumes (/.tktw, /tmp, /data).
func hardenKubernetesContainer(c *corev1.Container, pod *corev1.PodSecurityContext) {
	sc := c.SecurityContext
	if sc == nil {
		sc = &corev1.SecurityContext{}
	}
	if runsAsRoot(sc, pod) {
		sc.RunAsUser = common.Ptr(toolkitUser)
	}
	sc.RunAsNonRoot = common.Ptr(true)
	sc.Privileged = common.Ptr(false)
	sc.AllowPrivilegeEscalation = common.Ptr(false)
	sc.ReadOnlyRootFilesystem = common.Ptr(true)
	sc.Capabilities = &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}
	c.SecurityContext = sc
}

// runsAsRoot reports whether the container would run as user 0 by its own or the pod's settings.
func runsAsRoot(sc *corev1.SecurityContext, pod *corev1.PodSecurityContext) bool {
	if sc.RunAsUser != nil {
		return *sc.RunAsUser == 0
	}
	return pod != nil && pod.RunAsUser != nil && *pod.RunAsUser == 0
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

// mountPullSecrets mounts the pull secrets into the containers with the token, read-only, at
// PullSecretsMountPath/<name>. The toolkit reads them there to inspect the images of parallel workers and services,
// so the execution service account needs no right on Secrets. Missing secrets do not block the pod.
func mountPullSecrets(spec *corev1.PodSpec, containers []*corev1.Container, names []string) {
	if len(names) == 0 || len(containers) == 0 {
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
				// Only the docker config keys, which the image inspector reads.
				Items: []corev1.KeyToPath{
					{Key: corev1.DockerConfigJsonKey, Path: corev1.DockerConfigJsonKey},
					{Key: corev1.DockerConfigKey, Path: corev1.DockerConfigKey},
				},
			}},
		})
		mounts = append(mounts, corev1.VolumeMount{Name: volume, MountPath: path.Join(PullSecretsMountPath, name), ReadOnly: true})
	}
	for _, c := range containers {
		c.VolumeMounts = append(c.VolumeMounts, mounts...)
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
// that run toolkit steps calling the Kubernetes API.
func (g securityGate) applyServiceAccountToken(spec *corev1.PodSpec, containers []*corev1.Container) {
	if g.allowStepServiceAccountToken {
		return
	}
	spec.AutomountServiceAccountToken = common.Ptr(false)
	if len(containers) == 0 {
		return
	}
	for _, c := range containers {
		c.VolumeMounts = append(c.VolumeMounts, corev1.VolumeMount{
			Name:      ServiceAccountTokenVolumeName,
			MountPath: ServiceAccountTokenMountPath,
			ReadOnly:  true,
		})
	}
	spec.Volumes = append(spec.Volumes, serviceAccountTokenVolume())
}

// secureBundle applies the security gate (TKC-8236) to the pod of a bundle: it checks the service account, the
// volumes and the privileges the workflow asks for, isolates the containers with the token from the workflow, and gives
// them the token and the pull secrets. actionGroups holds one group per container; workflowPod is the pod config of the
// workflow itself, whose volumes are the only ones that are not the processor's.
func secureBundle(options BundleOptions, spec *corev1.PodSpec, actionGroups actiontypes.ActionGroups, workflow testworkflowsv1.TestWorkflowSpec) error {
	gate := newSecurityGate(options)
	if err := gate.checkServiceAccount(spec.ServiceAccountName); err != nil {
		return err
	}
	if err := gate.checkVolumes(spec.Volumes, spec.ServiceAccountName); err != nil {
		return err
	}
	if err := gate.checkPrivileged(spec); err != nil {
		return err
	}
	if err := checkReservedMounts(spec); err != nil {
		return err
	}

	kubernetesAccess := make([]bool, len(actionGroups))
	for i := range actionGroups {
		kubernetesAccess[i] = action.HasKubernetesAccess(actionGroups[i])
	}
	containers := kubernetesContainers(spec, kubernetesAccess)
	internalVolumes := internalVolumeNames(spec.Volumes, workflow.Pod)
	for _, c := range containers {
		isolateKubernetesContainer(c, internalVolumes)
		hardenKubernetesContainer(c, spec.SecurityContext)
	}
	gate.applyServiceAccountToken(spec, containers)
	mountPullSecrets(spec, containers, collectPullSecretNames(struct {
		Secrets []corev1.LocalObjectReference
		Spec    testworkflowsv1.TestWorkflowSpec
	}{spec.ImagePullSecrets, workflow}))
	return nil
}

// internalVolumeNames returns the volumes of the pod that the processor added, not the workflow.
func internalVolumeNames(volumes []corev1.Volume, workflowPod *testworkflowsv1.PodConfig) map[string]struct{} {
	var workflowVolumes []corev1.Volume
	if workflowPod != nil {
		workflowVolumes = workflowPod.Volumes
	}
	names := map[string]struct{}{}
	for _, v := range volumes {
		if !slices.ContainsFunc(workflowVolumes, func(u corev1.Volume) bool { return u.Name == v.Name }) {
			names[v.Name] = struct{}{}
		}
	}
	return names
}
