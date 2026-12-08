package controller

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/maintenance"
)

func TestPushOnce_Maintenance(t *testing.T) {
	cases := []struct {
		mode       maintenance.Mode
		wantPushes int
	}{
		{mode: maintenance.None, wantPushes: 1},
		{mode: maintenance.Cordon, wantPushes: 1},
		{mode: maintenance.ReadOnly, wantPushes: 0},
	}
	for _, c := range cases {
		t.Run(c.mode.String(), func(t *testing.T) {
			pusher := &fakePusher{}
			ctrl := newController(&fakeDiscoverer{}, pusher, time.Hour)
			ctrl.Maintenance = maintenance.Static(c.mode)

			ctrl.pushOnce(context.Background())

			assert.Equal(t, c.wantPushes, pusher.callCount())
		})
	}
}

// switchingMode is a maintenance.State that the test changes during discovery.
type switchingMode struct{ mode atomic.Int32 }

func (s *switchingMode) Mode() maintenance.Mode { return maintenance.Mode(s.mode.Load()) }

// Requirement: a runner that turns read-only during discovery pushes nothing.
func TestPushOnce_RechecksMaintenanceAfterDiscovery(t *testing.T) {
	state := &switchingMode{}
	discoverer := &fakeDiscoverer{listFn: func(int32) ([]testkube.ClusterResource, error) {
		state.mode.Store(int32(maintenance.ReadOnly))
		return nil, nil
	}}
	pusher := &fakePusher{}
	ctrl := newController(discoverer, pusher, time.Hour)
	ctrl.Maintenance = state

	ctrl.pushOnce(context.Background())

	assert.Equal(t, int32(1), atomic.LoadInt32(&discoverer.calls), "discovery ran")
	assert.Zero(t, pusher.callCount(), "nothing is pushed once the runner is read-only")
}
