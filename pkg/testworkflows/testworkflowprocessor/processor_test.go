package testworkflowprocessor

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	initconstants "github.com/kubeshop/testkube/cmd/testworkflow-init/constants"
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/imageinspector"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/constants"
)

type dummyInspector struct{}

func (*dummyInspector) Inspect(_ context.Context, _, _ string, _ corev1.PullPolicy, _ []string) (*imageinspector.Info, error) {
	return &imageinspector.Info{
		Entrypoint: []string{"/bin/sh"},
		Cmd:        []string{"-c"},
		User:       0,
		Group:      1001,
	}, nil
}

func (*dummyInspector) ResolveName(_, image string) string {
	return image
}

type recordingInspector struct {
	dummyInspector
	calls map[string][]corev1.PullPolicy
}

func (r *recordingInspector) Inspect(ctx context.Context, registry, image string, pullPolicy corev1.PullPolicy, pullSecretNames []string) (*imageinspector.Info, error) {
	if r.calls == nil {
		r.calls = map[string][]corev1.PullPolicy{}
	}
	r.calls[image] = append(r.calls[image], pullPolicy)
	return r.dummyInspector.Inspect(ctx, registry, image, pullPolicy, pullSecretNames)
}

func TestBundle_InvalidEmptyDirSizeLimit_ReturnsError(t *testing.T) {
	proc := New(&dummyInspector{})
	workflow := &testworkflowsv1.TestWorkflow{}

	_, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{
				Id:     "resource-id",
				RootId: "resource-root-id",
			},
			Worker: testworkflowconfig.WorkerConfig{
				EmptyDirSizeLimit: "not-a-quantity",
			},
		},
	})

	require.Error(t, err)
	require.ErrorContains(t, err, `invalid worker emptyDir sizeLimit "not-a-quantity"`)
}

func TestBundle_InvalidDefaultImagePullPolicy_ReturnsError(t *testing.T) {
	proc := New(&dummyInspector{})
	workflow := &testworkflowsv1.TestWorkflow{}

	_, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{
				Id:     "resource-id",
				RootId: "resource-root-id",
			},
			Worker: testworkflowconfig.WorkerConfig{
				DefaultImagePullPolicy: "InvalidPolicy",
			},
		},
	})

	require.Error(t, err)
	require.ErrorContains(t, err, `invalid worker default image pull policy "InvalidPolicy"`)
}

func TestBundle_InvalidDefaultRunnerResources_ReturnsError(t *testing.T) {
	proc := New(&dummyInspector{})
	workflow := &testworkflowsv1.TestWorkflow{}

	_, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{
				Id:     "resource-id",
				RootId: "resource-root-id",
			},
			Worker: testworkflowconfig.WorkerConfig{
				DefaultRunnerResources: testworkflowconfig.ContainerResourceConfig{
					Requests: testworkflowconfig.ContainerResources{
						CPU: "not-valid",
					},
				},
			},
		},
	})

	require.Error(t, err)
	require.ErrorContains(t, err, `invalid worker default runner CPU request "not-valid"`)
}

func TestBundle_WorkflowNameLabel_Applied(t *testing.T) {
	proc := New(&dummyInspector{}).
		Register(ProcessRunCommand).
		Register(ProcessShellCommand).
		Register(ProcessNestedSteps)
	workflow := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Shell: "echo hello"}},
			},
		},
	}

	bundle, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{
				Id:     "resource-id",
				RootId: "resource-root-id",
			},
			Workflow: testworkflowconfig.WorkflowConfig{
				Name: "my-workflow",
			},
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "my-workflow", bundle.Job.Labels[constants.WorkflowNameLabelName])
	assert.Equal(t, "my-workflow", bundle.Job.Spec.Template.Labels[constants.WorkflowNameLabelName])
}

