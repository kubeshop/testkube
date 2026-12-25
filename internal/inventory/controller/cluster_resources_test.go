package controller

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
)

// fakeDiscoverer implements ClusterResourcesDiscoverer with caller-controlled
// responses. listFn lets tests change the return per call.
type fakeDiscoverer struct {
	mu     sync.Mutex
	calls  int32
	listFn func(call int32) ([]testkube.ClusterResource, error)
}

func (f *fakeDiscoverer) List(ctx context.Context) ([]testkube.ClusterResource, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := atomic.AddInt32(&f.calls, 1)
	if f.listFn != nil {
		return f.listFn(c)
	}
	return nil, nil
}

// fakePusher implements ClusterResourcesPusher and captures every snapshot it
// was asked to push, plus a configurable per-call error.
type fakePusher struct {
	mu        sync.Mutex
	snapshots [][]testkube.ClusterResource
	pushErr   error
}

func (p *fakePusher) PutClusterResources(_ context.Context, resources []testkube.ClusterResource) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.snapshots = append(p.snapshots, resources)
	return p.pushErr
}

func (p *fakePusher) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.snapshots)
}

func (p *fakePusher) lastSnapshot() []testkube.ClusterResource {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.snapshots) == 0 {
		return nil
	}
	return p.snapshots[len(p.snapshots)-1]
}

func newController(d *fakeDiscoverer, p *fakePusher, interval time.Duration) *ClusterResourcesController {
	return &ClusterResourcesController{
		Discoverer: d,
		Pusher:     p,
		Interval:   interval,
		Log:        zap.NewNop().Sugar(),
	}
}

func TestPushOnceFiltersWatchableOnly(t *testing.T) {
	d := &fakeDiscoverer{listFn: func(int32) ([]testkube.ClusterResource, error) {
		return []testkube.ClusterResource{
			{Group: "", Version: "v1", Kind: "Pod", CanWatch: true},
			{Group: "", Version: "v1", Kind: "Secret", CanWatch: false},
			{Group: "argoproj.io", Version: "v1alpha1", Kind: "Rollout", CanWatch: true},
		}, nil
	}}
	p := &fakePusher{}
	c := newController(d, p, 0)

	c.pushOnce(context.Background())

	assert.Equal(t, 1, p.callCount())
	got := p.lastSnapshot()
	assert.Len(t, got, 2)
	for _, r := range got {
		assert.True(t, r.CanWatch, "unwatchable resource leaked into push: %v", r)
	}
}

func TestPushOnceSkipsPushWhenDiscoveryFails(t *testing.T) {
	d := &fakeDiscoverer{listFn: func(int32) ([]testkube.ClusterResource, error) {
		return nil, errors.New("discovery boom")
	}}
	p := &fakePusher{}
	c := newController(d, p, 0)

	c.pushOnce(context.Background())

	assert.Equal(t, 0, p.callCount(), "push must not run when discovery returns an error")
}

func TestPushOnceContinuesWhenPushFails(t *testing.T) {
	d := &fakeDiscoverer{listFn: func(int32) ([]testkube.ClusterResource, error) {
		return []testkube.ClusterResource{{Kind: "Pod", CanWatch: true}}, nil
	}}
	p := &fakePusher{pushErr: errors.New("cp unavailable")}
	c := newController(d, p, 0)

	// Calling twice in a row exercises the "next tick retries" path: the first
	// call's push error must NOT be propagated to the caller, and the second
	// call must still run.
	c.pushOnce(context.Background())
	c.pushOnce(context.Background())

	assert.Equal(t, int32(2), atomic.LoadInt32(&d.calls))
	assert.Equal(t, 2, p.callCount())
}

func TestPushOnceWithEmptyResourceList(t *testing.T) {
	// Discovery legitimately returns empty (e.g., RBAC denies everything).
	// We should still push (CP needs to know there are no watchables) - but
	// the snapshot is an empty slice, not nil.
	d := &fakeDiscoverer{listFn: func(int32) ([]testkube.ClusterResource, error) {
		return []testkube.ClusterResource{}, nil
	}}
	p := &fakePusher{}
	c := newController(d, p, 0)

	c.pushOnce(context.Background())

	assert.Equal(t, 1, p.callCount())
	assert.Empty(t, p.lastSnapshot())
}

