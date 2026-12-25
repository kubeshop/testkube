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

func TestAgentLoop_Start_SimpleReconnectionDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Create test gRPC server and client
		testServer := &testGRPCServer{
			getRunnerRequestsErrorToReturn:                   status.Error(codes.Unavailable, "server unavailable"),
			getRunnerRequestSendPing:                         true,
			getTestWorkflowNotificationsSendPing:             true,
			getTestWorkflowServiceNotificationsSendPing:      true,
			getTestWorkflowParallelStepNotificationsSendPing: true,
		}
		grpcServer, conn, testServer := createTestGRPCServer(testServer, limitStreams(t))
		defer grpcServer.Stop()
		defer conn.Close()

		// Create real gRPC client
		grpcClient := cloud.NewTestKubeCloudAPIClient(conn)

		// Create control plane client
		mockClient := controlplaneclient.New(grpcClient, config.ProContext{
			Agent: config.ProContextAgent{
				ID: "test-agent",
			},
		}, controlplaneclient.ClientOptions{
			StorageSkipVerify: true,
			Runtime: controlplaneclient.RuntimeConfig{
				Namespace: "test-namespace",
			},
			SendTimeout: 5 * time.Second,
			RecvTimeout: 5 * time.Second,
		}, zap.NewNop().Sugar())

		// Create mocks for other dependencies
		mockRunner := &MockRunner{}
		mockWorker := executionworkertypes.NewMockWorker(nil)
		mockEmitter := &simpleMockEventEmitter{}

		logger := zap.NewExample().Sugar()

		// Create agent loop
		agent := newAgentLoop(
			mockRunner,
			mockWorker,
			logger,
			mockEmitter,
			mockClient,
			testworkflowconfig.ControlPlaneConfig{},
			config.ProContext{
				Agent: config.ProContextAgent{
					ID: "test-agent",
				},
			},
			"test-org",
			"test-env",
		)

		// Create context with timeout
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// Start the agent loop
		err := agent.Start(ctx, true)

		// Should return context deadline exceeded error (expected) and should have made multiple calls
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "context deadline exceeded")
		assert.Equal(t, 2, testServer.GetCallCount(), "one call at the start and one after the reconnect delay")
	})
}

func TestAgentLoop_GetRunnerRequests_ReconnectionOnReceiveTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		testServer := &testGRPCServer{
			getRunnerRequestSendPing:                         false,
			getTestWorkflowNotificationsSendPing:             true,
			getTestWorkflowServiceNotificationsSendPing:      true,
			getTestWorkflowParallelStepNotificationsSendPing: true,
		}
		grpcServer, conn, testServer := createTestGRPCServer(testServer, limitStreams(t))
		defer grpcServer.Stop()
		defer conn.Close()

		grpcClient := cloud.NewTestKubeCloudAPIClient(conn)

		testTimeout := time.Second

		mockClient := controlplaneclient.New(grpcClient, config.ProContext{
			Agent: config.ProContextAgent{
				ID: "test-agent",
			},
		}, controlplaneclient.ClientOptions{
			StorageSkipVerify: true,
			Runtime: controlplaneclient.RuntimeConfig{
				Namespace: "test-namespace",
			},
			SendTimeout: 100 * time.Second,
			RecvTimeout: testTimeout,
		}, zap.NewExample().Sugar())

		// Create mocks for other dependencies
		mockRunner := &MockRunner{}
		mockWorker := executionworkertypes.NewMockWorker(nil)
		mockEmitter := &simpleMockEventEmitter{}

		// Enable debug logging to see what's happening
		logger := zap.NewExample().Sugar()

		// Create agent loop
		agent := newAgentLoop(
			mockRunner,
			mockWorker,
			logger,
			mockEmitter,
			mockClient,
			testworkflowconfig.ControlPlaneConfig{},
			config.ProContext{
				Agent: config.ProContextAgent{
					ID: "test-agent",
				},
			},
			"test-org",
			"test-env",
		)

		// Create context with timeout long enough for two receive timeouts and reconnect delays.
		ctx, cancel := context.WithTimeout(context.Background(), 2*(testTimeout+agentLoopReconnectionDelay)+500*time.Millisecond)
		defer cancel()

		// Start the agent loop
		err := agent.Start(ctx, true)

		// Should return context deadline exceeded error (expected) and should have made multiple calls
		// due to receive timeout causing reconnections
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "context deadline exceeded")

		// Should have made multiple calls due to receive timeout reconnections
		assert.Equal(t, 3, testServer.GetCallCount(),
			"one call at the start and one after each receive timeout and reconnect delay")
	})
}

func TestAgentLoop_GetNotifications_ReconnectionOnReceiveTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		testServer := &testGRPCServer{
			getRunnerRequestSendPing:                         true,
			getTestWorkflowNotificationsSendPing:             false,
			getTestWorkflowServiceNotificationsSendPing:      true,
			getTestWorkflowParallelStepNotificationsSendPing: true,
		}
		grpcServer, conn, testServer := createTestGRPCServer(testServer, limitStreams(t))
		defer grpcServer.Stop()
		defer conn.Close()

		grpcClient := cloud.NewTestKubeCloudAPIClient(conn)

		testTimeout := time.Second

		mockClient := controlplaneclient.New(grpcClient, config.ProContext{
			Agent: config.ProContextAgent{
				ID: "test-agent",
			},
		}, controlplaneclient.ClientOptions{
			StorageSkipVerify: true,
			Runtime: controlplaneclient.RuntimeConfig{
				Namespace: "test-namespace",
			},
			SendTimeout: 100 * time.Second,
			RecvTimeout: testTimeout,
		}, zap.NewExample().Sugar())

		// Create mocks for other dependencies
		mockRunner := &MockRunner{}
		mockWorker := executionworkertypes.NewMockWorker(nil)
		mockEmitter := &simpleMockEventEmitter{}

		// Enable debug logging to see what's happening
		logger := zap.NewExample().Sugar()

		// Create agent loop
		agent := newAgentLoop(
			mockRunner,
			mockWorker,
			logger,
			mockEmitter,
			mockClient,
			testworkflowconfig.ControlPlaneConfig{},
			config.ProContext{
				Agent: config.ProContextAgent{
					ID: "test-agent",
				},
			},
			"test-org",
			"test-env",
		)

		// Create context with timeout long enough for two receive timeouts and reconnect delays.
		ctx, cancel := context.WithTimeout(context.Background(), 2*(testTimeout+agentLoopReconnectionDelay)+500*time.Millisecond)
		defer cancel()

		// Start the agent loop
		err := agent.Start(ctx, true)

		// Should return context deadline exceeded error (expected) and should have made multiple calls
		// due to receive timeout causing reconnections
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "context deadline exceeded")

		// Should have made multiple notification stream connections due to receive timeout reconnections
		assert.Equal(t, 3, testServer.GetNotificationStreamCallCount(),
			"one stream at the start and one after each receive timeout and reconnect delay")
	})
}