func TestBundle_PvcNameResolvesInPodVolume(t *testing.T) {
	pvcWorkflow := func(step testworkflowsv1.Step) *testworkflowsv1.TestWorkflow {
		return &testworkflowsv1.TestWorkflow{
			Spec: testworkflowsv1.TestWorkflowSpec{
				TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
					Pod: &testworkflowsv1.PodConfig{
						Volumes: []corev1.Volume{{
							Name: "logs",
							VolumeSource: corev1.VolumeSource{
								PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "{{ pvcs.logs.name }}"},
							},
						}},
					},
					Container: &testworkflowsv1.ContainerConfig{
						VolumeMounts: []corev1.VolumeMount{{Name: "logs", MountPath: "/data"}},
					},
				},
				Pvcs: map[string]corev1.PersistentVolumeClaimSpec{
					"logs": {
						AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
						},
					},
				},
				Steps: []testworkflowsv1.Step{step},
			},
		}
	}

	tests := []struct {
		name     string
		step     testworkflowsv1.Step
		resolved func(t *testing.T, bundle *Bundle) string
	}{
		{
			name: "pod volume claim name",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{Shell: "echo hello"}},
			resolved: func(t *testing.T, bundle *Bundle) string {
				for _, v := range bundle.Job.Spec.Template.Spec.Volumes {
					if v.Name == "logs" {
						require.NotNil(t, v.PersistentVolumeClaim)
						return v.PersistentVolumeClaim.ClaimName
					}
				}
				require.FailNow(t, "pod volume logs not found")
				return ""
			},
		},
		{
			name: "step container env",
			step: testworkflowsv1.Step{
				StepDefaults: testworkflowsv1.StepDefaults{
					Container: &testworkflowsv1.ContainerConfig{
						Env: []testworkflowsv1.EnvVar{{EnvVar: corev1.EnvVar{Name: "PVC_NAME", Value: "{{ pvcs.logs.name }}"}}},
					},
				},
				StepOperations: testworkflowsv1.StepOperations{Shell: "echo hello"},
			},
			resolved: func(t *testing.T, bundle *Bundle) string {
				for _, c := range append(bundle.Job.Spec.Template.Spec.InitContainers, bundle.Job.Spec.Template.Spec.Containers...) {
					for _, e := range c.Env {
						if strings.HasSuffix(e.Name, "PVC_NAME") {
							return e.Value
						}
					}
				}
				require.FailNow(t, "env PVC_NAME not found")
				return ""
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proc := New(&dummyInspector{}).
				Register(ProcessRunCommand).
				Register(ProcessShellCommand).
				Register(ProcessNestedSteps)

			bundle, err := proc.Bundle(context.Background(), pvcWorkflow(tt.step), BundleOptions{
				Config: testworkflowconfig.InternalConfig{
					Resource: testworkflowconfig.ResourceConfig{
						Id:     "resource-id",
						RootId: "resource-root-id",
					},
				},
			})

			require.NoError(t, err)
			require.Len(t, bundle.Pvcs, 1)
			pvcName := bundle.Pvcs[0].Name
			assert.True(t, strings.HasPrefix(pvcName, "resource-root-id-"), pvcName)
			storage := bundle.Pvcs[0].Spec.Resources.Requests[corev1.ResourceStorage]
			assert.Equal(t, "1Gi", storage.String())

			value := tt.resolved(t, bundle)
			assert.NotContains(t, value, "{{")
			assert.Equal(t, pvcName, value)
		})
	}
}

func TestBundle_WorkflowNameLabel_Sanitized(t *testing.T) {
	proc := New(&dummyInspector{}).
		Register(ProcessRunCommand).
		Register(ProcessShellCommand).
		Register(ProcessNestedSteps)
	workflow := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Shell: "echo hello"}},
			},
		},
	}

	bundle, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{
				Id:     "resource-id",
				RootId: "resource-root-id",
			},
			Workflow: testworkflowconfig.WorkflowConfig{
				Name: "My Workflow/Name",
			},
		},
	})

	require.NoError(t, err)
	assert.Equal(t, "My-Workflow-Name", bundle.Job.Labels[constants.WorkflowNameLabelName])
	assert.Equal(t, "My-Workflow-Name", bundle.Job.Spec.Template.Labels[constants.WorkflowNameLabelName])
}

