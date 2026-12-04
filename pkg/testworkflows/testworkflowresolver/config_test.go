// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//     https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package testworkflowresolver

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/expressions"
)

func TestApplyConfigTestWorkflow(t *testing.T) {
	cfg := map[string]testworkflowsv1.ConfigValue{
		"foo":    "30",
		"bar":    "some value",
		"baz":    "some {{ 30 }} value",
		"foobar": "some {{ unknown(300) }} value",
	}
	want := &testworkflowsv1.TestWorkflow{
		Description: "{{some description here }}",
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Pod: &testworkflowsv1.PodConfig{
					ServiceAccountName: "abra 30",
					Labels: map[string]string{
						"some value-key": "some 30 value",
						"other":          "{{value}}",
					},
				},
			},
			Steps: []testworkflowsv1.Step{
				{
					StepDefaults: testworkflowsv1.StepDefaults{
						Container: &testworkflowsv1.ContainerConfig{
							WorkingDir: common.Ptr("some {{unknown(300)}} value {{another(500)}}"),
						},
					},
				},
			},
		},
	}
	got, err := ApplyWorkflowConfig(&testworkflowsv1.TestWorkflow{
		Description: "{{some description here }}",
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Pod: &testworkflowsv1.PodConfig{
					ServiceAccountName: "abra {{config.foo}}",
					Labels: map[string]string{
						"{{config.bar}}-key": "{{config.baz}}",
						"other":              "{{value}}",
					},
				},
			},
			Steps: []testworkflowsv1.Step{
				{
					StepDefaults: testworkflowsv1.StepDefaults{
						Container: &testworkflowsv1.ContainerConfig{
							WorkingDir: common.Ptr("{{config.foobar}} {{another(500)}}"),
						},
					},
				},
			},
		},
	}, cfg, nil)

	assert.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestApplyMissingConfig(t *testing.T) {
	cfg := map[string]testworkflowsv1.ConfigValue{
		"foo":    "30",
		"bar":    "some value",
		"foobar": "some {{ unknown(300) }} value",
	}
	_, err := ApplyWorkflowConfig(&testworkflowsv1.TestWorkflow{
		Description: "{{some description here }}",
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Pod: &testworkflowsv1.PodConfig{
					ServiceAccountName: "abra {{config.foo}}",
					Labels: map[string]string{
						"{{config.bar}}-key": "{{config.baz}}",
					},
				},
			},
			Steps: []testworkflowsv1.Step{
				{
					StepDefaults: testworkflowsv1.StepDefaults{
						Container: &testworkflowsv1.ContainerConfig{
							WorkingDir: common.Ptr("{{config.foobar}} {{another(500)}}"),
						},
					},
				},
			},
		},
	}, cfg, nil)

	assert.EqualError(t, err, `the config value "baz" is not set`)
	assert.ErrorIs(t, err, expressions.ErrUnknownVariable)
}

func TestApplyConfigJobNamespace(t *testing.T) {
	schema := map[string]testworkflowsv1.ParameterSchema{
		"namespace": {Type: testworkflowsv1.ParameterTypeString},
	}
	tests := []struct {
		name      string
		cfg       map[string]testworkflowsv1.ConfigValue
		namespace string
		want      string
		wantErr   string
	}{
		{
			name:      "a config expression in job.namespace resolves to the config value",
			cfg:       map[string]testworkflowsv1.ConfigValue{"namespace": "ephemeral-test"},
			namespace: "{{ config.namespace }}",
			want:      "ephemeral-test",
		},
		{
			name:      "a static job.namespace stays as it is",
			namespace: "ephemeral-test",
			want:      "ephemeral-test",
		},
		{
			name:      "a config value that nothing sets gives the config error",
			cfg:       map[string]testworkflowsv1.ConfigValue{},
			namespace: "{{ config.namespace }}",
			wantErr:   `the config value "namespace" is not set`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ApplyWorkflowConfig(&testworkflowsv1.TestWorkflow{
				Spec: testworkflowsv1.TestWorkflowSpec{
					TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
						Config: schema,
						Job:    &testworkflowsv1.JobConfig{Namespace: tt.namespace},
					},
				},
			}, tt.cfg, nil)

			if tt.wantErr != "" {
				assert.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got.Spec.Job.Namespace)
		})
	}
}

