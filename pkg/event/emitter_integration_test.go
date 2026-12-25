package event

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/kubeshop/testkube/internal/config"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/event/bus"
	"github.com/kubeshop/testkube/pkg/event/kind/dummy"
	"github.com/kubeshop/testkube/pkg/repository/leasebackend"
	"github.com/kubeshop/testkube/pkg/utils"
	"github.com/kubeshop/testkube/pkg/utils/test"
)

var (
	cfg, _ = config.Get()
)

// tests based on real NATS event bus

// subscribedSignalBus closes subscribed when the emitter has its subscription.
type subscribedSignalBus struct {
	bus.Bus
	subscribed chan struct{}
}

func (b *subscribedSignalBus) SubscribeTopic(topic, queue string, handler bus.Handler) error {
	err := b.Bus.SubscribeTopic(topic, queue, handler)
	if err == nil {
		close(b.subscribed)
	}
	return err
}

// startListeningNATS starts the emitter and returns when it is subscribed. NATS handles the
// commands of one connection in order, so the subscription receives each later event of the emitter.
func startListeningNATS(t *testing.T, emitter *Emitter) {
	t.Helper()
	signal := &subscribedSignalBus{Bus: emitter.bus, subscribed: make(chan struct{})}
	emitter.bus = signal
	go emitter.Listen(t.Context())
	select {
	case <-signal.subscribed:
	case <-time.After(10 * time.Second):
		require.FailNow(t, "the emitter did not subscribe")
	}
}

// waitForEarlierEvents sends a marker event and waits for its delivery. The emitter matches events
// one at a time and in order, so it has then matched all events that the test sent before.
func waitForEarlierEvents(t *testing.T, emitter *Emitter) {
	t.Helper()
	marker := &dummy.DummyListener{Id: "marker", SelectorString: "type=marker"}
	emitter.Register(marker)
	execution := testkube.NewExecutionWithID("executionID-marker", "marker")
	execution.Workflow.Labels = map[string]string{"type": "marker"}
	emitter.Notify(testkube.Event{Id: "marker", Type_: testkube.EventStartTestWorkflow, TestWorkflowExecution: execution})
	waitForNotification(t, marker)
}

func waitForNotification(t *testing.T, listeners ...*dummy.DummyListener) {
	t.Helper()
	require.Eventually(t, func() bool {
		count := 0
		for _, listener := range listeners {
			count += listener.GetNotificationCount()
		}
		return count > 0
	}, 10*time.Second, 5*time.Millisecond)
}