func TestBundle_DefaultImagePullPolicy_Applied(t *testing.T) {
	proc := New(&dummyInspector{}).
		Register(ProcessRunCommand).
		Register(ProcessShellCommand).
		Register(ProcessNestedSteps)
	workflow := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Shell: "echo hello"}},
			},
		},
	}

	bundle, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{
				Id:     "resource-id",
				RootId: "resource-root-id",
			},
			Worker: testworkflowconfig.WorkerConfig{
				DefaultImagePullPolicy: "Always",
			},
		},
	})

	require.NoError(t, err)
	allContainers := append(bundle.Job.Spec.Template.Spec.InitContainers, bundle.Job.Spec.Template.Spec.Containers...)
	for _, c := range allContainers {
		assert.Equalf(t, corev1.PullAlways, c.ImagePullPolicy, "container %s should have PullAlways", c.Name)
	}
}

func TestBundle_DefaultRunnerResources_Applied(t *testing.T) {
	proc := New(&dummyInspector{}).
		Register(ProcessRunCommand).
		Register(ProcessShellCommand).
		Register(ProcessNestedSteps)
	workflow := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Shell: "echo hello"}},
			},
		},
	}

	bundle, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{
				Id:     "resource-id",
				RootId: "resource-root-id",
			},
			Worker: testworkflowconfig.WorkerConfig{
				DefaultRunnerResources: testworkflowconfig.ContainerResourceConfig{
					Requests: testworkflowconfig.ContainerResources{
						CPU:    "100m",
						Memory: "128Mi",
					},
					Limits: testworkflowconfig.ContainerResources{
						CPU:    "500m",
						Memory: "512Mi",
					},
				},
			},
		},
	})

	require.NoError(t, err)
	allContainers := append(bundle.Job.Spec.Template.Spec.InitContainers, bundle.Job.Spec.Template.Spec.Containers...)
	for _, c := range allContainers {
		assert.Equalf(t, resource.MustParse("100m"), c.Resources.Requests[corev1.ResourceCPU], "container %s CPU request", c.Name)
		assert.Equalf(t, resource.MustParse("128Mi"), c.Resources.Requests[corev1.ResourceMemory], "container %s memory request", c.Name)
		assert.Equalf(t, resource.MustParse("500m"), c.Resources.Limits[corev1.ResourceCPU], "container %s CPU limit", c.Name)
		assert.Equalf(t, resource.MustParse("512Mi"), c.Resources.Limits[corev1.ResourceMemory], "container %s memory limit", c.Name)
	}
}

func TestBundle_DefaultImagePullPolicy_DoesNotOverrideExplicitPolicy(t *testing.T) {
	proc := New(&dummyInspector{}).
		Register(ProcessRunCommand).
		Register(ProcessShellCommand).
		Register(ProcessNestedSteps)
	workflow := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{
					StepOperations: testworkflowsv1.StepOperations{
						Run: &testworkflowsv1.StepRun{
							ContainerConfig: testworkflowsv1.ContainerConfig{
								Image:           "custom-image:latest",
								ImagePullPolicy: corev1.PullNever,
							},
						},
					},
				},
			},
		},
	}

	bundle, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{
				Id:     "resource-id",
				RootId: "resource-root-id",
			},
			Worker: testworkflowconfig.WorkerConfig{
				DefaultImagePullPolicy: "Always",
			},
		},
	})

	require.NoError(t, err)
	allContainers := append(bundle.Job.Spec.Template.Spec.InitContainers, bundle.Job.Spec.Template.Spec.Containers...)
	found := false
	for _, c := range allContainers {
		if c.Image == "custom-image:latest" {
			// The container with an explicit PullNever must not be overridden.
			found = true
			assert.Equalf(t, corev1.PullNever, c.ImagePullPolicy, "container %s should keep explicit PullNever policy", c.Name)
		} else {
			// All other (runner) containers without an explicit policy should receive the default.
			assert.Equalf(t, corev1.PullAlways, c.ImagePullPolicy, "container %s should have default PullAlways policy", c.Name)
		}
	}
	require.True(t, found, "expected to find container with custom-image:latest")
}

