package presets

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	constants2 "github.com/kubeshop/testkube/cmd/testworkflow-init/constants"
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/expressions"
	"github.com/kubeshop/testkube/pkg/imageinspector"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/action/actiontypes"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/action/actiontypes/lite"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/constants"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/stage"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowresolver"
)

const (
	dummyUserId  = 1234
	dummyGroupId = 4321
)

var (
	dummyEntrypoint = []string{"/dummy-entrypoint", "entrypoint-arg"}
	dummyCmd        = []string{"/dummy-cmd", "cmd-arg"}
	dummyTime       = time.Date(2020, 10, 14, 1, 2, 3, 400, time.UTC)
)

type dummyInspector struct{}

func (*dummyInspector) Inspect(ctx context.Context, registry, image string, pullPolicy corev1.PullPolicy, pullSecretNames []string) (*imageinspector.Info, error) {
	return &imageinspector.Info{
		Entrypoint: dummyEntrypoint,
		Cmd:        dummyCmd,
		User:       dummyUserId,
		Group:      dummyGroupId,
	}, nil
}

func (*dummyInspector) ResolveName(registry, image string) string {
	return image
}

var (
	ins        = &dummyInspector{}
	proc       = NewPro(ins)
	testConfig = testworkflowconfig.InternalConfig{
		Resource: testworkflowconfig.ResourceConfig{
			Id:     "dummy-id-abc",
			RootId: "dummy-id",
		},
	}
	envActions = actiontypes.EnvVarFrom(constants2.EnvGroupActions, false, false, constants2.EnvActions, corev1.EnvVarSource{
		FieldRef: &corev1.ObjectFieldSelector{FieldPath: constants.SpecAnnotationFieldPath},
	})
	envInternal = actiontypes.EnvVarFrom(constants2.EnvGroupInternal, false, false, constants2.EnvInternalConfig, corev1.EnvVarSource{
		FieldRef: &corev1.ObjectFieldSelector{FieldPath: constants.InternalAnnotationFieldPath},
	})
	envSignature = actiontypes.EnvVarFrom(constants2.EnvGroupInternal, false, false, constants2.EnvSignature, corev1.EnvVarSource{
		FieldRef: &corev1.ObjectFieldSelector{FieldPath: constants.SignatureAnnotationFieldPath},
	})
	envDebugNode = actiontypes.EnvVarFrom(constants2.EnvGroupDebug, false, false, constants2.EnvNodeName, corev1.EnvVarSource{
		FieldRef: &corev1.ObjectFieldSelector{FieldPath: "spec.nodeName"},
	})
	envDebugPod = actiontypes.EnvVarFrom(constants2.EnvGroupDebug, false, false, constants2.EnvPodName, corev1.EnvVarSource{
		FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"},
	})
	envDebugNamespace = actiontypes.EnvVarFrom(constants2.EnvGroupDebug, false, false, constants2.EnvNamespaceName, corev1.EnvVarSource{
		FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.namespace"},
	})
	envDebugServiceAccount = actiontypes.EnvVarFrom(constants2.EnvGroupDebug, false, false, constants2.EnvServiceAccountName, corev1.EnvVarSource{
		FieldRef: &corev1.ObjectFieldSelector{FieldPath: "spec.serviceAccountName"},
	})
)

func newResourceEnvVars(container string) []corev1.EnvVar {
	return []corev1.EnvVar{
		newResourceFieldRefEnvVar(constants2.EnvResourceRequestsCPU, container, "requests.cpu", resource.MustParse("1m")),
		newResourceFieldRefEnvVar(constants2.EnvResourceLimitsCPU, container, "limits.cpu", resource.MustParse("1m")),
		newResourceFieldRefEnvVar(constants2.EnvResourceRequestsMemory, container, "requests.memory", resource.Quantity{}),
		newResourceFieldRefEnvVar(constants2.EnvResourceLimitsMemory, container, "limits.memory", resource.Quantity{}),
	}
}

func newRuntimeEnvVar(container string) corev1.EnvVar {
	return actiontypes.EnvVar(constants2.EnvGroupRuntime, false, false, constants2.EnvContainerName, container)
}

func newResourceFieldRefEnvVar(envvar, container, resource string, divisor resource.Quantity) corev1.EnvVar {
	return actiontypes.EnvVarFrom(constants2.EnvGroupResources, false, false, envvar, corev1.EnvVarSource{
		ResourceFieldRef: &corev1.ResourceFieldSelector{ContainerName: container, Resource: resource, Divisor: divisor},
	})
}

func env(index int, computed bool, name, value string) corev1.EnvVar {
	return actiontypes.EnvVar(fmt.Sprintf("%d", index), computed, false, name, value)
}

func cmd(values ...string) *[]string {
	return &values
}

func cmdShell(shell string) *[]string {
	args := []string{"-c", "set -e\n" + shell}
	return &args
}

func and(values ...string) string {
	return strings.Join(values, "&&")
}

func getSpec(actions actiontypes.ActionGroups) string {
	v, err := json.Marshal(actions)
	if err != nil {
		panic(err)
	}
	return string(v)
}

func workflowInt(v int) *testworkflowsv1.ConfigValue {
	return testworkflowsv1.NewConfigValue(strconv.Itoa(v))
}

func TestProcessEmpty(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{}

	_, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "has nothing to run")
}

func TestProcessBasic(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Shell: "shell-test"}},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig, ScheduledAt: dummyTime})
	assert.NoError(t, err)

	sig := res.Signature
	sigSerialized, _ := json.Marshal(sig)

	internalConfigSerialized, _ := json.Marshal(testConfig)

	volumes := res.Job.Spec.Template.Spec.Volumes
	volumeMounts := res.Job.Spec.Template.Spec.Containers[0].VolumeMounts

	wantActions := actiontypes.NewActionGroups().
		Append(func(list actiontypes.ActionList) actiontypes.ActionList {
			return list.
				Setup(false, false, false).
				Declare(constants.RootOperationName, "", "true").
				Declare(sig[0].Ref(), sig[0].Id(), "true", constants.RootOperationName).
				Result(constants.RootOperationName, sig[0].Ref()).
				Result("", constants.RootOperationName).
				Start("").
				CurrentStatus("true").
				Start(constants.RootOperationName).
				CurrentStatus(constants.RootOperationName).

				// Joined as default image is used
				MutateContainer(sig[0].Ref(), testworkflowsv1.ContainerConfig{
					Command: cmd("/.tktw-bin/sh"),
					Args:    cmdShell("shell-test"),
				}).
				Start(sig[0].Ref()).
				Execute(sig[0].Ref(), false, false).
				End(sig[0].Ref()).
				End(constants.RootOperationName).
				End("")
		})

	wantEnv := []corev1.EnvVar{
		env(0, false, "CI", "1"),
		envDebugNode,
		envDebugPod,
		envDebugNamespace,
		envDebugServiceAccount,
		envActions,
		envInternal,
		envSignature,
	}
	wantEnv = append(append(wantEnv, newResourceEnvVars("1")...), newRuntimeEnvVar("1"))
	want := batchv1.Job{
		TypeMeta: metav1.TypeMeta{Kind: "Job", APIVersion: "batch/v1"},
		ObjectMeta: metav1.ObjectMeta{
			Name: "dummy-id-abc",
			Labels: map[string]string{
				constants.ResourceIdLabelName:     "dummy-id-abc",
				constants.RootResourceIdLabelName: "dummy-id",
			},
			Annotations: nil,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit: common.Ptr(int32(0)),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						constants.ResourceIdLabelName:     "dummy-id-abc",
						constants.RootResourceIdLabelName: "dummy-id",
					},
					Annotations: map[string]string{
						constants.SignatureAnnotationName:   string(sigSerialized),
						constants.InternalAnnotationName:    string(internalConfigSerialized),
						constants.SpecAnnotationName:        getSpec(wantActions),
						constants.ScheduledAtAnnotationName: dummyTime.Format(time.RFC3339Nano),
					},
				},
				Spec: corev1.PodSpec{
					AutomountServiceAccountToken: common.Ptr(false),
					RestartPolicy:                corev1.RestartPolicyNever,
					EnableServiceLinks:           common.Ptr(false),
					Volumes:                      volumes,
					InitContainers:               []corev1.Container{},
					Containers: []corev1.Container{
						{
							Name:            "1",
							Image:           constants.DefaultInitImage,
							ImagePullPolicy: corev1.PullIfNotPresent,
							Command:         []string{"/init", "0"},
							Env:             wantEnv,
							VolumeMounts:    volumeMounts,
							SecurityContext: &corev1.SecurityContext{
								RunAsGroup: common.Ptr(constants.DefaultFsGroup),
							},
						},
					},
					SecurityContext: &corev1.PodSecurityContext{
						FSGroup: common.Ptr(constants.DefaultFsGroup),
					},
				},
			},
		},
	}

	assert.Equal(t, want, res.Job)

	assert.Equal(t, 4, len(volumeMounts))
	assert.Equal(t, 4, len(volumes))
	assert.Equal(t, constants.DefaultInternalPath, volumeMounts[0].MountPath)
	assert.Equal(t, constants.DefaultTmpDirPath, volumeMounts[1].MountPath)
	assert.Equal(t, constants.DefaultDataPath, volumeMounts[2].MountPath)
	assert.Equal(t, constants.DefaultTestkubePath, volumeMounts[3].MountPath)
	assert.True(t, volumeMounts[0].Name == volumes[0].Name)
	assert.True(t, volumeMounts[1].Name == volumes[1].Name)
	assert.True(t, volumeMounts[2].Name == volumes[2].Name)
	assert.True(t, volumeMounts[3].Name == volumes[3].Name)
}

