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