func TestBundle_InspectorPullPolicy_UsesEffectivePolicyPerImage(t *testing.T) {
	inspector := &recordingInspector{}
	proc := New(inspector).
		Register(ProcessRunCommand).
		Register(ProcessShellCommand).
		Register(ProcessNestedSteps)
	workflow := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{
					StepOperations: testworkflowsv1.StepOperations{
						Run: &testworkflowsv1.StepRun{
							ContainerConfig: testworkflowsv1.ContainerConfig{
								Image:           "custom-image:latest",
								ImagePullPolicy: corev1.PullNever,
							},
						},
					},
				},
			},
		},
	}

	_, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{
				Id:     "resource-id",
				RootId: "resource-root-id",
			},
			Worker: testworkflowconfig.WorkerConfig{
				DefaultImagePullPolicy: "Always",
			},
		},
	})

	require.NoError(t, err)
	require.NotEmpty(t, inspector.calls["custom-image:latest"], "expected custom image to be inspected")
	assert.Contains(t, inspector.calls["custom-image:latest"], corev1.PullIfNotPresent, "custom image with explicit PullNever should be inspected with cache enabled")
	assert.NotContains(t, inspector.calls["custom-image:latest"], corev1.PullAlways, "custom image with explicit PullNever should not be inspected with PullAlways")
}

// TestBundle_InspectorPullPolicy_UserAlwaysImageUsesCache locks in the fix for the
// cache-bypass regression: a user container with an explicit imagePullPolicy: Always
// must still be inspected with PullIfNotPresent (from cache), so a registry hiccup at
// Bundle time cannot fail an otherwise-working workflow. Only the internally injected
// runner images may bypass the cache. See finding #1.
func TestBundle_InspectorPullPolicy_UserAlwaysImageUsesCache(t *testing.T) {
	inspector := &recordingInspector{}
	proc := New(inspector).
		Register(ProcessRunCommand).
		Register(ProcessShellCommand).
		Register(ProcessNestedSteps)
	workflow := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{
					StepOperations: testworkflowsv1.StepOperations{
						Run: &testworkflowsv1.StepRun{
							ContainerConfig: testworkflowsv1.ContainerConfig{
								Image:           "custom-image:latest",
								ImagePullPolicy: corev1.PullAlways,
							},
						},
					},
				},
			},
		},
	}

	_, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{
				Id:     "resource-id",
				RootId: "resource-root-id",
			},
		},
	})

	require.NoError(t, err)
	require.NotEmpty(t, inspector.calls["custom-image:latest"], "expected custom image to be inspected")
	assert.NotContains(t, inspector.calls["custom-image:latest"], corev1.PullAlways,
		"user container with explicit PullAlways must not bypass the inspector cache")
	for _, p := range inspector.calls["custom-image:latest"] {
		assert.Equal(t, corev1.PullIfNotPresent, p,
			"user container with explicit PullAlways must be inspected from cache (PullIfNotPresent)")
	}
}

func TestBundle_DefaultRunnerResources_DoesNotOverrideExplicitResources(t *testing.T) {
	proc := New(&dummyInspector{}).
		Register(ProcessRunCommand).
		Register(ProcessShellCommand).
		Register(ProcessNestedSteps)
	workflow := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{
					StepOperations: testworkflowsv1.StepOperations{
						Run: &testworkflowsv1.StepRun{
							ContainerConfig: testworkflowsv1.ContainerConfig{
								Image: "custom-image:latest",
								Resources: &testworkflowsv1.Resources{
									Requests: map[corev1.ResourceName]testworkflowsv1.ConfigValue{
										corev1.ResourceCPU:    "200m",
										corev1.ResourceMemory: "256Mi",
									},
								},
							},
						},
					},
				},
			},
		},
	}

	bundle, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{
				Id:     "resource-id",
				RootId: "resource-root-id",
			},
			Worker: testworkflowconfig.WorkerConfig{
				DefaultRunnerResources: testworkflowconfig.ContainerResourceConfig{
					Requests: testworkflowconfig.ContainerResources{
						CPU:    "100m",
						Memory: "128Mi",
					},
				},
			},
		},
	})

	require.NoError(t, err)
	allContainers := append(bundle.Job.Spec.Template.Spec.InitContainers, bundle.Job.Spec.Template.Spec.Containers...)
	found := false
	for _, c := range allContainers {
		if c.Image == "custom-image:latest" {
			// The container with explicit resources must not have its values replaced by defaults.
			found = true
			assert.Equalf(t, resource.MustParse("200m"), c.Resources.Requests[corev1.ResourceCPU], "container %s should keep explicit CPU request", c.Name)
			assert.Equalf(t, resource.MustParse("256Mi"), c.Resources.Requests[corev1.ResourceMemory], "container %s should keep explicit memory request", c.Name)
		} else {
			// All other (runner) containers without explicit resources should receive the defaults.
			assert.Equalf(t, resource.MustParse("100m"), c.Resources.Requests[corev1.ResourceCPU], "container %s should have default CPU request", c.Name)
			assert.Equalf(t, resource.MustParse("128Mi"), c.Resources.Requests[corev1.ResourceMemory], "container %s should have default memory request", c.Name)
		}
	}
	require.True(t, found, "expected to find container with custom-image:latest")
}