func TestProcessShellWithNonStandardImage(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{
					StepDefaults:   testworkflowsv1.StepDefaults{Container: &testworkflowsv1.ContainerConfig{Image: "custom:1.2.3"}},
					StepOperations: testworkflowsv1.StepOperations{Shell: "shell-test"},
				},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig, ScheduledAt: dummyTime})
	assert.NoError(t, err)

	sig := res.Signature
	sigSerialized, _ := json.Marshal(sig)

	internalConfigSerialized, _ := json.Marshal(testConfig)

	volumes := res.Job.Spec.Template.Spec.Volumes
	volumeMounts := res.Job.Spec.Template.Spec.InitContainers[0].VolumeMounts

	wantActions := actiontypes.NewActionGroups().
		Append(func(list actiontypes.ActionList) actiontypes.ActionList {
			return list.
				Setup(true, false, true).
				Declare(constants.RootOperationName, "", "true").
				Declare(sig[0].Ref(), sig[0].Id(), "true", constants.RootOperationName).
				Result(constants.RootOperationName, sig[0].Ref()).
				Result("", constants.RootOperationName).
				Start("").
				CurrentStatus("true").
				Start(constants.RootOperationName).
				CurrentStatus(constants.RootOperationName)
		}).
		Append(func(list actiontypes.ActionList) actiontypes.ActionList {
			return list.
				MutateContainer(sig[0].Ref(), testworkflowsv1.ContainerConfig{
					Command: cmd("/.tktw/bin/sh"),
					Args:    cmdShell("shell-test"),
				}).
				Start(sig[0].Ref()).
				Execute(sig[0].Ref(), false, false).
				End(sig[0].Ref()).
				End(constants.RootOperationName).
				End("")
		})

	wantEnv1 := []corev1.EnvVar{
		envDebugNode,
		envDebugPod,
		envDebugNamespace,
		envDebugServiceAccount,
		envActions,
		envInternal,
		envSignature,
	}
	wantEnv1 = append(append(wantEnv1, newResourceEnvVars("1")...), newRuntimeEnvVar("1"))
	wantEnv2 := []corev1.EnvVar{
		env(0, false, "CI", "1"),
	}
	wantEnv2 = append(append(wantEnv2, newResourceEnvVars("2")...), newRuntimeEnvVar("2"))
	want := batchv1.Job{
		TypeMeta: metav1.TypeMeta{Kind: "Job", APIVersion: "batch/v1"},
		ObjectMeta: metav1.ObjectMeta{
			Name: "dummy-id-abc",
			Labels: map[string]string{
				constants.ResourceIdLabelName:     "dummy-id-abc",
				constants.RootResourceIdLabelName: "dummy-id",
			},
			Annotations: nil,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit: common.Ptr(int32(0)),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						constants.ResourceIdLabelName:     "dummy-id-abc",
						constants.RootResourceIdLabelName: "dummy-id",
					},
					Annotations: map[string]string{
						constants.SignatureAnnotationName:   string(sigSerialized),
						constants.InternalAnnotationName:    string(internalConfigSerialized),
						constants.SpecAnnotationName:        getSpec(wantActions),
						constants.ScheduledAtAnnotationName: dummyTime.Format(time.RFC3339Nano),
					},
				},
				Spec: corev1.PodSpec{
					AutomountServiceAccountToken: common.Ptr(false),
					RestartPolicy:                corev1.RestartPolicyNever,
					EnableServiceLinks:           common.Ptr(false),
					Volumes:                      volumes,
					InitContainers: []corev1.Container{
						{
							Name:            "1",
							Image:           constants.DefaultInitImage,
							ImagePullPolicy: corev1.PullIfNotPresent,
							Command:         []string{"/init", "0"},
							Env:             wantEnv1,
							VolumeMounts:    volumeMounts,
							SecurityContext: &corev1.SecurityContext{
								RunAsGroup: common.Ptr(int64(dummyGroupId)),
							},
						},
					},
					Containers: []corev1.Container{
						{
							Name:            "2",
							Image:           "custom:1.2.3",
							ImagePullPolicy: corev1.PullIfNotPresent,
							Command:         []string{"/.tktw/init", "1"},
							Env:             wantEnv2,
							VolumeMounts:    volumeMounts,
							SecurityContext: &corev1.SecurityContext{
								RunAsGroup: common.Ptr(int64(dummyGroupId)),
							},
						},
					},
					SecurityContext: &corev1.PodSecurityContext{
						FSGroup: common.Ptr(int64(dummyGroupId)),
					},
				},
			},
		},
	}

	assert.Equal(t, want, res.Job)

	assert.Equal(t, 4, len(volumeMounts))
	assert.Equal(t, 4, len(volumes))
	assert.Equal(t, constants.DefaultInternalPath, volumeMounts[0].MountPath)
	assert.Equal(t, constants.DefaultTmpDirPath, volumeMounts[1].MountPath)
	assert.Equal(t, constants.DefaultDataPath, volumeMounts[2].MountPath)
	assert.Equal(t, constants.DefaultTestkubePath, volumeMounts[3].MountPath)
	assert.True(t, volumeMounts[0].Name == volumes[0].Name)
	assert.True(t, volumeMounts[1].Name == volumes[1].Name)
	assert.True(t, volumeMounts[2].Name == volumes[2].Name)
	assert.True(t, volumeMounts[3].Name == volumes[3].Name)
}

func TestProcessShellWithNonStandardImageDisableFsGroupDefaulting(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Pod: &testworkflowsv1.PodConfig{
					DisableFsGroupDefaulting: common.Ptr(true),
				},
			},
			Steps: []testworkflowsv1.Step{
				{
					StepDefaults:   testworkflowsv1.StepDefaults{Container: &testworkflowsv1.ContainerConfig{Image: "custom:1.2.3"}},
					StepOperations: testworkflowsv1.StepOperations{Shell: "shell-test"},
				},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig, ScheduledAt: dummyTime})

	assert.NoError(t, err)
	if assert.NotNil(t, res.Job.Spec.Template.Spec.SecurityContext) {
		assert.Nil(t, res.Job.Spec.Template.Spec.SecurityContext.FSGroup)
	}
	if assert.Len(t, res.Job.Spec.Template.Spec.Containers, 1) && assert.NotNil(t, res.Job.Spec.Template.Spec.Containers[0].SecurityContext) {
		assert.Equal(t, common.Ptr(int64(dummyGroupId)), res.Job.Spec.Template.Spec.Containers[0].SecurityContext.RunAsGroup)
	}
	if assert.Len(t, res.Job.Spec.Template.Spec.InitContainers, 1) && res.Job.Spec.Template.Spec.InitContainers[0].SecurityContext != nil {
		assert.Nil(t, res.Job.Spec.Template.Spec.InitContainers[0].SecurityContext.RunAsGroup)
	}
}

func TestProcessTemplateIntegerSecurityContextConfig(t *testing.T) {
	templates := map[string]*testworkflowsv1.TestWorkflowTemplate{
		"repro-integer-config": {
			Spec: testworkflowsv1.TestWorkflowTemplateSpec{
				TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
					Config: map[string]testworkflowsv1.ParameterSchema{
						"runAsUser": {
							Type:    testworkflowsv1.ParameterTypeInteger,
							Default: workflowInt(65532),
						},
						"runAsGroup": {
							Type:    testworkflowsv1.ParameterTypeInteger,
							Default: workflowInt(65532),
						},
					},
					Container: &testworkflowsv1.ContainerConfig{
						SecurityContext: &testworkflowsv1.WorkflowSecurityContext{
							RunAsUser:  testworkflowsv1.NewWorkflowInt64OrString("{{ config.runAsUser }}"),
							RunAsGroup: testworkflowsv1.NewWorkflowInt64OrString("{{ config.runAsGroup }}"),
						},
					},
					Pod: &testworkflowsv1.PodConfig{
						SecurityContext: &testworkflowsv1.WorkflowPodSecurityContext{
							FSGroup: testworkflowsv1.NewWorkflowInt64OrString("{{ config.runAsGroup }}"),
						},
					},
				},
			},
		},
	}
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Use: []testworkflowsv1.TemplateRef{{Name: "repro-integer-config"}},
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Shell: "shell-test"}},
			},
		},
	}

	err := testworkflowresolver.ApplyTemplates(wf, templates, nil)
	assert.NoError(t, err)
	runAsUser, err := testworkflowsv1.ResolveWorkflowInt64("container.securityContext.runAsUser", wf.Spec.Container.SecurityContext.RunAsUser)
	assert.NoError(t, err)
	assert.Equal(t, int64(65532), *runAsUser)

	runAsGroup, err := testworkflowsv1.ResolveWorkflowInt64("container.securityContext.runAsGroup", wf.Spec.Container.SecurityContext.RunAsGroup)
	assert.NoError(t, err)
	assert.Equal(t, int64(65532), *runAsGroup)

	fsGroup, err := testworkflowsv1.ResolveWorkflowInt64("pod.securityContext.fsGroup", wf.Spec.Pod.SecurityContext.FSGroup)
	assert.NoError(t, err)
	assert.Equal(t, int64(65532), *fsGroup)

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig, ScheduledAt: dummyTime})
	assert.NoError(t, err)

	assert.Len(t, res.Job.Spec.Template.Spec.InitContainers, 0)
	if assert.Len(t, res.Job.Spec.Template.Spec.Containers, 1) {
		assert.Equal(t, int64(65532), *res.Job.Spec.Template.Spec.Containers[0].SecurityContext.RunAsUser)
		assert.Equal(t, int64(65532), *res.Job.Spec.Template.Spec.Containers[0].SecurityContext.RunAsGroup)
	}
	assert.Equal(t, int64(65532), *res.Job.Spec.Template.Spec.SecurityContext.FSGroup)
}

