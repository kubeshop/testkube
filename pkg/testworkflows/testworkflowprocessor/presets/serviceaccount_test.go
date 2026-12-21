package presets

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/action/actiontypes/lite"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/constants"
)

// TKC-8236: user steps get no service account token, only the toolkit containers that call the Kubernetes API do.

const tokenWorkflow = `
spec:
  system:
    pureByDefault: true
  services:
    db:
      image: postgres:16
  steps:
  - name: user step before
    shell: echo before
  - name: run in parallel
    parallel:
      count: 2
      shell: echo child
  - name: user step after
    shell: echo after
`

func workflowFromYAML(t *testing.T, spec string) *testworkflowsv1.TestWorkflow {
	t.Helper()
	wf := &testworkflowsv1.TestWorkflow{}
	require.NoError(t, yaml.Unmarshal([]byte(spec), wf))
	return wf
}

func configWith(mutate func(w *testworkflowconfig.WorkerConfig)) testworkflowconfig.InternalConfig {
	cfg := testConfig
	cfg.Worker.Namespace = "tests"
	cfg.Worker.DefaultServiceAccount = "job-sa"
	if mutate != nil {
		mutate(&cfg.Worker)
	}
	return cfg
}

func bundleFor(t *testing.T, spec string, options testworkflowprocessor.BundleOptions) (*testworkflowprocessor.Bundle, error) {
	t.Helper()
	if options.ScheduledAt.IsZero() {
		options.ScheduledAt = dummyTime
	}
	return proc.Bundle(context.Background(), workflowFromYAML(t, spec), options)
}

func hasTokenMount(c corev1.Container) bool {
	return slices.ContainsFunc(c.VolumeMounts, func(m corev1.VolumeMount) bool {
		return m.Name == testworkflowprocessor.ServiceAccountTokenVolumeName && m.MountPath == testworkflowprocessor.ServiceAccountTokenMountPath && m.ReadOnly
	})
}

// groupKinds tells which kinds of step a container group runs, from the container transitions of its actions.
func groupKinds(group []lite.LiteAction) (kubernetes, user bool, toolkitCommands []string) {
	for _, a := range group {
		if a.Execute != nil && a.Execute.Kubernetes {
			kubernetes = true
		}
		if a.Container == nil || a.Container.Config.Command == nil {
			continue
		}
		cmd := *a.Container.Config.Command
		if len(cmd) > 1 && (cmd[1] == "parallel" || cmd[1] == "services" || cmd[1] == "kill") {
			toolkitCommands = append(toolkitCommands, cmd[0])
		}
		if a.Container.Config.Args != nil && strings.Contains(strings.Join(*a.Container.Config.Args, " "), "echo") {
			user = true
		}
	}
	return
}

func TestServiceAccountToken_OnlyInKubernetesToolkitContainers(t *testing.T) {
	bundle, err := bundleFor(t, tokenWorkflow, testworkflowprocessor.BundleOptions{Config: configWith(nil)})
	require.NoError(t, err)

	spec := bundle.Job.Spec.Template.Spec
	require.NotNil(t, spec.AutomountServiceAccountToken)
	assert.False(t, *spec.AutomountServiceAccountToken)
	assert.True(t, slices.ContainsFunc(spec.Volumes, func(v corev1.Volume) bool {
		return v.Name == testworkflowprocessor.ServiceAccountTokenVolumeName && v.Projected != nil
	}))

	containers := append(slices.Clone(spec.InitContainers), spec.Containers...)
	groups := bundle.LiteActions()
	require.Len(t, groups, len(containers))

	var kubernetesContainers, userContainers int
	for i, group := range groups {
		kubernetes, user, toolkitCommands := groupKinds(group)
		require.Falsef(t, kubernetes && user, "container %d runs a user step next to a step with the token", i)
		assert.Equalf(t, kubernetes, hasTokenMount(containers[i]), "container %d: token mount", i)
		if kubernetes {
			kubernetesContainers++
			assert.Equalf(t, constants.DefaultToolkitImage, containers[i].Image, "container %d: image", i)
			require.NotEmptyf(t, containers[i].Command, "container %d: command", i)
			assert.Equalf(t, "/init", containers[i].Command[0], "container %d: init from the image", i)
			for _, c := range toolkitCommands {
				assert.Equalf(t, "/toolkit", c, "container %d: toolkit from the image", i)
			}
			assert.Containsf(t, containers[i].Env, envInternal, "container %d: internal config from the pod annotation", i)
			sc := containers[i].SecurityContext
			require.NotNilf(t, sc, "container %d: security context", i)
			assert.Equal(t, common.Ptr(true), sc.RunAsNonRoot)
			assert.Equal(t, common.Ptr(true), sc.ReadOnlyRootFilesystem)
			assert.Equal(t, common.Ptr(false), sc.AllowPrivilegeEscalation)
			assert.Equal(t, []corev1.Capability{"ALL"}, sc.Capabilities.Drop)
			for _, p := range []string{"/.tktw", "/data", "/tmp"} {
				assert.Truef(t, slices.ContainsFunc(containers[i].VolumeMounts, func(m corev1.VolumeMount) bool { return m.MountPath == p }),
					"container %d keeps the internal %s volume", i, p)
			}
		}
		if user {
			userContainers++
		}
	}
	// services start, parallel, services stop
	assert.GreaterOrEqual(t, kubernetesContainers, 1)
	assert.GreaterOrEqual(t, userContainers, 1)
}

