package data

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
