package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeVerificationClient struct {
	started  []VerificationRequest
	startErr error
	reads    []Verification
	readErr  error
	calls    int
	// blockAfter makes reads after this many wait for ctx to end, like a slow server.
	blockAfter int
}

func (f *fakeVerificationClient) StartVerification(_ context.Context, req VerificationRequest) (Verification, error) {
	f.started = append(f.started, req)
	if f.startErr != nil {
		return Verification{}, f.startErr
	}
	return Verification{TaskID: "t1", State: "TASK_STATE_WORKING"}, nil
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

func TestVerifyChange_RequiresRepositoryBranchAndCommit(t *testing.T) {
	full := map[string]any{"repository": "acme/shop", "branch": "feat", "commit": "abc"}
	for _, missing := range []string{"repository", "branch", "commit"} {
		t.Run(missing, func(t *testing.T) {
			f := &fakeVerificationClient{}
			_, handler := VerifyChange(f)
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

func TestVerifyChange_StartsAndSaysItIsRunning(t *testing.T) {
	f := &fakeVerificationClient{}
	_, handler := VerifyChange(f)
	result := callTool(t, handler, map[string]any{"repository": "acme/shop", "branch": "feat", "commit": "abc", "prompt": "check login"})
	require.False(t, result.IsError, resultText(t, result))
	assert.Equal(t, []VerificationRequest{{Repository: "acme/shop", Branch: "feat", Commit: "abc", Prompt: "check login"}}, f.started)
	assert.Contains(t, resultText(t, result), "t1")
	assert.Contains(t, resultText(t, result), "Still running")
}

// A refusal carries the fix (push the branch, ask for the Run role), so it is shown as the server worded it.
func TestVerifyChange_PassesRefusalOn(t *testing.T) {
	f := &fakeVerificationClient{startErr: fmt.Errorf("%w: push the branch first", ErrVerificationRefused)}
	_, handler := VerifyChange(f)
	result := callTool(t, handler, map[string]any{"repository": "r", "branch": "b", "commit": "c"})
	assert.True(t, result.IsError)
	assert.Equal(t, "push the branch first", resultText(t, result))
}

// The 404 also hides refusals when A2A is off, so the server's detail follows the wording.
func TestVerifyChange_UnavailableKeepsServerDetail(t *testing.T) {
	f := &fakeVerificationClient{startErr: fmt.Errorf("%w: 404 not found", ErrVerificationUnavailable)}
	_, handler := VerifyChange(f)
	result := callTool(t, handler, map[string]any{"repository": "r", "branch": "b", "commit": "c"})
	assert.True(t, result.IsError)
	assert.Equal(t, "Verification is not available here: 404 not found", resultText(t, result))
}

func TestGetVerification_FormatsFinalVerdict(t *testing.T) {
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

// The client skips a result part it cannot decode, so a completed task can arrive with no verdict.
func TestGetVerification_CompletedWithoutVerdictIsNotRunning(t *testing.T) {
	f := &fakeVerificationClient{reads: []Verification{{TaskID: "t1", State: "TASK_STATE_COMPLETED"}}}
	_, handler := getVerification(f, time.Nanosecond, time.Second)
	text := resultText(t, callTool(t, handler, map[string]any{"taskId": "t1"}))
	assert.Contains(t, text, "could not be read")
	assert.NotContains(t, text, "Still running")
}

func TestGetVerification_PollsUntilStateChanges(t *testing.T) {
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

// A state change that is not final, such as a request for input, ends the wait too.
func TestGetVerification_StopsOnNonFinalStateChange(t *testing.T) {
	f := &fakeVerificationClient{reads: []Verification{
		{TaskID: "t1", State: "TASK_STATE_WORKING"},
		{TaskID: "t1", State: "TASK_STATE_INPUT_REQUIRED"},
		{TaskID: "t1", State: "TASK_STATE_COMPLETED", Verdict: "passed"},
	}}
	_, handler := getVerification(f, time.Nanosecond, time.Second)
	callTool(t, handler, map[string]any{"taskId": "t1"})
	assert.Equal(t, 2, f.calls)
}

// waitSeconds 0 reads once, whatever the state.
func TestGetVerification_ZeroWaitReadsOnce(t *testing.T) {
	f := &fakeVerificationClient{reads: []Verification{{TaskID: "t1", State: "TASK_STATE_WORKING"}}}
	_, handler := getVerification(f, time.Nanosecond, time.Second)
	text := resultText(t, callTool(t, handler, map[string]any{"taskId": "t1", "waitSeconds": "0"}))
	assert.Equal(t, 1, f.calls)
	assert.Contains(t, text, "Still running")
}

func TestGetVerification_RejectsBadWaitAndMissingTask(t *testing.T) {
	f := &fakeVerificationClient{reads: []Verification{{State: "TASK_STATE_WORKING"}}}
	_, handler := getVerification(f, time.Nanosecond, time.Second)
	for _, wait := range []any{"-1", "301", "soon"} {
		result := callTool(t, handler, map[string]any{"taskId": "t1", "waitSeconds": wait})
		assert.True(t, result.IsError, wait)
	}
	assert.True(t, callTool(t, handler, map[string]any{}).IsError)
	assert.Zero(t, f.calls)
}

func TestGetVerification_PassesRefusalOn(t *testing.T) {
	f := &fakeVerificationClient{readErr: fmt.Errorf("%w: task not found", ErrVerificationRefused)}
	_, handler := getVerification(f, time.Nanosecond, time.Second)
	result := callTool(t, handler, map[string]any{"taskId": "t1"})
	assert.True(t, result.IsError)
	assert.Equal(t, "task not found", resultText(t, result))
}

// The wait running out while the state is unchanged is a result, not an error.
func TestGetVerification_WaitEndingReportsLastState(t *testing.T) {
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
