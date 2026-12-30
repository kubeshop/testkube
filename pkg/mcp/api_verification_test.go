package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/mcp/tools"
)

type verificationCapture struct {
	method, path, auth, version string
	rpc                         map[string]any
}

func verificationServer(t *testing.T, status int, reply string) (*APIClient, *verificationCapture) {
	t.Helper()
	got := &verificationCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method, got.path = r.Method, r.URL.Path
		got.auth, got.version = r.Header.Get("Authorization"), r.Header.Get("A2A-Version")
		require.NoError(t, json.NewDecoder(r.Body).Decode(&got.rpc))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(server.Close)
	return NewAPIClient(&MCPServerConfig{ControlPlaneUrl: server.URL, AccessToken: "tok", OrgId: "org-1", EnvId: "env-1"}, server.Client()), got
}

const completedTask = `{"id":"t1","contextId":"c1","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"artifactId":"answer","name":"answer","parts":[
	{"text":"- Verdict","mediaType":"text/markdown"},
	{"data":{"kind":"verification","version":1,"verdict":"failed","reason":"one run failed","commit":"abc123",
	"runs":[{"workflow":"ql-api","executionId":"e1","status":"failed","executionUrl":"https://x/e1"}],
	"findings":[{"title":"f"}],"executionStatus":"failed","executionUrl":"https://x/e1"}}]}]}`

func TestAPIClient_StartVerificationSendsTheCommitAndDecodesTheTask(t *testing.T) {
	client, got := verificationServer(t, http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"task":{"id":"t1","contextId":"c1","status":{"state":"TASK_STATE_WORKING"},"metadata":{"testkube.io/chatUrl":"https://app/chat/c1"}}}}`)

	v, err := client.StartVerification(context.Background(), tools.VerificationRequest{Repository: "org/repo", Branch: "feat", Commit: "abc123", Prompt: "focus on api"})
	require.NoError(t, err)

	assert.Equal(t, http.MethodPost, got.method)
	assert.Equal(t, "/organizations/org-1/environments/env-1/a2a/agents/quality-loop", got.path)
	assert.Equal(t, "Bearer tok", got.auth)
	assert.Equal(t, "1.0", got.version)
	assert.Equal(t, "SendMessage", got.rpc["method"])
	params := got.rpc["params"].(map[string]any)
	assert.Equal(t, map[string]any{"returnImmediately": true}, params["configuration"])
	msg := params["message"].(map[string]any)
	assert.NotEmpty(t, msg["messageId"])
	assert.Equal(t, "ROLE_USER", msg["role"])
	assert.Equal(t, []any{
		map[string]any{"data": map[string]any{"repository": "org/repo", "branch": "feat", "commit": "abc123"}},
		map[string]any{"text": "focus on api"},
	}, msg["parts"])
	assert.Equal(t, tools.Verification{TaskID: "t1", State: "TASK_STATE_WORKING", ChatURL: "https://app/chat/c1"}, v)
}

func TestAPIClient_StartVerificationOmitsAnEmptyPrompt(t *testing.T) {
	client, got := verificationServer(t, http.StatusOK, `{"result":{"task":{"id":"t1","status":{"state":"TASK_STATE_WORKING"}}}}`)

	_, err := client.StartVerification(context.Background(), tools.VerificationRequest{Repository: "r", Branch: "b", Commit: "c"})
	require.NoError(t, err)

	msg := got.rpc["params"].(map[string]any)["message"].(map[string]any)
	assert.Len(t, msg["parts"], 1)
}

func TestAPIClient_GetVerificationDecodesTheResultOfACompletedTask(t *testing.T) {
	client, got := verificationServer(t, http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":`+completedTask+`}`)

	v, err := client.GetVerification(context.Background(), "t1")
	require.NoError(t, err)

	assert.Equal(t, "GetTask", got.rpc["method"])
	assert.Equal(t, map[string]any{"id": "t1"}, got.rpc["params"])
	assert.Equal(t, "t1", v.TaskID)
	assert.Equal(t, "TASK_STATE_COMPLETED", v.State)
	assert.Equal(t, "failed", v.Verdict)
	assert.Equal(t, "one run failed", v.Reason)
	assert.Equal(t, "abc123", v.Commit)
	assert.Equal(t, []tools.VerificationRun{{Workflow: "ql-api", ExecutionID: "e1", Status: "failed", ExecutionURL: "https://x/e1"}}, v.Runs)
	require.Len(t, v.Findings, 1)
	assert.JSONEq(t, `{"title":"f"}`, string(v.Findings[0]))
	assert.Equal(t, "failed", v.ExecutionStatus)
	assert.Equal(t, "https://x/e1", v.ExecutionURL)
}

