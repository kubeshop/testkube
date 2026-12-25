// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//	https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package testworkflowprocessor

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/pkg/paralleldata"
	"github.com/kubeshop/testkube/pkg/tcl/expressionstcl"
	"github.com/kubeshop/testkube/pkg/tcl/testworkflowstcl/agentsettings"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/constants"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/stage"
)

func TestProcessAgent(t *testing.T) {
	tests := []struct {
		name string
		step testworkflowsv1.Step
		// wantSpec is the step spec that the toolkit must get. Nil means no stage.
		wantSpec *testworkflowsv1.StepAgent
		wantErr  string
	}{
		{
			name: "ignores a step with no agent operation",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{Shell: "true"}},
		},
		{
			name: "fails when the AI Agent has no name",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Agent: &testworkflowsv1.StepAgent{Prompt: "Find the cause."},
			}},
			wantErr: "no AI Agent name",
		},
		{
			name: "fails when the name of the AI Agent has an expression",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Agent: &testworkflowsv1.StepAgent{Name: "{{ step.pick.outputs.agent }}", Prompt: "Find the cause."},
			}},
			wantErr: "accepts a literal or a config value only",
		},
		{
			name: "gives the toolkit the spec with its expressions not resolved",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Agent: &testworkflowsv1.StepAgent{Name: "failure-triage", Prompt: "Read {{ step.tests.outputs.summary }}."},
			}},
			wantSpec: &testworkflowsv1.StepAgent{Name: "failure-triage", Prompt: "Read {{ step.tests.outputs.summary }}."},
		},
		{
			name: "fails when another operation makes a stage before the agent stage, because that stage takes the ID of the step",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Delay: "1s",
				Shell: "true",
				Agent: &testworkflowsv1.StepAgent{Name: "failure-triage"},
			}},
			wantErr: "agent: an agent step runs only the AI Agent. Move delay, shell to an earlier step",
		},
		{
			name: "fails for a Git checkout before the agent stage",
			step: testworkflowsv1.Step{
				StepSource:     testworkflowsv1.StepSource{Content: &testworkflowsv1.Content{Git: &testworkflowsv1.ContentGit{Uri: "https://github.com/kubeshop/testkube"}}},
				StepOperations: testworkflowsv1.StepOperations{Agent: &testworkflowsv1.StepAgent{Name: "failure-triage"}},
			},
			wantErr: "Move content.git to an earlier step",
		},
		{
			name: "accepts files, which only mount volumes and make no stage",
			step: testworkflowsv1.Step{
				StepSource:     testworkflowsv1.StepSource{Content: &testworkflowsv1.Content{Files: []testworkflowsv1.ContentFile{{Path: "/data/prompt.md", Content: "Find the cause."}}}},
				StepOperations: testworkflowsv1.StepOperations{Agent: &testworkflowsv1.StepAgent{Name: "failure-triage"}},
			},
			wantSpec: &testworkflowsv1.StepAgent{Name: "failure-triage"},
		},
		{
			name: "accepts artifacts, which make a stage after the agent stage",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Agent:     &testworkflowsv1.StepAgent{Name: "failure-triage"},
				Artifacts: &testworkflowsv1.StepArtifacts{Paths: []string{"report.md"}},
			}},
			wantSpec: &testworkflowsv1.StepAgent{Name: "failure-triage"},
		},
		{
			name: "fails for an output name that the init process does not read",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Agent: &testworkflowsv1.StepAgent{Name: "failure-triage", Outputs: map[string]testworkflowsv1.ParameterSchema{"../verdict": {}}},
			}},
			wantErr: `agent: outputs: the output name "../verdict" is not valid`,
		},
		{
			name: "gives the toolkit the model, the reasoning effort and the tool approvals",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Agent: &testworkflowsv1.StepAgent{Name: "failure-triage", Model: "fast-model", Thinking: "low", AutoApprove: []string{"create_issue"}},
			}},
			wantSpec: &testworkflowsv1.StepAgent{Name: "failure-triage", Model: "fast-model", Thinking: "low", AutoApprove: []string{"create_issue"}},
		},
		{
			name: "fails when the model has an expression",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Agent: &testworkflowsv1.StepAgent{Name: "failure-triage", Model: "{{ env.MODEL }}"},
			}},
			wantErr: `agent: model "{{ env.MODEL }}": accepts a literal or a config value only`,
		},
		{
			name: "fails for a reasoning effort that is not in the list",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Agent: &testworkflowsv1.StepAgent{Name: "failure-triage", Thinking: "extreme"},
			}},
			wantErr: `agent: thinking "extreme": use one of none, minimal, low, medium, high, xhigh, max`,
		},
		{
			name: "fails when a tool approval has an expression",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Agent: &testworkflowsv1.StepAgent{Name: "failure-triage", AutoApprove: []string{"{{ step.pick.outputs.tool }}"}},
			}},
			wantErr: `agent: autoApprove "{{ step.pick.outputs.tool }}": accepts a literal or a config value only`,
		},
		{
			name: "fails for a wildcard in a tool approval",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Agent: &testworkflowsv1.StepAgent{Name: "failure-triage", AutoApprove: []string{"create_*"}},
			}},
			wantErr: `agent: autoApprove "create_*": give the exact name of the tool, with no wildcard`,
		},
		{
			name: "fails for an empty tool approval",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Agent: &testworkflowsv1.StepAgent{Name: "failure-triage", AutoApprove: []string{" "}},
			}},
			wantErr: "agent: autoApprove: a tool name is empty",
		},
		{
			name: "fails for a tool approval with spaces around the name, which matches no tool",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Agent: &testworkflowsv1.StepAgent{Name: "failure-triage", AutoApprove: []string{"create_issue "}},
			}},
			wantErr: `agent: autoApprove "create_issue ": remove the spaces around the tool name`,
		},
		{
			name: "fails when the reasoning effort has an expression",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Agent: &testworkflowsv1.StepAgent{Name: "failure-triage", Thinking: "{{ env.EFFORT }}"},
			}},
			wantErr: `agent: thinking "{{ env.EFFORT }}": accepts a literal or a config value only`,
		},
		{
			name: "fails for a tool approval that is in the list twice",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Agent: &testworkflowsv1.StepAgent{Name: "failure-triage", AutoApprove: []string{"create_issue", "create_issue"}},
			}},
			wantErr: `agent: autoApprove "create_issue": the tool is in the list twice`,
		},
		{
			name: "accepts a step with no prompt",
			step: testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{
				Agent: &testworkflowsv1.StepAgent{Name: "failure-triage"},
			}},
			wantSpec: &testworkflowsv1.StepAgent{Name: "failure-triage"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ProcessAgent(nil, testworkflowprocessor.NewIntermediate(""), stage.NewContainer(), tt.step)

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			if tt.wantSpec == nil {
				assert.Nil(t, got)
				return
			}

			containerStage, ok := got.(stage.ContainerStage)
			require.True(t, ok, "the stage runs a container")
			assert.Equal(t, agentsettings.StageCategory, containerStage.Category(), "the dashboard finds the agent step by the category")
			container := containerStage.Container()
			assert.Equal(t, []string{constants.DefaultToolkitPath, "agent"}, container.Command())
			require.Len(t, container.Args(), 2)
			assert.Equal(t, "--base64", container.Args()[0])

			var spec testworkflowsv1.StepAgent
			require.NoError(t, expressionstcl.DecodeBase64JSON(container.Args()[1], &spec))
			assert.Equal(t, *tt.wantSpec, spec)
		})
	}
}