func TestProcessBasicEnvReference(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{StepDefaults: testworkflowsv1.StepDefaults{
					Container: &testworkflowsv1.ContainerConfig{
						Env: []testworkflowsv1.EnvVar{
							{EnvVar: corev1.EnvVar{Name: "ZERO", Value: "foo"}},
							{EnvVar: corev1.EnvVar{Name: "UNDETERMINED", Value: "{{call(abc)}}xxx"}},
							{EnvVar: corev1.EnvVar{Name: "INPUT", Value: "{{env.ZERO}}bar"}},
							{EnvVar: corev1.EnvVar{Name: "NEXT", Value: "foo{{env.UNDETERMINED}}{{env.LAST}}"}},
							{EnvVar: corev1.EnvVar{Name: "LAST", Value: "foo{{env.INPUT}}bar"}},
						},
					},
				}, StepOperations: testworkflowsv1.StepOperations{
					Shell: "shell-test",
				}},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})
	sig := res.Signature

	volumes := res.Job.Spec.Template.Spec.Volumes
	volumeMounts := res.Job.Spec.Template.Spec.Containers[0].VolumeMounts

	wantActions := lite.NewLiteActionGroups().
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				Setup(false, false, false).
				Declare(constants.RootOperationName, "", "true").
				Declare(sig[0].Ref(), sig[0].Id(), "true", constants.RootOperationName).
				Result(constants.RootOperationName, sig[0].Ref()).
				Result("", constants.RootOperationName).
				Start("").
				CurrentStatus("true").
				Start(constants.RootOperationName).
				CurrentStatus(constants.RootOperationName).
				MutateContainer(lite.LiteContainerConfig{
					Command: cmd("/.tktw-bin/sh"),
					Args:    cmdShell("shell-test"),
				}).
				Start(sig[0].Ref()).
				Execute(sig[0].Ref(), false, false).
				End(sig[0].Ref()).
				End(constants.RootOperationName).
				End("")
		})

	wantEnv := []corev1.EnvVar{
		env(0, false, "CI", "1"),
		env(0, false, "ZERO", "foo"),
		env(0, true, "UNDETERMINED", "{{call(abc)}}xxx"),
		env(0, false, "INPUT", "foobar"),
		env(0, true, "NEXT", "foo{{env.UNDETERMINED}}foofoobarbar"),
		env(0, false, "LAST", "foofoobarbar"),
		envDebugNode,
		envDebugPod,
		envDebugNamespace,
		envDebugServiceAccount,
		envActions,
		envInternal,
		envSignature,
	}
	wantEnv = append(append(wantEnv, newResourceEnvVars("1")...), newRuntimeEnvVar("1"))
	wantPod := corev1.PodSpec{
		AutomountServiceAccountToken: common.Ptr(false),
		RestartPolicy:                corev1.RestartPolicyNever,
		EnableServiceLinks:           common.Ptr(false),
		Volumes:                      volumes,
		InitContainers:               []corev1.Container{},
		Containers: []corev1.Container{
			{
				Name:            "1",
				Image:           constants.DefaultInitImage,
				ImagePullPolicy: corev1.PullIfNotPresent,
				Command:         []string{"/init", "0"},
				Env:             wantEnv,
				VolumeMounts:    volumeMounts,
				SecurityContext: &corev1.SecurityContext{
					RunAsGroup: common.Ptr(constants.DefaultFsGroup),
				},
			},
		},
		SecurityContext: &corev1.PodSecurityContext{
			FSGroup: common.Ptr(constants.DefaultFsGroup),
		},
	}

	assert.NoError(t, err)
	assert.Equal(t, wantPod, res.Job.Spec.Template.Spec)
	assert.Equal(t, wantActions, res.LiteActions())
}

func TestProcessMultipleSteps(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Shell: "shell-test"}},
				{StepOperations: testworkflowsv1.StepOperations{Shell: "shell-test-2"}},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})
	sig := res.Signature

	volumes := res.Job.Spec.Template.Spec.Volumes
	volumeMounts := res.Job.Spec.Template.Spec.InitContainers[0].VolumeMounts

	wantActions := lite.NewLiteActionGroups().
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				Setup(false, false, false).
				Declare(constants.RootOperationName, "", "true").
				Declare(sig[0].Ref(), sig[0].Id(), "true", constants.RootOperationName).
				Declare(sig[1].Ref(), sig[1].Id(), sig[0].Ref(), constants.RootOperationName).
				Result(constants.RootOperationName, and(sig[0].Ref(), sig[1].Ref())).
				Result("", constants.RootOperationName).
				Start("").
				CurrentStatus("true").
				Start(constants.RootOperationName).
				CurrentStatus(constants.RootOperationName).

				// Joined as default container is used
				MutateContainer(lite.LiteContainerConfig{
					Command: cmd("/.tktw-bin/sh"),
					Args:    cmdShell("shell-test"),
				}).
				Start(sig[0].Ref()).
				Execute(sig[0].Ref(), false, false).
				End(sig[0].Ref()).
				CurrentStatus(and(sig[0].Ref(), constants.RootOperationName))
		}).
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				MutateContainer(lite.LiteContainerConfig{
					Command: cmd("/.tktw-bin/sh"),
					Args:    cmdShell("shell-test-2"),
				}).
				Start(sig[1].Ref()).
				Execute(sig[1].Ref(), false, false).
				End(sig[1].Ref()).
				End(constants.RootOperationName).
				End("")
		})

	wantEnv1 := []corev1.EnvVar{
		env(0, false, "CI", "1"),
		envDebugNode,
		envDebugPod,
		envDebugNamespace,
		envDebugServiceAccount,
		envActions,
		envInternal,
		envSignature,
	}
	wantEnv1 = append(append(wantEnv1, newResourceEnvVars("1")...), newRuntimeEnvVar("1"))
	wantEnv2 := []corev1.EnvVar{
		env(0, false, "CI", "1"),
	}
	wantEnv2 = append(append(wantEnv2, newResourceEnvVars("2")...), newRuntimeEnvVar("2"))
	want := corev1.PodSpec{
		AutomountServiceAccountToken: common.Ptr(false),
		RestartPolicy:                corev1.RestartPolicyNever,
		EnableServiceLinks:           common.Ptr(false),
		Volumes:                      volumes,
		InitContainers: []corev1.Container{
			{
				Name:            "1",
				Image:           constants.DefaultInitImage,
				ImagePullPolicy: corev1.PullIfNotPresent,
				Command:         []string{"/init", "0"},
				Env:             wantEnv1,
				VolumeMounts:    volumeMounts,
				SecurityContext: &corev1.SecurityContext{
					RunAsGroup: common.Ptr(constants.DefaultFsGroup),
				},
			},
		},
		Containers: []corev1.Container{
			{
				Name:            "2",
				Image:           constants.DefaultInitImage,
				ImagePullPolicy: corev1.PullIfNotPresent,
				Command:         []string{"/init", "1"},
				Env:             wantEnv2,
				VolumeMounts:    volumeMounts,
				SecurityContext: &corev1.SecurityContext{
					RunAsGroup: common.Ptr(constants.DefaultFsGroup),
				},
			},
		},
		SecurityContext: &corev1.PodSecurityContext{
			FSGroup: common.Ptr(constants.DefaultFsGroup),
		},
	}

	assert.NoError(t, err)
	assert.Equal(t, want, res.Job.Spec.Template.Spec)
	assert.Equal(t, wantActions, res.LiteActions())
}