func TestRunPushesOnStartupThenOnTick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &fakeDiscoverer{listFn: func(int32) ([]testkube.ClusterResource, error) {
			return []testkube.ClusterResource{{Kind: "Pod", CanWatch: true}}, nil
		}}
		p := &fakePusher{}
		c := newController(d, p, time.Hour)

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			_ = c.Run(ctx)
			close(done)
		}()

		synctest.Wait()
		assert.Equal(t, 1, p.callCount(), "startup push")

		time.Sleep(time.Hour)
		synctest.Wait()
		assert.Equal(t, 2, p.callCount(), "startup push and one tick")

		cancel()
		<-done
	})
}

func TestRunReturnsCleanlyOnContextCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &fakeDiscoverer{listFn: func(int32) ([]testkube.ClusterResource, error) {
			return nil, nil
		}}
		p := &fakePusher{}
		// The long interval keeps the tick path out of this test.
		c := newController(d, p, 24*time.Hour)

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- c.Run(ctx) }()

		synctest.Wait()
		cancel()

		assert.NoError(t, <-done)
		assert.Equal(t, 1, p.callCount(), "only the startup push")
	})
}

func TestRunPushesOnNotifierAfterDebounce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &fakeDiscoverer{listFn: func(int32) ([]testkube.ClusterResource, error) {
			return []testkube.ClusterResource{{Kind: "Pod", CanWatch: true}}, nil
		}}
		p := &fakePusher{}
		notifier := make(chan struct{}, 4)
		c := newController(d, p, time.Hour)
		c.Notifier = notifier
		c.Debounce = 30 * time.Millisecond

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { _ = c.Run(ctx); close(done) }()

		synctest.Wait()
		require.Equal(t, 1, p.callCount(), "startup push did not land")

		notifier <- struct{}{}
		time.Sleep(c.Debounce - time.Nanosecond)
		synctest.Wait()
		assert.Equal(t, 1, p.callCount(), "no push before the debounce window ends")
		time.Sleep(time.Nanosecond)
		synctest.Wait()

		cancel()
		<-done
		assert.Equal(t, 2, p.callCount(), "expected exactly startup + 1 notifier push")
	})
}

func TestRunCoalescesNotifierBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &fakeDiscoverer{listFn: func(int32) ([]testkube.ClusterResource, error) {
			return []testkube.ClusterResource{{Kind: "Pod", CanWatch: true}}, nil
		}}
		p := &fakePusher{}
		notifier := make(chan struct{}, 16)
		c := newController(d, p, time.Hour)
		c.Notifier = notifier
		c.Debounce = 50 * time.Millisecond

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { _ = c.Run(ctx); close(done) }()

		synctest.Wait()
		require.Equal(t, 1, p.callCount(), "startup push did not land")

		// Each event resets the debounce timer, so the burst must become one push.
		for i := 0; i < 10; i++ {
			notifier <- struct{}{}
		}

		// The wait ends before the first tick, so a third push can only come from the burst.
		time.Sleep(time.Hour - time.Nanosecond)
		synctest.Wait()

		cancel()
		<-done
		assert.Equal(t, 2, p.callCount(), "burst of 10 events must coalesce into 1 push (plus startup)")
	})
}

func TestRunNotifierWithoutChannelDoesNothingExtra(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &fakeDiscoverer{listFn: func(int32) ([]testkube.ClusterResource, error) {
			return nil, nil
		}}
		p := &fakePusher{}
		c := newController(d, p, time.Hour)

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { _ = c.Run(ctx); close(done) }()
		time.Sleep(time.Hour - time.Nanosecond)
		synctest.Wait()
		cancel()
		<-done

		assert.Equal(t, 1, p.callCount(), "without notifier, only startup push fires before the first tick")
	})
}

func TestDefaultIntervalUsedWhenZero(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &fakeDiscoverer{listFn: func(int32) ([]testkube.ClusterResource, error) {
			return nil, nil
		}}
		p := &fakePusher{}
		c := newController(d, p, 0)

		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			_ = c.Run(ctx)
			close(done)
		}()
		time.Sleep(time.Hour - time.Nanosecond)
		synctest.Wait()
		assert.Equal(t, 1, p.callCount(), "only the startup push fires before the default interval ends")

		time.Sleep(time.Nanosecond)
		synctest.Wait()
		assert.Equal(t, 2, p.callCount(), "the default interval is one hour")

		cancel()
		<-done
	})
}
