package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeQualityGateClient serves one gate and records the update it gets.
type fakeQualityGateClient struct {
	gate    string
	updated *QualityGateInput
}

func (f *fakeQualityGateClient) GetQualityGate(context.Context, string) (string, error) {
	return f.gate, nil
}

func (f *fakeQualityGateClient) UpdateQualityGate(_ context.Context, _ string, input QualityGateInput) (string, error) {
	f.updated = &input
	return f.gate, nil
}

func resultText(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	require.Len(t, result.Content, 1)
	text, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok)
	return text.Text
}

// The update replaces the whole gate, so leaving out the name must keep the
// gate's current name, not send an empty one.
func TestUpdateQualityGate_KeepsNameWhenOmitted(t *testing.T) {
	client := &fakeQualityGateClient{gate: `{"id":"g1","name":"release","spec":{"checks":[{"name":"e2e"}]}}`}
	_, handler := UpdateQualityGate(client)

	result := callTool(t, handler, map[string]any{
		"gateId": "g1",
		"spec":   map[string]any{"checks": []any{map[string]any{"name": "smoke", "workflowRef": map[string]any{"name": "api-smoke"}}}},
	})

	require.False(t, result.IsError, resultText(t, result))
	require.NotNil(t, client.updated)
	assert.Equal(t, "release", client.updated.Name)
	var spec map[string]any
	require.NoError(t, json.Unmarshal(client.updated.Spec, &spec))
	assert.Equal(t, "smoke", spec["checks"].([]any)[0].(map[string]any)["name"])
}
