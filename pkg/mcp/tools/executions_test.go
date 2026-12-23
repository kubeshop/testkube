package tools

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockExecutionLogger records the params passed to GetExecutionLogs.
type mockExecutionLogger struct {
	capturedID     string
	capturedParams ExecutionLogParams
	returnLogs     string
	returnErr      error
}

func (m *mockExecutionLogger) GetExecutionLogs(_ context.Context, id string, params ExecutionLogParams) (string, error) {
	m.capturedID = id
	m.capturedParams = params
	return m.returnLogs, m.returnErr
}

func callFetchExecutionLogs(t *testing.T, logger ExecutionLogger, args map[string]any) (*mcp.CallToolResult, error) {
	t.Helper()
	_, handler := FetchExecutionLogs(logger)
	req := mcp.CallToolRequest{}
	req.Params.Arguments = args
	return handler(context.Background(), req)
}

func TestFetchExecutionLogs_NoParams_DefaultsTail100(t *testing.T) {
	m := &mockExecutionLogger{returnLogs: "log output"}
	result, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "abc123",
	})
	require.NoError(t, err)
	assert.Equal(t, "abc123", m.capturedID)
	// No range params → handler must inject Tail=100 so agents never get unbounded logs.
	assert.Equal(t, ExecutionLogParams{Tail: 100}, m.capturedParams)
	require.NotNil(t, result)
	require.NotEmpty(t, result.Content)
	textContent, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok)
	assert.Equal(t, "log output", textContent.Text)
}

// funcExecutionLogger allows per-call behavior so we can simulate a first call
// failing and a retry succeeding.
type funcExecutionLogger struct {
	calls   []ExecutionLogParams
	handler func(call int, params ExecutionLogParams) (string, error)
}

func (m *funcExecutionLogger) GetExecutionLogs(_ context.Context, _ string, params ExecutionLogParams) (string, error) {
	n := len(m.calls)
	m.calls = append(m.calls, params)
	return m.handler(n, params)
}

func TestFetchExecutionLogs_InvalidStep_RetriesWithoutStep(t *testing.T) {
	invalidStepErr := fmt.Errorf(`API returned status 400: invalid filter: step "rtff5nk" not found; available steps: init, rwj87r6, rhhrw5b`)
	m := &funcExecutionLogger{handler: func(call int, params ExecutionLogParams) (string, error) {
		if call == 0 {
			// First call still carries the invalid step filter.
			assert.Equal(t, "rtff5nk", params.Step)
			return "", invalidStepErr
		}
		// Retry must drop the step filter but keep the rest (e.g. workerRef).
		assert.Equal(t, "", params.Step)
		assert.Equal(t, "rtff5nk", params.WorkerRef)
		return "worker log line 1\nworker log line 2", nil
	}}

	result, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "abc123",
		"step":        "rtff5nk",
		"workerRef":   "rtff5nk",
		"workerIndex": "1",
	})
	require.NoError(t, err)
	require.Len(t, m.calls, 2, "expected one failed call and one retry")
	require.NotNil(t, result)
	require.False(t, result.IsError)
	textContent, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok)
	// The recovered result must include the worker logs and a note explaining the
	// dropped filter, including the available-steps detail from the server.
	assert.Contains(t, textContent.Text, "worker log line 1")
	assert.Contains(t, textContent.Text, "step filter \"rtff5nk\" was invalid")
	assert.Contains(t, textContent.Text, "available steps: init, rwj87r6, rhhrw5b")
}

func TestFetchExecutionLogs_InvalidStep_RetryAlsoFails_SurfacesDetail(t *testing.T) {
	invalidStepErr := fmt.Errorf(`API returned status 400: invalid filter: step "x" not found; available steps: init, a, b`)
	retryErr := fmt.Errorf("API returned status 500: backend unavailable")
	m := &funcExecutionLogger{handler: func(call int, _ ExecutionLogParams) (string, error) {
		if call == 0 {
			return "", invalidStepErr
		}
		return "", retryErr
	}}

	result, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "abc123",
		"step":        "x",
	})
	require.NoError(t, err)
	require.Len(t, m.calls, 2, "expected original call plus one retry attempt")
	require.NotNil(t, result)
	require.True(t, result.IsError)
	textContent, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok)
	// When the retry also fails, both the original detail (available steps) and the
	// distinct retry failure must be surfaced so neither is lost.
	assert.Contains(t, textContent.Text, "available steps: init, a, b")
	assert.Contains(t, textContent.Text, "retry without step filter also failed")
	assert.Contains(t, textContent.Text, "backend unavailable")
}

