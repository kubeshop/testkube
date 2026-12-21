package webhook

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	v1 "github.com/kubeshop/testkube/internal/app/api/metrics"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	cloudwebhook "github.com/kubeshop/testkube/pkg/cloud/data/webhook"
	"github.com/kubeshop/testkube/pkg/maintenance"
)

func TestWebhookListener_MatchMaintenance(t *testing.T) {
	eventType := testkube.END_TESTWORKFLOW_SUCCESS_EventType
	event := testkube.Event{
		Type_:                 &eventType,
		TestWorkflowExecution: &testkube.TestWorkflowExecution{Id: executionID},
	}
	cases := []struct {
		state maintenance.State
		want  bool
	}{
		{state: nil, want: true},
		{state: maintenance.Static(maintenance.None), want: true},
		{state: maintenance.Static(maintenance.Cordon), want: false},
		{state: maintenance.Static(maintenance.ReadOnly), want: false},
	}
	for _, c := range cases {
		t.Run(maintenance.Current(c.state).String(), func(t *testing.T) {
			l := NewWebhookListener("l1", "http://localhost", "", []testkube.EventType{eventType}, "", "", nil, false, nil, nil,
				ListenerWithMaintenance(c.state))
			assert.Equal(t, c.want, l.Match(event))
		})
	}
}

// switchingState is a maintenance.State whose mode the test changes while a delivery runs.
type switchingState struct{ mode atomic.Int32 }

func (s *switchingState) Mode() maintenance.Mode { return maintenance.Mode(s.mode.Load()) }

// Requirement: a delivery that started before the runner went read-only sends no more retries and
// writes no result to the Control Plane.
func TestWebhookListener_NotifyStopsInMaintenance(t *testing.T) {
	state := &switchingState{}
	var calls atomic.Int32
	svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		// The mode changes while the first attempt is in flight.
		state.mode.Store(int32(maintenance.ReadOnly))
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer svr.Close()

	ctrl := gomock.NewController(t)
	repo := cloudwebhook.NewMockWebhookRepository(ctrl)
	repo.EXPECT().CollectExecutionResult(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

	l := NewWebhookListener("l1", svr.URL, "", testEventTypes, "", "", nil, false, nil, nil,
		listenerWithMetrics(v1.NewMetrics()),
		listenerWithWebhookResultsRepository(repo),
		ListenerWithMaintenance(state))
	l.sendRetryBaseDelay = time.Millisecond

	r := l.Notify(testkube.Event{Type_: testkube.EventStartTestWorkflow, TestWorkflowExecution: exampleExecution()})

	assert.Equal(t, int32(1), calls.Load(), "no retry after the runner went read-only")
	assert.Contains(t, r.Error(), "maintenance mode")
}

// Requirement: in cordon the result of a delivery is still collected, because cordon writes.
func TestWebhookListener_NotifyCollectsInCordon(t *testing.T) {
	state := &switchingState{}
	svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		state.mode.Store(int32(maintenance.Cordon))
		w.WriteHeader(http.StatusOK)
	}))
	defer svr.Close()

	ctrl := gomock.NewController(t)
	repo := cloudwebhook.NewMockWebhookRepository(ctrl)
	repo.EXPECT().CollectExecutionResult(gomock.Any(), gomock.Any(), "l1", "", http.StatusOK).Times(1)

	l := NewWebhookListener("l1", svr.URL, "", testEventTypes, "", "", nil, false, nil, nil,
		listenerWithMetrics(v1.NewMetrics()),
		listenerWithWebhookResultsRepository(repo),
		ListenerWithMaintenance(state))

	r := l.Notify(testkube.Event{Type_: testkube.EventStartTestWorkflow, TestWorkflowExecution: exampleExecution()})
	assert.Equal(t, "", r.Error())
}

// Requirement: the mode can change after Match; the first attempt is not sent in maintenance.
func TestWebhookListener_NotifySendsNothingInMaintenance(t *testing.T) {
	var calls atomic.Int32
	svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer svr.Close()

	l := NewWebhookListener("l1", svr.URL, "", testEventTypes, "", "", nil, false, nil, nil,
		listenerWithMetrics(v1.NewMetrics()),
		ListenerWithMaintenance(maintenance.Static(maintenance.Cordon)))

	r := l.Notify(testkube.Event{Type_: testkube.EventStartTestWorkflow, TestWorkflowExecution: exampleExecution()})
	assert.Equal(t, int32(0), calls.Load())
	assert.Contains(t, r.Error(), "maintenance mode")
}

// Requirement: a retry stopped in cordon records the subscriber's last response, not status 0.
func TestWebhookListener_StoppedRetryKeepsTheLastStatus(t *testing.T) {
	state := &switchingState{}
	svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		state.mode.Store(int32(maintenance.Cordon))
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer svr.Close()

	ctrl := gomock.NewController(t)
	repo := cloudwebhook.NewMockWebhookRepository(ctrl)
	repo.EXPECT().CollectExecutionResult(gomock.Any(), gomock.Any(), "l1", gomock.Any(), http.StatusBadGateway).Times(1)

	l := NewWebhookListener("l1", svr.URL, "", testEventTypes, "", "", nil, false, nil, nil,
		listenerWithMetrics(v1.NewMetrics()),
		listenerWithWebhookResultsRepository(repo),
		ListenerWithMaintenance(state))
	l.sendRetryBaseDelay = time.Millisecond

	r := l.Notify(testkube.Event{Type_: testkube.EventStartTestWorkflow, TestWorkflowExecution: exampleExecution()})
	assert.Contains(t, r.Error(), "maintenance mode")
}
