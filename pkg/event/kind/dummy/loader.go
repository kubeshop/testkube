package dummy

import (
	"fmt"
	"sync"

	"github.com/kubeshop/testkube/pkg/event/kind/common"
)

type DummyLoader struct {
	IdPrefix          string
	Err               error
	SelectorString    string
	listenersOverride []common.Listener
	mu                sync.Mutex
}

// SetListeners replaces the listeners that Load returns.
func (r *DummyLoader) SetListeners(listeners []common.Listener) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listenersOverride = listeners
}

func (r *DummyLoader) Kind() string {
	return "dummy"
}

func (r *DummyLoader) Load() (common.Listeners, error) {
	if r.Err != nil {
		return nil, r.Err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.listenersOverride != nil {
		return r.listenersOverride, nil
	}
	return common.Listeners{
		&DummyListener{Id: r.name(1), SelectorString: r.SelectorString},
		&DummyListener{Id: r.name(2), SelectorString: r.SelectorString},
	}, nil
}

func (r *DummyLoader) name(i int) string {
	return fmt.Sprintf("%s.%d", r.IdPrefix, i)
}
