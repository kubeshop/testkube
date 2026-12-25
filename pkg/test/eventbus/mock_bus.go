package eventbus

import (
	"sync"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/event/bus"
)

var _ bus.Bus = (*EventBusMock)(nil)

type EventBusMock struct {
	events sync.Map
}

type mockSubscription struct {
	events chan testkube.Event
	done   chan struct{}
}

func newMockSubscription(handler bus.Handler) *mockSubscription {
	s := &mockSubscription{events: make(chan testkube.Event), done: make(chan struct{})}
	go func() {
		for {
			select {
			case e := <-s.events:
				handler(e)
			case <-s.done:
				return
			}
		}
	}()
	return s
}

// publish gives up when the subscription ends, because then no goroutine receives the event.
func (s *mockSubscription) publish(event testkube.Event) {
	select {
	case s.events <- event:
	case <-s.done:
	}
}

func NewEventBusMock() *EventBusMock {
	return &EventBusMock{}
}

func (b *EventBusMock) ListQueues() []string {
	var keys []string
	b.events.Range(func(key, value any) bool {
		keys = append(keys, key.(string))
		return true
	})
	return keys
}

func (b *EventBusMock) Publish(event testkube.Event) error {
	b.events.Range(func(key, e interface{}) bool {
		e.(*mockSubscription).publish(event)
		return true
	})
	return nil
}
func (b *EventBusMock) Subscribe(queue string, handler bus.Handler) error {
	b.events.Store(queue, newMockSubscription(handler))
	return nil
}

func (b *EventBusMock) PublishTopic(topic string, event testkube.Event) error {
	b.events.Range(func(key, e interface{}) bool {
		e.(*mockSubscription).publish(event)
		return true
	})
	return nil
}
func (b *EventBusMock) SubscribeTopic(topic, queue string, handler bus.Handler) error {
	b.events.Store(queue, newMockSubscription(handler))
	return nil
}

func (b *EventBusMock) Unsubscribe(queue string) error {
	if s, ok := b.events.LoadAndDelete(queue); ok {
		close(s.(*mockSubscription).done)
	}
	return nil
}

func (b *EventBusMock) Close() error {
	b.events.Range(func(key, _ interface{}) bool {
		_ = b.Unsubscribe(key.(string))
		return true
	})
	return nil
}
