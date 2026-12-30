package presets

import (
	"context"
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

// The pod gets the service account token only when a step of the resolved workflow calls the Kubernetes API, the
// workflow names another service account, or the runner gives it to every pod.
func TestServiceAccountToken_OnlyWhenNeeded(t *testing.T) {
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
		"services":             {spec: "services: {db: {image: 'postgres:16'}}\n  steps: [{shell: echo user}]", want: true},
		"services of a step":   {spec: "steps: [{services: {db: {image: 'postgres:16'}}, shell: echo user}]", want: true},
		"parallel that is off": {spec: "steps: [{condition: never, parallel: {count: 2, shell: echo child}}, {shell: echo user}]"},
		"default named":        {spec: "pod: {serviceAccountName: exec-sa}\n  steps: [{shell: echo user}]"},
		"other account named":  {spec: "pod: {serviceAccountName: kube-tests}\n  steps: [{shell: echo user}]", want: true},
		"runner opt-out": {
			spec: "steps: [{shell: echo user}]", want: true,
			worker: func(w *testworkflowconfig.WorkerConfig) { w.AllowStepServiceAccountToken = true }},
		"template adds parallel": {
			spec: "use: [{name: workers}]\n  steps: [{shell: echo user}]", want: true,
			templates: map[string]string{"workers": "after: [{parallel: {count: 2, shell: echo child}}]"}},
		"template names another account": {
			spec: "use: [{name: kube}]\n  steps: [{shell: echo user}]", want: true,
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

// Without a job service account Kubernetes uses "default", so naming it is the same as naming none.
func TestServiceAccount_KubernetesDefault(t *testing.T) {
	tests := map[string]struct {
		spec, configured string
		wantToken        bool
	}{
		"not named":                       {spec: "steps: [{shell: echo user}]"},
		"named":                           {spec: "{pod: {serviceAccountName: default}, steps: [{shell: echo user}]}"},
		"named, with another job account": {spec: "{pod: {serviceAccountName: default}, steps: [{shell: echo user}]}", configured: "job-sa", wantToken: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			wf := &testworkflowsv1.TestWorkflow{}
			require.NoError(t, yaml.Unmarshal([]byte(tt.spec), &wf.Spec))
			bundle, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{
				Config: configWith(func(w *testworkflowconfig.WorkerConfig) {
					w.DefaultServiceAccount = tt.configured
				}),
				ScheduledAt: dummyTime,
			})
			require.NoError(t, err)
			automount := bundle.Job.Spec.Template.Spec.AutomountServiceAccountToken
			assert.Equal(t, tt.wantToken, automount == nil || *automount)
		})
	}
}