// TestBundle_DefaultRunnerResources_AppliesLimitsWhenOnlyRequestsSet locks in the fix
// for finding #4: defaults for requests and limits must be applied independently. A
// runner container that already has only requests set (here inherited from the
// workflow-level container config) must still receive the configured default limits,
// instead of being skipped because it has some resources set.
func TestBundle_DefaultRunnerResources_AppliesLimitsWhenOnlyRequestsSet(t *testing.T) {
	proc := New(&dummyInspector{}).
		Register(ProcessRunCommand).
		Register(ProcessShellCommand).
		Register(ProcessNestedSteps)
	workflow := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			// Container-level config propagates to the injected runner containers,
			// giving them a request but no limit.
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Container: &testworkflowsv1.ContainerConfig{
					Resources: &testworkflowsv1.Resources{
						Requests: map[corev1.ResourceName]testworkflowsv1.ConfigValue{
							corev1.ResourceCPU: "50m",
						},
					},
				},
			},
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Shell: "echo hello"}},
			},
		},
	}

	bundle, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{
				Id:     "resource-id",
				RootId: "resource-root-id",
			},
			Worker: testworkflowconfig.WorkerConfig{
				DefaultRunnerResources: testworkflowconfig.ContainerResourceConfig{
					Limits: testworkflowconfig.ContainerResources{
						CPU:    "500m",
						Memory: "512Mi",
					},
				},
			},
		},
	})

	require.NoError(t, err)
	allContainers := append(bundle.Job.Spec.Template.Spec.InitContainers, bundle.Job.Spec.Template.Spec.Containers...)
	require.NotEmpty(t, allContainers)
	for _, c := range allContainers {
		// The pre-existing request must be preserved.
		assert.Equalf(t, resource.MustParse("50m"), c.Resources.Requests[corev1.ResourceCPU], "container %s should keep its inherited CPU request", c.Name)
		// The default limits must still be applied even though requests were already set.
		assert.Equalf(t, resource.MustParse("500m"), c.Resources.Limits[corev1.ResourceCPU], "container %s should receive default CPU limit", c.Name)
		assert.Equalf(t, resource.MustParse("512Mi"), c.Resources.Limits[corev1.ResourceMemory], "container %s should receive default memory limit", c.Name)
	}
}

func TestBundle_PodRuntimeSchedulerAndHostUsers_Applied(t *testing.T) {
	proc := New(&dummyInspector{}).
		Register(ProcessRunCommand).
		Register(ProcessShellCommand).
		Register(ProcessNestedSteps)
	runtimeClass := "gvisor"
	hostUsers := false
	workflow := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Pod: &testworkflowsv1.PodConfig{
					RuntimeClassName: &runtimeClass,
					SchedulerName:    "{{ \"volcano\" }}",
					HostUsers:        &hostUsers,
				},
			},
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Shell: "echo hello"}},
			},
		},
	}

	bundle, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{Id: "resource-id", RootId: "resource-root-id"},
		},
	})

	require.NoError(t, err)
	podSpec := bundle.Job.Spec.Template.Spec
	require.NotNil(t, podSpec.RuntimeClassName)
	assert.Equal(t, "gvisor", *podSpec.RuntimeClassName)
	assert.Equal(t, "volcano", podSpec.SchedulerName)
	require.NotNil(t, podSpec.HostUsers)
	assert.False(t, *podSpec.HostUsers)
}