func TestFetchExecutionLogs_NonStepError_NoRetry(t *testing.T) {
	m := &funcExecutionLogger{handler: func(_ int, _ ExecutionLogParams) (string, error) {
		return "", fmt.Errorf("API returned status 500: internal error")
	}}

	result, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "abc123",
		"step":        "run-tests",
	})
	require.NoError(t, err)
	// A non-step error must not trigger a retry.
	require.Len(t, m.calls, 1)
	require.NotNil(t, result)
	require.True(t, result.IsError)
}

func TestFetchExecutionLogs_AllParams_ParsedCorrectly(t *testing.T) {
	m := &mockExecutionLogger{returnLogs: "filtered logs"}
	_, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "def456",
		"tail":        "50",
		"startLine":   "100",
		"endLine":     "200",
		"grep":        "ERROR",
		"step":        "run-tests",
	})
	require.NoError(t, err)
	assert.Equal(t, "def456", m.capturedID)
	assert.Equal(t, ExecutionLogParams{
		Tail:      50,
		StartLine: 100,
		EndLine:   200,
		Grep:      "ERROR",
		Step:      "run-tests",
	}, m.capturedParams)
}

func TestFetchExecutionLogs_GrepOnly_NoTailInjected(t *testing.T) {
	m := &mockExecutionLogger{returnLogs: "grep results"}
	_, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "grep001",
		"grep":        "ERROR",
	})
	require.NoError(t, err)
	// grep searches the full log — Tail must NOT be injected so the whole log is scanned.
	// Server-side match cap bounds the output size instead.
	assert.Equal(t, ExecutionLogParams{Grep: "ERROR"}, m.capturedParams)
}

func TestFetchExecutionLogs_StepOnly_TailInjected(t *testing.T) {
	m := &mockExecutionLogger{returnLogs: "step logs"}
	_, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "step001",
		"step":        "run-tests",
	})
	require.NoError(t, err)
	// step with no range/grep → default tail=100 applied to that step's lines.
	assert.Equal(t, ExecutionLogParams{Tail: 100, Step: "run-tests"}, m.capturedParams)
}

func TestFetchExecutionLogs_GrepAndStep_ParsedCorrectly(t *testing.T) {
	m := &mockExecutionLogger{returnLogs: "step logs"}
	_, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "ghi789",
		"grep":        "FAIL",
		"step":        "setup-env",
	})
	require.NoError(t, err)
	// grep is set → no Tail injection; server-side match cap handles output size.
	assert.Equal(t, ExecutionLogParams{
		Grep: "FAIL",
		Step: "setup-env",
	}, m.capturedParams)
}

func TestFetchExecutionLogs_InvalidIntParams_Ignored(t *testing.T) {
	m := &mockExecutionLogger{returnLogs: "logs"}
	_, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "jkl012",
		"tail":        "not-a-number",
		"startLine":   "-5",
		"endLine":     "0",
	})
	require.NoError(t, err)
	// "not-a-number" fails Atoi; "-5" parses as -5 which fails the v>0 guard; "0" also fails v>0.
	// All integer params are discarded → no range set → handler injects Tail=100.
	assert.Equal(t, ExecutionLogParams{Tail: 100}, m.capturedParams)
}

func TestFetchExecutionLogs_TailZero_FallsBackToDefault(t *testing.T) {
	m := &mockExecutionLogger{returnLogs: "logs"}
	_, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "mno345",
		"tail":        "0",
	})
	require.NoError(t, err)
	// tail=0 is rejected by the v>0 guard; no other range set → default Tail=100 applied.
	assert.Equal(t, 100, m.capturedParams.Tail)
}

