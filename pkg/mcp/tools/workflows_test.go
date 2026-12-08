package tools

import (
	"context"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeWorkflowRunner records the params passed to RunWorkflow.
type fakeWorkflowRunner struct {
	called   bool
	captured RunWorkflowParams
}

func (f *fakeWorkflowRunner) RunWorkflow(_ context.Context, params RunWorkflowParams) (string, error) {
	f.called = true
	f.captured = params
	return `{"id":"exec-1","name":"checkout-smoke-1"}`, nil
}

// A run is silent only when the caller asks for it, so existing callers keep their webhooks.
func TestRunWorkflow_SilentReachesTheRunnerOnlyWhenAsked(t *testing.T) {
	tests := map[string]struct {
		args       map[string]any
		wantSilent bool
	}{
		"omitted":      {args: map[string]any{"workflowName": "checkout-smoke"}, wantSilent: false},
		"silent false": {args: map[string]any{"workflowName": "checkout-smoke", "silent": false}, wantSilent: false},
		"silent true":  {args: map[string]any{"workflowName": "checkout-smoke", "silent": true}, wantSilent: true},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			runner := &fakeWorkflowRunner{}
			_, handler := RunWorkflow(runner)
			req := mcp.CallToolRequest{}
			req.Params.Arguments = tt.args

			result, err := handler(context.Background(), req)

			require.NoError(t, err)
			require.False(t, result.IsError, "got an error result for args %v", tt.args)
			assert.Equal(t, tt.wantSilent, runner.captured.Silent, "silent for args %v", tt.args)
		})
	}
}

// A silent value that is not a boolean must not start a run that then alerts people.
func TestRunWorkflow_NonBooleanSilentIsRefusedBeforeRunning(t *testing.T) {
	runner := &fakeWorkflowRunner{}
	_, handler := RunWorkflow(runner)
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{"workflowName": "checkout-smoke", "silent": "true"}

	result, err := handler(context.Background(), req)

	require.NoError(t, err)
	assert.True(t, result.IsError, "got a success result for a string silent, want an error")
	assert.False(t, runner.called, "the workflow ran despite an invalid silent value")
}
