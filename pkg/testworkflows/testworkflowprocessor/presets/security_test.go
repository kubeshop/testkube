package presets

import (
	"context"
	"fmt"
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
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowresolver"
)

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

// containerRun describes one container of a bundle: what it runs and which pull secrets it can read.
type containerRun struct {
	user, startsWorkers bool
	pullSecrets         []string
}

func containerRuns(bundle *testworkflowprocessor.Bundle) []containerRun {
	spec := bundle.Job.Spec.Template.Spec
	containers := append(slices.Clone(spec.InitContainers), spec.Containers...)
	runs := make([]containerRun, len(containers))
	for i, group := range bundle.LiteActions() {
		for _, a := range group {
			if a.Container != nil && a.Container.Config.Command != nil {
				runs[i].addCommand(*a.Container.Config.Command, common.ResolvePtr(a.Container.Config.Args, nil))
			}
		}
		runs[i].pullSecrets = pullSecretMounts(containers[i])
	}
	return runs
}

func (r *containerRun) addCommand(cmd, args []string) {
	if len(cmd) > 1 && (cmd[1] == "parallel" || cmd[1] == "services") {
		r.startsWorkers = true
	}
	if strings.Contains(strings.Join(args, " "), "echo user") {
		r.user = true
	}
}

func pullSecretMounts(container corev1.Container) (paths []string) {
	for _, m := range container.VolumeMounts {
		if strings.HasPrefix(m.Name, testworkflowprocessor.PullSecretVolumePrefix) {
			paths = append(paths, m.MountPath)
		}
	}
	return paths
}

const workersWorkflow = `
spec:%s
  services:
    db: {image: "postgres:16"%s}
  steps:
  - {shell: echo user before}
  - parallel: {count: 2, shell: echo child}
  - {shell: echo user after}
`

// The toolkit reads the pull secrets from files, because the job service account may not read Secrets. No container
// that runs a user command has those files.
func TestPullSecrets_OnlyInContainersThatStartWorkers(t *testing.T) {
	spec := strings.Replace(workersWorkflow, "%s", "\n  pod: {imagePullSecrets: [{name: root}]}", 1)
	spec = strings.Replace(spec, "%s", ", pod: {imagePullSecrets: [{name: only-db}, {name: '{{ config.dynamic }}'}]}", 1)
	wf := workflowFromYAML(t, spec)
	bundle, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: configWith(nil), ScheduledAt: dummyTime})
	require.NoError(t, err)

	want := []string{"/.tktw-pull-secrets/only-db", "/.tktw-pull-secrets/root"}
	var starters, users int
	for i, r := range containerRuns(bundle) {
		assert.Falsef(t, r.user && r.startsWorkers, "container %d runs a user command next to the pull secrets", i)
		if r.startsWorkers {
			starters++
			assert.Equalf(t, want, r.pullSecrets, "container %d", i)
		} else {
			assert.Emptyf(t, r.pullSecrets, "container %d", i)
		}
		if r.user {
			users++
		}
	}
	assert.Equal(t, 2, starters, "services start and parallel")
	assert.Equal(t, 2, users)
	for _, v := range bundle.Job.Spec.Template.Spec.Volumes {
		if strings.HasPrefix(v.Name, testworkflowprocessor.PullSecretVolumePrefix) {
			assert.True(t, *v.Secret.Optional)
			assert.Len(t, v.Secret.Items, 2, "only the docker config keys")
		}
	}
	assert.NotContains(t, bundle.Job.Spec.Template.Annotations["testkube.io/spec"], "PullSecret", "the marks stay in the processor")
}

// A workflow without pull secrets keeps the containers it had: a user command may share one with a parallel step.
func TestPullSecrets_NoneKeepsTheContainers(t *testing.T) {
	bundle, err := bundleFor(t, strings.ReplaceAll(workersWorkflow, "%s", ""), testworkflowprocessor.BundleOptions{Config: configWith(nil)})
	require.NoError(t, err)
	shared := false
	for _, r := range containerRuns(bundle) {
		assert.Empty(t, r.pullSecrets)
		shared = shared || (r.user && r.startsWorkers)
	}
	assert.True(t, shared)
}

