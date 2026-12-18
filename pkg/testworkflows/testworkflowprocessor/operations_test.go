package testworkflowprocessor

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/constants"
)

func TestStubAgent(t *testing.T) {
	tests := []struct {
		name    string
		step    testworkflowsv1.Step
		wantErr error
	}{
		{
			name: "ignores a step with no agent operation",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{Shell: "true"}},
		},
		{
			name: "refuses a step with an agent operation",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Agent: &testworkflowsv1.StepAgent{Name: "failure-triage"},
			}},
			wantErr: constants.ErrOpenSourceAgentOperationIsNotAvailable,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stage, err := StubAgent(nil, nil, nil, tt.step)

			assert.Nil(t, stage)
			assert.ErrorIs(t, err, tt.wantErr)
		})
	}
}

func TestProcessArtifacts_StepResults(t *testing.T) {
	artifacts := func(workingDir string, paths ...string) *testworkflowsv1.StepArtifacts {
		a := &testworkflowsv1.StepArtifacts{Paths: paths}
		if workingDir != "" {
			a.WorkingDir = common.Ptr(workingDir)
		}
		return a
	}
	tests := []struct {
		name           string
		step           testworkflowsv1.Step
		wantArgs       []string
		wantWorkingDir string
		wantErr        string
	}{
		{
			name: "a step with a name uploads from its own results directory",
			step: testworkflowsv1.Step{
				StepMeta:       testworkflowsv1.StepMeta{Name: "Triage"},
				StepOperations: testworkflowsv1.StepOperations{Shell: "echo {{ step.results }}", Artifacts: artifacts("", "{{ step.results }}/*")},
			},
			wantArgs: []string{"{{step.triage.results}}/*"},
		},
		{
			name: "a step with an explicit id uses the id and not the name",
			step: testworkflowsv1.Step{
				StepMeta:       testworkflowsv1.StepMeta{Id: "triage", Name: "The AI Agent reads the log"},
				StepOperations: testworkflowsv1.StepOperations{Shell: "echo {{ step.results }}", Artifacts: artifacts("", "{{ step.results }}/*")},
			},
			wantArgs: []string{"{{step.triage.results}}/*"},
		},
		{
			name: "a step without a name uses the id that the processor gives it",
			step: testworkflowsv1.Step{
				StepOperations: testworkflowsv1.StepOperations{Shell: "echo {{ step.results }}", Artifacts: artifacts("", "{{ step.results }}/*")},
			},
			wantArgs: []string{"{{step.run_shell_command.results}}/*"},
		},
		{
			name: "a step with nested steps uploads from its own results directory",
			step: testworkflowsv1.Step{
				StepMeta: testworkflowsv1.StepMeta{Name: "Outer"},
				Steps: []testworkflowsv1.Step{
					{StepMeta: testworkflowsv1.StepMeta{Name: "Inner"}, StepOperations: testworkflowsv1.StepOperations{Shell: "true"}},
				},
				StepOperations: testworkflowsv1.StepOperations{Artifacts: artifacts("", "{{ step.results }}/*")},
			},
			wantArgs: []string{"{{step.outer.results}}/*"},
		},
		{
			name: "the working directory of the artifacts means the step too",
			step: testworkflowsv1.Step{
				StepMeta:       testworkflowsv1.StepMeta{Name: "Triage"},
				StepOperations: testworkflowsv1.StepOperations{Shell: "true", Artifacts: artifacts("{{ step.results }}", "*")},
			},
			wantArgs:       []string{"*"},
			wantWorkingDir: "step.triage.results",
		},
		{
			name: "a step with only artifacts inside a named step keeps its own step.results",
			step: testworkflowsv1.Step{
				StepMeta: testworkflowsv1.StepMeta{Name: "Outer"},
				Steps: []testworkflowsv1.Step{
					{StepMeta: testworkflowsv1.StepMeta{Name: "Report"}, StepOperations: testworkflowsv1.StepOperations{Artifacts: artifacts("", "{{ step.results }}/*")}},
				},
			},
			wantArgs: []string{"{{step.results}}/*"},
		},
		{
			name: "a step with content.git uploads from the results directory of its shell, not of the clone",
			step: testworkflowsv1.Step{
				StepMeta:       testworkflowsv1.StepMeta{Name: "Triage"},
				StepSource:     testworkflowsv1.StepSource{Content: &testworkflowsv1.Content{Git: &testworkflowsv1.ContentGit{Uri: "https://example.com/repo.git"}}},
				StepOperations: testworkflowsv1.StepOperations{Shell: "echo {{ step.results }}", Artifacts: artifacts("", "{{ step.results }}/*")},
			},
			wantArgs: []string{"{{step.triage_run_shell_command.results}}/*"},
		},
		{
			name: "a step with setup uploads from the results directory of its shell, not of the setup step",
			step: testworkflowsv1.Step{
				StepMeta:       testworkflowsv1.StepMeta{Name: "Triage"},
				Setup:          []testworkflowsv1.Step{{StepOperations: testworkflowsv1.StepOperations{Shell: "true"}}},
				StepOperations: testworkflowsv1.StepOperations{Shell: "echo {{ step.results }}", Artifacts: artifacts("", "{{ step.results }}/*")},
			},
			wantArgs: []string{"{{step.triage_run_shell_command.results}}/*"},
		},
		{
			name: "a step with delay uploads from the results directory of its shell, not of the delay",
			step: testworkflowsv1.Step{
				StepMeta:       testworkflowsv1.StepMeta{Name: "Triage"},
				StepOperations: testworkflowsv1.StepOperations{Delay: "1s", Shell: "echo {{ step.results }}", Artifacts: artifacts("", "{{ step.results }}/*")},
			},
			wantArgs: []string{"{{step.triage_run_shell_command.results}}/*"},
		},
		{
			name: "fails for step.results in the artifacts of a step with run and shell, because each has its own directory",
			step: testworkflowsv1.Step{
				StepMeta: testworkflowsv1.StepMeta{Name: "Triage"},
				StepOperations: testworkflowsv1.StepOperations{
					Run:       &testworkflowsv1.StepRun{ContainerConfig: testworkflowsv1.ContainerConfig{Image: "busybox"}},
					Shell:     "echo {{ step.results }}",
					Artifacts: artifacts("", "{{ step.results }}/*"),
				},
			},
			wantErr: `step.results in the step "triage" is not clear, because the step runs more than one operation`,
		},
		{
			name: "fails for step.results in the artifacts working directory of a step with run and shell",
			step: testworkflowsv1.Step{
				StepMeta: testworkflowsv1.StepMeta{Name: "Triage"},
				StepOperations: testworkflowsv1.StepOperations{
					Run:       &testworkflowsv1.StepRun{ContainerConfig: testworkflowsv1.ContainerConfig{Image: "busybox"}},
					Shell:     "echo {{ step.results }}",
					Artifacts: artifacts("{{ step.results }}", "*"),
				},
			},
			wantErr: `step.results in the step "triage" is not clear, because the step runs more than one operation`,
		},
		{
			name: "starts a step with run and shell that reads step.results only in the environment that the artifacts inherit",
			step: testworkflowsv1.Step{
				StepMeta:     testworkflowsv1.StepMeta{Name: "Triage"},
				StepDefaults: testworkflowsv1.StepDefaults{Container: &testworkflowsv1.ContainerConfig{Env: []testworkflowsv1.EnvVar{{EnvVar: corev1.EnvVar{Name: "RESULTS", Value: "{{ step.results }}"}}}}},
				StepOperations: testworkflowsv1.StepOperations{
					Run:       &testworkflowsv1.StepRun{ContainerConfig: testworkflowsv1.ContainerConfig{Image: "busybox"}},
					Shell:     "echo {{ step.results }}",
					Artifacts: artifacts("", "/data/report.xml"),
				},
			},
			wantArgs: []string{"/data/report.xml"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proc := New(&dummyInspector{}).
				Register(ProcessDelay).
				Register(ProcessContentGit).
				Register(ProcessNestedSetupSteps).
				Register(ProcessRunCommand).
				Register(ProcessShellCommand).
				Register(ProcessNestedSteps).
				Register(ProcessArtifacts)
			workflow := &testworkflowsv1.TestWorkflow{
				Spec: testworkflowsv1.TestWorkflowSpec{Steps: []testworkflowsv1.Step{tt.step}},
			}

			bundle, err := proc.Bundle(context.Background(), workflow, BundleOptions{
				Config: testworkflowconfig.InternalConfig{
					Resource: testworkflowconfig.ResourceConfig{Id: "resource-id", RootId: "resource-root-id"},
				},
			})
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)

			var upload, shell *testworkflowsv1.ContainerConfig
			for _, group := range bundle.Actions() {
				for _, action := range group {
					if action.Container == nil {
						continue
					}
					config := action.Container.Config
					if config.Command != nil && slices.Contains(*config.Command, "artifacts") {
						upload = &config
					} else if config.Args != nil && strings.Contains(strings.Join(*config.Args, " "), "echo") {
						shell = &config
					}
				}
			}
			require.NotNil(t, upload, "the artifacts stage is missing")
			require.NotNil(t, upload.Args)
			assert.Equal(t, tt.wantArgs, *upload.Args)
			if tt.wantWorkingDir != "" {
				require.NotNil(t, upload.WorkingDir)
				assert.Contains(t, *upload.WorkingDir, tt.wantWorkingDir)
			}
			if shell != nil {
				assert.Contains(t, strings.Join(*shell.Args, " "), "{{step.results}}", "the main container of the step must keep step.results")
			}
		})
	}
}