func TestFetchExecutionLogs_InvalidLineRange_ReturnsError(t *testing.T) {
	m := &mockExecutionLogger{}
	result, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "pqr678",
		"startLine":   "200",
		"endLine":     "100",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.True(t, result.IsError, "expected tool result error for startLine > endLine")
	// Client must not have been called
	assert.Equal(t, "", m.capturedID)
}

func TestFetchExecutionLogs_ValidLineRange_Passes(t *testing.T) {
	m := &mockExecutionLogger{returnLogs: "logs"}
	_, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "stu901",
		"startLine":   "100",
		"endLine":     "200",
	})
	require.NoError(t, err)
	assert.Equal(t, 100, m.capturedParams.StartLine)
	assert.Equal(t, 200, m.capturedParams.EndLine)
}

func TestFetchExecutionLogs_EqualLineRange_Passes(t *testing.T) {
	m := &mockExecutionLogger{returnLogs: "logs"}
	_, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "vwx234",
		"startLine":   "100",
		"endLine":     "100",
	})
	require.NoError(t, err)
	assert.Equal(t, 100, m.capturedParams.StartLine)
	assert.Equal(t, 100, m.capturedParams.EndLine)
}

func TestFetchExecutionLogs_ToolName(t *testing.T) {
	m := &mockExecutionLogger{}
	tool, _ := FetchExecutionLogs(m)
	assert.Equal(t, "fetch_execution_logs", tool.Name)
}

func TestFetchExecutionLogs_ToolHasExpectedParams(t *testing.T) {
	m := &mockExecutionLogger{}
	tool, _ := FetchExecutionLogs(m)
	paramNames := make([]string, 0)
	for name := range tool.InputSchema.Properties {
		paramNames = append(paramNames, name)
	}
	assert.Contains(t, paramNames, "executionId")
	assert.Contains(t, paramNames, "tail")
	assert.Contains(t, paramNames, "startLine")
	assert.Contains(t, paramNames, "endLine")
	assert.Contains(t, paramNames, "grep")
	assert.Contains(t, paramNames, "step")
	assert.Contains(t, paramNames, "workerRef")
	assert.Contains(t, paramNames, "workerIndex")
}

func TestFetchExecutionLogs_WorkerRefAndIndex_ParsedCorrectly(t *testing.T) {
	m := &mockExecutionLogger{returnLogs: "worker logs"}
	_, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "abc123",
		"workerRef":   "r72qph9",
		"workerIndex": "2",
	})
	require.NoError(t, err)
	assert.Equal(t, "r72qph9", m.capturedParams.WorkerRef)
	assert.Equal(t, 2, m.capturedParams.WorkerIndex)
	// No other range params → default tail=100 still applies.
	assert.Equal(t, 100, m.capturedParams.Tail)
}

func TestFetchExecutionLogs_WorkerRefOnly_DefaultsIndex0(t *testing.T) {
	m := &mockExecutionLogger{returnLogs: "worker logs"}
	_, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "abc123",
		"workerRef":   "r72qph9",
	})
	require.NoError(t, err)
	assert.Equal(t, "r72qph9", m.capturedParams.WorkerRef)
	assert.Equal(t, 0, m.capturedParams.WorkerIndex)
}

func TestFetchExecutionLogs_WorkerIndexWithoutRef_Parsed(t *testing.T) {
	m := &mockExecutionLogger{returnLogs: "logs"}
	_, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "abc123",
		"workerIndex": "5",
	})
	require.NoError(t, err)
	// WorkerRef is empty; WorkerIndex is parsed but the server ignores it without a ref.
	assert.Equal(t, "", m.capturedParams.WorkerRef)
	assert.Equal(t, 5, m.capturedParams.WorkerIndex)
}

func TestFetchExecutionLogs_WorkerWithGrep_Combined(t *testing.T) {
	m := &mockExecutionLogger{returnLogs: "filtered worker logs"}
	_, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "abc123",
		"workerRef":   "r72qph9",
		"workerIndex": "1",
		"grep":        "ERROR",
	})
	require.NoError(t, err)
	assert.Equal(t, "r72qph9", m.capturedParams.WorkerRef)
	assert.Equal(t, 1, m.capturedParams.WorkerIndex)
	assert.Equal(t, "ERROR", m.capturedParams.Grep)
	// grep set → no tail injection.
	assert.Equal(t, 0, m.capturedParams.Tail)
}

