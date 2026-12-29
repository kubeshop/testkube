package leader

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	waitLimit = 5 * time.Second
	waitTick  = 5 * time.Millisecond
)

type leaseResponse struct {
	leased bool
	err    error
}

type stubLeaseBackend struct {
	responses chan leaseResponse
	calls     atomic.Int32
}

func newStubLeaseBackend(buffer int) *stubLeaseBackend {
	return &stubLeaseBackend{
		responses: make(chan leaseResponse, buffer),
	}
}

func (s *stubLeaseBackend) TryAcquire(ctx context.Context, _, _ string) (bool, error) {
	s.calls.Add(1)
	select {
	case res := <-s.responses:
		return res.leased, res.err
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (s *stubLeaseBackend) push(res leaseResponse) {
	s.responses <- res
}

func TestCoordinatorStartsTasksWhenLeaseAcquired(t *testing.T) {
	backend := newStubLeaseBackend(1)
	backend.push(leaseResponse{leased: true})

	var started atomic.Int32

	task := Task{
		Name: "starter",
		Start: func(ctx context.Context) error {
			started.Add(1)
			<-ctx.Done()
			return nil
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	coord := New(backend, "id-1", "cluster-1", nil, WithCheckInterval(10*time.Millisecond))
	coord.Register(task)

	done := make(chan struct{})
	go func() {
		if err := coord.Run(ctx); err != context.Canceled {
			t.Errorf("expected context.Canceled, got %v", err)
		}
		close(done)
	}()

	require.Eventually(t, func() bool { return started.Load() > 0 }, waitLimit, waitTick)

	cancel()
	require.Eventually(t, func() bool { return isClosed(done) }, waitLimit, waitTick)

	if got := started.Load(); got != 1 {
		t.Fatalf("expected task to start once, got %d", got)
	}
}

func TestCoordinatorStopsTasksWhenLeaseLost(t *testing.T) {
	backend := newStubLeaseBackend(3)
	backend.push(leaseResponse{leased: true})
	backend.push(leaseResponse{leased: true})
	backend.push(leaseResponse{leased: false})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stopped := make(chan struct{})
	task := Task{
		Name: "stopper",
		Start: func(tctx context.Context) error {
			<-tctx.Done()
			close(stopped)
			return nil
		},
	}

	coord := New(backend, "id-1", "cluster-1", nil, WithCheckInterval(10*time.Millisecond))
	coord.Register(task)

	go func() {
		_ = coord.Run(ctx)
	}()

	require.Eventually(t, func() bool { return isClosed(stopped) }, waitLimit, waitTick)
}

func TestCoordinatorRestartsTasksAfterReacquire(t *testing.T) {
	backend := newStubLeaseBackend(5)
	backend.push(leaseResponse{leased: true})
	backend.push(leaseResponse{leased: false})
	backend.push(leaseResponse{leased: true})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	startCount := 0
	stopCount := 0

	task := Task{
		Name: "flappy",
		Start: func(tctx context.Context) error {
			mu.Lock()
			startCount++
			mu.Unlock()

			<-tctx.Done()

			mu.Lock()
			stopCount++
			mu.Unlock()
			return nil
		},
	}

	coord := New(backend, "id-1", "cluster-1", nil, WithCheckInterval(10*time.Millisecond))
	coord.Register(task)

	done := make(chan struct{})
	go func() {
		_ = coord.Run(ctx)
		close(done)
	}()

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return startCount >= 2 && stopCount >= 1
	}, waitLimit, waitTick)

	cancel()
	require.Eventually(t, func() bool { return isClosed(done) }, waitLimit, waitTick)

	mu.Lock()
	defer mu.Unlock()
	if startCount < 2 {
		t.Fatalf("expected task to start at least twice, got %d", startCount)
	}
	if stopCount < 1 {
		t.Fatalf("expected task to stop at least once, got %d", stopCount)
	}
}

func TestCoordinatorTreatsErrorsAsLeaseLoss(t *testing.T) {
	backend := newStubLeaseBackend(3)
	backend.push(leaseResponse{leased: true})
	backend.push(leaseResponse{err: errors.New("boom")})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	stopped := make(chan struct{})
	task := Task{
		Name: "error",
		Start: func(tctx context.Context) error {
			<-tctx.Done()
			close(stopped)
			return nil
		},
	}

	coord := New(backend, "id-1", "cluster-1", nil, WithCheckInterval(10*time.Millisecond))
	coord.Register(task)

	go func() {
		_ = coord.Run(ctx)
	}()

	require.Eventually(t, func() bool { return isClosed(stopped) }, waitLimit, waitTick)
}

func TestCoordinatorDisabledRunsTasksWithoutLease(t *testing.T) {
	// No responses are pushed: if the coordinator touched the backend it would block,
	// and we also assert calls == 0 below.
	backend := newStubLeaseBackend(1)

	var started atomic.Int32
	task := Task{
		Name: "direct",
		Start: func(ctx context.Context) error {
			started.Add(1)
			<-ctx.Done()
			return nil
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	coord := New(backend, "id-1", "cluster-1", nil, WithLeaderElectionDisabled(true))
	coord.Register(task)

	done := make(chan struct{})
	go func() {
		if err := coord.Run(ctx); err != context.Canceled {
			t.Errorf("expected context.Canceled, got %v", err)
		}
		close(done)
	}()

	// The task runs immediately, without any lease coordination.
	require.Eventually(t, func() bool { return started.Load() == 1 }, waitLimit, waitTick)

	if got := backend.calls.Load(); got != 0 {
		t.Fatalf("expected lease backend to never be called when election is disabled, got %d calls", got)
	}

	cancel()
	require.Eventually(t, func() bool { return isClosed(done) }, waitLimit, waitTick)

	if got := started.Load(); got != 1 {
		t.Fatalf("expected task to start exactly once, got %d", got)
	}
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}