func GetTestNATSEmitter(mockCtrl *gomock.Controller) *Emitter {
	os.Setenv("DEBUG", "true")
	// configure NATS event bus
	nc, err := bus.NewNATSEncodedConnection(bus.ConnectionConfig{
		NatsURI: cfg.NatsURI,
	})

	if err != nil {
		panic(err)
	}
	mockLeaseRepository := leasebackend.NewMockRepository(mockCtrl)
	mockLeaseRepository.EXPECT().
		TryAcquire(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(true, nil).AnyTimes()
	// Emitters with the same subject share a queue group, and NATS gives each event to only one of
	// them. A unique subject keeps the events away from an emitter of another test.
	subjectRoot := "agentevents-" + utils.RandAlphanum(10)
	return NewEmitter(bus.NewNATSBus(nc, bus.ConnectionConfig{NatsURI: cfg.NatsURI}), mockLeaseRepository, subjectRoot, "", DefaultEventTTL, DefaultEventCacheCapacity)
}

func TestEmitter_NATS_Register_Integration(t *testing.T) {
	test.IntegrationTest(t)

	t.Run("Register adds new listener", func(t *testing.T) {
		mockCtrl := gomock.NewController(t)
		defer mockCtrl.Finish()
		// given
		emitter := GetTestNATSEmitter(mockCtrl)
		// when
		emitter.Register(&dummy.DummyListener{Id: "l1"})

		// then
		assert.Equal(t, 1, len(emitter.listeners))

		t.Log("T1 completed")
	})
}

func TestEmitter_NATS_Listen_Integration(t *testing.T) {
	test.IntegrationTest(t)

	t.Run("listener handles only given events based on selectors", func(t *testing.T) {
		mockCtrl := gomock.NewController(t)
		defer mockCtrl.Finish()
		// given
		emitter := GetTestNATSEmitter(mockCtrl)
		// given listener with matching selector
		listener1 := &dummy.DummyListener{Id: "l1", SelectorString: "type=OnlyMe"}
		// and listener with non-matching selector
		listener2 := &dummy.DummyListener{Id: "l2", SelectorString: "type=NotMe"}

		// and emitter with registered listeners
		emitter.Register(listener1)
		emitter.Register(listener2)

		startListeningNATS(t, emitter)

		// events
		event1 := newExampleTestEvent3()
		event1.TestWorkflowExecution.Workflow.Labels = map[string]string{"type": "OnlyMe"}
		event2 := newExampleTestEvent4()

		// when
		emitter.Notify(event1)
		emitter.Notify(event2)

		// then
		waitForNotification(t, listener1)
		waitForEarlierEvents(t, emitter)
		assert.Equal(t, 1, listener1.GetNotificationCount())
		assert.Equal(t, 0, listener2.GetNotificationCount())
		t.Log("T3 completed")
	})

}

func TestEmitter_NATS_Notify_Integration(t *testing.T) {
	test.IntegrationTest(t)

	t.Run("notifies listeners in queue groups", func(t *testing.T) {
		mockCtrl := gomock.NewController(t)
		defer mockCtrl.Finish()
		// given
		emitter := GetTestNATSEmitter(mockCtrl)
		// and 2 listeners subscribed to the same queue
		// * first on pod1
		listener1 := &dummy.DummyListener{Id: "l3", NotificationCount: 0}
		// * second on pod2
		listener2 := &dummy.DummyListener{Id: "l3", NotificationCount: 0}

		emitter.Register(listener1)
		emitter.Register(listener2)

		startListeningNATS(t, emitter)

		// when event sent to queue group
		emitter.Notify(newExampleTestEvent3())

		// then listeners should be notified at least once
		waitForNotification(t, listener1, listener2)
	})
}

func TestEmitter_NATS_Reconcile_Integration(t *testing.T) {
	test.IntegrationTest(t)

	t.Run("emitter refersh listeners in reconcile loop", func(t *testing.T) {
		mockCtrl := gomock.NewController(t)
		defer mockCtrl.Finish()
		// given
		emitter := GetTestNATSEmitter(mockCtrl)
		// given listener with matching selector
		listener1 := &dummy.DummyListener{Id: "l1", SelectorString: "type=listener1"}
		// and listener with second matic selector
		listener2 := &dummy.DummyListener{Id: "l2", SelectorString: "type=listener2"}

		// and emitter with registered listeners
		emitter.Register(listener1)
		emitter.Register(listener2)

		startListeningNATS(t, emitter)

		// events
		event1 := newExampleTestEvent3()
		event1.TestWorkflowExecution.Workflow.Labels = map[string]string{"type": "listener1"}
		event2 := newExampleTestEvent4()
		event2.TestWorkflowExecution.Workflow.Labels = map[string]string{"type": "listener2"}

		// when
		emitter.Notify(event1)
		emitter.Notify(event2)

		// then
		waitForNotification(t, listener1)
		waitForNotification(t, listener2)
		waitForEarlierEvents(t, emitter)
		assert.Equal(t, 1, listener1.GetNotificationCount())
		assert.Equal(t, 1, listener2.GetNotificationCount())
	})

}

func newExampleTestEvent3() testkube.Event {
	return testkube.Event{
		Id:                    "eventID3",
		Type_:                 testkube.EventStartTestWorkflow,
		TestWorkflowExecution: testkube.NewExecutionWithID("executionID3", "test"),
	}
}

func newExampleTestEvent4() testkube.Event {
	return testkube.Event{
		Id:                    "eventID4",
		Type_:                 testkube.EventStartTestWorkflow,
		TestWorkflowExecution: testkube.NewExecutionWithID("executionID4", "test"),
	}
}
