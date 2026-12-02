package controller

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/kubeshop/testkube/pkg/maintenance"
)

func TestPushOnce_Maintenance(t *testing.T) {
	cases := []struct {
		mode       maintenance.Mode
		wantPushes int
	}{
		{mode: maintenance.None, wantPushes: 1},
		{mode: maintenance.Drain, wantPushes: 1},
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