func TestProcessNestedSteps(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{StepMeta: testworkflowsv1.StepMeta{Name: "A"}, StepOperations: testworkflowsv1.StepOperations{Shell: "shell-test"}},
				{
					StepMeta: testworkflowsv1.StepMeta{Name: "B"},
					Steps: []testworkflowsv1.Step{
						{StepMeta: testworkflowsv1.StepMeta{Name: "C"}, StepOperations: testworkflowsv1.StepOperations{Shell: "shell-test-2"}},
						{StepMeta: testworkflowsv1.StepMeta{Name: "D"}, StepOperations: testworkflowsv1.StepOperations{Shell: "shell-test-3"}},
					},
				},
				{StepMeta: testworkflowsv1.StepMeta{Name: "E"}, StepOperations: testworkflowsv1.StepOperations{Shell: "shell-test-4"}},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})
	sig := res.Signature

	volumes := res.Job.Spec.Template.Spec.Volumes
	volumeMounts := res.Job.Spec.Template.Spec.InitContainers[0].VolumeMounts

	wantActions := lite.NewLiteActionGroups().
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				Setup(false, false, false).
				Declare(constants.RootOperationName, "", "true").
				Declare(sig[0].Ref(), sig[0].Id(), "true", constants.RootOperationName).
				Declare(sig[1].Ref(), sig[1].Id(), sig[0].Ref(), constants.RootOperationName).
				Declare(sig[1].Children()[0].Ref(), sig[1].Children()[0].Id(), sig[0].Ref(), constants.RootOperationName, sig[1].Ref()).
				Declare(sig[1].Children()[1].Ref(), sig[1].Children()[1].Id(), and(sig[1].Children()[0].Ref(), sig[0].Ref()), constants.RootOperationName, sig[1].Ref()).
				Declare(sig[2].Ref(), sig[2].Id(), and(sig[1].Ref(), sig[0].Ref()), constants.RootOperationName).
				Result(sig[1].Ref(), and(sig[1].Children()[0].Ref(), sig[1].Children()[1].Ref())).
				Result(constants.RootOperationName, and(sig[0].Ref(), sig[1].Ref(), sig[2].Ref())).
				Result("", constants.RootOperationName).
				Start("").
				CurrentStatus("true").
				Start(constants.RootOperationName).
				CurrentStatus(constants.RootOperationName).

				// Joined as default container is used
				MutateContainer(lite.LiteContainerConfig{
					Command: cmd("/.tktw-bin/sh"),
					Args:    cmdShell("shell-test"),
				}).
				Start(sig[0].Ref()).
				Execute(sig[0].Ref(), false, false).
				End(sig[0].Ref()).
				CurrentStatus(and(sig[0].Ref(), constants.RootOperationName)).
				Start(sig[1].Ref()).
				CurrentStatus(and(sig[1].Ref(), sig[0].Ref(), constants.RootOperationName))
		}).
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				MutateContainer(lite.LiteContainerConfig{
					Command: cmd("/.tktw-bin/sh"),
					Args:    cmdShell("shell-test-2"),
				}).
				Start(sig[1].Children()[0].Ref()).
				Execute(sig[1].Children()[0].Ref(), false, false).
				End(sig[1].Children()[0].Ref()).
				CurrentStatus(and(sig[1].Children()[0].Ref(), sig[1].Ref(), sig[0].Ref(), constants.RootOperationName))
		}).
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				MutateContainer(lite.LiteContainerConfig{
					Command: cmd("/.tktw-bin/sh"),
					Args:    cmdShell("shell-test-3"),
				}).
				Start(sig[1].Children()[1].Ref()).
				Execute(sig[1].Children()[1].Ref(), false, false).
				End(sig[1].Children()[1].Ref()).
				End(sig[1].Ref()).
				CurrentStatus(and(sig[1].Ref(), sig[0].Ref(), constants.RootOperationName))
		}).
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				MutateContainer(lite.LiteContainerConfig{
					Command: cmd("/.tktw-bin/sh"),
					Args:    cmdShell("shell-test-4"),
				}).
				Start(sig[2].Ref()).
				Execute(sig[2].Ref(), false, false).
				End(sig[2].Ref()).
				End(constants.RootOperationName).
				End("")
		})

	wantEnv1 := []corev1.EnvVar{
		env(0, false, "CI", "1"),
		envDebugNode,
		envDebugPod,
		envDebugNamespace,
		envDebugServiceAccount,
		envActions,
		envInternal,
		envSignature,
	}
	wantEnv1 = append(append(wantEnv1, newResourceEnvVars("1")...), newRuntimeEnvVar("1"))
	wantEnv2 := []corev1.EnvVar{
		env(0, false, "CI", "1"),
	}
	wantEnv2 = append(append(wantEnv2, newResourceEnvVars("2")...), newRuntimeEnvVar("2"))
	wantEnv3 := []corev1.EnvVar{
		env(0, false, "CI", "1"),
	}
	wantEnv3 = append(append(wantEnv3, newResourceEnvVars("3")...), newRuntimeEnvVar("3"))
	wantEnv4 := []corev1.EnvVar{
		env(0, false, "CI", "1"),
	}
	wantEnv4 = append(append(wantEnv4, newResourceEnvVars("4")...), newRuntimeEnvVar("4"))
	want := corev1.PodSpec{
		AutomountServiceAccountToken: common.Ptr(false),
		RestartPolicy:                corev1.RestartPolicyNever,
		EnableServiceLinks:           common.Ptr(false),
		Volumes:                      volumes,
		InitContainers: []corev1.Container{
			{
				Name:            "1",
				Image:           constants.DefaultInitImage,
				ImagePullPolicy: corev1.PullIfNotPresent,
				Command:         []string{"/init", "0"},
				Env:             wantEnv1,
				VolumeMounts:    volumeMounts,
				SecurityContext: &corev1.SecurityContext{
					RunAsGroup: common.Ptr(constants.DefaultFsGroup),
				},
			},
			{
				Name:            "2",
				Image:           constants.DefaultInitImage,
				ImagePullPolicy: corev1.PullIfNotPresent,
				Command:         []string{"/init", "1"},
				Env:             wantEnv2,
				VolumeMounts:    volumeMounts,
				SecurityContext: &corev1.SecurityContext{
					RunAsGroup: common.Ptr(constants.DefaultFsGroup),
				},
			},
			{
				Name:            "3",
				Image:           constants.DefaultInitImage,
				ImagePullPolicy: corev1.PullIfNotPresent,
				Command:         []string{"/init", "2"},
				Env:             wantEnv3,
				VolumeMounts:    volumeMounts,
				SecurityContext: &corev1.SecurityContext{
					RunAsGroup: common.Ptr(constants.DefaultFsGroup),
				},
			},
		},
		Containers: []corev1.Container{
			{
				Name:            "4",
				Image:           constants.DefaultInitImage,
				ImagePullPolicy: corev1.PullIfNotPresent,
				Command:         []string{"/init", "3"},
				Env:             wantEnv4,
				VolumeMounts:    volumeMounts,
				SecurityContext: &corev1.SecurityContext{
					RunAsGroup: common.Ptr(constants.DefaultFsGroup),
				},
			},
		},
		SecurityContext: &corev1.PodSecurityContext{
			FSGroup: common.Ptr(constants.DefaultFsGroup),
		},
	}

	assert.NoError(t, err)
	assert.Equal(t, wantActions, res.LiteActions())
	assert.Equal(t, want, res.Job.Spec.Template.Spec)
}

func TestProcessLocalContent(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{
					Shell: "shell-test",
				}, StepSource: testworkflowsv1.StepSource{
					Content: &testworkflowsv1.Content{
						Files: []testworkflowsv1.ContentFile{{
							Path:    "/some/path",
							Content: `some-{{"{{"}}content`,
						}},
					},
				}},
				{StepOperations: testworkflowsv1.StepOperations{Shell: "shell-test-2"}},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})
	assert.NoError(t, err)

	volumes := res.Job.Spec.Template.Spec.Volumes
	volumeMounts := res.Job.Spec.Template.Spec.Containers[0].VolumeMounts
	volumeMountsWithContent := res.Job.Spec.Template.Spec.InitContainers[0].VolumeMounts

	wantEnv1 := []corev1.EnvVar{
		env(0, false, "CI", "1"),
		envDebugNode,
		envDebugPod,
		envDebugNamespace,
		envDebugServiceAccount,
		envActions,
		envInternal,
		envSignature,
	}
	wantEnv1 = append(append(wantEnv1, newResourceEnvVars("1")...), newRuntimeEnvVar("1"))
	wantEnv2 := []corev1.EnvVar{
		env(0, false, "CI", "1"),
	}
	wantEnv2 = append(append(wantEnv2, newResourceEnvVars("2")...), newRuntimeEnvVar("2"))
	want := corev1.PodSpec{
		AutomountServiceAccountToken: common.Ptr(false),
		RestartPolicy:                corev1.RestartPolicyNever,
		EnableServiceLinks:           common.Ptr(false),
		Volumes:                      volumes,
		InitContainers: []corev1.Container{
			{
				Name:            "1",
				Image:           constants.DefaultInitImage,
				ImagePullPolicy: corev1.PullIfNotPresent,
				Command:         []string{"/init", "0"},
				Env:             wantEnv1,
				VolumeMounts:    volumeMountsWithContent,
				SecurityContext: &corev1.SecurityContext{
					RunAsGroup: common.Ptr(constants.DefaultFsGroup),
				},
			},
		},
		Containers: []corev1.Container{
			{
				Name:            "2",
				Image:           constants.DefaultInitImage,
				ImagePullPolicy: corev1.PullIfNotPresent,
				Command:         []string{"/init", "1"},
				Env:             wantEnv2,
				VolumeMounts:    volumeMounts,
				SecurityContext: &corev1.SecurityContext{
					RunAsGroup: common.Ptr(constants.DefaultFsGroup),
				},
			},
		},
		SecurityContext: &corev1.PodSecurityContext{
			FSGroup: common.Ptr(constants.DefaultFsGroup),
		},
	}

	assert.Equal(t, want, res.Job.Spec.Template.Spec)
	assert.Equal(t, 4, len(volumeMounts))
	assert.Equal(t, 5, len(volumeMountsWithContent))
	assert.Equal(t, volumeMounts, volumeMountsWithContent[:4])
	assert.Equal(t, "/some/path", volumeMountsWithContent[4].MountPath)
	assert.Equal(t, 1, len(res.ConfigMaps))
	assert.Equal(t, volumeMountsWithContent[4].Name, volumes[4].Name)
	assert.Equal(t, volumes[4].ConfigMap.Name, res.ConfigMaps[0].Name)
	assert.Equal(t, "some-{{content", res.ConfigMaps[0].Data[volumeMountsWithContent[4].SubPath])
}

