package maintenance

import (
	"context"
	"sync/atomic"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/kubeshop/testkube/pkg/cloud"
)

// refreshTimeout bounds one GetProContext call of the watcher.
const refreshTimeout = 15 * time.Second

// Source reads the maintenance modes of the Control Plane and of this runner.
type Source interface {
	Modes(ctx context.Context) (controlPlane Mode, runner Mode, err error)
}

// ProContextGetter is the part of the Control Plane gRPC client that Source needs.
type ProContextGetter interface {
	GetProContext(ctx context.Context, in *emptypb.Empty, opts ...grpc.CallOption) (*cloud.ProContextResponse, error)
}

type proContextSource struct {
	client ProContextGetter
	md     metadata.MD
}

// NewProContextSource reads the modes through GetProContext, sending md (the agent's api-key,
// organization-id and agent-id) as outgoing metadata.
func NewProContextSource(client ProContextGetter, md metadata.MD) Source {
	return &proContextSource{client: client, md: md}
}

func (s *proContextSource) Modes(ctx context.Context) (Mode, Mode, error) {
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	if s.md != nil {
		ctx = metadata.NewOutgoingContext(ctx, s.md)
	}
	res, err := s.client.GetProContext(ctx, &emptypb.Empty{})
	if err != nil {
		return None, None, err
	}
	controlPlane, runner := ModesFromProContext(res)
	return controlPlane, runner, nil
}

// ModesFromProContext returns the Control Plane mode and the runner mode of a GetProContext response.
func ModesFromProContext(res *cloud.ProContextResponse) (controlPlane Mode, runner Mode) {
	return FromProto(res.GetMaintenanceMode()), FromProto(res.GetAgent().GetMaintenanceMode())
}

// Watcher is a State that follows the modes in the Control Plane.
type Watcher struct {
	source   Source
	interval time.Duration
	log      *zap.SugaredLogger
	current  atomic.Int32
}

// DefaultPollInterval is how often a Watcher reads the modes when no positive interval is given.
const DefaultPollInterval = 15 * time.Second

// NewWatcher returns a Watcher that starts in initial and polls source every interval once Run is
// called. An interval that is not positive (MAINTENANCE_POLL_INTERVAL=0s) would make Run panic and
// stop the whole agent, so it falls back to DefaultPollInterval.
func NewWatcher(source Source, initial Mode, interval time.Duration, log *zap.SugaredLogger) *Watcher {
	if interval <= 0 {
		log.Warnw("the maintenance poll interval must be positive, using the default",
			"interval", interval.String(), "default", DefaultPollInterval.String())
		interval = DefaultPollInterval
	}
	w := &Watcher{source: source, interval: interval, log: log}
	w.current.Store(int32(initial))
	return w
}

// Mode returns the stricter of the Control Plane mode and the runner mode last read.
func (w *Watcher) Mode() Mode {
	return Mode(w.current.Load())
}

// Refresh reads the modes once. On error the current mode stays.
func (w *Watcher) Refresh(ctx context.Context) error {
	controlPlane, runner, err := w.source.Modes(ctx)
	if err != nil {
		return err
	}
	next := Max(controlPlane, runner)
	previous := Mode(w.current.Swap(int32(next)))
	if previous != next {
		w.log.Infow("maintenance mode changed", "from", previous.String(), "to", next.String(),
			"controlPlane", controlPlane.String(), "runner", runner.String())
	}
	return nil
}

// Run refreshes the mode every interval until ctx is done. It always returns nil.
func (w *Watcher) Run(ctx context.Context) error {
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if err := w.Refresh(ctx); err != nil && ctx.Err() == nil {
				w.log.Warnw("cannot refresh the maintenance mode, keeping the last known one",
					"mode", w.Mode().String(), "error", err)
			}
		}
	}
}