func TestPullSecrets_ReservedVolumeName(t *testing.T) {
	for _, spec := range []string{
		"pod: {volumes: [{name: tktw-pull-secret-0, emptyDir: {}}]}",
		"container: {volumeMounts: [{name: tktw-pull-secret-0, mountPath: /x}]}",
	} {
		_, err := bundleFor(t, "\nspec:\n  "+spec+"\n  steps:\n  - shell: echo hello\n", testworkflowprocessor.BundleOptions{Config: configWith(nil)})
		require.ErrorContains(t, err, "reserved for Testkube", spec)
	}
}

// The pod gets the service account token only when a step of the resolved workflow calls the Kubernetes API, the
// workflow names an allowed service account, or the runner gives it to every pod.
func TestServiceAccountToken_OnlyWhenNeeded(t *testing.T) {
	named := func(w *testworkflowconfig.WorkerConfig) { w.AllowedServiceAccounts = []string{"kube-tests"} }
	tests := map[string]struct {
		spec      string
		worker    func(*testworkflowconfig.WorkerConfig)
		templates map[string]string
		want      bool
	}{
		"shell":     {spec: "steps: [{shell: echo user}]"},
		"artifacts": {spec: "steps: [{shell: echo user, artifacts: {paths: ['**']}}]"},
		"content":   {spec: "content: {git: {uri: 'https://example.test/r'}}\n  steps: [{shell: echo user}]"},
		"execute":   {spec: "steps: [{execute: {workflows: [{name: other}]}}]"},
		"parallel":  {spec: "steps: [{parallel: {count: 2, shell: echo child}}]", want: true},
		"nested parallel": {
			spec: "steps: [{steps: [{shell: echo user}, {parallel: {count: 2, shell: echo child}}]}]", want: true},
		"services":              {spec: "services: {db: {image: 'postgres:16'}}\n  steps: [{shell: echo user}]", want: true},
		"services of a step":    {spec: "steps: [{services: {db: {image: 'postgres:16'}}, shell: echo user}]", want: true},
		"parallel that is off":  {spec: "steps: [{condition: never, parallel: {count: 2, shell: echo child}}, {shell: echo user}]"},
		"default named":         {spec: "pod: {serviceAccountName: exec-sa}\n  steps: [{shell: echo user}]"},
		"allowed account named": {spec: "pod: {serviceAccountName: kube-tests}\n  steps: [{shell: echo user}]", worker: named, want: true},
		"runner opt-out": {
			spec: "steps: [{shell: echo user}]", want: true,
			worker: func(w *testworkflowconfig.WorkerConfig) { w.AllowStepServiceAccountToken = true }},
		"template adds parallel": {
			spec: "use: [{name: workers}]\n  steps: [{shell: echo user}]", want: true,
			templates: map[string]string{"workers": "after: [{parallel: {count: 2, shell: echo child}}]"}},
		"template names an allowed account": {
			spec: "use: [{name: kube}]\n  steps: [{shell: echo user}]", worker: named, want: true,
			templates: map[string]string{"kube": "pod: {serviceAccountName: kube-tests}"}},
		"template adds a plain step": {
			spec: "use: [{name: plain}]\n  steps: [{shell: echo user}]", templates: map[string]string{"plain": "after: [{shell: echo user}]"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			wf := workflowFromYAML(t, "\nspec:\n  "+tt.spec+"\n")
			templates := make(map[string]*testworkflowsv1.TestWorkflowTemplate, len(tt.templates))
			for n, spec := range tt.templates {
				tpl := &testworkflowsv1.TestWorkflowTemplate{}
				require.NoError(t, yaml.Unmarshal([]byte("spec:\n  "+spec), tpl))
				tpl.Name = n
				templates[n] = tpl
			}
			require.NoError(t, testworkflowresolver.ApplyTemplates(wf, templates, nil))
			cfg := configWith(func(w *testworkflowconfig.WorkerConfig) {
				w.DefaultServiceAccount = "exec-sa"
				if tt.worker != nil {
					tt.worker(w)
				}
			})
			bundle, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: cfg, ScheduledAt: dummyTime})
			require.NoError(t, err)
			automount := bundle.Job.Spec.Template.Spec.AutomountServiceAccountToken
			if tt.want {
				assert.Nil(t, automount, "the pod keeps the token")
			} else {
				require.NotNil(t, automount)
				assert.False(t, *automount)
			}
		})
	}
}