func TestProcessGlobalContent(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Content: &testworkflowsv1.Content{
					Files: []testworkflowsv1.ContentFile{{
						Path:    "/some/path",
						Content: `some-{{"{{"}}content`,
					}},
				},
			},
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Shell: "shell-test"}},
				{StepOperations: testworkflowsv1.StepOperations{Shell: "shell-test-2"}},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})
	assert.NoError(t, err)

	volumes := res.Job.Spec.Template.Spec.Volumes
	volumeMounts := res.Job.Spec.Template.Spec.InitContainers[0].VolumeMounts

	wantEnv1 := []corev1.EnvVar{
		env(0, false, "CI", "1"),
		envDebugNode,
		envDebugPod,
		envDebugNamespace,
		envDebugServiceAccount,
		envActions,
		envInternal,
		envSignature,
	}
	wantEnv1 = append(append(wantEnv1, newResourceEnvVars("1")...), newRuntimeEnvVar("1"))
	wantEnv2 := []corev1.EnvVar{
		env(0, false, "CI", "1"),
	}
	wantEnv2 = append(append(wantEnv2, newResourceEnvVars("2")...), newRuntimeEnvVar("2"))
	want := corev1.PodSpec{
		AutomountServiceAccountToken: common.Ptr(false),
		RestartPolicy:                corev1.RestartPolicyNever,
		EnableServiceLinks:           common.Ptr(false),
		Volumes:                      volumes,
		InitContainers: []corev1.Container{
			{
				Name:            "1",
				Image:           constants.DefaultInitImage,
				ImagePullPolicy: corev1.PullIfNotPresent,
				Command:         []string{"/init", "0"},
				Env:             wantEnv1,
				VolumeMounts:    volumeMounts,
				SecurityContext: &corev1.SecurityContext{
					RunAsGroup: common.Ptr(constants.DefaultFsGroup),
				},
			},
		},
		Containers: []corev1.Container{
			{
				Name:            "2",
				Image:           constants.DefaultInitImage,
				ImagePullPolicy: corev1.PullIfNotPresent,
				Command:         []string{"/init", "1"},
				Env:             wantEnv2,
				VolumeMounts:    volumeMounts,
				SecurityContext: &corev1.SecurityContext{
					RunAsGroup: common.Ptr(constants.DefaultFsGroup),
				},
			},
		},
		SecurityContext: &corev1.PodSecurityContext{
			FSGroup: common.Ptr(constants.DefaultFsGroup),
		},
	}

	v, _ := json.Marshal(want)
	fmt.Println(string(v))

	assert.Equal(t, want, res.Job.Spec.Template.Spec)
	assert.Equal(t, 5, len(volumeMounts))
	assert.Equal(t, "/some/path", volumeMounts[4].MountPath)
	assert.Equal(t, 1, len(res.ConfigMaps))
	assert.Equal(t, volumeMounts[4].Name, volumes[4].Name)
	assert.Equal(t, volumes[4].ConfigMap.Name, res.ConfigMaps[0].Name)
	assert.Equal(t, "some-{{content", res.ConfigMaps[0].Data[volumeMounts[4].SubPath])
}

func TestProcessEscapedAnnotations(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Pod: &testworkflowsv1.PodConfig{
					Annotations: map[string]string{
						"vault.hashicorp.com/agent-inject-template-database-config.txt": `{{"{{"}}- with secret "internal/data/database/config" -}}{{"{{"}} .Data.data.username }}@{{"{{"}} .Data.data.password }}{{"{{"}}- end -}}`,
					},
				},
			},
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Run: &testworkflowsv1.StepRun{Shell: common.Ptr("shell-test")}}},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})
	assert.NoError(t, err)
	assert.Equal(t, `{{- with secret "internal/data/database/config" -}}{{ .Data.data.username }}@{{ .Data.data.password }}{{- end -}}`, res.Job.Spec.Template.Annotations["vault.hashicorp.com/agent-inject-template-database-config.txt"])
}

func TestProcessShell(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Run: &testworkflowsv1.StepRun{Shell: common.Ptr("shell-test")}}},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})
	sig := res.Signature

	want := lite.NewLiteActionGroups().
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				Setup(false, false, false).
				Declare(constants.RootOperationName, "", "true").
				Declare(sig[0].Ref(), sig[0].Id(), "true", constants.RootOperationName).
				Result(constants.RootOperationName, sig[0].Ref()).
				Result("", constants.RootOperationName).
				Start("").
				CurrentStatus("true").
				Start(constants.RootOperationName).
				CurrentStatus(constants.RootOperationName).

				// Joined together as default image is used
				MutateContainer(lite.LiteContainerConfig{
					Command: cmd("/.tktw-bin/sh"),
					Args:    cmdShell("shell-test"),
				}).
				Start(sig[0].Ref()).
				Execute(sig[0].Ref(), false, false).
				End(sig[0].Ref()).
				End(constants.RootOperationName).
				End("")
		})

	assert.NoError(t, err)
	assert.Equal(t, want, res.LiteActions())
}

func TestProcessShellExplicitFsGroup(t *testing.T) {
	explicitFsGroup := int64(2222)
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Pod: &testworkflowsv1.PodConfig{
					SecurityContext: &testworkflowsv1.WorkflowPodSecurityContext{
						FSGroup: testworkflowsv1.Int64ToWorkflowIntOrString(common.Ptr(explicitFsGroup)),
					},
				},
			},
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Run: &testworkflowsv1.StepRun{Shell: common.Ptr("shell-test")}}},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})

	assert.NoError(t, err)
	if assert.NotNil(t, res.Job.Spec.Template.Spec.SecurityContext) {
		assert.Equal(t, common.Ptr(explicitFsGroup), res.Job.Spec.Template.Spec.SecurityContext.FSGroup)
	}
	if assert.Len(t, res.Job.Spec.Template.Spec.Containers, 1) && assert.NotNil(t, res.Job.Spec.Template.Spec.Containers[0].SecurityContext) {
		assert.Equal(t, common.Ptr(explicitFsGroup), res.Job.Spec.Template.Spec.Containers[0].SecurityContext.RunAsGroup)
	}
}

func TestProcessShellDisableFsGroupDefaulting(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Pod: &testworkflowsv1.PodConfig{
					DisableFsGroupDefaulting: common.Ptr(true),
				},
			},
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Run: &testworkflowsv1.StepRun{Shell: common.Ptr("shell-test")}}},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})

	assert.NoError(t, err)
	if assert.NotNil(t, res.Job.Spec.Template.Spec.SecurityContext) {
		assert.Nil(t, res.Job.Spec.Template.Spec.SecurityContext.FSGroup)
	}
	if assert.Len(t, res.Job.Spec.Template.Spec.Containers, 1) && res.Job.Spec.Template.Spec.Containers[0].SecurityContext != nil {
		assert.Nil(t, res.Job.Spec.Template.Spec.Containers[0].SecurityContext.RunAsGroup)
	}
}

func TestProcessParallelWorkerDisableFsGroupDefaulting(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Pod: &testworkflowsv1.PodConfig{
					DisableFsGroupDefaulting: common.Ptr(true),
				},
			},
			Steps: []testworkflowsv1.Step{{
				Parallel: &testworkflowsv1.StepParallel{
					Steps: []testworkflowsv1.Step{
						{StepOperations: testworkflowsv1.StepOperations{Run: &testworkflowsv1.StepRun{Shell: common.Ptr("shell-test")}}},
					},
				},
			}},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})

	assert.NoError(t, err)
	if assert.NotNil(t, res.Job.Spec.Template.Spec.SecurityContext) {
		assert.Nil(t, res.Job.Spec.Template.Spec.SecurityContext.FSGroup)
	}
	if assert.Len(t, res.Job.Spec.Template.Spec.Containers, 1) && res.Job.Spec.Template.Spec.Containers[0].SecurityContext != nil {
		assert.Nil(t, res.Job.Spec.Template.Spec.Containers[0].SecurityContext.RunAsGroup)
	}
}

func TestProcessParallelWorkerDisableFsGroupDefaultingOverride(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: *(&testworkflowsv1.StepParallel{
			Pod: &testworkflowsv1.PodConfig{
				DisableFsGroupDefaulting: common.Ptr(true),
			},
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Run: &testworkflowsv1.StepRun{Shell: common.Ptr("shell-test")}}},
			},
		}).NewTestWorkflowSpec(),
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})

	assert.NoError(t, err)
	if assert.NotNil(t, res.Job.Spec.Template.Spec.SecurityContext) {
		assert.Nil(t, res.Job.Spec.Template.Spec.SecurityContext.FSGroup)
	}
	if assert.Len(t, res.Job.Spec.Template.Spec.Containers, 1) && res.Job.Spec.Template.Spec.Containers[0].SecurityContext != nil {
		assert.Nil(t, res.Job.Spec.Template.Spec.Containers[0].SecurityContext.RunAsGroup)
	}
}