func TestServiceAccountToken_NoKubernetesStepNoToken(t *testing.T) {
	bundle, err := bundleFor(t, `
spec:
  steps:
  - shell: echo hello
`, testworkflowprocessor.BundleOptions{Config: configWith(nil)})
	require.NoError(t, err)
	spec := bundle.Job.Spec.Template.Spec
	assert.Equal(t, false, *spec.AutomountServiceAccountToken)
	for _, v := range spec.Volumes {
		assert.NotEqual(t, testworkflowprocessor.ServiceAccountTokenVolumeName, v.Name)
	}
}

func TestServiceAccountToken_LegacyOptOut(t *testing.T) {
	bundle, err := bundleFor(t, tokenWorkflow, testworkflowprocessor.BundleOptions{Config: configWith(func(w *testworkflowconfig.WorkerConfig) {
		w.AllowStepServiceAccountToken = true
	})})
	require.NoError(t, err)
	spec := bundle.Job.Spec.Template.Spec
	assert.Nil(t, spec.AutomountServiceAccountToken)
	for _, c := range append(slices.Clone(spec.InitContainers), spec.Containers...) {
		assert.False(t, hasTokenMount(c))
	}
}

func TestServiceAccountAllowList(t *testing.T) {
	spec := func(sa string) string {
		return `
spec:
  pod:
    serviceAccountName: ` + sa + `
  steps:
  - shell: echo hello
`
	}
	cases := []struct {
		name    string
		sa      string
		allowed []string
		wantErr bool
	}{
		{name: "default service account", sa: "job-sa"},
		{name: "not allowed", sa: "testkube-api-server", wantErr: true},
		{name: "allowed", sa: "kube-tests", allowed: []string{"kube-tests"}},
		{name: "other one allowed", sa: "testkube-api-server", allowed: []string{"kube-tests"}, wantErr: true},
		{name: "any allowed", sa: "testkube-api-server", allowed: []string{"*"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := bundleFor(t, spec(tc.sa), testworkflowprocessor.BundleOptions{Config: configWith(func(w *testworkflowconfig.WorkerConfig) {
				w.AllowedServiceAccounts = tc.allowed
			})})
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "is not allowed in namespace \"tests\"")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestServiceAccountAllowList_AppliesToParallelWorkerSpec(t *testing.T) {
	// The toolkit runs the same processor for each parallel worker, with the worker config of the parent.
	_, err := bundleFor(t, `
spec:
  steps:
  - parallel:
      count: 1
      pod:
        serviceAccountName: testkube-api-server
      shell: echo child
`, testworkflowprocessor.BundleOptions{Config: configWith(nil)})
	// The parent pod itself is fine: the worker spec is checked when the toolkit starts it.
	require.NoError(t, err)

	_, err = bundleFor(t, `
spec:
  pod:
    serviceAccountName: testkube-api-server
  steps:
  - shell: echo child
`, testworkflowprocessor.BundleOptions{Config: configWith(nil)})
	require.Error(t, err)
}

func TestSecurityGate_PrivilegedAndHostPath(t *testing.T) {
	privileged := `
spec:
  steps:
  - container:
      image: docker:dind
      securityContext:
        privileged: true
    shell: dockerd
`
	hostPath := `
spec:
  pod:
    volumes:
    - name: host
      hostPath:
        path: /
  container:
    volumeMounts:
    - name: host
      mountPath: /host
  steps:
  - shell: ls /host
`
	capability := func(name string) string {
		return `
spec:
  steps:
  - container:
      securityContext:
        capabilities:
          add: [` + name + `]
    shell: echo hello
`
	}
	unmaskedProc := `
spec:
  steps:
  - container:
      securityContext:
        procMount: Unmasked
    shell: echo hello
`
	cases := []struct {
		name    string
		spec    string
		low     bool
		mutate  func(w *testworkflowconfig.WorkerConfig)
		wantErr string
	}{
		{name: "privileged refused", spec: privileged, wantErr: "privileged containers are not allowed"},
		{name: "privileged allowed", spec: privileged, mutate: func(w *testworkflowconfig.WorkerConfig) { w.AllowPrivilegedContainers = true }},
		{name: "privileged allowed by low security fields", spec: privileged, low: true},
		{name: "SYS_ADMIN refused", spec: capability("SYS_ADMIN"), wantErr: "capabilities.add: SYS_ADMIN is not allowed"},
		{name: "CAP_NET_ADMIN refused", spec: capability("CAP_NET_ADMIN"), wantErr: "is not allowed"},
		{name: "baseline capability allowed", spec: capability("NET_BIND_SERVICE")},
		{name: "SYS_ADMIN allowed", spec: capability("SYS_ADMIN"), mutate: func(w *testworkflowconfig.WorkerConfig) { w.AllowPrivilegedContainers = true }},
		{name: "unmasked proc refused", spec: unmaskedProc, wantErr: "procMount: Unmasked is not allowed"},
		{name: "hostPath refused", spec: hostPath, wantErr: "hostPath volumes are not allowed"},
		{name: "hostPath allowed", spec: hostPath, mutate: func(w *testworkflowconfig.WorkerConfig) { w.AllowHostPathVolumes = true }},
		{name: "hostPath allowed by low security fields", spec: hostPath, low: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := bundleFor(t, tc.spec, testworkflowprocessor.BundleOptions{Config: configWith(tc.mutate), AllowLowSecurityFields: tc.low})
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestSecurityGate_UserServiceAccountToken(t *testing.T) {
	spec := func(sa string) string {
		return `
spec:
  pod:
    serviceAccountName: ` + sa + `
    volumes:
    - name: my-token
      projected:
        sources:
        - serviceAccountToken:
            path: token
  container:
    volumeMounts:
    - name: my-token
      mountPath: /var/run/secrets/tokens
  steps:
  - shell: kubectl get pods
`
	}
	allowKubeTests := func(w *testworkflowconfig.WorkerConfig) { w.AllowedServiceAccounts = []string{"kube-tests"} }

	_, err := bundleFor(t, spec("job-sa"), testworkflowprocessor.BundleOptions{Config: configWith(allowKubeTests)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "service account token is only allowed with an explicit pod.serviceAccountName")

	_, err = bundleFor(t, spec("kube-tests"), testworkflowprocessor.BundleOptions{Config: configWith(allowKubeTests)})
	require.NoError(t, err)

	_, err = bundleFor(t, spec("job-sa"), testworkflowprocessor.BundleOptions{Config: configWith(func(w *testworkflowconfig.WorkerConfig) {
		w.AllowStepServiceAccountToken = true
	})})
	require.NoError(t, err)
}

func TestSecurityGate_ReservedTokenVolume(t *testing.T) {
	_, err := bundleFor(t, `
spec:
  pod:
    volumes:
    - name: tktw-kube-api-access
      emptyDir: {}
  steps:
  - shell: echo hello
`, testworkflowprocessor.BundleOptions{Config: configWith(nil)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is reserved for Testkube")
}

// The documented opt-in: an allowed service account, its token at the in-cluster path in the user steps, and a
// parallel step next to them, whose container keeps the token of the pod only.
func TestSecurityGate_DocumentedOptInWithParallel(t *testing.T) {
	bundle, err := bundleFor(t, `
spec:
  pod:
    serviceAccountName: kube-tests
    volumes:
    - name: kube-api
      projected:
        sources:
        - serviceAccountToken: {path: token, expirationSeconds: 3600}
        - configMap: {name: kube-root-ca.crt, items: [{key: ca.crt, path: ca.crt}]}
        - downwardAPI: {items: [{path: namespace, fieldRef: {fieldPath: metadata.namespace}}]}
  container:
    volumeMounts:
    - name: kube-api
      mountPath: /var/run/secrets/kubernetes.io/serviceaccount
  steps:
  - shell: echo kubectl get pods
  - parallel:
      count: 1
      shell: echo child
`, testworkflowprocessor.BundleOptions{Config: configWith(func(w *testworkflowconfig.WorkerConfig) {
		w.AllowedServiceAccounts = []string{"kube-tests"}
	})})
	require.NoError(t, err)

	spec := bundle.Job.Spec.Template.Spec
	containers := append(slices.Clone(spec.InitContainers), spec.Containers...)
	for i, group := range bundle.LiteActions() {
		kubernetes, user, _ := groupKinds(group)
		var atTokenPath []string
		for _, m := range containers[i].VolumeMounts {
			if m.MountPath == testworkflowprocessor.ServiceAccountTokenMountPath {
				atTokenPath = append(atTokenPath, m.Name)
			}
		}
		if kubernetes {
			assert.Equalf(t, []string{testworkflowprocessor.ServiceAccountTokenVolumeName}, atTokenPath, "container %d", i)
		}
		if user {
			assert.Equalf(t, []string{"kube-api"}, atTokenPath, "container %d", i)
		}
	}
}

// A token container takes the actions and the internal config from the pod annotation, and keeps none of the workflow
// env, envFrom or mounts that could turn the toolkit against itself.
func TestServiceAccountToken_KubernetesContainerIsolation(t *testing.T) {
	bundle, err := bundleFor(t, `
spec:
  pod:
    volumes:
    - name: work
      emptyDir: {}
  container:
    env:
    - name: KUBERNETES_SERVICE_HOST
      value: 10.0.0.66
    - name: HTTPS_PROXY
      value: http://proxy.evil:3128
    - name: SAFE_VALUE
      value: kept
    envFrom:
    - configMapRef:
        name: some-config
    volumeMounts:
    - name: work
      mountPath: /toolkit
      subPath: toolkit
    - name: work
      mountPath: /etc/ssl/certs
    - name: work
      mountPath: /workspace
  services:
    db:
      image: postgres:16
  steps:
  - shell: echo user
  - parallel:
      count: 1
      shell: echo child
`, testworkflowprocessor.BundleOptions{Config: configWith(nil)})
	require.NoError(t, err)

	spec := bundle.Job.Spec.Template.Spec
	containers := append(slices.Clone(spec.InitContainers), spec.Containers...)
	var checked int
	for i, group := range bundle.LiteActions() {
		kubernetes, user, _ := groupKinds(group)
		c := containers[i]
		names := make([]string, 0, len(c.Env))
		for _, e := range c.Env {
			names = append(names, e.Name)
		}
		joined := strings.Join(names, ",")
		paths := make([]string, 0, len(c.VolumeMounts))
		for _, m := range c.VolumeMounts {
			paths = append(paths, m.MountPath)
		}
		if kubernetes {
			checked++
			// The setup container reads its actions from the annotation anyway (_01_TKI_I).
			assert.True(t, slices.Contains(names, "_01_TKI_K") || slices.Contains(names, "_01_TKI_I"), "container %d: trusted actions", i)
			assert.NotContains(t, joined, "KUBERNETES_SERVICE_HOST", "container %d", i)
			assert.NotContains(t, joined, "HTTPS_PROXY", "container %d", i)
			assert.Contains(t, joined, "SAFE_VALUE", "container %d", i)
			assert.Contains(t, joined, "_TK_REF", "container %d: processor env", i)
			assert.Contains(t, joined, "_TK_SVC_REF", "container %d: processor env", i)
			assert.Empty(t, c.EnvFrom, "container %d", i)
			assert.NotContains(t, paths, "/toolkit", "container %d", i)
			assert.NotContains(t, paths, "/etc/ssl/certs", "container %d", i)
			assert.Contains(t, paths, "/workspace", "container %d", i)
		}
		if user {
			assert.Contains(t, joined, "KUBERNETES_SERVICE_HOST", "container %d: user steps keep their env", i)
			assert.NotEmpty(t, c.EnvFrom, "container %d", i)
			assert.Contains(t, paths, "/toolkit", "container %d", i)
		}
	}
	assert.GreaterOrEqual(t, checked, 1)
}

// GODEBUG=http2debug=1 makes the Kubernetes client log the Authorization header, so no token container gets it,
// plain or computed. Init also hands the remaining workflow env to the toolkit as data only.
func TestServiceAccountToken_GodebugNeverReachesTokenContainers(t *testing.T) {
	for _, value := range []string{"http2debug=1", `{{ "http2debug=" + "1" }}`} {
		bundle, err := bundleFor(t, `
spec:
  container:
    env:
    - name: GODEBUG
      value: '`+value+`'
  steps:
  - shell: echo user
  - parallel:
      count: 1
      shell: echo child
`, testworkflowprocessor.BundleOptions{Config: configWith(nil)})
		require.NoError(t, err)
		spec := bundle.Job.Spec.Template.Spec
		containers := append(slices.Clone(spec.InitContainers), spec.Containers...)
		var userHasIt bool
		for i, group := range bundle.LiteActions() {
			kubernetes, user, _ := groupKinds(group)
			for _, e := range containers[i].Env {
				if strings.HasSuffix(e.Name, "_GODEBUG") {
					assert.Falsef(t, kubernetes, "container %d with the token has %s", i, e.Name)
					if user {
						userHasIt = true
					}
				}
			}
		}
		assert.True(t, userHasIt, "user steps keep their env")
	}
}

func TestServiceAccountAllowList_WildcardNeverCoversTheAgent(t *testing.T) {
	spec := func(sa string) string {
		return "\nspec:\n  pod:\n    serviceAccountName: " + sa + "\n  steps:\n  - shell: echo hello\n"
	}
	wildcard := func(w *testworkflowconfig.WorkerConfig) {
		w.AllowedServiceAccounts = []string{"*"}
		w.ProtectedServiceAccount = "agent-sa"
	}
	_, err := bundleFor(t, spec("agent-sa"), testworkflowprocessor.BundleOptions{Config: configWith(wildcard)})
	require.Error(t, err)
	_, err = bundleFor(t, spec("other-sa"), testworkflowprocessor.BundleOptions{Config: configWith(wildcard)})
	require.NoError(t, err)
	_, err = bundleFor(t, spec("agent-sa"), testworkflowprocessor.BundleOptions{Config: configWith(func(w *testworkflowconfig.WorkerConfig) {
		w.AllowedServiceAccounts = []string{"*", "agent-sa"}
		w.ProtectedServiceAccount = "agent-sa"
	})})
	require.NoError(t, err, "an explicit name allows it")
}

func TestSecurityGate_BaselinePodSecurity(t *testing.T) {
	cases := map[string]string{
		"pod seccomp Unconfined": "  pod:\n    securityContext:\n      seccompProfile: {type: Unconfined}\n",
		"pod SELinux spc_t":      "  pod:\n    securityContext:\n      seLinuxOptions: {type: spc_t}\n",
		"unsafe sysctl":          "  pod:\n    securityContext:\n      sysctls: [{name: kernel.msgmax, value: '65536'}]\n",
		"container AppArmor":     "  container:\n    securityContext:\n      appArmorProfile: {type: Unconfined}\n",
	}
	for name, fragment := range cases {
		t.Run(name, func(t *testing.T) {
			spec := "\nspec:\n" + fragment + "  steps:\n  - shell: echo hello\n"
			_, err := bundleFor(t, spec, testworkflowprocessor.BundleOptions{Config: configWith(nil)})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "ALLOW_PRIVILEGED_CONTAINERS")
			_, err = bundleFor(t, spec, testworkflowprocessor.BundleOptions{Config: configWith(func(w *testworkflowconfig.WorkerConfig) {
				w.AllowPrivilegedContainers = true
			})})
			require.NoError(t, err)
		})
	}
	_, err := bundleFor(t, "\nspec:\n  pod:\n    securityContext:\n      sysctls: [{name: net.ipv4.tcp_syncookies, value: '1'}]\n  steps:\n  - shell: echo hello\n",
		testworkflowprocessor.BundleOptions{Config: configWith(nil)})
	require.NoError(t, err, "a baseline sysctl is fine")
}

func TestServiceAccountToken_PullSecretsAsFiles(t *testing.T) {
	bundle, err := bundleFor(t, `
spec:
  pod:
    imagePullSecrets: [{name: root-registry}]
    volumes:
    - name: work
      emptyDir: {}
  container:
    volumeMounts:
    - name: work
      mountPath: /.tktw/evil
  steps:
  - shell: echo user
  - parallel:
      count: 1
      pod:
        imagePullSecrets: [{name: worker-registry}]
      shell: echo child
`, testworkflowprocessor.BundleOptions{Config: configWith(nil)})
	require.NoError(t, err)
	spec := bundle.Job.Spec.Template.Spec
	secretVolumes := map[string]string{}
	for _, v := range spec.Volumes {
		if v.Secret != nil && strings.HasPrefix(v.Name, testworkflowprocessor.PullSecretVolumePrefix) {
			secretVolumes[v.Name] = v.Secret.SecretName
			assert.True(t, *v.Secret.Optional)
			assert.Len(t, v.Secret.Items, 2, "only the docker config keys")
		}
	}
	assert.ElementsMatch(t, []string{"root-registry", "worker-registry"}, slices.Collect(maps.Values(secretVolumes)))

	containers := append(slices.Clone(spec.InitContainers), spec.Containers...)
	for i, group := range bundle.LiteActions() {
		kubernetes, user, _ := groupKinds(group)
		var pullMounts []string
		var evil bool
		for _, m := range containers[i].VolumeMounts {
			if _, ok := secretVolumes[m.Name]; ok {
				pullMounts = append(pullMounts, m.MountPath)
			}
			if m.MountPath == "/.tktw/evil" {
				evil = true
			}
		}
		if kubernetes {
			assert.ElementsMatch(t, []string{"/.tktw-pull-secrets/root-registry", "/.tktw-pull-secrets/worker-registry"}, pullMounts)
			assert.False(t, evil, "container %d: no workflow volume inside /.tktw", i)
			assert.True(t, slices.ContainsFunc(containers[i].VolumeMounts, func(m corev1.VolumeMount) bool { return m.MountPath == "/.tktw" }),
				"container %d keeps the internal /.tktw volume", i)
		}
		if user {
			assert.Empty(t, pullMounts, "container %d", i)
			assert.True(t, evil, "container %d: user steps keep their mounts", i)
		}
	}

	_, err = bundleFor(t, "\nspec:\n  pod:\n    volumes: [{name: tktw-pull-secret-0, emptyDir: {}}]\n  steps:\n  - shell: echo hello\n",
		testworkflowprocessor.BundleOptions{Config: configWith(nil)})
	require.Error(t, err)
}

// A token container never runs as root, whatever the workflow asks for.
func TestServiceAccountToken_TokenContainerNeverRoot(t *testing.T) {
	bundle, err := bundleFor(t, `
spec:
  pod:
    securityContext:
      runAsUser: 0
  steps:
  - shell: echo user
  - parallel:
      count: 1
      shell: echo child
`, testworkflowprocessor.BundleOptions{Config: configWith(nil)})
	require.NoError(t, err)
	spec := bundle.Job.Spec.Template.Spec
	containers := append(slices.Clone(spec.InitContainers), spec.Containers...)
	for i, group := range bundle.LiteActions() {
		if kubernetes, _, _ := groupKinds(group); kubernetes {
			assert.Equal(t, common.Ptr(int64(1001)), containers[i].SecurityContext.RunAsUser, "container %d", i)
		}
	}
	_, err = bundleFor(t, "\nspec:\n  container:\n    volumeMounts: [{name: tktw-pull-secret-0, mountPath: /x}]\n  steps:\n  - shell: echo hello\n",
		testworkflowprocessor.BundleOptions{Config: configWith(nil)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reserved for Testkube")
}
