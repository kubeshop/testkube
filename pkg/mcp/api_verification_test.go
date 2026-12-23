package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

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

// The message goes to the quality-loop target as a 1.0 SendMessage that returns at once, with the
// commit in a data part and the prompt in a text part.
func TestAPIClient_StartVerificationSendsTheCommitAndDecodesTheTask(t *testing.T) {
	client, got := verificationServer(t, http.StatusOK, `{"jsonrpc":"2.0","id":1,"result":{"task":{"id":"t1","contextId":"c1","status":{"state":"TASK_STATE_WORKING"}}}}`)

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
	assert.Equal(t, tools.Verification{TaskID: "t1", State: "TASK_STATE_WORKING"}, v)
}

// Without a prompt there is no text part.
func TestAPIClient_StartVerificationOmitsAnEmptyPrompt(t *testing.T) {
	client, got := verificationServer(t, http.StatusOK, `{"result":{"task":{"id":"t1","status":{"state":"TASK_STATE_WORKING"}}}}`)

	_, err := client.StartVerification(context.Background(), tools.VerificationRequest{Repository: "r", Branch: "b", Commit: "c"})
	require.NoError(t, err)

	msg := got.rpc["params"].(map[string]any)["message"].(map[string]any)
	assert.Len(t, msg["parts"], 1)
}

// A finished task carries the verdict, the runs and the findings in the data part of its answer.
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

// A task still running has no artifacts yet; only its state is known.
func TestAPIClient_GetVerificationOfAWorkingTaskHasNoResult(t *testing.T) {
	client, _ := verificationServer(t, http.StatusOK, `{"result":{"id":"t1","status":{"state":"TASK_STATE_WORKING"}}}`)

	v, err := client.GetVerification(context.Background(), "t1")
	require.NoError(t, err)

	assert.Equal(t, tools.Verification{TaskID: "t1", State: "TASK_STATE_WORKING"}, v)
}

// A JSON-RPC error arrives in a 2xx body; it is a refusal and keeps the server's text.
func TestAPIClient_VerificationJSONRPCErrorIsARefusal(t *testing.T) {
	client, _ := verificationServer(t, http.StatusOK, `{"jsonrpc":"2.0","id":1,"error":{"code":-32001,"message":"the branch head is not abc123"}}`)

	_, err := client.StartVerification(context.Background(), tools.VerificationRequest{Repository: "r", Branch: "b", Commit: "abc123"})
	require.ErrorIs(t, err, tools.ErrVerificationRefused)
	assert.Contains(t, err.Error(), "the branch head is not abc123")

	_, err = client.GetVerification(context.Background(), "nope")
	assert.ErrorIs(t, err, tools.ErrVerificationRefused)
}

// A 404 means no verification target here, such as A2A being off; the problem text is kept.
func TestAPIClient_VerificationNotFoundIsUnavailable(t *testing.T) {
	client, _ := verificationServer(t, http.StatusNotFound, `{"title":"Not Found","detail":"A2A is not enabled for this organization"}`)

	_, err := client.StartVerification(context.Background(), tools.VerificationRequest{Repository: "r", Branch: "b", Commit: "c"})
	require.ErrorIs(t, err, tools.ErrVerificationUnavailable)
	assert.Contains(t, err.Error(), "A2A is not enabled for this organization")

	_, err = client.GetVerification(context.Background(), "t1")
	assert.ErrorIs(t, err, tools.ErrVerificationUnavailable)
}

// Other statuses are not recoded, so a 403 is not mistaken for a missing target.
func TestAPIClient_VerificationOtherStatusIsNotUnavailable(t *testing.T) {
	client, _ := verificationServer(t, http.StatusForbidden, `{"detail":"no"}`)

	_, err := client.GetVerification(context.Background(), "t1")
	require.Error(t, err)
	assert.NotErrorIs(t, err, tools.ErrVerificationUnavailable)
	assert.NotErrorIs(t, err, tools.ErrVerificationRefused)
}