func TestProcessConsecutiveAlways(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				System: &testworkflowsv1.TestWorkflowSystem{
					IsolatedContainers: common.Ptr(true),
				},
			},
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Run: &testworkflowsv1.StepRun{Shell: common.Ptr("shell-test")}}},
				{StepMeta: testworkflowsv1.StepMeta{Condition: "always"}, StepOperations: testworkflowsv1.StepOperations{Run: &testworkflowsv1.StepRun{Shell: common.Ptr("shell-test")}}},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})
	sig := res.Signature

	want := lite.NewLiteActionGroups().
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				Setup(false, false, false).
				Declare(constants.RootOperationName, "", "true").
				Declare(sig[0].Ref(), sig[0].Id(), "true", constants.RootOperationName).
				Declare(sig[1].Ref(), sig[1].Id(), "true", constants.RootOperationName).
				Result(constants.RootOperationName, and(sig[0].Ref(), sig[1].Ref())).
				Result("", constants.RootOperationName).
				Start("").
				CurrentStatus("true").
				Start(constants.RootOperationName).
				CurrentStatus(constants.RootOperationName)
		}).Append(func(list lite.LiteActionList) lite.LiteActionList {
		return list.
			MutateContainer(lite.LiteContainerConfig{
				Command: cmd("/.tktw-bin/sh"),
				Args:    cmdShell("shell-test"),
			}).
			Start(sig[0].Ref()).
			Execute(sig[0].Ref(), false, false).
			End(sig[0].Ref()).
			CurrentStatus(and(sig[0].Ref(), constants.RootOperationName))
	}).Append(func(list lite.LiteActionList) lite.LiteActionList {
		return list.
			MutateContainer(lite.LiteContainerConfig{
				Command: cmd("/.tktw-bin/sh"),
				Args:    cmdShell("shell-test"),
			}).
			Start(sig[1].Ref()).
			Execute(sig[1].Ref(), false, false).
			End(sig[1].Ref()).
			End(constants.RootOperationName).
			End("")
	})

	assert.NoError(t, err)
	assert.Equal(t, want, res.LiteActions())
}

func TestProcessNestedCondition(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				System: &testworkflowsv1.TestWorkflowSystem{
					IsolatedContainers: common.Ptr(true),
				},
			},
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Run: &testworkflowsv1.StepRun{Shell: common.Ptr("shell-test")}}},
				{StepMeta: testworkflowsv1.StepMeta{Condition: "always"}, Steps: []testworkflowsv1.Step{
					{StepOperations: testworkflowsv1.StepOperations{Run: &testworkflowsv1.StepRun{Shell: common.Ptr("shell-test")}}},
				}},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})
	sig := res.Signature

	want := lite.NewLiteActionGroups().
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				Setup(false, false, false).
				Declare(constants.RootOperationName, "", "true").
				Declare(sig[0].Ref(), sig[0].Id(), "true", constants.RootOperationName).
				Declare(sig[1].Ref(), sig[1].Id(), sig[0].Ref(), constants.RootOperationName).
				Result(constants.RootOperationName, and(sig[0].Ref(), sig[1].Ref())).
				Result("", constants.RootOperationName).
				Start("").
				CurrentStatus("true").
				Start(constants.RootOperationName).
				CurrentStatus(constants.RootOperationName)
		}).Append(func(list lite.LiteActionList) lite.LiteActionList {
		return list.
			MutateContainer(lite.LiteContainerConfig{
				Command: cmd("/.tktw-bin/sh"),
				Args:    cmdShell("shell-test"),
			}).
			Start(sig[0].Ref()).
			Execute(sig[0].Ref(), false, false).
			End(sig[0].Ref()).
			CurrentStatus(and(sig[0].Ref(), constants.RootOperationName))
	}).Append(func(list lite.LiteActionList) lite.LiteActionList {
		return list.
			MutateContainer(lite.LiteContainerConfig{
				Command: cmd("/.tktw-bin/sh"),
				Args:    cmdShell("shell-test"),
			}).
			Start(sig[1].Ref()).
			Execute(sig[1].Ref(), false, false).
			End(sig[1].Ref()).
			End(constants.RootOperationName).
			End("")
	})

	assert.NoError(t, err)
	assert.Equal(t, want, res.LiteActions())
}

func TestProcessConditionWithMultipleOperations(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				System: &testworkflowsv1.TestWorkflowSystem{
					IsolatedContainers: common.Ptr(true),
				},
			},
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Run: &testworkflowsv1.StepRun{Shell: common.Ptr("shell-test")}}},
				{StepMeta: testworkflowsv1.StepMeta{Condition: "always"}, StepOperations: testworkflowsv1.StepOperations{
					Run:   &testworkflowsv1.StepRun{Shell: common.Ptr("shell-test")},
					Shell: "shell-test-2",
				}},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})
	sig := res.Signature
	virtual := res.FullSignature[1]

	want := lite.NewLiteActionGroups().
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				Setup(false, false, false).
				Declare(constants.RootOperationName, "", "true").
				Declare(sig[0].Ref(), sig[0].Id(), "true", constants.RootOperationName).
				Declare(virtual.Ref(), virtual.Id(), "true", constants.RootOperationName).
				Declare(sig[1].Ref(), sig[1].Id(), "true", constants.RootOperationName, virtual.Ref()).
				Declare(sig[2].Ref(), sig[2].Id(), "true", constants.RootOperationName, virtual.Ref()).
				Result(virtual.Ref(), and(sig[1].Ref(), sig[2].Ref())).
				Result(constants.RootOperationName, and(sig[0].Ref(), virtual.Ref())).
				Result("", constants.RootOperationName).
				Start("").
				CurrentStatus("true").
				Start(constants.RootOperationName).
				CurrentStatus(constants.RootOperationName)
		}).Append(func(list lite.LiteActionList) lite.LiteActionList {
		return list.
			MutateContainer(lite.LiteContainerConfig{
				Command: cmd("/.tktw-bin/sh"),
				Args:    cmdShell("shell-test"),
			}).
			Start(sig[0].Ref()).
			Execute(sig[0].Ref(), false, false).
			End(sig[0].Ref()).
			CurrentStatus(and(sig[0].Ref(), constants.RootOperationName)).
			Start(virtual.Ref()).
			CurrentStatus(and(virtual.Ref(), sig[0].Ref(), constants.RootOperationName))
	}).Append(func(list lite.LiteActionList) lite.LiteActionList {
		return list.
			MutateContainer(lite.LiteContainerConfig{
				Command: cmd("/.tktw-bin/sh"),
				Args:    cmdShell("shell-test"),
			}).
			Start(sig[1].Ref()).
			Execute(sig[1].Ref(), false, false).
			End(sig[1].Ref()).
			CurrentStatus(and(sig[1].Ref(), virtual.Ref(), sig[0].Ref(), constants.RootOperationName))

	}).Append(func(list lite.LiteActionList) lite.LiteActionList {
		return list.
			MutateContainer(lite.LiteContainerConfig{
				Command: cmd("/.tktw-bin/sh"),
				Args:    cmdShell("shell-test-2"),
			}).
			Start(sig[2].Ref()).
			Execute(sig[2].Ref(), false, false).
			End(sig[2].Ref()).
			End(virtual.Ref()).
			End(constants.RootOperationName).
			End("")
	})

	assert.NoError(t, err)
	assert.Equal(t, want, res.LiteActions())
}

func TestProcessNamedGroupWithSkippedSteps(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				System: &testworkflowsv1.TestWorkflowSystem{
					IsolatedContainers: common.Ptr(true),
				},
			},
			Steps: []testworkflowsv1.Step{
				{StepMeta: testworkflowsv1.StepMeta{Name: "test-group", Condition: "always"}, Steps: []testworkflowsv1.Step{
					{StepMeta: testworkflowsv1.StepMeta{Condition: "never"}, StepOperations: testworkflowsv1.StepOperations{Shell: "shell-test-1"}},
					{StepMeta: testworkflowsv1.StepMeta{Condition: "never"}, StepOperations: testworkflowsv1.StepOperations{Shell: "shell-test-2"}},
				}},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})
	sig := res.Signature

	want := lite.NewLiteActionGroups().
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				// configure
				Setup(false, false, false).
				Declare(constants.RootOperationName, "", "true").
				Declare(sig[0].Ref(), sig[0].Id(), "true", constants.RootOperationName).
				Declare(sig[0].Children()[0].Ref(), sig[0].Children()[0].Id(), "false").
				Declare(sig[0].Children()[1].Ref(), sig[0].Children()[1].Id(), "false").
				Result(sig[0].Ref(), "true").
				Result(constants.RootOperationName, sig[0].Ref()).
				Result("", constants.RootOperationName).
				Start("").
				CurrentStatus("true").
				Start(constants.RootOperationName).
				CurrentStatus(constants.RootOperationName).

				// start the group
				Start(sig[0].Ref()).
				CurrentStatus(and(sig[0].Ref(), constants.RootOperationName)).

				// void operations
				Start(sig[0].Children()[0].Ref()).
				End(sig[0].Children()[0].Ref()).
				CurrentStatus(and(sig[0].Ref(), constants.RootOperationName)).
				Start(sig[0].Children()[1].Ref()).
				End(sig[0].Children()[1].Ref()).

				// finish all
				End(sig[0].Ref()).
				End(constants.RootOperationName).
				End("")
		})

	assert.NoError(t, err)
	assert.Equal(t, want, res.LiteActions())
}

