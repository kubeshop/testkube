package agent

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/kubeshop/testkube/internal/config"
	"github.com/kubeshop/testkube/pkg/cloud"
)

// sendOnlyClient implements just the Send stream of the Control Plane client. Any other call
// panics on the nil embedded interface, which is what proves the health check loop makes none.
type sendOnlyClient struct {
	cloud.TestKubeCloudAPIClient
	sent chan *cloud.WebsocketData
}

func (c *sendOnlyClient) Send(_ context.Context, _ ...grpc.CallOption) (cloud.TestKubeCloudAPI_SendClient, error) {
	return &recordingSendStream{sent: c.sent}, nil
}

type recordingSendStream struct {
	grpc.ClientStream
	sent chan *cloud.WebsocketData
}

func (s *recordingSendStream) Send(msg *cloud.WebsocketData) error {
	s.sent <- msg
	return nil
}

func (s *recordingSendStream) CloseAndRecv() (*emptypb.Empty, error) {
	return &emptypb.Empty{}, nil
}

func TestEventLoop_SendsHealthChecksWithoutEvents(t *testing.T) {
	client := &sendOnlyClient{sent: make(chan *cloud.WebsocketData, 10)}
	ag, err := NewAgent(zap.NewNop().Sugar(), nil, client, "cluster", "cluster", &config.ProContext{}, "", nil)
	require.NoError(t, err)
	ag.healthInterval = 10 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- ag.runEventLoop(ctx) }()

	for i := 0; i < 2; i++ {
		select {
		case msg := <-client.sent:
			assert.Equal(t, cloud.Opcode_HEALTH_CHECK, msg.Opcode)
			assert.Empty(t, msg.Body)
		case <-time.After(5 * time.Second):
			t.Fatal("no health check sent")
		}
	}

	cancel()
	select {
	case err := <-done:
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("health check loop did not stop on cancellation")
	}
}

// cancelOnSendClient cancels the context of the loop inside Send, so the cancel always comes while
// a send is in flight, the case that the timing of a busy machine only hits sometimes.
type cancelOnSendClient struct {
	cloud.TestKubeCloudAPIClient
	cancel context.CancelFunc
}

func (c *cancelOnSendClient) Send(_ context.Context, _ ...grpc.CallOption) (cloud.TestKubeCloudAPI_SendClient, error) {
	return &cancelOnSendStream{cancel: c.cancel}, nil
}

type cancelOnSendStream struct {
	cloud.TestKubeCloudAPI_SendClient
	cancel context.CancelFunc
}

func (s *cancelOnSendStream) Send(_ *cloud.WebsocketData) error {
	s.cancel()
	return context.Canceled
}

func TestEventLoop_ReturnsCancelErrorWhenCancelledDuringSend(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	ag, err := NewAgent(zap.NewNop().Sugar(), nil, &cancelOnSendClient{cancel: cancel}, "cluster", "cluster", &config.ProContext{}, "", nil)
	require.NoError(t, err)
	ag.healthInterval = time.Millisecond

	assert.ErrorIs(t, ag.runEventLoop(ctx), context.Canceled)
}

// cancelOnOpenClient cancels the context of the loop when the loop opens the stream, so the loop
// sees the cancel in its select and not in a send.
type cancelOnOpenClient struct {
	cloud.TestKubeCloudAPIClient
	cancel context.CancelFunc
}

func (c *cancelOnOpenClient) Send(_ context.Context, _ ...grpc.CallOption) (cloud.TestKubeCloudAPI_SendClient, error) {
	c.cancel()
	return &recordingSendStream{sent: make(chan *cloud.WebsocketData, 1)}, nil
}