func TestBundle_PodLevelResources_Applied(t *testing.T) {
	proc := New(&dummyInspector{}).
		Register(ProcessRunCommand).
		Register(ProcessShellCommand).
		Register(ProcessNestedSteps)
	workflow := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Pod: &testworkflowsv1.PodConfig{
					Resources: &testworkflowsv1.Resources{
						Requests: map[corev1.ResourceName]testworkflowsv1.ConfigValue{
							corev1.ResourceCPU:    "500m",
							corev1.ResourceMemory: "{{ \"256Mi\" }}",
						},
						Limits: map[corev1.ResourceName]testworkflowsv1.ConfigValue{
							corev1.ResourceMemory: "1Gi",
						},
					},
				},
			},
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Shell: "echo hello"}},
			},
		},
	}

	bundle, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{Id: "resource-id", RootId: "resource-root-id"},
		},
	})

	require.NoError(t, err)
	podResources := bundle.Job.Spec.Template.Spec.Resources
	require.NotNil(t, podResources)
	assert.Equal(t, corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("500m"),
			corev1.ResourceMemory: resource.MustParse("256Mi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse("1Gi"),
		},
	}, *podResources)
}

func TestBundle_PodLevelResources_NotSetByDefault(t *testing.T) {
	proc := New(&dummyInspector{}).
		Register(ProcessRunCommand).
		Register(ProcessShellCommand).
		Register(ProcessNestedSteps)
	workflow := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Shell: "echo hello"}},
			},
		},
	}

	bundle, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{Id: "resource-id", RootId: "resource-root-id"},
		},
	})

	require.NoError(t, err)
	assert.Nil(t, bundle.Job.Spec.Template.Spec.Resources)
}

func TestBundle_PodLevelResources_InvalidValue_ReturnsError(t *testing.T) {
	proc := New(&dummyInspector{}).
		Register(ProcessRunCommand).
		Register(ProcessShellCommand).
		Register(ProcessNestedSteps)
	workflow := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Pod: &testworkflowsv1.PodConfig{
					Resources: &testworkflowsv1.Resources{
						Limits: map[corev1.ResourceName]testworkflowsv1.ConfigValue{corev1.ResourceCPU: "lots"},
					},
				},
			},
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Shell: "echo hello"}},
			},
		},
	}

	_, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{Id: "resource-id", RootId: "resource-root-id"},
		},
	})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "pod.resources")
}

func TestBundle_PodHostNamespacesAndFQDN(t *testing.T) {
	proc := New(&dummyInspector{}).
		Register(ProcessRunCommand).
		Register(ProcessShellCommand).
		Register(ProcessNestedSteps)
	newWorkflow := func(pod testworkflowsv1.PodConfig) *testworkflowsv1.TestWorkflow {
		return &testworkflowsv1.TestWorkflow{
			Spec: testworkflowsv1.TestWorkflowSpec{
				TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{Pod: &pod},
				Steps: []testworkflowsv1.Step{
					{StepOperations: testworkflowsv1.StepOperations{Shell: "echo hello"}},
				},
			},
		}
	}
	options := func(allowLowSecurityFields bool) BundleOptions {
		return BundleOptions{
			Config: testworkflowconfig.InternalConfig{
				Resource: testworkflowconfig.ResourceConfig{Id: "resource-id", RootId: "resource-root-id"},
			},
			AllowLowSecurityFields: allowLowSecurityFields,
		}
	}

	bundle, err := proc.Bundle(context.Background(), newWorkflow(testworkflowsv1.PodConfig{
		HostNetwork:       common.Ptr(true),
		HostIPC:           common.Ptr(true),
		Hostname:          "runner",
		Subdomain:         "tests",
		SetHostnameAsFQDN: common.Ptr(true),
	}), options(true))
	require.NoError(t, err)
	podSpec := bundle.Job.Spec.Template.Spec
	assert.True(t, podSpec.HostNetwork)
	assert.True(t, podSpec.HostIPC)
	assert.False(t, podSpec.HostPID)
	require.NotNil(t, podSpec.SetHostnameAsFQDN)
	assert.True(t, *podSpec.SetHostnameAsFQDN)
	// the control port is reserved so host network pods don't collide on a node
	mainContainer := podSpec.Containers[len(podSpec.Containers)-1]
	assert.Contains(t, mainContainer.Ports, corev1.ContainerPort{
		Name:          "tk-control",
		ContainerPort: int32(initconstants.ControlServerPort),
		Protocol:      corev1.ProtocolTCP,
	})

	// sharing a host namespace is a low security field
	for name, pod := range map[string]testworkflowsv1.PodConfig{
		"hostNetwork": {HostNetwork: common.Ptr(true)},
		"hostIPC":     {HostIPC: common.Ptr(true)},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := proc.Bundle(context.Background(), newWorkflow(pod), options(false))
			assert.ErrorContains(t, err, "low security fields are not allowed")
		})
	}

	// setHostnameAsFQDN is not one, and nothing changes when the fields aren't set
	bundle, err = proc.Bundle(context.Background(), newWorkflow(testworkflowsv1.PodConfig{
		SetHostnameAsFQDN: common.Ptr(true),
	}), options(false))
	require.NoError(t, err)
	podSpec = bundle.Job.Spec.Template.Spec
	assert.False(t, podSpec.HostNetwork)
	assert.False(t, podSpec.HostIPC)
	require.NotNil(t, podSpec.SetHostnameAsFQDN)
}

