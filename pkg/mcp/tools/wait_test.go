package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
)

const testPollInterval = 5 * time.Second

// scriptedReader answers each read of an execution with the next step of its script, repeating the
// last one. A step is a status, or an error.
type scriptedReader struct {
	scripts map[string][]any
	reads   []string
}

func (r *scriptedReader) read(_ context.Context, id string) (string, error) {
	r.reads = append(r.reads, id)
	script := r.scripts[id]
	step := script[0]
	if len(script) > 1 {
		r.scripts[id] = script[1:]
	}
	if err, ok := step.(error); ok {
		return "", err
	}
	return waitRecord(id, step), nil
}

func waitRecord(id string, status any) string {
	return fmt.Sprintf(`{"id":%q,"name":"run-%s","result":{"status":%q}}`, id, id, status)
}

func TestPollExecutions_FinishedExecutionReturnsWithoutWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader := &scriptedReader{scripts: map[string][]any{"a": {"passed"}, "b": {"failed"}}}
		start := time.Now()

		got, err := PollExecutions(t.Context(), []string{"a", "b"}, testPollInterval, reader.read)

		require.NoError(t, err)
		assert.JSONEq(t, "["+waitRecord("a", "passed")+","+waitRecord("b", "failed")+"]", got)
		assert.Equal(t, []string{"a", "b"}, reader.reads)
		assert.Zero(t, time.Since(start))
	})
}

func TestPollExecutions_RereadsOnlyTheUnfinished(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader := &scriptedReader{scripts: map[string][]any{"a": {"queued", "running", "passed"}, "b": {"passed"}}}
		start := time.Now()

		got, err := PollExecutions(t.Context(), []string{"a", "b"}, testPollInterval, reader.read)

		require.NoError(t, err)
		assert.JSONEq(t, "["+waitRecord("a", "passed")+","+waitRecord("b", "passed")+"]", got)
		assert.Equal(t, []string{"a", "b", "a", "a"}, reader.reads)
		assert.Equal(t, 2*testPollInterval, time.Since(start))
	})
}

func TestPollExecutions_StatusesThatEndTheWait(t *testing.T) {
	statuses := map[testkube.TestWorkflowStatus]bool{
		testkube.PASSED_TestWorkflowStatus:   true,
		testkube.FAILED_TestWorkflowStatus:   true,
		testkube.ABORTED_TestWorkflowStatus:  true,
		testkube.CANCELED_TestWorkflowStatus: true,
		testkube.STOPPING_TestWorkflowStatus: false,
		testkube.PAUSED_TestWorkflowStatus:   false,
	}
	for status, ends := range statuses {
		t.Run(string(status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				reader := &scriptedReader{scripts: map[string][]any{"a": {status}}}

				_, err := PollExecutions(ctx, []string{"a"}, testPollInterval, reader.read)

				if ends {
					require.NoError(t, err)
					return
				}
				require.ErrorIs(t, err, context.DeadlineExceeded)
			})
		})
	}
}

func TestPollExecutions_StopsAtTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		reader := &scriptedReader{scripts: map[string][]any{"a": {"running"}}}
		start := time.Now()

		_, err := PollExecutions(ctx, []string{"a"}, testPollInterval, reader.read)

		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorContains(t, err, "timeout waiting for executions")
		assert.Len(t, reader.reads, 3)
		assert.Equal(t, 12*time.Second, time.Since(start))
	})
}

func TestPollExecutions_CancelledContextReadsNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	reader := &scriptedReader{scripts: map[string][]any{"a": {"passed"}}}

	_, err := PollExecutions(ctx, []string{"a"}, testPollInterval, reader.read)

	require.ErrorIs(t, err, context.Canceled)
	assert.Empty(t, reader.reads)
}

// The reads fail with an error that does not wrap the context's, as the Control Plane's do.
func TestPollExecutions_DeadlineDuringAReadIsATimeout(t *testing.T) {
	for name, script := range map[string][]any{"first read": {}, "later read": {"running"}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				start := time.Now()

				_, err := PollExecutions(ctx, []string{"a"}, testPollInterval, func(ctx context.Context, id string) (string, error) {
					if len(script) > 0 {
						status := script[0]
						script = script[1:]
						return waitRecord(id, status), nil
					}
					<-ctx.Done()
					return "", errors.New("HTTP 500")
				})

				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.ErrorContains(t, err, "timeout waiting for executions")
				assert.Equal(t, time.Minute, time.Since(start))
			})
		})
	}
}

func TestPollExecutions_WaitsTheWholeIntervalAfterASlowRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader := &scriptedReader{scripts: map[string][]any{"a": {errors.New("HTTP 404"), "passed"}}}
		var starts []time.Time

		_, err := PollExecutions(t.Context(), []string{"a"}, testPollInterval, func(ctx context.Context, id string) (string, error) {
			starts = append(starts, time.Now())
			time.Sleep(2 * testPollInterval)
			return reader.read(ctx, id)
		})

		require.NoError(t, err)
		require.Len(t, starts, 2)
		assert.Equal(t, 3*testPollInterval, starts[1].Sub(starts[0]))
	})
}

func TestPollExecutions_ReadFailures(t *testing.T) {
	notFound := errors.New("HTTP 404")
	tests := map[string]struct {
		ids     []string
		scripts map[string][]any
		wantErr bool
		reads   int
	}{
		"first read fails once":               {ids: []string{"a"}, scripts: map[string][]any{"a": {notFound, "passed"}}, reads: 2},
		"each execution may fail once":        {ids: []string{"a", "b"}, scripts: map[string][]any{"a": {notFound, "passed"}, "b": {notFound, "passed"}}, reads: 4},
		"repeated ID counts as one execution": {ids: []string{"a", "a"}, scripts: map[string][]any{"a": {notFound, "passed"}}, reads: 2},
		"first two reads fail":                {ids: []string{"a"}, scripts: map[string][]any{"a": {notFound}}, wantErr: true, reads: 2},
		"read fails after one succeeded":      {ids: []string{"a"}, scripts: map[string][]any{"a": {"running", notFound}}, wantErr: true, reads: 2},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				reader := &scriptedReader{scripts: tt.scripts}
				start := time.Now()

				got, err := PollExecutions(t.Context(), tt.ids, testPollInterval, reader.read)

				assert.Len(t, reader.reads, tt.reads)
				assert.Equal(t, testPollInterval, time.Since(start))
				if tt.wantErr {
					require.ErrorIs(t, err, notFound)
					require.ErrorContains(t, err, "failed to get execution a")
					return
				}
				require.NoError(t, err)
				var records []json.RawMessage
				require.NoError(t, json.Unmarshal([]byte(got), &records))
				assert.Len(t, records, len(tt.ids))
			})
		})
	}
}

func TestPollExecutions_RecordWithoutStatus(t *testing.T) {
	for _, record := range []string{`{"id":"a"}`, `{"id":"a","result":{}}`} {
		_, err := PollExecutions(t.Context(), []string{"a"}, testPollInterval, func(context.Context, string) (string, error) {
			return record, nil
		})
		require.ErrorContains(t, err, "status not found in execution response for a")
	}
}
