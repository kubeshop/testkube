package agent

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/grpc"

	"github.com/kubeshop/testkube/internal/config"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/cloud"
)

var errStreamEnded = errors.New("stream ended")

// eventStreamClient serves the given events on GetEventStream, then ends the stream.
type eventStreamClient struct {
	cloud.TestKubeCloudAPIClient
	events []*cloud.Event
}

func (c *eventStreamClient) GetEventStream(_ context.Context, _ *cloud.EventStreamRequest, _ ...grpc.CallOption) (cloud.TestKubeCloudAPI_GetEventStreamClient, error) {
	return &eventStream{events: c.events}, nil
}

type eventStream struct {
	grpc.ClientStream
	events []*cloud.Event
}

func (s *eventStream) Recv() (*cloud.EventStreamData, error) {
	if len(s.events) == 0 {
		return nil, errStreamEnded
	}
	next := s.events[0]
	s.events = s.events[1:]
	return &cloud.EventStreamData{Event: next}, nil
}

type recordingEmitter struct {
	events []testkube.Event
}

func (e *recordingEmitter) Notify(event testkube.Event) {
	e.events = append(e.events, event)
}

func TestEventsReaderLoop_QualityGateVerdictChange(t *testing.T) {
	change := testkube.QualityGateVerdictChange{
		GateId:          "gate-1",
		GateName:        "release",
		EvaluationId:    "evaluation-1",
		SnapshotId:      "snapshot-2",
		Subject:         map[string]string{"release": "1.4"},
		PreviousVerdict: "pending",
		Verdict:         "blocked",
		BlockingChecks:  []string{"e2e"},
	}
	data, err := json.Marshal(change)
	require.NoError(t, err)

	client := &eventStreamClient{events: []*cloud.Event{{
		Id:       "snapshot-2",
		Resource: &cloud.EventResource{Type: string(testkube.QUALITYGATEEVALUATION_EventResource), Id: "evaluation-1"},
		Type:     string(testkube.BECOME_QUALITYGATE_BLOCKED_EventType),
		Data:     data,
	}}}
	emitter := &recordingEmitter{}
	ag, err := NewAgent(zap.NewNop().Sugar(), nil, client, "cluster", "cluster", &config.ProContext{EnvID: "env-1"}, "", emitter)
	require.NoError(t, err)

	err = ag.runEventsReaderLoop(context.Background())
	require.ErrorIs(t, err, errStreamEnded)

	require.Len(t, emitter.events, 1)
	got := emitter.events[0]
	assert.Equal(t, "snapshot-2", got.Id)
	assert.Equal(t, testkube.BECOME_QUALITYGATE_BLOCKED_EventType, got.Type())
	assert.Equal(t, testkube.QUALITYGATEEVALUATION_EventResource, *got.Resource)
	assert.Equal(t, "evaluation-1", got.ResourceId)
	assert.Equal(t, "env-1", got.GroupId)
	assert.True(t, got.External)
	assert.Nil(t, got.TestWorkflowExecution)
	require.NotNil(t, got.QualityGateVerdictChange)
	assert.Equal(t, change, *got.QualityGateVerdictChange)
}