func TestProcess_ConditionAlways(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{StepOperations: testworkflowsv1.StepOperations{Shell: "test-command-1"}},
				{
					StepMeta: testworkflowsv1.StepMeta{Condition: "always"},
					StepOperations: testworkflowsv1.StepOperations{
						Run: &testworkflowsv1.StepRun{
							ContainerConfig: testworkflowsv1.ContainerConfig{
								Env: []testworkflowsv1.EnvVar{
									{EnvVar: corev1.EnvVar{Name: "result", Value: "{{passed}}"}},
								},
							},
							Shell: common.Ptr("echo $result"),
						},
					},
				},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})
	sig := res.Signature

	want := lite.NewLiteActionGroups().
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				// configure
				Setup(false, false, false).
				Declare(constants.RootOperationName, "", "true").
				Declare(sig[0].Ref(), sig[0].Id(), "true", constants.RootOperationName).
				Declare(sig[1].Ref(), sig[1].Id(), "true", constants.RootOperationName).
				Result(constants.RootOperationName, and(sig[0].Ref(), sig[1].Ref())).
				Result("", constants.RootOperationName).

				// initialize
				Start("").
				CurrentStatus("true").
				Start(constants.RootOperationName).
				CurrentStatus(constants.RootOperationName).

				// start first container
				MutateContainer(lite.LiteContainerConfig{
					Command: cmd("/.tktw-bin/sh"),
					Args:    cmdShell("test-command-1"),
				}).
				Start(sig[0].Ref()).
				Execute(sig[0].Ref(), false, false).
				End(sig[0].Ref()).
				CurrentStatus(and(sig[0].Ref(), constants.RootOperationName))
		}).
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				MutateContainer(lite.LiteContainerConfig{
					Command: cmd("/.tktw-bin/sh"),
					Args:    cmdShell("echo $result"),
				}).
				Start(sig[1].Ref()).
				Execute(sig[1].Ref(), false, false).
				End(sig[1].Ref()).
				End(constants.RootOperationName).
				End("")
		})

	assert.NoError(t, err)
	assert.Equal(t, want, res.LiteActions())
}

func TestProcess_PureShellAtTheEnd(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{
					StepMeta: testworkflowsv1.StepMeta{Pure: common.Ptr(true)},
					StepDefaults: testworkflowsv1.StepDefaults{Container: &testworkflowsv1.ContainerConfig{
						Image: "custom-image:1.2.3",
					}},
					StepOperations: testworkflowsv1.StepOperations{Shell: "test-command-1"},
				},
				{
					StepMeta:       testworkflowsv1.StepMeta{Pure: common.Ptr(true)},
					StepOperations: testworkflowsv1.StepOperations{Shell: "test-command-2"},
				},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})
	sig := res.Signature

	want := lite.NewLiteActionGroups().
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				// configure
				Setup(true, false, true).
				Declare(constants.RootOperationName, "", "true").
				Declare(sig[0].Ref(), sig[0].Id(), "true", constants.RootOperationName).
				Declare(sig[1].Ref(), sig[1].Id(), sig[0].Ref(), constants.RootOperationName).
				Result(constants.RootOperationName, and(sig[0].Ref(), sig[1].Ref())).
				Result("", constants.RootOperationName).

				// initialize
				Start("").
				CurrentStatus("true").
				Start(constants.RootOperationName).
				CurrentStatus(constants.RootOperationName)
		}).
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				// start first container
				MutateContainer(lite.LiteContainerConfig{
					Command: cmd("/.tktw/bin/sh"),
					Args:    cmdShell("test-command-1"),
				}).
				Start(sig[0].Ref()).
				Execute(sig[0].Ref(), false, true).
				End(sig[0].Ref()).
				CurrentStatus(and(sig[0].Ref(), constants.RootOperationName)).
				MutateContainer(lite.LiteContainerConfig{
					Command: cmd("/.tktw/bin/sh"),
					Args:    cmdShell("test-command-2"),
				}).
				Start(sig[1].Ref()).
				Execute(sig[1].Ref(), false, true).
				End(sig[1].Ref()).
				End(constants.RootOperationName).
				End("")
		})

	assert.NoError(t, err)
	assert.Equal(t, want, res.LiteActions())
}

func TestProcess_MergingActions(t *testing.T) {
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			Steps: []testworkflowsv1.Step{
				{
					StepOperations: testworkflowsv1.StepOperations{Delay: "1s"},
				},
				{
					StepDefaults: testworkflowsv1.StepDefaults{Container: &testworkflowsv1.ContainerConfig{
						Image: "custom-image:1.2.3",
					}},
					StepOperations: testworkflowsv1.StepOperations{Shell: "test-command"},
				},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})
	sig := res.Signature

	wantActions := lite.NewLiteActionGroups().
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				// configure
				Setup(true, false, true).
				Declare(constants.RootOperationName, "", "true").
				Declare(sig[0].Ref(), sig[0].Id(), "true", constants.RootOperationName).
				Declare(sig[1].Ref(), sig[1].Id(), sig[0].Ref(), constants.RootOperationName).
				Result(constants.RootOperationName, and(sig[0].Ref(), sig[1].Ref())).
				Result("", constants.RootOperationName).

				// initialize
				Start("").
				CurrentStatus("true").
				Start(constants.RootOperationName).
				CurrentStatus(constants.RootOperationName)
		}).
		Append(func(list lite.LiteActionList) lite.LiteActionList {
			return list.
				// start first container
				MutateContainer(lite.LiteContainerConfig{
					Command: cmd("sleep"),
					Args:    cmd("1"),
				}).
				Start(sig[0].Ref()).
				Execute(sig[0].Ref(), false, true).
				End(sig[0].Ref()).
				CurrentStatus(and(sig[0].Ref(), constants.RootOperationName)).
				MutateContainer(lite.LiteContainerConfig{
					Command: cmd("/.tktw/bin/sh"),
					Args:    cmdShell("test-command"),
				}).
				Start(sig[1].Ref()).
				Execute(sig[1].Ref(), false, false).
				End(sig[1].Ref()).
				End(constants.RootOperationName).
				End("")
		})

	assert.NoError(t, err)
	assert.Equal(t, wantActions, res.LiteActions())
	assert.Equal(t, res.Job.Spec.Template.Spec.Containers[0].Image, "custom-image:1.2.3")
}

func TestProcess_ConditionWithArtifacts(t *testing.T) {
	// Regression test: when a step has a condition (env.TEST) and artifacts,
	// the group must not evaluate the condition before the Container transition
	// that loads scoped env vars. The group should have condition "true" and
	// children should carry the actual condition.
	wf := &testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Container: &testworkflowsv1.ContainerConfig{
					Env: []testworkflowsv1.EnvVar{
						{EnvVar: corev1.EnvVar{Name: "TEST", Value: "true"}},
					},
				},
			},
			Steps: []testworkflowsv1.Step{
				{
					StepMeta: testworkflowsv1.StepMeta{Condition: "env.TEST"},
					StepOperations: testworkflowsv1.StepOperations{
						Shell: `echo "test"`,
						Artifacts: &testworkflowsv1.StepArtifacts{
							Paths: []string{"*.xml"},
						},
					},
				},
			},
		},
	}

	res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig})
	assert.NoError(t, err)

	// Find the Declare actions to verify conditions
	actions := res.LiteActions()
	var declares []lite.ActionDeclare
	for _, group := range actions {
		for _, a := range group {
			if a.Declare != nil {
				declares = append(declares, *a.Declare)
			}
		}
	}

	// There should be 4 declares: root, group, shell, artifacts
	assert.Len(t, declares, 4)

	// Root condition should be "true"
	assert.Equal(t, "true", declares[0].Condition, "root should have condition 'true'")
	assert.Equal(t, constants.RootOperationName, declares[0].Ref)

	// Group condition should be "true" (not "env.TEST") so it starts
	// before Container transition loads env vars
	groupRef := declares[1].Ref
	assert.Equal(t, "true", declares[1].Condition, "group should have condition 'true', not the step condition")

	// Shell condition should contain "env.TEST" (evaluated after Container transition)
	assert.Contains(t, declares[2].Condition, "env.TEST", "shell should have env.TEST condition")
	assert.Contains(t, declares[2].Parents, groupRef, "shell should be child of group")

	// Artifacts condition should also contain "env.TEST"
	assert.Contains(t, declares[3].Condition, "env.TEST", "artifacts should have env.TEST condition")
	assert.Contains(t, declares[3].Parents, groupRef, "artifacts should be child of group")

	// Verify the ordering: group Start must come before Container transitions,
	// and Container transitions must come before child Starts
	var foundGroupStart, foundContainer, foundChildStart bool
	for _, group := range actions {
		for _, a := range group {
			if a.Start != nil && *a.Start == groupRef {
				foundGroupStart = true
				assert.False(t, foundContainer, "group Start should come before any Container transition")
			}
			if a.Container != nil && foundGroupStart && !foundChildStart {
				foundContainer = true
			}
			if a.Start != nil && *a.Start == declares[2].Ref {
				foundChildStart = true
				assert.True(t, foundContainer, "child Start should come after Container transition")
			}
		}
	}
	assert.True(t, foundGroupStart, "should find group Start")
	assert.True(t, foundContainer, "should find Container transition")
	assert.True(t, foundChildStart, "should find child Start")
}

