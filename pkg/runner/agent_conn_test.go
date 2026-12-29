package runner

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/kubeshop/testkube/internal/config"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/cloud"
	"github.com/kubeshop/testkube/pkg/controlplaneclient"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
)

// Simple mock event emitter
type simpleMockEventEmitter struct{}

func (m *simpleMockEventEmitter) Notify(event testkube.Event) {}

// limitStreams fails the test when the agent loop opens too many streams, and then blocks each new stream.
// The clock of a synctest bubble moves only when all goroutines block, so a loop without a delay would never end.
func limitStreams(t *testing.T) grpc.ServerOption {
	const limit = 100
	var streams atomic.Int32
	return grpc.StreamInterceptor(func(srv any, stream grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		n := streams.Add(1)
		if n < limit {
			return handler(srv, stream)
		}
		if n == limit {
			t.Errorf("the agent loop opened %d streams, so it reconnects without a delay", limit)
		}
		<-stream.Context().Done()
		return stream.Context().Err()
	})
}

func TestAgentLoop_Start_Reconnects(t *testing.T) {
	const recvTimeout = time.Second
	// The time is sufficient for two receive timeouts, each with a reconnect delay after it.
	const twoReconnects = 2*(recvTimeout+agentLoopReconnectionDelay) + 500*time.Millisecond

	tests := []struct {
		name                string
		requestsErr         error
		silentRequests      bool
		silentNotifications bool
		runFor              time.Duration
		connections         func(*testGRPCServer) int
		want                int
	}{
		{
			name:        "after a delay when the server returns an error",
			requestsErr: status.Error(codes.Unavailable, "server unavailable"),
			runFor:      5 * time.Second,
			connections: (*testGRPCServer).GetCallCount,
			want:        2,
		},
		{
			name:           "after a receive timeout and a delay when the runner requests are silent",
			silentRequests: true,
			runFor:         twoReconnects,
			connections:    (*testGRPCServer).GetCallCount,
			want:           3,
		},
		{
			name:                "after a receive timeout and a delay when the notifications are silent",
			silentNotifications: true,
			runFor:              twoReconnects,
			connections:         (*testGRPCServer).GetNotificationStreamCallCount,
			want:                3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				grpcServer, conn, server := createTestGRPCServer(&testGRPCServer{
					getRunnerRequestsErrorToReturn:                   tt.requestsErr,
					getRunnerRequestSendPing:                         !tt.silentRequests,
					getTestWorkflowNotificationsSendPing:             !tt.silentNotifications,
					getTestWorkflowServiceNotificationsSendPing:      true,
					getTestWorkflowParallelStepNotificationsSendPing: true,
				}, limitStreams(t))
				defer grpcServer.Stop()
				defer conn.Close()

				logger := zap.NewNop().Sugar()
				proContext := config.ProContext{Agent: config.ProContextAgent{ID: "test-agent"}}
				client := controlplaneclient.New(cloud.NewTestKubeCloudAPIClient(conn), proContext, controlplaneclient.ClientOptions{
					StorageSkipVerify: true,
					Runtime:           controlplaneclient.RuntimeConfig{Namespace: "test-namespace"},
					SendTimeout:       100 * time.Second,
					RecvTimeout:       recvTimeout,
				}, logger)
				agent := newAgentLoop(
					&MockRunner{},
					executionworkertypes.NewMockWorker(nil),
					logger,
					&simpleMockEventEmitter{},
					client,
					testworkflowconfig.ControlPlaneConfig{},
					proContext,
					"test-org",
					"test-env",
				)
				ctx, cancel := context.WithTimeout(t.Context(), tt.runFor)
				defer cancel()

				err := agent.Start(ctx, true)

				assert.ErrorContains(t, err, "context deadline exceeded")
				assert.Equal(t, tt.want, tt.connections(server))
			})
		})
	}
}