func TestFetchExecutionLogs_InvalidWorkerIndex_FallsBackToZero(t *testing.T) {
	m := &mockExecutionLogger{returnLogs: "logs"}
	_, err := callFetchExecutionLogs(t, m, map[string]any{
		"executionId": "abc123",
		"workerRef":   "r72qph9",
		"workerIndex": "not-a-number",
	})
	require.NoError(t, err)
	assert.Equal(t, "r72qph9", m.capturedParams.WorkerRef)
	// Invalid index falls back to zero (zero value of int).
	assert.Equal(t, 0, m.capturedParams.WorkerIndex)
}

// mockExecutionInfoGetter records the args passed to GetExecutionInfo so tests
// can assert how the tool routes between the workflow-scoped and
// id-only API paths.
type mockExecutionInfoGetter struct {
	capturedWorkflowName string
	capturedExecutionID  string
	returnInfo           string
	returnErr            error
}

func (m *mockExecutionInfoGetter) GetExecutionInfo(_ context.Context, workflowName, executionID string) (string, error) {
	m.capturedWorkflowName = workflowName
	m.capturedExecutionID = executionID
	return m.returnInfo, m.returnErr
}

func callGetExecutionInfo(t *testing.T, mock *mockExecutionInfoGetter, args map[string]any) (*mcp.CallToolResult, error) {
	t.Helper()
	_, handler := GetExecutionInfo(mock)
	req := mcp.CallToolRequest{}
	req.Params.Arguments = args
	return handler(context.Background(), req)
}

