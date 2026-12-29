package orchestration

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/cmd/testworkflow-init/constants"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
)

func TestExecution_Run(t *testing.T) {
	tests := []struct {
		name              string
		script            string
		abortWhileRunning bool
		want              executionResult
	}{
		{
			name:   "reports no details for a process that exits",
			script: "exit 3",
			want:   executionResult{ExitCode: 3},
		},
		{
			name:   "reports the process-killed message and its code for a process that a signal from outside killed",
			script: "kill -9 $$",
			want: executionResult{
				Aborted:  true,
				ExitCode: constants.CodeAborted,
				Details:  "the test process was killed, possibly by an out-of-memory kill (signal: killed)",
				Reason:   string(testkube.StopReasonProcessKilled),
			},
		},
		{
			name:   "reports no details for a process that SIGTERM stopped, because a stop of the pod has its own cause",
			script: "kill -TERM $$",
			want:   executionResult{Aborted: true, ExitCode: constants.CodeAborted},
		},
		{
			name:   "reports no details for a process that crashed with another signal",
			script: "kill -SEGV $$",
			want:   executionResult{Aborted: true, ExitCode: constants.CodeAborted},
		},
		{
			name:              "reports no details when the init process aborts the group while the process runs",
			script:            "sleep 30 & echo ready; wait",
			abortWhileRunning: true,
			want:              executionResult{Aborted: true, ExitCode: constants.CodeAborted},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			group := newExecutionGroup(io.Discard, io.Discard)
			if tt.abortWhileRunning {
				group.outStream = abortOnOutput{group}
			}
			execution := group.CreateWithContext(context.Background(), "/bin/sh", []string{"-c", tt.script})

			result, err := execution.Run()

			require.NoError(t, err)
			assert.Equal(t, tt.want, *result)
		})
	}
}

// abortOnOutput aborts the group when the script writes output, so the process and its child run then.
// An abort before the start takes the early return of Run, and that return does not test the branch after
// the process exits. An abort before the shell starts its child can miss the child, which keeps the output
// open, and Run then waits for the full WaitDelay.
type abortOnOutput struct{ group *executionGroup }

func (w abortOnOutput) Write(p []byte) (int, error) {
	w.group.Abort()
	return len(p), nil
}
