package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeVerificationClient struct {
	started    []VerificationRequest
	startErr   error
	reads      []Verification
	readErr    error
	calls      int
	blockAfter int
}

func (f *fakeVerificationClient) StartVerification(_ context.Context, req VerificationRequest) (Verification, error) {
	f.started = append(f.started, req)
	if f.startErr != nil {
		return Verification{}, f.startErr
	}
	return Verification{TaskID: "t1", State: "TASK_STATE_WORKING", ChatURL: "https://app/chat/c1"}, nil
}

func (f *fakeVerificationClient) GetVerification(ctx context.Context, _ string) (Verification, error) {
	if err := ctx.Err(); err != nil {
		return Verification{}, err
	}
	if f.readErr != nil {
		return Verification{}, f.readErr
	}
	if f.blockAfter > 0 && f.calls >= f.blockAfter {
		<-ctx.Done()
		return Verification{}, ctx.Err()
	}
	v := f.reads[min(f.calls, len(f.reads)-1)]
	f.calls++
	return v, nil
}

func TestVerifyCommit_RequiresRepositoryBranchAndCommit(t *testing.T) {
	full := map[string]any{"repository": "acme/shop", "branch": "feat", "commit": "abc"}
	for _, missing := range []string{"repository", "branch", "commit"} {
		t.Run(missing, func(t *testing.T) {
			f := &fakeVerificationClient{}
			_, handler := VerifyCommit(f)
			args := map[string]any{}
			for k, v := range full {
				if k != missing {
					args[k] = v
				}
			}
			result := callTool(t, handler, args)
			assert.True(t, result.IsError)
			assert.Contains(t, resultText(t, result), missing)
			assert.Empty(t, f.started)
		})
	}
}

func TestVerifyCommit_StartsAndSaysItIsRunning(t *testing.T) {
	f := &fakeVerificationClient{}
	_, handler := VerifyCommit(f)
	result := callTool(t, handler, map[string]any{"repository": "acme/shop", "branch": "feat", "commit": "abc", "prompt": "check login"})
	require.False(t, result.IsError, resultText(t, result))
	assert.Equal(t, []VerificationRequest{{Repository: "acme/shop", Branch: "feat", Commit: "abc", Prompt: "check login"}}, f.started)
	assert.Contains(t, resultText(t, result), "t1")
	assert.Contains(t, resultText(t, result), "Still running")
	assert.Contains(t, resultText(t, result), "Chat: https://app/chat/c1", "the start links the chat, to follow the turn in the dashboard")
}

func TestVerifyCommit_PassesRefusalOn(t *testing.T) {
	f := &fakeVerificationClient{startErr: fmt.Errorf("%w: push the branch first", ErrVerificationRefused)}
	_, handler := VerifyCommit(f)
	result := callTool(t, handler, map[string]any{"repository": "r", "branch": "b", "commit": "c"})
	assert.True(t, result.IsError)
	assert.Equal(t, "push the branch first", resultText(t, result))
}

func TestVerificationTools_UnavailableNamesCausesAndKeepsServerDetail(t *testing.T) {
	unavailable := fmt.Errorf("%w: 404 not found", ErrVerificationUnavailable)
	f := &fakeVerificationClient{startErr: unavailable, readErr: unavailable}
	_, start := VerifyCommit(f)
	_, get := getVerification(f, time.Nanosecond, time.Second)
	results := map[string]*mcp.CallToolResult{
		"verify_commit":           callTool(t, start, map[string]any{"repository": "r", "branch": "b", "commit": "c"}),
		"get_commit_verification": callTool(t, get, map[string]any{"taskId": "t1"}),
	}
	for name, result := range results {
		assert.True(t, result.IsError, name)
		assert.Equal(t, "Verification isn't available here: it's off for this Testkube deployment or Organization, "+
			"or the CLI points at the wrong Organization/Environment (check testkube get context).\n404 not found",
			resultText(t, result), name)
	}
}

func TestGetCommitVerification_FormatsFinalVerdict(t *testing.T) {
	f := &fakeVerificationClient{reads: []Verification{{
		TaskID: "t1", State: "TASK_STATE_COMPLETED", Verdict: "failed", Commit: "abc",
		Runs:     []VerificationRun{{Workflow: "e2e", ExecutionID: "e1", Status: "failed", ExecutionURL: "https://x/e1"}},
		Findings: []json.RawMessage{json.RawMessage(`{"kind":"test","evidence":"timeout in login"}`)},
	}}}
	_, handler := getVerification(f, time.Nanosecond, time.Second)
	text := resultText(t, callTool(t, handler, map[string]any{"taskId": "t1"}))
	assert.Contains(t, text, "Verdict: failed")
	assert.Contains(t, text, "Commit: abc")
	assert.Contains(t, text, "- e2e: failed (execution e1) https://x/e1")
	assert.Contains(t, text, "- test: timeout in login")
	assert.NotContains(t, text, "Still running")
}