func TestGetExecutionInfo_ExecutionIdOnly_PassesEmptyWorkflowName(t *testing.T) {
	m := &mockExecutionInfoGetter{returnInfo: `{"id":"abc123","name":"test-1"}`}
	result, err := callGetExecutionInfo(t, m, map[string]any{
		"executionId": "abc123",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.False(t, result.IsError, "id-only call must not produce a tool error")
	assert.Equal(t, "abc123", m.capturedExecutionID)
	// Empty workflowName is the signal APIClient.GetExecutionInfo uses to take the
	// /test-workflow-executions/{executionId} branch instead of the workflow-scoped path.
	assert.Equal(t, "", m.capturedWorkflowName)
}

func TestGetExecutionInfo_BothParams_PassesWorkflowName(t *testing.T) {
	m := &mockExecutionInfoGetter{returnInfo: `{"id":"abc123","name":"test-1"}`}
	result, err := callGetExecutionInfo(t, m, map[string]any{
		"executionId":  "abc123",
		"workflowName": "my-workflow",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.False(t, result.IsError, "workflow-scoped call must not produce a tool error")
	assert.Equal(t, "abc123", m.capturedExecutionID)
	// Non-empty workflowName keeps the legacy workflow-scoped path live so name-based,
	// workflow-disambiguated lookups still work.
	assert.Equal(t, "my-workflow", m.capturedWorkflowName)
}

func TestGetExecutionInfo_MissingExecutionId_ReturnsError(t *testing.T) {
	m := &mockExecutionInfoGetter{}
	result, err := callGetExecutionInfo(t, m, map[string]any{
		"workflowName": "my-workflow",
	})
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.True(t, result.IsError, "missing executionId must surface as a tool error")
	// Client must not have been called.
	assert.Equal(t, "", m.capturedExecutionID)
	assert.Equal(t, "", m.capturedWorkflowName)
}

func TestGetExecutionInfo_ToolSchema_WorkflowNameNotRequired(t *testing.T) {
	m := &mockExecutionInfoGetter{}
	tool, _ := GetExecutionInfo(m)
	assert.Equal(t, "get_execution_info", tool.Name)

	paramNames := make([]string, 0)
	for name := range tool.InputSchema.Properties {
		paramNames = append(paramNames, name)
	}
	assert.Contains(t, paramNames, "executionId")
	assert.Contains(t, paramNames, "workflowName")

	assert.Contains(t, tool.InputSchema.Required, "executionId", "executionId must be required")
	assert.NotContains(t, tool.InputSchema.Required, "workflowName", "workflowName must be optional so id-only lookups are allowed")
}

// mockExecutionLister records the params passed to ListExecutions.
type mockExecutionLister struct {
	capturedParams ListExecutionsParams
	returnResult   string
	returnErr      error
}

func (m *mockExecutionLister) ListExecutions(_ context.Context, params ListExecutionsParams) (string, error) {
	m.capturedParams = params
	return m.returnResult, m.returnErr
}

func TestListExecutions_ToolHasExpectedParams(t *testing.T) {
	m := &mockExecutionLister{}
	tool, _ := ListExecutions(m)
	assert.Equal(t, "list_executions", tool.Name)

	paramNames := make([]string, 0)
	for name := range tool.InputSchema.Properties {
		paramNames = append(paramNames, name)
	}
	assert.Contains(t, paramNames, "workflowName")
	assert.Contains(t, paramNames, "selector")
	assert.Contains(t, paramNames, "tagSelector")
	assert.Contains(t, paramNames, "status")
	assert.Contains(t, paramNames, "since")
	assert.Contains(t, paramNames, "startDate")
	assert.Contains(t, paramNames, "endDate")
	assert.Contains(t, paramNames, "pageSize")
	assert.Contains(t, paramNames, "page")
	assert.Contains(t, paramNames, "textSearch")
}

func TestListExecutions_TagSelectorPassedThrough(t *testing.T) {
	m := &mockExecutionLister{returnResult: `{"totals":{"results":0},"results":[]}`}
	_, handler := ListExecutions(m)
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{
		"tagSelector": "type=suite,env=prod",
		"since":       "2026-03-31T09:00:00Z",
		"selector":    "tool=cypress",
	}
	_, err := handler(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, "type=suite,env=prod", m.capturedParams.TagSelector)
	assert.Equal(t, "2026-03-31T09:00:00Z", m.capturedParams.Since)
	assert.Equal(t, "tool=cypress", m.capturedParams.Selector)
}

// mockExecutionBulkGetter records the params passed to GetExecutions.
type mockExecutionBulkGetter struct {
	capturedParams ListExecutionsParams
	returnResult   map[string]string
	returnErr      error
}

func (m *mockExecutionBulkGetter) GetExecutions(_ context.Context, params ListExecutionsParams) (map[string]string, error) {
	m.capturedParams = params
	return m.returnResult, m.returnErr
}

func TestQueryExecutions_ToolHasExpectedParams(t *testing.T) {
	m := &mockExecutionBulkGetter{}
	tool, _ := QueryExecutions(m)
	assert.Equal(t, "query_executions", tool.Name)

	paramNames := make([]string, 0)
	for name := range tool.InputSchema.Properties {
		paramNames = append(paramNames, name)
	}
	assert.Contains(t, paramNames, "expression")
	assert.Contains(t, paramNames, "workflowName")
	assert.Contains(t, paramNames, "status")
	assert.Contains(t, paramNames, "selector")
	assert.Contains(t, paramNames, "tagSelector")
	assert.Contains(t, paramNames, "since")
	assert.Contains(t, paramNames, "startDate")
	assert.Contains(t, paramNames, "endDate")
	assert.Contains(t, paramNames, "limit")
	assert.Contains(t, paramNames, "aggregate")
}

func TestQueryExecutions_FiltersPassedThrough(t *testing.T) {
	m := &mockExecutionBulkGetter{returnResult: map[string]string{
		"exec-1": `{"id":"exec-1","result":{"status":"passed","duration":"45s"}}`,
	}}
	_, handler := QueryExecutions(m)
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{
		"expression":  "$.result.status",
		"tagSelector": "type=suite",
		"selector":    "tool=k6",
		"since":       "2026-03-31T09:00:00Z",
		"startDate":   "2026-03-31",
		"endDate":     "2026-03-31",
		"status":      "passed",
	}
	_, err := handler(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, "type=suite", m.capturedParams.TagSelector)
	assert.Equal(t, "tool=k6", m.capturedParams.Selector)
	assert.Equal(t, "2026-03-31T09:00:00Z", m.capturedParams.Since)
	assert.Equal(t, "2026-03-31", m.capturedParams.StartDate)
	assert.Equal(t, "2026-03-31", m.capturedParams.EndDate)
	assert.Equal(t, "passed", m.capturedParams.Status)
}

func TestExtractExecutionIdFromResponse(t *testing.T) {
	tests := []struct {
		name          string
		responseJSON  string
		targetName    string
		wantID        string
		wantErr       bool
		wantErrSubstr string
	}{
		{
			name:         "direct id response returns id",
			responseJSON: `{"id":"abc123"}`,
			targetName:   "workflow-name-1",
			wantID:       "abc123",
		},
		{
			name:         "empty direct id falls back to list and resolves exact name",
			responseJSON: `{"id":"","results":[{"name":"foo","id":"xyz"}]}`,
			targetName:   "foo",
			wantID:       "xyz",
		},
		{
			// Top-level JSON null unmarshals cleanly into the struct with ID="", so
			// we fall through to extractExecutionIdFromListResponse. `null` also
			// unmarshals cleanly into a nil map[string]any, so the map parse does
			// not error either; the `results` type-assertion fails (nil map), and
			// the "no execution found" branch reports the miss.
			name:          "top-level null falls through to list parser and errors on missing results",
			responseJSON:  `null`,
			targetName:    "workflow-name-1",
			wantErr:       true,
			wantErrSubstr: "no execution found",
		},
		{
			// Top-level JSON array fails the struct unmarshal (err != nil branch),
			// then the list parser's map unmarshal also fails, yielding the parse
			// error from the list path.
			name:          "top-level array falls through to list parser and errors on parse",
			responseJSON:  `[]`,
			targetName:    "workflow-name-1",
			wantErr:       true,
			wantErrSubstr: "failed to parse response",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, err := extractExecutionIdFromResponse(tc.responseJSON, tc.targetName)
			if tc.wantErr {
				require.Error(t, err)
				if tc.wantErrSubstr != "" {
					assert.Contains(t, err.Error(), tc.wantErrSubstr)
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantID, id)
		})
	}
}

func TestExtractExecutionIdFromListResponse(t *testing.T) {
	// The legacy /agent/tests list endpoint is a text search, so the results slice can
	// contain substring/prefix matches of the requested name. These tests verify the
	// exact-name guard and a few edge cases.
	tests := []struct {
		name          string
		responseJSON  string
		targetName    string
		wantID        string
		wantErr       bool
		wantErrSubstr string
	}{
		{
			// Substring-collision guard: asking for "my-test-1" must not return the
			// id of "my-test-10" or "my-test-100" just because they share a prefix.
			name:         "substring collision: target my-test-1 returns only exact match",
			responseJSON: `{"results":[{"name":"my-test-1","id":"ONE"},{"name":"my-test-10","id":"TEN"},{"name":"my-test-100","id":"HUNDRED"}]}`,
			targetName:   "my-test-1",
			wantID:       "ONE",
		},
		{
			// Reverse order to prove exact matching does not depend on array position.
			name:         "substring collision reverse order still returns exact match",
			responseJSON: `{"results":[{"name":"my-test-100","id":"HUNDRED"},{"name":"my-test-10","id":"TEN"},{"name":"my-test-1","id":"ONE"}]}`,
			targetName:   "my-test-1",
			wantID:       "ONE",
		},
		{
			name:         "exact match at non-first position",
			responseJSON: `{"results":[{"name":"other","id":"X"},{"name":"target","id":"Y"}]}`,
			targetName:   "target",
			wantID:       "Y",
		},
		{
			// First match has empty id, a later exact-name entry with a populated id wins.
			// This reflects actual behaviour: the name-match block does not `continue` on
			// empty id, it falls through the inner `if` and advances the loop.
			name:         "match with empty id is skipped and later populated id wins",
			responseJSON: `{"results":[{"name":"foo","id":""},{"name":"foo","id":"BAR"}]}`,
			targetName:   "foo",
			wantID:       "BAR",
		},
		{
			name:          "empty results errors",
			responseJSON:  `{"results":[]}`,
			targetName:    "foo",
			wantErr:       true,
			wantErrSubstr: "no execution found",
		},
		{
			name:          "no matching name errors",
			responseJSON:  `{"results":[{"name":"bar","id":"1"},{"name":"baz","id":"2"}]}`,
			targetName:    "foo",
			wantErr:       true,
			wantErrSubstr: "no execution ID found",
		},
		{
			name:          "invalid JSON errors",
			responseJSON:  `{not json`,
			targetName:    "foo",
			wantErr:       true,
			wantErrSubstr: "failed to parse response",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			id, err := extractExecutionIdFromListResponse(tc.responseJSON, tc.targetName)
			if tc.wantErr {
				require.Error(t, err)
				if tc.wantErrSubstr != "" {
					assert.Contains(t, err.Error(), tc.wantErrSubstr)
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantID, id)
		})
	}
}

func TestIsValidExecutionName(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  bool
	}{
		{name: "typical workflow-number", input: "my-test-123", want: true},
		{name: "zero-padded number", input: "workflow-name-000001", want: true},
		// Empty-prefix input is the new behaviour from the `<=0` guard in this PR.
		// For "-123", LastIndex returns 0 (the only dash, at position 0), which
		// the old `== -1` check would have accepted (suffix "123" is numeric);
		// `<=0` now correctly rejects names with an empty prefix.
		{name: "empty prefix rejected (new guard)", input: "-123", want: false},
		// Leading dash with a later dash is still accepted because LastIndex
		// returns a positive index (>0). Documented for clarity; this is NOT
		// changed by the `<=0` guard.
		{name: "leading dash with later dash still accepted", input: "-foo-123", want: true},
		{name: "no dash", input: "noDash", want: false},
		{name: "trailing dash only", input: "foo-", want: false},
		{name: "non-numeric suffix", input: "my-test-abc", want: false},
		{name: "empty string", input: "", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, isValidExecutionName(tc.input))
		})
	}
}

// fakeExecutionRecords returns a stored record per execution ID and remembers the IDs asked for.
type fakeExecutionRecords struct {
	records map[string]string
	asked   []string
}

func (f *fakeExecutionRecords) GetExecutionInfo(_ context.Context, _, executionID string) (string, error) {
	f.asked = append(f.asked, executionID)
	record, ok := f.records[executionID]
	if !ok {
		return "", fmt.Errorf("execution %s not found", executionID)
	}
	return record, nil
}

func executionRecord(name, storedShell, resolvedShell string) string {
	return fmt.Sprintf(`{"id":"id-%s","name":%q,
		"workflow":{"name":"api-tests","spec":{"steps":[{"name":"run","shell":%q}]}},
		"resolvedWorkflow":{"name":"api-tests","spec":{"steps":[{"name":"run","shell":%q}]}}}`,
		name, name, storedShell, resolvedShell)
}

func callExecutionTool(t *testing.T, handler func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error), args map[string]any) (text string, isError bool) {
	t.Helper()
	req := mcp.CallToolRequest{}
	req.Params.Arguments = args
	result, err := handler(context.Background(), req)
	require.NoError(t, err)
	require.NotEmpty(t, result.Content)
	textContent, ok := result.Content[0].(mcp.TextContent)
	require.True(t, ok)
	return textContent.Text, result.IsError
}

