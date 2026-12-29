package runner

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"

	"github.com/kubeshop/testkube/pkg/controlplaneclient"
)

func TestAgentLoop_Start_StopsDuringReconnectionDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		errUnavailable := errors.New("server unavailable")
		client := controlplaneclient.NewMockClient(gomock.NewController(t))
		client.EXPECT().ProcessExecutionNotificationRequests(gomock.Any(), gomock.Any()).Return(errUnavailable)
		client.EXPECT().ProcessExecutionServiceNotificationRequests(gomock.Any(), gomock.Any()).Return(errUnavailable)
		client.EXPECT().ProcessExecutionParallelWorkerNotificationRequests(gomock.Any(), gomock.Any()).Return(errUnavailable)
		loop := &agentLoop{client: client, logger: zap.NewNop().Sugar()}

		const stopAfter = agentLoopReconnectionDelay / 3
		ctx, cancel := context.WithTimeout(t.Context(), stopAfter)
		defer cancel()

		start := time.Now()
		err := loop.Start(ctx, false)

		assert.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, stopAfter, time.Since(start))
	})
}
