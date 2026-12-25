package event

import (
	"slices"
	"sync"

	"go.uber.org/zap"

	"github.com/kubeshop/testkube/pkg/event/kind/common"
	"github.com/kubeshop/testkube/pkg/log"
)

func NewLoader() *loader {
	return &loader{
		Log:     log.DefaultLogger,
		Loaders: make([]common.ListenerLoader, 0),
	}
}

// loader updates list of available listeners in the background as we don't want to load them on each event
type loader struct {
	Log     *zap.SugaredLogger
	Loaders []common.ListenerLoader
	mu      sync.Mutex
}

// RegisterLoader registers a new loader. It is safe to call while the reconcile loop runs.
func (s *loader) RegisterLoader(loader common.ListenerLoader) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Loaders = append(s.Loaders, loader)
}

// Reconcile loop for reconciling listeners from different sources
func (s *loader) Reconcile() (listeners common.Listeners) {
	// Load can be slow, so it runs without the lock.
	s.mu.Lock()
	loaders := slices.Clone(s.Loaders)
	s.mu.Unlock()

	listeners = make(common.Listeners, 0)
	for _, loader := range loaders {
		l, err := loader.Load()
		log.Tracef(s.Log, "Got listeners from loader %T %+v\n", loader, l)

		if err != nil {
			s.Log.Warnw("error loading listeners", "error", err)
			continue
		}
		listeners = append(listeners, l...)
	}

	return listeners
}