func TestProcessParallel(t *testing.T) {
	agentStep := func(agent testworkflowsv1.StepAgent) testworkflowsv1.Step {
		return testworkflowsv1.Step{StepOperations: testworkflowsv1.StepOperations{Agent: &agent}}
	}
	tests := []struct {
		name     string
		parallel testworkflowsv1.StepParallel
		wantErr  string
	}{
		{
			name: "accepts the expressions of a worker in the prompt and in other steps, because the worker resolves them",
			parallel: testworkflowsv1.StepParallel{
				Description: "{{ matrix.browser }}",
				Steps: []testworkflowsv1.Step{
					{StepOperations: testworkflowsv1.StepOperations{Shell: "echo {{ index }}"}},
					agentStep(testworkflowsv1.StepAgent{Name: "failure-triage", Prompt: "Check {{ matrix.browser }}."}),
				},
			},
		},
		{
			name: "fails for an expression in the model of the agent operation of the parallel spec, which a worker runs as its first step",
			parallel: testworkflowsv1.StepParallel{StepOperations: testworkflowsv1.StepOperations{
				Agent: &testworkflowsv1.StepAgent{Name: "failure-triage", Model: "{{ matrix.model }}"},
			}},
			wantErr: `parallel: agent: model "{{ matrix.model }}": accepts a literal or a config value only`,
		},
		{
			name: "fails for an operation of the parallel spec that makes a stage before its agent operation",
			parallel: testworkflowsv1.StepParallel{StepOperations: testworkflowsv1.StepOperations{
				Shell: "true",
				Agent: &testworkflowsv1.StepAgent{Name: "failure-triage"},
			}},
			wantErr: "parallel: agent: an agent step runs only the AI Agent. Move shell to an earlier step",
		},
		{
			name: "fails for an expression in the name of an AI Agent in the setup of the parallel spec",
			parallel: testworkflowsv1.StepParallel{
				Setup: []testworkflowsv1.Step{agentStep(testworkflowsv1.StepAgent{Name: "{{ matrix.agent }}"})},
			},
			wantErr: `parallel: agent: name "{{ matrix.agent }}": the name of the AI Agent accepts a literal or a config value only`,
		},
		{
			name: "fails for an expression in the reasoning effort of an agent step in the steps of the parallel spec",
			parallel: testworkflowsv1.StepParallel{
				Steps: []testworkflowsv1.Step{agentStep(testworkflowsv1.StepAgent{Name: "failure-triage", Thinking: "{{ matrix.effort }}"})},
			},
			wantErr: `parallel: agent: thinking "{{ matrix.effort }}": accepts a literal or a config value only`,
		},
		{
			name: "fails for an expression in a tool approval of an agent step in the after steps of the parallel spec",
			parallel: testworkflowsv1.StepParallel{
				After: []testworkflowsv1.Step{agentStep(testworkflowsv1.StepAgent{Name: "failure-triage", AutoApprove: []string{"{{ matrix.tool }}"}})},
			},
			wantErr: `parallel: agent: autoApprove "{{ matrix.tool }}": accepts a literal or a config value only`,
		},
		{
			name: "fails for a reasoning effort that is not in the list in a child step of the parallel spec",
			parallel: testworkflowsv1.StepParallel{Steps: []testworkflowsv1.Step{{
				Steps: []testworkflowsv1.Step{agentStep(testworkflowsv1.StepAgent{Name: "failure-triage", Thinking: "extreme"})},
			}}},
			wantErr: `parallel: agent: thinking "extreme": use one of none, minimal, low, medium, high, xhigh, max`,
		},
		{
			name: "fails for an output name that the init process does not read in the setup of a child step of the parallel spec",
			parallel: testworkflowsv1.StepParallel{Steps: []testworkflowsv1.Step{{
				Setup: []testworkflowsv1.Step{agentStep(testworkflowsv1.StepAgent{
					Name:    "failure-triage",
					Outputs: map[string]testworkflowsv1.ParameterSchema{"../verdict": {}},
				})},
			}}},
			wantErr: `parallel: agent: outputs: the output name "../verdict" is not valid`,
		},
		{
			name: "fails for an expression in the name of an AI Agent in a nested parallel spec",
			parallel: testworkflowsv1.StepParallel{Steps: []testworkflowsv1.Step{{
				Parallel: &testworkflowsv1.StepParallel{
					Steps: []testworkflowsv1.Step{agentStep(testworkflowsv1.StepAgent{Name: "agent-{{ index }}"})},
				},
			}}},
			wantErr: `parallel: agent: name "agent-{{ index }}": the name of the AI Agent accepts a literal or a config value only`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ProcessParallel(nil, testworkflowprocessor.NewIntermediate(""), stage.NewContainer(),
				testworkflowsv1.Step{Parallel: &tt.parallel})

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.NotNil(t, got)
		})
	}
}