func TestApplyConfigDefaults(t *testing.T) {
	cfg := map[string]testworkflowsv1.ConfigValue{
		"foo":    "30",
		"bar":    "some value",
		"foobar": "some {{ unknown(300) }} value",
	}
	want := &testworkflowsv1.TestWorkflow{
		Description: "{{some description here }}",
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Config: map[string]testworkflowsv1.ParameterSchema{
					"baz": {Default: testworkflowsv1.NewConfigValue("something")},
				},
				Pod: &testworkflowsv1.PodConfig{
					ServiceAccountName: "abra 30",
					Labels: map[string]string{
						"some value-key": "something",
					},
				},
			},
			Steps: []testworkflowsv1.Step{
				{
					StepDefaults: testworkflowsv1.StepDefaults{
						Container: &testworkflowsv1.ContainerConfig{
							WorkingDir: common.Ptr("some {{unknown(300)}} value {{another(500)}}"),
						},
					},
				},
			},
		},
	}
	got, err := ApplyWorkflowConfig(&testworkflowsv1.TestWorkflow{
		Description: "{{some description here }}",
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Config: map[string]testworkflowsv1.ParameterSchema{
					"baz": {Default: testworkflowsv1.NewConfigValue("something")},
				},
				Pod: &testworkflowsv1.PodConfig{
					ServiceAccountName: "abra {{config.foo}}",
					Labels: map[string]string{
						"{{config.bar}}-key": "{{config.baz}}",
					},
				},
			},
			Steps: []testworkflowsv1.Step{
				{
					StepDefaults: testworkflowsv1.StepDefaults{
						Container: &testworkflowsv1.ContainerConfig{
							WorkingDir: common.Ptr("{{config.foobar}} {{another(500)}}"),
						},
					},
				},
			},
		},
	}, cfg, nil)

	assert.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestInvalidInteger(t *testing.T) {
	cfg := map[string]testworkflowsv1.ConfigValue{
		"foo": "some value",
	}
	_, err := ApplyWorkflowConfig(&testworkflowsv1.TestWorkflow{
		Description: "{{some description here }}",
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Config: map[string]testworkflowsv1.ParameterSchema{
					"foo": {Type: testworkflowsv1.ParameterTypeInteger},
				},
				Pod: &testworkflowsv1.PodConfig{
					ServiceAccountName: "{{config.foo}}",
				},
			},
		},
	}, cfg, nil)

	assert.Error(t, err)
	assert.Contains(t, err.Error(), "config.foo: error")
	assert.Contains(t, err.Error(), "error while converting value to number")
}