// The resolved flag picks which of the two stored definitions comes back.
func TestGetExecutionWorkflow_ResolvedPicksTheDefinition(t *testing.T) {
	client := &fakeExecutionRecords{records: map[string]string{"e12": executionRecord("api-tests-12", "echo stored", "echo resolved")}}
	_, handler := GetExecutionWorkflow(client)

	stored, isError := callExecutionTool(t, handler, map[string]any{"executionId": "e12"})
	assert.False(t, isError)
	assert.Contains(t, stored, "echo stored")
	assert.NotContains(t, stored, "echo resolved")

	resolved, isError := callExecutionTool(t, handler, map[string]any{"executionId": "e12", "resolved": true})
	assert.False(t, isError)
	assert.Contains(t, resolved, "echo resolved")
}

func TestGetExecutionWorkflow_UnknownExecutionIsAToolError(t *testing.T) {
	_, handler := GetExecutionWorkflow(&fakeExecutionRecords{})

	text, isError := callExecutionTool(t, handler, map[string]any{"executionId": "missing"})

	assert.True(t, isError)
	assert.Contains(t, text, "execution missing not found")
}

// The diff runs from the base execution to the other one, so an added line is a + line.
func TestCompareExecutionWorkflows_DiffsBaseAgainstTheOther(t *testing.T) {
	client := &fakeExecutionRecords{records: map[string]string{
		"e12": executionRecord("api-tests-12", "echo one", "echo one"),
		"e13": executionRecord("api-tests-13", "echo two", "echo two"),
	}}
	_, handler := CompareExecutionWorkflows(client)

	text, isError := callExecutionTool(t, handler, map[string]any{"baseExecutionId": "e12", "executionId": "e13"})

	assert.False(t, isError)
	assert.Equal(t, []string{"e12", "e13"}, client.asked)
	assert.Regexp(t, `(?m)^-.*echo one$`, text)
	assert.Regexp(t, `(?m)^\+.*echo two$`, text)
}

