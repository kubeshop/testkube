package runner

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"

	"github.com/kubeshop/testkube/cmd/testworkflow-init/orchestration"
)

func TestSetupAbortHandler(t *testing.T) {
	orchestration.Initialize()

	tests := []struct {
		name        string
		detach      bool
		wantAborted bool
	}{
		{
			name:        "aborts executions when the context ends during the run",
			detach:      false,
			wantAborted: true,
		},
		{
			name:        "never aborts once the handler is detached",
			detach:      true,
			wantAborted: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			orchestration.Executions.ClearAbortedStatus()
			t.Cleanup(orchestration.Executions.ClearAbortedStatus)

			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				stop := setupAbortHandler(ctx)
				if tt.detach {
					assert.True(t, stop(), "handler should detach before the context ends")
				} else {
					defer stop()
				}
				cancel()
				synctest.Wait()

				assert.Equal(t, tt.wantAborted, orchestration.Executions.IsAborted())
			})
		})
	}
}
