package data

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/cmd/testworkflow-init/output"
)

// Each container of the pod runs its own init process, which knows only what the state file tells it. A token one
// container resolved, and a step saved as an output, has to stay sensitive for the containers after it.
func TestState_SensitiveValuesSurviveReload(t *testing.T) {
	const token = "eyJhbGciOiJSUzI1NiJ9.fake-identity-token.signature"
	statePath := filepath.Join(t.TempDir(), "state")
	t.Cleanup(ClearState)

	// The container that resolved the token.
	ClearState()
	currentState.SetOutput("step", "token", token)
	currentState.AddSensitiveValues(token, token, "")
	require.NoError(t, persistState(statePath))

	// A later container, starting from what the file holds.
	ClearState()
	require.Empty(t, currentState.GetSensitiveValues())
	require.NoError(t, readState(statePath))

	assert.Equal(t, []string{token}, currentState.GetSensitiveValues(), "stored once, without the empty value")

	saved, ok, err := currentState.GetOutput("token")
	require.NoError(t, err)
	require.True(t, ok)
	value, _ := saved.Static().StringValue()
	require.Equal(t, token, value)

	var logs bytes.Buffer
	stream := output.NewStream(&logs)
	stream.SetSensitiveWords(currentState.GetSensitiveValues())
	stream.Printf("token: %s\n", value)
	stream.Flush()
	assert.NotContains(t, logs.String(), token)
	assert.Contains(t, logs.String(), "token: *****")
}

// TestState_StepOutputsAreApartFromOutputs guards that the state keeps step outputs and the outputs of instructions in
// two stores, so neither one reads or changes the other.
func TestState_StepOutputsAreApartFromOutputs(t *testing.T) {
	tests := []struct {
		name  string
		setup func(s *state)
		check func(t *testing.T, s *state)
	}{
		{
			name:  "a step output is not an output of an instruction",
			setup: func(s *state) { s.SetStepOutput("auth", "token", "abc") },
			check: func(t *testing.T, s *state) {
				_, ok, err := s.GetOutput("step.auth.token")
				require.NoError(t, err)
				assert.False(t, ok)
			},
		},
		{
			name: "an output of an instruction with the same name does not change the step output",
			setup: func(s *state) {
				s.SetStepOutput("auth", "token", "abc")
				s.SetOutput("ref1", "step.auth.token", "other")
			},
			check: func(t *testing.T, s *state) {
				got, ok, err := s.GetStepOutput("auth", "token")
				require.NoError(t, err)
				assert.True(t, ok)
				assert.Equal(t, "abc", got)
			},
		},
		{
			name: "a clear removes only the outputs of its step",
			setup: func(s *state) {
				s.SetStepOutput("auth", "token", "abc")
				s.SetStepOutput("deploy", "token", "def")
				s.ClearStepOutputs("auth")
			},
			check: func(t *testing.T, s *state) {
				_, ok, err := s.GetStepOutput("auth", "token")
				require.NoError(t, err)
				assert.False(t, ok)
				got, ok, err := s.GetStepOutput("deploy", "token")
				require.NoError(t, err)
				assert.True(t, ok)
				assert.Equal(t, "def", got)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupTestState(nil, "")
			tt.setup(GetState())
			tt.check(t, GetState())
		})
	}
}

// TestState_StepOutputsSurviveTheStateFile guards the next container of the pod, which reads the step outputs
// of the earlier steps from the state file.
func TestState_StepOutputsSurviveTheStateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	setupTestState(nil, "")
	GetState().SetStepOutput("auth", "token", "abc")
	require.NoError(t, persistState(path))

	setupTestState(nil, "")
	require.NoError(t, readState(path))

	got, ok, err := GetState().GetStepOutput("auth", "token")
	require.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "abc", got)
}
