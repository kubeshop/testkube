package kubernetesworker

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	pkgerrors "github.com/pkg/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/pkg/imageinspector"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/controller"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/registry"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/presets"
)

func TestWorker_AbortInBackground(t *testing.T) {
	previousDelay, previousTimeout := abortRetryDelay, abortTimeout
	abortRetryDelay, abortTimeout = time.Millisecond, 50*time.Millisecond
	t.Cleanup(func() { abortRetryDelay, abortTimeout = previousDelay, previousTimeout })

	notFound := apierrors.NewNotFound(schema.GroupResource{Group: "batch", Resource: "jobs"}, "exec-1")

	unavailable := errors.New("the API server is not available")

	tests := []struct {
		name   string
		errors []error
		// wantCalls is the number of attempts; zero means more than one attempt
		wantCalls int32
	}{
		{name: "aborts one time when the first attempt works", errors: []error{nil}, wantCalls: 1},
		{name: "retries a transient failure", errors: []error{unavailable, nil}, wantCalls: 2},
		{name: "stops when the job is already gone, also behind the wrap of Abort", errors: []error{pkgerrors.Wrapf(notFound, "failed to patch job")}, wantCalls: 1},
		{name: "stops when the registry does not know the execution", errors: []error{registry.ErrResourceNotFound}, wantCalls: 1},
		{name: "stops when the time limit of the abort ends", errors: []error{unavailable}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := &worker{}
			var calls atomic.Int32
			release := make(chan struct{})
			abort := func(context.Context) error {
				call := calls.Add(1)
				if call == 1 {
					// The first attempt waits, so the second request of the test comes while the abort runs.
					<-release
				}
				return tt.errors[min(int(call), len(tt.errors))-1]
			}

			done := w.abortInBackground("exec-1", abort)
			require.NotNil(t, done)
			assert.Nil(t, w.abortInBackground("exec-1", abort), "a second watch of the same execution must not start another abort")
			close(release)

			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("the abort did not end")
			}
			if tt.wantCalls == 0 {
				assert.Greater(t, calls.Load(), int32(1))
			} else {
				assert.Equal(t, tt.wantCalls, calls.Load())
			}
		})
	}
}

// TestWorker_BuildInternalConfig_TLSRetry guards that the kubelet TLS log retry of the runner reaches
// the execution's internal config, which the toolkit reads to build the workers of parallel steps.
func TestWorker_BuildInternalConfig_TLSRetry(t *testing.T) {
	tests := []struct {
		name     string
		tlsRetry controller.TLSRetryConfig
		want     testworkflowconfig.WorkerConfig
	}{
		{
			name:     "carries the configured retry",
			tlsRetry: controller.TLSRetryConfig{MaxAttempts: 12, InitialDelay: 2 * time.Second, MaxDelay: time.Minute},
			want: testworkflowconfig.WorkerConfig{
				LogsTLSRetryMaxAttempts:  12,
				LogsTLSRetryInitialDelay: 2 * time.Second,
				LogsTLSRetryMaxDelay:     time.Minute,
			},
		},
		{
			// Zero values are omitted from the serialized config, so the controller defaults apply.
			name:     "leaves the retry empty when none is configured",
			tlsRetry: controller.TLSRetryConfig{},
			want:     testworkflowconfig.WorkerConfig{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := NewWorker(fake.NewSimpleClientset(), nil, Config{
				Cluster:  ClusterConfig{DefaultNamespace: "ns", Namespaces: map[string]NamespaceConfig{"ns": {}}},
				TLSRetry: tt.tlsRetry,
			})

			cfg := w.buildInternalConfig("exec-1", "", testworkflowconfig.ExecutionConfig{Id: "exec-1"}, testworkflowconfig.ControlPlaneConfig{}, testworkflowsv1.TestWorkflow{}, "")

			assert.Equal(t, tt.want.LogsTLSRetryMaxAttempts, cfg.Worker.LogsTLSRetryMaxAttempts)
			assert.Equal(t, tt.want.LogsTLSRetryInitialDelay, cfg.Worker.LogsTLSRetryInitialDelay)
			assert.Equal(t, tt.want.LogsTLSRetryMaxDelay, cfg.Worker.LogsTLSRetryMaxDelay)
		})
	}
}