func TestProcessParallelPassesStepId(t *testing.T) {
	tests := []struct {
		name   string
		id     string
		wantId []string
	}{
		{name: "a step with an id", id: "shard", wantId: []string{"shard"}},
		{name: "a step without an id"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := ProcessParallel(nil, testworkflowprocessor.NewIntermediate(""), stage.NewContainer(), testworkflowsv1.Step{
				StepMeta: testworkflowsv1.StepMeta{Id: tt.id},
				Parallel: &testworkflowsv1.StepParallel{},
			})
			require.NoError(t, err)
			containerStage, ok := result.(stage.ContainerStage)
			require.True(t, ok)

			// An older toolkit image fails on an unknown flag, so the id must not change the arguments
			args := containerStage.Container().Args()
			require.Len(t, args, 2)
			assert.Equal(t, base64Flag, args[0])

			var ids []string
			for _, env := range containerStage.Container().Env() {
				if env.Name == paralleldata.StepIdEnv {
					ids = append(ids, env.Value)
				}
			}
			assert.Equal(t, tt.wantId, ids)

			// The workers are separate steps, so they must not get the id of this one
			var spec testworkflowsv1.StepParallel
			require.NoError(t, expressionstcl.DecodeBase64JSON(args[1], &spec))
			for _, env := range spec.Container.Env {
				assert.NotEqual(t, paralleldata.StepIdEnv, env.Name)
			}
		})
	}
}