// deadlineWaiter records how long the wait_for_executions tool lets it run.
type deadlineWaiter struct {
	calls   int
	allowed time.Duration
}

func (w *deadlineWaiter) WaitForExecutions(ctx context.Context, _ []string) (string, error) {
	w.calls++
	if deadline, ok := ctx.Deadline(); ok {
		w.allowed = time.Until(deadline)
	}
	return "[]", nil
}

func callWaitForExecutions(t *testing.T, waiter ExecutionWaiter, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	_, handler := WaitForExecutions(waiter)
	req := mcp.CallToolRequest{}
	req.Params.Arguments = args
	result, err := handler(t.Context(), req)
	require.NoError(t, err)
	return result
}

func TestWaitForExecutions_TimeoutMinutes(t *testing.T) {
	tests := map[string]struct {
		args map[string]any
		want time.Duration
	}{
		"missing":      {args: map[string]any{}, want: 30 * time.Minute},
		"null":         {args: map[string]any{"timeoutMinutes": nil}, want: 30 * time.Minute},
		"empty string": {args: map[string]any{"timeoutMinutes": ""}, want: 30 * time.Minute},
		"shortest":     {args: map[string]any{"timeoutMinutes": "1"}, want: time.Minute},
		"longest":      {args: map[string]any{"timeoutMinutes": "60"}, want: time.Hour},
		"JSON number":  {args: map[string]any{"timeoutMinutes": float64(45)}, want: 45 * time.Minute},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				waiter := &deadlineWaiter{}
				tt.args["executionIds"] = "exec-1"

				result := callWaitForExecutions(t, waiter, tt.args)

				require.False(t, result.IsError, "tool error: %v", result.Content)
				assert.Equal(t, tt.want, waiter.allowed)
			})
		})
	}
}