func TestWorker_BuildInternalConfig_SourceNamespace(t *testing.T) {
	tests := []struct {
		name               string
		flag               bool
		sourceNamespace    string
		job                *testworkflowsv1.JobConfig
		wantNamespace      string
		wantServiceAccount string
	}{
		{name: "keeps the default namespace when the flag is off", flag: false, sourceNamespace: "src", wantNamespace: "ns", wantServiceAccount: "sa-ns"},
		{name: "runs in the source namespace when the flag is on and the runner allows it", flag: true, sourceNamespace: "src", wantNamespace: "src", wantServiceAccount: "sa-src"},
		{name: "keeps the default namespace when the flag is on and the runner does not allow the source namespace", flag: true, sourceNamespace: "other", wantNamespace: "ns", wantServiceAccount: "sa-ns"},
		{name: "lets spec.job.namespace win over the source namespace", flag: true, sourceNamespace: "src", job: &testworkflowsv1.JobConfig{Namespace: "ns"}, wantNamespace: "ns", wantServiceAccount: "sa-ns"},
		{name: "drops the default service account when the source namespace has none", flag: true, sourceNamespace: "bare", wantNamespace: "bare", wantServiceAccount: ""},
		{name: "keeps the default namespace when the workflow has no namespace", flag: true, sourceNamespace: "", wantNamespace: "ns", wantServiceAccount: "sa-ns"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := NewWorker(fake.NewSimpleClientset(), nil, Config{
				Cluster: ClusterConfig{DefaultNamespace: "ns", Namespaces: map[string]NamespaceConfig{
					"ns":   {DefaultServiceAccountName: "sa-ns"},
					"src":  {DefaultServiceAccountName: "sa-src"},
					"bare": {},
				}},
				ExecuteInSourceNamespace: tt.flag,
			})
			workflow := testworkflowsv1.TestWorkflow{
				ObjectMeta: metav1.ObjectMeta{Namespace: tt.sourceNamespace},
				Spec:       testworkflowsv1.TestWorkflowSpec{TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{Job: tt.job}},
			}

			cfg := w.buildInternalConfig("exec-1", "", testworkflowconfig.ExecutionConfig{Id: "exec-1"}, testworkflowconfig.ControlPlaneConfig{}, workflow, "")

			assert.Equal(t, tt.wantNamespace, cfg.Worker.Namespace)
			assert.Equal(t, tt.wantServiceAccount, cfg.Worker.DefaultServiceAccount)
		})
	}
}

// The allow list is the one of the execution namespace, and the agent service account is protected only in its own.
func TestWorker_BuildInternalConfig_SecurityGate(t *testing.T) {
	tests := map[string]struct {
		namespace     string
		wantAllowed   []string
		wantProtected string
	}{
		"agent namespace": {namespace: "ns", wantAllowed: []string{"kube-tests"}, wantProtected: "agent"},
		"other namespace": {namespace: "src", wantAllowed: []string{"*"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			w := NewWorker(fake.NewSimpleClientset(), nil, Config{
				Cluster: ClusterConfig{DefaultNamespace: "ns", Namespaces: map[string]NamespaceConfig{
					"ns":  {DefaultServiceAccountName: "sa", AllowedServiceAccountNames: []string{"kube-tests"}},
					"src": {DefaultServiceAccountName: "sa", AllowedServiceAccountNames: []string{"*"}},
				}},
				AgentNamespace:               "ns",
				AgentServiceAccountName:      "agent",
				AllowPrivilegedContainers:    true,
				AllowHostPathVolumes:         true,
				AllowStepServiceAccountToken: true,
				APIServerAudiences:           []string{"https://kubernetes.default.svc"},
			})
			workflow := testworkflowsv1.TestWorkflow{Spec: testworkflowsv1.TestWorkflowSpec{
				TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{Job: &testworkflowsv1.JobConfig{Namespace: tt.namespace}},
			}}

			cfg := w.buildInternalConfig("exec-1", "", testworkflowconfig.ExecutionConfig{Id: "exec-1"}, testworkflowconfig.ControlPlaneConfig{}, workflow, "")

			assert.Equal(t, tt.wantAllowed, cfg.Worker.AllowedServiceAccounts)
			assert.Equal(t, tt.wantProtected, cfg.Worker.ProtectedServiceAccount)
			assert.True(t, cfg.Worker.AllowPrivilegedContainers)
			assert.True(t, cfg.Worker.AllowHostPathVolumes)
			assert.True(t, cfg.Worker.AllowStepServiceAccountToken)
			assert.Equal(t, []string{"https://kubernetes.default.svc"}, cfg.Worker.APIServerAudiences)
		})
	}
}

