package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeQualityGateClient serves one gate and its evaluations, in pages.
type fakeQualityGateClient struct {
	gate string
	// evaluationPages are the pages ListQualityGateEvaluations returns, in order.
	evaluationPages []string
	createErr       error

	listedPages []int
	gotEval     string
	updated     *QualityGateInput
}

func (f *fakeQualityGateClient) GetQualityGate(context.Context, string) (string, error) {
	return f.gate, nil
}

func (f *fakeQualityGateClient) UpdateQualityGate(_ context.Context, _ string, input QualityGateInput) (string, error) {
	f.updated = &input
	return f.gate, nil
}

func (f *fakeQualityGateClient) CreateQualityGateEvaluation(context.Context, string, map[string]string) (string, error) {
	if f.createErr != nil {
		return "", f.createErr
	}
	return `{"id":"new","verdict":"pending"}`, nil
}

func (f *fakeQualityGateClient) ListQualityGateEvaluations(_ context.Context, _ string, params QualityGatePageParams) (string, error) {
	f.listedPages = append(f.listedPages, params.Page)
	if params.Page >= len(f.evaluationPages) {
		return `{"elements":[]}`, nil
	}
	return f.evaluationPages[params.Page], nil
}

func (f *fakeQualityGateClient) GetQualityGateEvaluation(_ context.Context, _, evaluationID string) (string, error) {
	f.gotEval = evaluationID
	return fmt.Sprintf(`{"id":%q,"verdict":"blocked"}`, evaluationID), nil
}

func resultText(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	require.Len(t, result.Content, 1)
	text, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok)
	return text.Text
}

// A subject that already has an evaluation returns that evaluation's current
// verdict instead of the conflict, matching the subject exactly: a page holding
// only a subject with an extra key, or a different value, is read past.
func TestEvaluateQualityGate_SubjectTakenReturnsExistingEvaluation(t *testing.T) {
	client := &fakeQualityGateClient{
		createErr: fmt.Errorf("%w: API returned status 409", ErrQualityGateSubjectTaken),
		evaluationPages: []string{
			`{"elements":[{"id":"e1","subject":{"release":"2.1","repo":"x"}},{"id":"e2","subject":{"release":"2.0"}}],"hasNextPage":true}`,
			`{"elements":[{"id":"e3","subject":{"release":"2.1"}}],"hasNextPage":false}`,
		},
	}
	_, handler := EvaluateQualityGate(client)

	result := callTool(t, handler, map[string]any{"gateId": "g1", "subject": map[string]any{"release": "2.1"}})

	require.False(t, result.IsError, resultText(t, result))
	assert.Equal(t, "e3", client.gotEval)
	assert.Equal(t, []int{0, 1}, client.listedPages)
	assert.JSONEq(t, `{"id":"e3","verdict":"blocked"}`, resultText(t, result))
}

// When the conflicting evaluation cannot be found, the tool reports the
// conflict rather than another subject's verdict.
func TestEvaluateQualityGate_SubjectTakenButNotFoundIsAnError(t *testing.T) {
	client := &fakeQualityGateClient{
		createErr:       fmt.Errorf("%w: API returned status 409", ErrQualityGateSubjectTaken),
		evaluationPages: []string{`{"elements":[{"id":"e2","subject":{"release":"2.0"}}],"hasNextPage":false}`},
	}
	_, handler := EvaluateQualityGate(client)

	result := callTool(t, handler, map[string]any{"gateId": "g1", "subject": map[string]any{"release": "2.1"}})

	assert.True(t, result.IsError)
	assert.Empty(t, client.gotEval)
	assert.Contains(t, resultText(t, result), "already has an evaluation for this subject")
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