// A workflow cannot mount the Kubernetes API token back into a pod that gets none, but tokens for other audiences work.
func TestServiceAccountToken_ProjectedVolume(t *testing.T) {
	const spec = `
spec:
  pod:
    serviceAccountName: %s
    volumes:
    - name: token
      projected:
        sources:
        - serviceAccountToken: {path: token, audience: "%s"}
  steps: [{shell: echo user}]
`
	tests := map[string]struct {
		account, audience string
		unknownAudiences  bool
		wantErr           bool
	}{
		"no audience":                         {account: "job-sa", wantErr: true},
		"audience of the API server":          {account: "job-sa", audience: "https://kubernetes.default.svc", wantErr: true},
		"second audience of the API server":   {account: "job-sa", audience: "k3s", wantErr: true},
		"other audience":                      {account: "job-sa", audience: "vault"},
		"other audience, API server unknown":  {account: "job-sa", audience: "vault", unknownAudiences: true, wantErr: true},
		"no audience, API server unknown":     {account: "job-sa", unknownAudiences: true, wantErr: true},
		"allowed account":                     {account: "kube-tests"},
		"allowed account, API server unknown": {account: "kube-tests", audience: "vault", unknownAudiences: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := proc.Bundle(context.Background(), workflowFromYAML(t, fmt.Sprintf(spec, tt.account, tt.audience)), testworkflowprocessor.BundleOptions{
				Config: configWith(func(w *testworkflowconfig.WorkerConfig) {
					w.AllowedServiceAccounts = []string{"kube-tests"}
					if !tt.unknownAudiences {
						w.APIServerAudiences = []string{"https://kubernetes.default.svc", "k3s"}
					}
				}),
				ScheduledAt: dummyTime,
			})
			if tt.wantErr {
				require.ErrorContains(t, err, "pod.volumes[token]")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// Without a job service account Kubernetes uses "default", so naming it is the same as naming none.
func TestServiceAccount_KubernetesDefault(t *testing.T) {
	tests := map[string]struct {
		spec, configured string
		allowed          []string
		wantErr          bool
	}{
		"not named":                       {spec: "steps: [{shell: echo user}]"},
		"named":                           {spec: "{pod: {serviceAccountName: default}, steps: [{shell: echo user}]}"},
		"named and allowed":               {spec: "{pod: {serviceAccountName: default}, steps: [{shell: echo user}]}", allowed: []string{"default"}},
		"named, with another job account": {spec: "{pod: {serviceAccountName: default}, steps: [{shell: echo user}]}", configured: "job-sa", wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			wf := &testworkflowsv1.TestWorkflow{}
			require.NoError(t, yaml.Unmarshal([]byte(tt.spec), &wf.Spec))
			bundle, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{
				Config: configWith(func(w *testworkflowconfig.WorkerConfig) {
					w.DefaultServiceAccount = tt.configured
					w.AllowedServiceAccounts = tt.allowed
				}),
				ScheduledAt: dummyTime,
			})
			if tt.wantErr {
				require.ErrorContains(t, err, "pod.serviceAccountName")
				return
			}
			require.NoError(t, err)
			automount := bundle.Job.Spec.Template.Spec.AutomountServiceAccountToken
			require.NotNil(t, automount)
			assert.False(t, *automount)
		})
	}
}

func TestSecurityGate_AppArmorAnnotation(t *testing.T) {
	const spec = `
spec:
  pod:
    annotations:
      container.apparmor.security.beta.kubernetes.io/1: unconfined
  steps: [{shell: echo user}]
`
	for _, allowed := range []bool{false, true} {
		_, err := proc.Bundle(context.Background(), workflowFromYAML(t, spec), testworkflowprocessor.BundleOptions{
			Config:      configWith(func(w *testworkflowconfig.WorkerConfig) { w.AllowPrivilegedContainers = allowed }),
			ScheduledAt: dummyTime,
		})
		if allowed {
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, "ALLOW_PRIVILEGED_CONTAINERS")
		}
	}
}