// The execution admission policy allows the same two accounts in a namespace without a job service account.
func TestWorker_BuildInternalConfig_NamespaceWithoutServiceAccount(t *testing.T) {
	tests := map[string]struct {
		namespace    string
		named        string
		agentAccount string
		want         string
	}{
		"named default":                          {namespace: "bare", named: "default", want: "default"},
		"no account named":                       {namespace: "bare", want: "sa"},
		"another account named":                  {namespace: "bare", named: "other", want: "sa"},
		"named default, namespace has its own":   {namespace: "src", named: "default", want: "sa-src"},
		"named default, which is the agent's":    {namespace: "bare", named: "default", agentAccount: "default", want: "sa"},
		"named default, namespace not supported": {namespace: "unknown", named: "default", want: "sa"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			w := NewWorker(fake.NewSimpleClientset(), nil, Config{
				Cluster: ClusterConfig{DefaultNamespace: "ns", Namespaces: map[string]NamespaceConfig{
					"ns":   {DefaultServiceAccountName: "sa"},
					"src":  {DefaultServiceAccountName: "sa-src"},
					"bare": {},
				}},
				AgentNamespace:          "bare",
				AgentServiceAccountName: tt.agentAccount,
			})
			workflow := testworkflowsv1.TestWorkflow{Spec: testworkflowsv1.TestWorkflowSpec{
				TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
					Job: &testworkflowsv1.JobConfig{Namespace: tt.namespace},
					Pod: &testworkflowsv1.PodConfig{ServiceAccountName: tt.named},
				},
			}}

			cfg := w.buildInternalConfig("exec-1", "", testworkflowconfig.ExecutionConfig{Id: "exec-1"}, testworkflowconfig.ControlPlaneConfig{}, workflow, "")

			assert.Equal(t, tt.want, cfg.Worker.DefaultServiceAccount)
		})
	}
}

type fakeInspector struct{}

func (fakeInspector) Inspect(context.Context, string, string, corev1.PullPolicy, []string) (*imageinspector.Info, error) {
	return &imageinspector.Info{}, nil
}

func (fakeInspector) ResolveName(_, image string) string { return image }

// In a namespace without a job service account, a workflow may name "default" without an allow list, but its pod gets the
// token only when the allow list covers that account.
func TestWorker_DefaultServiceAccountToken(t *testing.T) {
	tests := map[string]struct {
		allowed   []string
		wantToken bool
	}{
		"no allow list":       {},
		"another one allowed": {allowed: []string{"kube-tests"}},
		"default allowed":     {allowed: []string{"default"}, wantToken: true},
		"any allowed":         {allowed: []string{AnyServiceAccount}, wantToken: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			w := NewWorker(fake.NewSimpleClientset(), nil, Config{
				Cluster: ClusterConfig{DefaultNamespace: "ns", Namespaces: map[string]NamespaceConfig{
					"ns":   {DefaultServiceAccountName: "sa"},
					"bare": {AllowedServiceAccountNames: tt.allowed},
				}},
			})
			workflow := testworkflowsv1.TestWorkflow{Spec: testworkflowsv1.TestWorkflowSpec{
				TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
					Job: &testworkflowsv1.JobConfig{Namespace: "bare"},
					Pod: &testworkflowsv1.PodConfig{ServiceAccountName: "default"},
				},
				Steps: []testworkflowsv1.Step{{StepOperations: testworkflowsv1.StepOperations{Shell: "echo hello"}}},
			}}
			cfg := w.buildInternalConfig("exec-1", "", testworkflowconfig.ExecutionConfig{Id: "exec-1"}, testworkflowconfig.ControlPlaneConfig{}, workflow, "")

			bundle, err := presets.NewPro(fakeInspector{}).Bundle(context.Background(), &workflow, testworkflowprocessor.BundleOptions{Config: cfg, ScheduledAt: time.Now()})

			require.NoError(t, err)
			spec := bundle.Job.Spec.Template.Spec
			assert.Equal(t, "default", spec.ServiceAccountName)
			noToken := spec.AutomountServiceAccountToken != nil && !*spec.AutomountServiceAccountToken
			assert.Equal(t, tt.wantToken, !noToken)
		})
	}
}

func TestWorker_BuildInternalConfig_LocalApiUrl(t *testing.T) {
	const (
		shortUrl = "http://testkube-api-server:8088"
		fullUrl  = "http://testkube-api-server.agent.svc.cluster.local.:8088"
	)
	tests := []struct {
		name    string
		job     *testworkflowsv1.JobConfig
		wantUrl string
	}{
		{name: "keeps the short Service name in the agent namespace", wantUrl: shortUrl},
		{name: "uses the absolute Service name in another namespace", job: &testworkflowsv1.JobConfig{Namespace: "src"}, wantUrl: fullUrl},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := NewWorker(fake.NewSimpleClientset(), nil, Config{
				Cluster: ClusterConfig{DefaultNamespace: "agent", Namespaces: map[string]NamespaceConfig{
					"agent": {},
					"src":   {},
				}},
				Connection:                testworkflowconfig.WorkerConnectionConfig{LocalApiUrl: shortUrl},
				AgentNamespace:            "agent",
				CrossNamespaceLocalApiUrl: fullUrl,
			})
			workflow := testworkflowsv1.TestWorkflow{
				Spec: testworkflowsv1.TestWorkflowSpec{TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{Job: tt.job}},
			}

			cfg := w.buildInternalConfig("exec-1", "", testworkflowconfig.ExecutionConfig{Id: "exec-1"}, testworkflowconfig.ControlPlaneConfig{}, workflow, "")

			assert.Equal(t, tt.wantUrl, cfg.Worker.Connection.LocalApiUrl)
		})
	}
}