func TestWaitForExecutions_InvalidTimeoutMinutes(t *testing.T) {
	for _, value := range []any{"0", "-5", "61", "10000", "abc", "1.5", float64(0), 1.5, true} {
		t.Run(fmt.Sprintf("%T %v", value, value), func(t *testing.T) {
			waiter := &deadlineWaiter{}

			result := callWaitForExecutions(t, waiter, map[string]any{"executionIds": "exec-1", "timeoutMinutes": value})

			require.True(t, result.IsError)
			assert.Equal(t,
				fmt.Sprintf(`timeoutMinutes "%v" isn't valid. Use a whole number from 1 to 60, or leave it out to wait up to 30 minutes.`, value),
				result.Content[0].(mcp.TextContent).Text)
			assert.Zero(t, waiter.calls)
		})
	}
}

type waiterFunc func(ctx context.Context, executionIds []string) (string, error)

func (f waiterFunc) WaitForExecutions(ctx context.Context, executionIds []string) (string, error) {
	return f(ctx, executionIds)
}

func TestWaitForExecutions_TimeoutSaysToCallAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		waiter := waiterFunc(func(ctx context.Context, _ []string) (string, error) {
			<-ctx.Done()
			return "", ctx.Err()
		})

		result := callWaitForExecutions(t, waiter, map[string]any{"executionIds": "exec-1", "timeoutMinutes": "1"})

		require.True(t, result.IsError)
		assert.Equal(t,
			"The executions didn't all finish in time. They keep running. Call wait_for_executions again with the same executionIds to keep waiting.",
			result.Content[0].(mcp.TextContent).Text)
	})
}