// identity_token() mints a short-lived token, so it has to stay an expression in the pod
// specification and be resolved by the init process when the step starts. A token baked
// into the specification would be visible to anyone who can read the pod.
func TestBundle_IdentityTokenStaysUnresolved(t *testing.T) {
	proc := New(&dummyInspector{}).
		Register(ProcessRunCommand).
		Register(ProcessShellCommand).
		Register(ProcessNestedSteps)
	workflow := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{
					StepDefaults: testworkflowsv1.StepDefaults{
						Container: &testworkflowsv1.ContainerConfig{
							Env: []testworkflowsv1.EnvVar{
								{EnvVar: corev1.EnvVar{Name: "AWS_WEB_IDENTITY_TOKEN", Value: `{{ identity_token("sts.amazonaws.com") }}`}},
							},
						},
					},
					StepOperations: testworkflowsv1.StepOperations{Shell: "aws sts get-caller-identity"},
				},
			},
		},
	}

	bundle, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{
				Id:     "resource-id",
				RootId: "resource-root-id",
			},
		},
	})
	require.NoError(t, err)

	var found []corev1.EnvVar
	spec := bundle.Job.Spec.Template.Spec
	for _, container := range append(spec.InitContainers, spec.Containers...) {
		for _, env := range container.Env {
			if strings.HasSuffix(env.Name, "AWS_WEB_IDENTITY_TOKEN") {
				found = append(found, env)
			}
		}
	}
	require.NotEmpty(t, found, "the variable is missing from the pod")
	for _, env := range found {
		assert.Contains(t, env.Name, "C_", "the variable has to be computed by the init process")
		assert.Contains(t, env.Value, `identity_token("sts.amazonaws.com")`)
		assert.Nil(t, env.ValueFrom)
	}
}

// setup steps prepare what the steps test (install, seed data, wait for a service),
// and after steps clean up or report, so the root runs them in that order.
func TestBundle_SetupStepsRunBeforeStepsAndAfterStepsLast(t *testing.T) {
	proc := New(&dummyInspector{}).
		Register(ProcessRunCommand).
		Register(ProcessShellCommand).
		Register(ProcessNestedSteps)
	step := func(name string) testworkflowsv1.Step {
		return testworkflowsv1.Step{
			StepMeta:       testworkflowsv1.StepMeta{Name: name},
			StepOperations: testworkflowsv1.StepOperations{Shell: "echo " + name},
		}
	}
	workflow := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Setup: []testworkflowsv1.Step{step("install"), step("seed")},
			Steps: []testworkflowsv1.Step{step("test")},
			After: []testworkflowsv1.Step{step("report")},
		},
	}

	bundle, err := proc.Bundle(context.Background(), workflow, BundleOptions{
		Config: testworkflowconfig.InternalConfig{
			Resource: testworkflowconfig.ResourceConfig{
				Id:     "resource-id",
				RootId: "resource-root-id",
			},
		},
	})
	require.NoError(t, err)

	names := make([]string, 0, len(bundle.Signature))
	for _, sig := range bundle.Signature {
		names = append(names, sig.Name())
	}
	assert.Equal(t, []string{"install", "seed", "test", "report"}, names)
}
