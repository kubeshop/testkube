package commands

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	commontcl "github.com/kubeshop/testkube/cmd/tcl/testworkflow-toolkit/common"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/env/config"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
)

const safeToEvict = "cluster-autoscaler.kubernetes.io/safe-to-evict"

func globalPod() *testworkflowsv1.PodConfig {
	return &testworkflowsv1.PodConfig{
		Annotations: map[string]string{safeToEvict: "false"},
		Tolerations: []corev1.Toleration{{Key: "cloud.google.com/gke-spot", Operator: corev1.TolerationOpEqual, Value: "true", Effect: corev1.TaintEffectNoSchedule}},
	}
}

func TestServiceInheritsGlobalTemplatePod(t *testing.T) {
	cfg := &testworkflowconfig.InternalConfig{
		Execution: testworkflowconfig.ExecutionConfig{Id: "test-exec", GlobalPod: globalPod()},
	}
	executor := &ServicesExecutor{
		groupRef: "test-group",
		deps:     ServicesDependencies{Config: cfg, BaseMachine: createTestMachineWithoutEnv(cfg), Namespace: "test-ns"},
	}
	shell := "echo ok"
	svc := testworkflowsv1.ServiceSpec{
		IndependentServiceSpec: testworkflowsv1.IndependentServiceSpec{
			StepRun: testworkflowsv1.StepRun{Shell: &shell},
			Pod: &testworkflowsv1.PodConfig{
				ServiceAccountName: "svc-sa",
				Annotations:        map[string]string{"own": "yes"},
			},
		},
	}
	instances, _, err := executor.buildServiceInstances("db", svc, &commontcl.ParamsSpec{Count: 1, ShardCount: 1, MatrixCount: 1})
	require.NoError(t, err)
	require.Len(t, instances, 1)

	pod := instances[0].Spec.Pod
	require.NotNil(t, pod)
	assert.Equal(t, "false", pod.Annotations[safeToEvict])
	assert.Equal(t, "yes", pod.Annotations["own"])
	assert.Len(t, pod.Tolerations, 1)
	assert.Equal(t, "svc-sa", pod.ServiceAccountName, "the service's own pod config wins")
	assert.Len(t, cfg.Execution.GlobalPod.Annotations, 1, "the global pod config must not be mutated")
}

func TestServiceWithoutGlobalTemplatePodIsUnchanged(t *testing.T) {
	cfg := &testworkflowconfig.InternalConfig{Execution: testworkflowconfig.ExecutionConfig{Id: "test-exec"}}
	executor := &ServicesExecutor{
		groupRef: "test-group",
		deps:     ServicesDependencies{Config: cfg, BaseMachine: createTestMachineWithoutEnv(cfg), Namespace: "test-ns"},
	}
	instance := buildServiceInstance(t, executor, "echo ok")
	require.NotNil(t, instance.Spec.Pod)
	assert.Empty(t, instance.Spec.Pod.Annotations)
	assert.Empty(t, instance.Spec.Pod.Tolerations)
}

func TestParallelWorkerInheritsGlobalTemplatePod(t *testing.T) {
	internal := testworkflowconfig.InternalConfig{
		Execution: testworkflowconfig.ExecutionConfig{Id: "test-exec", GlobalPod: globalPod()},
		Worker:    testworkflowconfig.WorkerConfig{Namespace: "test-ns"},
	}
	cfg := config.NewConfigV2ForTest(internal)
	parallel := &testworkflowsv1.StepParallel{}
	parallel.Pod = &testworkflowsv1.PodConfig{Annotations: map[string]string{"own": "yes"}}
	parallel.Content = &testworkflowsv1.Content{}

	b := NewParallelWorkersBuilder(nil, createTestMachineWithoutEnv(&internal), &commontcl.ParamsSpec{Count: 1, ShardCount: 1, MatrixCount: 1}, cfg)
	worker, err := b.buildSingleWorkerSpec(parallel, 0)
	require.NoError(t, err)

	pod := worker.Spec.Pod
	require.NotNil(t, pod)
	assert.Equal(t, "false", pod.Annotations[safeToEvict])
	assert.Equal(t, "yes", pod.Annotations["own"])
	assert.Len(t, pod.Tolerations, 1)
	assert.Len(t, cfg.Internal().Execution.GlobalPod.Annotations, 1, "the global pod config must not be mutated")
}
