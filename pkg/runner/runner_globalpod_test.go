package runner

import (
	stderrors "errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	corev1 "k8s.io/api/core/v1"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
)

const safeToEvict = "cluster-autoscaler.kubernetes.io/safe-to-evict"

// executeWithGlobalTemplate runs execute with the given global template (nil: none configured)
// and returns the request the worker received.
func executeWithGlobalTemplate(t *testing.T, tpl *testworkflowsv1.TestWorkflowTemplate) executionworkertypes.ExecuteRequest {
	t.Helper()
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	var got executionworkertypes.ExecuteRequest
	worker := executionworkertypes.NewMockWorker(ctrl)
	worker.EXPECT().Execute(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ any, req executionworkertypes.ExecuteRequest) (*executionworkertypes.ExecuteResult, error) {
			got = req
			return nil, stderrors.New("stop here")
		})

	r := &runner{worker: worker}
	if tpl != nil {
		r.getGlobalTemplate = func(string) (*testworkflowsv1.TestWorkflowTemplate, error) { return tpl, nil }
	}
	_, err := r.execute(executionworkertypes.ExecuteRequest{})
	require.Error(t, err)
	return got
}

func templateWithPod(pod *testworkflowsv1.PodConfig) *testworkflowsv1.TestWorkflowTemplate {
	return &testworkflowsv1.TestWorkflowTemplate{Spec: testworkflowsv1.TestWorkflowTemplateSpec{
		TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{Pod: pod},
	}}
}

// Services and parallel workers build their own pods in the toolkit, so the runner
// hands them the global template's pod config through the execution config.
func TestExecute_PassesGlobalTemplatePodToExecution(t *testing.T) {
	got := executeWithGlobalTemplate(t, templateWithPod(&testworkflowsv1.PodConfig{Annotations: map[string]string{safeToEvict: "false"}}))

	require.NotNil(t, got.Execution.GlobalPod)
	assert.Equal(t, "false", got.Execution.GlobalPod.Annotations[safeToEvict])
	assert.Equal(t, "false", got.Workflow.Spec.Pod.Annotations[safeToEvict], "main pod still gets it via the template")
}

func TestExecute_NoGlobalTemplateConfiguredLeavesGlobalPodEmpty(t *testing.T) {
	assert.Nil(t, executeWithGlobalTemplate(t, nil).Execution.GlobalPod)
}

// A global template may read its own config defaults in the pod config; services and
// workers must get the resolved value, like the main pod does.
func TestExecute_ResolvesGlobalTemplateConfigDefaults(t *testing.T) {
	tpl := templateWithPod(&testworkflowsv1.PodConfig{NodeSelector: map[string]string{"pool": "{{config.pool}}"}})
	tpl.Spec.Config = map[string]testworkflowsv1.ParameterSchema{
		"pool": {Type: testworkflowsv1.ParameterTypeString, Default: testworkflowsv1.NewConfigValue("spot")},
	}

	got := executeWithGlobalTemplate(t, tpl)

	require.NotNil(t, got.Execution.GlobalPod)
	assert.Equal(t, "spot", got.Execution.GlobalPod.NodeSelector["pool"])
	assert.Equal(t, "{{config.pool}}", tpl.Spec.Pod.NodeSelector["pool"], "the shared template must not be mutated")
}

func TestSpawnedPodConfig(t *testing.T) {
	deadline := int64(60)
	got := spawnedPodConfig(&testworkflowsv1.PodConfig{
		ServiceAccountName:    "main-sa",
		ActiveDeadlineSeconds: &deadline,
		NodeName:              "node-1",
		Annotations:           map[string]string{"a": "b"},
		NodeSelector:          map[string]string{"pool": "x"},
		Affinity:              &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{}, PodAntiAffinity: &corev1.PodAntiAffinity{}},
	})
	require.NotNil(t, got)
	assert.Equal(t, map[string]string{"a": "b"}, got.Annotations)
	assert.Equal(t, map[string]string{"pool": "x"}, got.NodeSelector)
	assert.Empty(t, got.ServiceAccountName)
	assert.Nil(t, got.ActiveDeadlineSeconds)
	assert.Empty(t, got.NodeName)
	require.NotNil(t, got.Affinity)
	assert.NotNil(t, got.Affinity.NodeAffinity)
	assert.Nil(t, got.Affinity.PodAntiAffinity)

	assert.Nil(t, spawnedPodConfig(&testworkflowsv1.PodConfig{ServiceAccountName: "only-sa"}))
	assert.Nil(t, spawnedPodConfig(&testworkflowsv1.PodConfig{Affinity: &corev1.Affinity{PodAffinity: &corev1.PodAffinity{}}}))
	assert.Nil(t, spawnedPodConfig(nil))
}
