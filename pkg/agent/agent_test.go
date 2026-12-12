package agent

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"github.com/kubeshop/testkube/internal/config"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/cloud"
)

func TestAgent_RunWithReconnect(t *testing.T) {
	tests := []struct {
		name           string
		cancelOnOpen   bool
		sendEvent      bool
		healthInterval time.Duration
	}{
		{
			name:           "event loop cancelled during a health check send",
			healthInterval: time.Millisecond,
		},
		{
			name:           "event loop cancelled during an event send",
			sendEvent:      true,
			healthInterval: time.Hour,
		},
		{
			name:           "event loop cancelled while it waits",
			cancelOnOpen:   true,
			healthInterval: time.Hour,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			var client cloud.TestKubeCloudAPIClient = &cancelOnSendClient{cancel: cancel}
			if tt.cancelOnOpen {
				client = &cancelOnOpenClient{cancel: cancel}
			}
			core, logs := observer.New(zapcore.InfoLevel)
			ag, err := NewAgent(zap.New(core).Sugar(), nil, client, "cluster", "cluster", &config.ProContext{}, "", nil)
			require.NoError(t, err)
			ag.healthInterval = tt.healthInterval
			if tt.sendEvent {
				go func() {
					select {
					case ag.events <- testkube.Event{Id: "event"}:
					case <-ctx.Done():
					}
				}()
			}

			err = ag.runWithReconnect(ctx, "event loop", ag.runEventLoop)

			assert.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, 1, logs.FilterMessage("starting reconnection loop").Len())
			assert.Zero(t, logs.FilterMessage("agent connection closed, reconnecting after delay").Len())
		})
	}
}