func TestApplyConfigTestWorkflowTemplate(t *testing.T) {
	cfg := map[string]testworkflowsv1.ConfigValue{
		"foo":    "30",
		"bar":    "some value",
		"baz":    "some {{ 30 }} value",
		"foobar": "some {{ unknown(300) }} value",
	}
	want := &testworkflowsv1.TestWorkflowTemplate{
		Description: "{{some description here }}",
		Spec: testworkflowsv1.TestWorkflowTemplateSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Pod: &testworkflowsv1.PodConfig{
					ServiceAccountName: "abra 30",
					Labels: map[string]string{
						"some value-key": "some 30 value",
					},
				},
			},
			Steps: []testworkflowsv1.IndependentStep{
				{
					StepDefaults: testworkflowsv1.StepDefaults{
						Container: &testworkflowsv1.ContainerConfig{
							WorkingDir: common.Ptr("some {{unknown(300)}} value {{another(500)}}"),
						},
					},
				},
			},
		},
	}
	got, err := ApplyWorkflowTemplateConfig(&testworkflowsv1.TestWorkflowTemplate{
		Description: "{{some description here }}",
		Spec: testworkflowsv1.TestWorkflowTemplateSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Pod: &testworkflowsv1.PodConfig{
					ServiceAccountName: "abra {{config.foo}}",
					Labels: map[string]string{
						"{{config.bar}}-key": "{{config.baz}}",
					},
				},
			},
			Steps: []testworkflowsv1.IndependentStep{
				{
					StepDefaults: testworkflowsv1.StepDefaults{
						Container: &testworkflowsv1.ContainerConfig{
							WorkingDir: common.Ptr("{{config.foobar}} {{another(500)}}"),
						},
					},
				},
			},
		},
	}, cfg, nil)

	assert.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestApplyConfigTestWorkflowTemplateIntegerSecurityContext(t *testing.T) {
	got, err := ApplyWorkflowTemplateConfig(&testworkflowsv1.TestWorkflowTemplate{
		Spec: testworkflowsv1.TestWorkflowTemplateSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Config: map[string]testworkflowsv1.ParameterSchema{
					"runAsUser": {
						Type:    testworkflowsv1.ParameterTypeInteger,
						Default: testworkflowsv1.NewConfigValue("65532"),
					},
					"runAsGroup": {
						Type:    testworkflowsv1.ParameterTypeInteger,
						Default: testworkflowsv1.NewConfigValue("65532"),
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
	}, nil, nil)

	assert.NoError(t, err)
	runAsUser, err := testworkflowsv1.ResolveWorkflowInt64("container.securityContext.runAsUser", got.Spec.Container.SecurityContext.RunAsUser)
	assert.NoError(t, err)
	assert.Equal(t, int64(65532), *runAsUser)

	runAsGroup, err := testworkflowsv1.ResolveWorkflowInt64("container.securityContext.runAsGroup", got.Spec.Container.SecurityContext.RunAsGroup)
	assert.NoError(t, err)
	assert.Equal(t, int64(65532), *runAsGroup)

	fsGroup, err := testworkflowsv1.ResolveWorkflowInt64("pod.securityContext.fsGroup", got.Spec.Pod.SecurityContext.FSGroup)
	assert.NoError(t, err)
	assert.Equal(t, int64(65532), *fsGroup)
}

func TestApplyConfigNumberKeepsFraction(t *testing.T) {
	got, err := ApplyWorkflowConfig(&testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Config: map[string]testworkflowsv1.ParameterSchema{
					"ratio":   {Type: testworkflowsv1.ParameterTypeNumber},
					"timeout": {Type: testworkflowsv1.ParameterTypeNumber, Default: common.Ptr(testworkflowsv1.ConfigValue("2.75"))},
				},
				Pod: &testworkflowsv1.PodConfig{
					ServiceAccountName: "{{config.ratio}} {{config.timeout}} {{config.ratio * 2}}",
				},
			},
		},
	}, map[string]testworkflowsv1.ConfigValue{"ratio": "1.5"}, nil)

	assert.NoError(t, err)
	assert.Equal(t, "1.5 2.75 3", got.Spec.Pod.ServiceAccountName)
}

func TestApplyConfigIntegerKeepsEveryDigit(t *testing.T) {
	got, err := ApplyWorkflowConfig(&testworkflowsv1.TestWorkflow{
		Spec: testworkflowsv1.TestWorkflowSpec{
			TestWorkflowSpecBase: testworkflowsv1.TestWorkflowSpecBase{
				Config: map[string]testworkflowsv1.ParameterSchema{
					"since": {Type: testworkflowsv1.ParameterTypeInteger},
					"seed":  {Type: testworkflowsv1.ParameterTypeInteger, Default: common.Ptr(testworkflowsv1.ConfigValue("9007199254740993"))},
				},
				Pod: &testworkflowsv1.PodConfig{
					ServiceAccountName: "{{config.since}} {{config.seed}}",
				},
			},
		},
	}, map[string]testworkflowsv1.ConfigValue{"since": "1700000000123456789"}, nil)

	assert.NoError(t, err)
	assert.Equal(t, "1700000000123456789 9007199254740993", got.Spec.Pod.ServiceAccountName)
}