func TestAPIClient_GetVerificationOfAWorkingTaskHasNoResult(t *testing.T) {
	client, _ := verificationServer(t, http.StatusOK, `{"result":{"id":"t1","status":{"state":"TASK_STATE_WORKING"}}}`)

	v, err := client.GetVerification(context.Background(), "t1")
	require.NoError(t, err)

	assert.Equal(t, tools.Verification{TaskID: "t1", State: "TASK_STATE_WORKING"}, v)
}

func TestAPIClient_VerificationJSONRPCErrorIsARefusal(t *testing.T) {
	client, _ := verificationServer(t, http.StatusOK, `{"jsonrpc":"2.0","id":1,"error":{"code":-32001,"message":"the branch head is not abc123"}}`)

	_, err := client.StartVerification(context.Background(), tools.VerificationRequest{Repository: "r", Branch: "b", Commit: "abc123"})
	require.ErrorIs(t, err, tools.ErrVerificationRefused)
	assert.Contains(t, err.Error(), "the branch head is not abc123")

	_, err = client.GetVerification(context.Background(), "nope")
	assert.ErrorIs(t, err, tools.ErrVerificationRefused)
}

func TestAPIClient_VerificationNotFoundIsUnavailable(t *testing.T) {
	client, _ := verificationServer(t, http.StatusNotFound, `{"title":"Not Found","detail":"A2A is not enabled for this organization"}`)

	_, err := client.StartVerification(context.Background(), tools.VerificationRequest{Repository: "r", Branch: "b", Commit: "c"})
	require.ErrorIs(t, err, tools.ErrVerificationUnavailable)
	assert.Contains(t, err.Error(), "A2A is not enabled for this organization")

	_, err = client.GetVerification(context.Background(), "t1")
	assert.ErrorIs(t, err, tools.ErrVerificationUnavailable)
}

func TestAPIClient_VerificationOtherStatusIsNotUnavailable(t *testing.T) {
	client, _ := verificationServer(t, http.StatusForbidden, `{"detail":"no"}`)

	_, err := client.GetVerification(context.Background(), "t1")
	require.Error(t, err)
	assert.NotErrorIs(t, err, tools.ErrVerificationUnavailable)
	assert.NotErrorIs(t, err, tools.ErrVerificationRefused)
}

// TestAPIClient_VerificationWithoutVerdictSaysWhy guards that a finished task without a verdict shows
// its status message, or else its answer, and that a running task shows neither.
func TestAPIClient_VerificationWithoutVerdictSaysWhy(t *testing.T) {
	const status = `"message":{"role":"ROLE_AGENT","parts":[{"text":"the reason"}]}`
	answer := `,"artifacts":[{"parts":[{"text":"the answer","mediaType":"text/markdown"}]}]`
	ended := func(state string) string {
		return "Verification t1\nThe verification ended without a verdict (" + state + ").\nthe reason"
	}

	tests := map[string]struct {
		task string
		want string
	}{
		"completed": {task: `"status":{"state":"TASK_STATE_COMPLETED",` + status + `}`, want: ended("completed")},
		"failed":    {task: `"status":{"state":"TASK_STATE_FAILED",` + status + `}`, want: ended("failed")},
		"canceled":  {task: `"status":{"state":"TASK_STATE_CANCELED",` + status + `}`, want: ended("canceled")},
		"rejected":  {task: `"status":{"state":"TASK_STATE_REJECTED",` + status + `}`, want: ended("rejected")},
		"unreadable result": {
			task: `"status":{"state":"TASK_STATE_COMPLETED"}` + answer,
			want: "Verification t1\nThe verification finished, but its result could not be read.\nthe answer",
		},
		"working": {
			task: `"status":{"state":"TASK_STATE_WORKING",` + status + `}`,
			want: "Verification t1\nStill running. Call get_commit_verification again with the same taskId.",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			client, _ := verificationServer(t, http.StatusOK, `{"result":{"id":"t1",`+tt.task+`}}`)
			_, handler := tools.GetCommitVerification(client)
			request := mcp.CallToolRequest{}
			request.Params.Arguments = map[string]any{"taskId": "t1", "waitSeconds": "0"}

			result, err := handler(context.Background(), request)
			require.NoError(t, err)

			require.Len(t, result.Content, 1)
			text, ok := result.Content[0].(mcp.TextContent)
			require.True(t, ok)
			assert.Equal(t, tt.want, text.Text)
		})
	}
}