func TestProcessor_Bundle(t *testing.T) {
	tests := []struct {
		name           string
		timeouts       *testworkflowsv1.TestWorkflowTimeouts
		wantAnnotation string
		wantErr        string
	}{
		{
			name:           "writes the initialization timeout into the pod annotations",
			timeouts:       &testworkflowsv1.TestWorkflowTimeouts{Initialization: "90s"},
			wantAnnotation: "1m30s",
		},
		{
			name:           "resolves an expression before the validation",
			timeouts:       &testworkflowsv1.TestWorkflowTimeouts{Initialization: `{{ "1m" + "30s" }}`},
			wantAnnotation: "1m30s",
		},
		{
			name:     "writes no annotation without an initialization timeout",
			timeouts: &testworkflowsv1.TestWorkflowTimeouts{Queue: "5m"},
		},
		{
			name:     "rejects a value that is not a duration",
			timeouts: &testworkflowsv1.TestWorkflowTimeouts{Initialization: "soon"},
			wantErr:  `timeouts.initialization: "soon" is not a positive duration`,
		},
		{
			name:     "rejects a zero duration",
			timeouts: &testworkflowsv1.TestWorkflowTimeouts{Initialization: "0s"},
			wantErr:  `timeouts.initialization: "0s" is not a positive duration`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wf := &testworkflowsv1.TestWorkflow{
				Spec: testworkflowsv1.TestWorkflowSpec{
					TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{Timeouts: tt.timeouts},
					Steps: []testworkflowsv1.Step{
						{StepOperations: testworkflowsv1.StepOperations{Shell: "shell-test"}},
					},
				},
			}

			res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig, ScheduledAt: dummyTime})

			if tt.wantErr != "" {
				assert.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			annotation, ok := res.Job.Spec.Template.Annotations[constants.InitializationTimeoutAnnotation]
			assert.Equal(t, tt.wantAnnotation != "", ok)
			assert.Equal(t, tt.wantAnnotation, annotation)
		})
	}
}

// TestProcessor_Bundle_GivesEveryStageAnId compiles real workflow shapes, so a stage that a later
// change adds after the id pass fails here. Only the stage that runs the operation of a group can
// repeat the id of the group, because that stage writes the outputs of the step.
func TestProcessor_Bundle_GivesEveryStageAnId(t *testing.T) {
	tests := []struct {
		name string
		spec string
	}{
		{name: "unnamed steps", spec: `
steps:
- shell: echo a
- shell: echo b
- run: {shell: echo c}`},
		{name: "a step with an operation and artifacts", spec: `
steps:
- name: Build
  shell: echo a
  artifacts: {paths: [report.txt]}`},
		{name: "nested groups with a timeout, a retry and a pause", spec: `
steps:
- name: Outer
  timeout: 1m
  steps:
  - name: Inner
    paused: true
    steps:
    - shell: echo a
      retry: {count: 2}
    - shell: echo b
  - shell: echo c`},
		{name: "setup and after steps with a condition and an optional step", spec: `
setup:
- shell: echo setup
steps:
- shell: exit 1
  optional: true
after:
- condition: always
  shell: echo after`},
		{name: "an explicit id that a generated id must avoid", spec: `
steps:
- shell: echo a
- id: run_shell_command
  shell: echo b`},
		{name: "a parallel step and services", spec: `
services:
  db:
    image: postgres:16
steps:
- name: Workers
  parallel:
    count: 2
    shell: echo worker`},
		{name: "content from Git", spec: `
content:
  git: {uri: "https://github.com/kubeshop/testkube"}
steps:
- shell: ls`},
		{name: "a long name inside nested groups", spec: `
steps:
- name: ` + strings.Repeat("Long ", 30) + `
  steps:
  - name: ` + strings.Repeat("Name ", 30) + `
    shell: echo a
    artifacts: {paths: [report.txt]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wf := &testworkflowsv1.TestWorkflow{}
			require.NoError(t, yaml.UnmarshalStrict([]byte("container: {image: alpine:3.22.0}\n"+tt.spec), &wf.Spec))

			res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig, ScheduledAt: dummyTime})
			require.NoError(t, err)

			assert.Equal(t, []string(nil), stageIdProblems(res.Signature))
		})
	}
}

// stageIdProblems returns each stage of the signature that has no id, a repeated id, or an id that
// is too long for a directory name.
func stageIdProblems(sigs []stage.Signature) []string {
	used := map[string]bool{}
	var problems []string
	var walk func(sigs []stage.Signature, groupId string)
	walk = func(sigs []stage.Signature, groupId string) {
		for i, sig := range sigs {
			switch {
			case sig.Id() == "":
				problems = append(problems, fmt.Sprintf("%s has no id", sig.Ref()))
			case len(sig.Id()) > 255:
				problems = append(problems, fmt.Sprintf("%s has an id of %d characters", sig.Ref(), len(sig.Id())))
			case used[sig.Id()] && (i != 0 || sig.Id() != groupId):
				problems = append(problems, fmt.Sprintf("%s repeats the id %s", sig.Ref(), sig.Id()))
			}
			used[sig.Id()] = true
			walk(sig.Children(), sig.Id())
		}
	}
	walk(sigs, "")
	return problems
}

func TestProcess_ConditionWithOrIsJoinedAsWhole(t *testing.T) {
	const branchOrForce = `env.BRANCH == "main" || env.FORCE == "1"`

	conditionOf := func(t *testing.T, step testworkflowsv1.Step, name string) string {
		wf := &testworkflowsv1.TestWorkflow{Spec: testworkflowsv1.TestWorkflowSpec{Steps: []testworkflowsv1.Step{step}}}
		res, err := proc.Bundle(context.Background(), wf, testworkflowprocessor.BundleOptions{Config: testConfig, ScheduledAt: dummyTime})
		require.NoError(t, err)

		var ref string
		for _, sig := range stage.MapSignatureToSequence(res.Signature) {
			if sig.Name() == name {
				ref = sig.Ref()
			}
		}
		for _, group := range res.LiteActions() {
			for _, action := range group {
				if action.Declare != nil && action.Declare.Ref == ref {
					return action.Declare.Condition
				}
			}
		}
		require.Failf(t, "no condition", "step %q", name)
		return ""
	}

	t.Run("nested step with its own condition", func(t *testing.T) {
		condition := conditionOf(t, testworkflowsv1.Step{
			StepMeta: testworkflowsv1.StepMeta{Name: "deploy", Condition: branchOrForce},
			Steps: []testworkflowsv1.Step{
				{StepMeta: testworkflowsv1.StepMeta{Name: "migrate", Condition: `env.DRY_RUN == "false" || env.DRY_RUN == ""`}, StepOperations: testworkflowsv1.StepOperations{Shell: "migrate"}},
				{StepMeta: testworkflowsv1.StepMeta{Name: "report"}, StepOperations: testworkflowsv1.StepOperations{Shell: "report"}},
			},
		}, "migrate")

		for _, tt := range []struct {
			branch, force, dryRun string
			want                  bool
		}{
			{branch: "main", dryRun: "true", want: false},
			{branch: "main", dryRun: "false", want: true},
			{branch: "dev", force: "1", dryRun: "true", want: false},
			{branch: "dev", force: "1", dryRun: "false", want: true},
			{branch: "dev", dryRun: "false", want: false},
			{branch: "dev", want: false},
		} {
			env := expressions.NewMachine().RegisterMap("env", map[string]any{"BRANCH": tt.branch, "FORCE": tt.force, "DRY_RUN": tt.dryRun})
			got, resolved, err := expressions.EvalBoolean(condition, env)
			require.NoError(t, err)
			require.True(t, resolved, condition)
			assert.Equal(t, tt.want, got, "%s with %+v", condition, tt)
		}
	})

	t.Run("nested step after a failed one", func(t *testing.T) {
		condition := conditionOf(t, testworkflowsv1.Step{
			StepMeta: testworkflowsv1.StepMeta{Name: "deploy", Condition: branchOrForce},
			Steps: []testworkflowsv1.Step{
				{StepMeta: testworkflowsv1.StepMeta{Name: "migrate"}, StepOperations: testworkflowsv1.StepOperations{Shell: "migrate"}},
				{StepMeta: testworkflowsv1.StepMeta{Name: "report"}, StepOperations: testworkflowsv1.StepOperations{Shell: "report"}},
			},
		}, "report")

		for _, passed := range []bool{true, false} {
			machine := expressions.NewMachine().
				RegisterMap("env", map[string]any{"BRANCH": "main", "FORCE": ""}).
				RegisterAccessor(func(name string) (any, bool) { return passed, name[0] == 'r' })
			got, resolved, err := expressions.EvalBoolean(condition, machine)
			require.NoError(t, err)
			require.True(t, resolved, condition)
			assert.Equal(t, passed, got, condition)
		}
	})
}