func TestGetCommitVerification_CompletedWithoutVerdictIsNotRunning(t *testing.T) {
	f := &fakeVerificationClient{reads: []Verification{{TaskID: "t1", State: "TASK_STATE_COMPLETED"}}}
	_, handler := getVerification(f, time.Nanosecond, time.Second)
	text := resultText(t, callTool(t, handler, map[string]any{"taskId": "t1"}))
	assert.Contains(t, text, "could not be read")
	assert.NotContains(t, text, "Still running")
}

func TestGetCommitVerification_PollsUntilStateChanges(t *testing.T) {
	f := &fakeVerificationClient{reads: []Verification{
		{TaskID: "t1", State: "TASK_STATE_WORKING"},
		{TaskID: "t1", State: "TASK_STATE_WORKING"},
		{TaskID: "t1", State: "TASK_STATE_COMPLETED", Verdict: "passed"},
	}}
	_, handler := getVerification(f, time.Nanosecond, time.Second)
	text := resultText(t, callTool(t, handler, map[string]any{"taskId": "t1"}))
	assert.Equal(t, 3, f.calls)
	assert.Contains(t, text, "Verdict: passed")
}

func TestGetCommitVerification_StopsOnNonFinalStateChange(t *testing.T) {
	f := &fakeVerificationClient{reads: []Verification{
		{TaskID: "t1", State: "TASK_STATE_WORKING"},
		{TaskID: "t1", State: "TASK_STATE_INPUT_REQUIRED"},
		{TaskID: "t1", State: "TASK_STATE_COMPLETED", Verdict: "passed"},
	}}
	_, handler := getVerification(f, time.Nanosecond, time.Second)
	callTool(t, handler, map[string]any{"taskId": "t1"})
	assert.Equal(t, 2, f.calls)
}

func TestGetCommitVerification_ZeroWaitReadsOnce(t *testing.T) {
	f := &fakeVerificationClient{reads: []Verification{{TaskID: "t1", State: "TASK_STATE_WORKING"}}}
	_, handler := getVerification(f, time.Nanosecond, time.Second)
	text := resultText(t, callTool(t, handler, map[string]any{"taskId": "t1", "waitSeconds": "0"}))
	assert.Equal(t, 1, f.calls)
	assert.Contains(t, text, "Still running")
}

func TestGetCommitVerification_RejectsBadWaitAndMissingTask(t *testing.T) {
	f := &fakeVerificationClient{reads: []Verification{{State: "TASK_STATE_WORKING"}}}
	_, handler := getVerification(f, time.Nanosecond, time.Second)
	for _, wait := range []any{"-1", "301", "soon"} {
		result := callTool(t, handler, map[string]any{"taskId": "t1", "waitSeconds": wait})
		assert.True(t, result.IsError, wait)
	}
	assert.True(t, callTool(t, handler, map[string]any{}).IsError)
	assert.Zero(t, f.calls)
}

func TestGetCommitVerification_PassesRefusalOn(t *testing.T) {
	f := &fakeVerificationClient{readErr: fmt.Errorf("%w: task not found", ErrVerificationRefused)}
	_, handler := getVerification(f, time.Nanosecond, time.Second)
	result := callTool(t, handler, map[string]any{"taskId": "t1"})
	assert.True(t, result.IsError)
	assert.Equal(t, "task not found", resultText(t, result))
}

func TestGetCommitVerification_WaitEndingReportsLastState(t *testing.T) {
	working := []Verification{{TaskID: "t1", State: "TASK_STATE_WORKING"}}
	tests := map[string]struct {
		f        *fakeVerificationClient
		interval time.Duration
	}{
		"deadline fires between polls": {&fakeVerificationClient{reads: working}, time.Hour},
		"deadline cuts off a poll":     {&fakeVerificationClient{reads: working, blockAfter: 1}, time.Nanosecond},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, handler := getVerification(tt.f, tt.interval, time.Millisecond)
			res := callTool(t, handler, map[string]any{"taskId": "t1", "waitSeconds": "5"})
			assert.False(t, res.IsError, resultText(t, res))
			assert.Contains(t, resultText(t, res), "Still running")
		})
	}
}
