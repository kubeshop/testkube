package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestAgent_RunWithReconnect(t *testing.T) {
	tests := map[string]struct {
		// fn is the loop. It gets the cancel function of the context.
		fn            func(cancel context.CancelFunc) error
		wantReconnect bool
	}{
		"stops when the loop returns nil after a cancel": {
			fn: func(cancel context.CancelFunc) error {
				cancel()
				return nil
			},
		},
		"stops during the reconnection delay when a cancel comes": {
			fn: func(cancel context.CancelFunc) error {
				time.AfterFunc(10*time.Millisecond, cancel)
				return errors.New("connection lost")
			},
			wantReconnect: true,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			core, logs := observer.New(zapcore.InfoLevel)
			ag := &Agent{logger: zap.New(core).Sugar()}
			start := time.Now()

			err := ag.runWithReconnect(ctx, "loop", func(context.Context) error { return tt.fn(cancel) })

			assert.ErrorIs(t, err, context.Canceled)
			assert.Less(t, time.Since(start), reconnectionLoopDelay)
			assert.Equal(t, tt.wantReconnect, logs.FilterMessage("agent connection closed, reconnecting after delay").Len() == 1)
		})
	}
}
