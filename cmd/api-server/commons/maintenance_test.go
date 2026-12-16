package commons

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/internal/config"
	"github.com/kubeshop/testkube/pkg/cloud"
	"github.com/kubeshop/testkube/pkg/maintenance"
)

// Requirement: restarting a read-only runner sends no capabilities, labels or runner policy, but
// still knows its own capabilities, so the listener starts the inventory push.
func TestApplyStartupCapabilities(t *testing.T) {
	fallback := []cloud.AgentCapability{cloud.AgentCapability_AGENT_CAPABILITY_LISTENER}
	stored := []cloud.AgentCapability{cloud.AgentCapability_AGENT_CAPABILITY_LISTENER, cloud.AgentCapability_AGENT_CAPABILITY_RUNNER}
	cases := []struct {
		name        string
		state       maintenance.State
		refreshErr  error
		wantRefresh bool
		want        []cloud.AgentCapability
	}{
		{name: "no mode", state: nil, wantRefresh: true, want: stored},
		{name: "none", state: maintenance.Static(maintenance.None), wantRefresh: true, want: stored},
		{name: "cordon still writes", state: maintenance.Static(maintenance.Cordon), wantRefresh: true, want: stored},
		{name: "read-only", state: maintenance.Static(maintenance.ReadOnly), wantRefresh: false, want: fallback},
		{name: "refresh fails", state: nil, refreshErr: errors.New("unavailable"), wantRefresh: true, want: fallback},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			agent := &config.ProContextAgent{}
			refreshed := false
			deferred := ApplyStartupCapabilities(agent, fallback, c.state, func() ([]cloud.AgentCapability, error) {
				refreshed = true
				if c.refreshErr != nil {
					return nil, c.refreshErr
				}
				return stored, nil
			})

			assert.Equal(t, c.wantRefresh, refreshed)
			assert.Equal(t, !c.wantRefresh, deferred, "the refresh is deferred only when it was held back")
			assert.Equal(t, c.want, agent.Capabilities)
			assert.True(t, config.ShouldPushClusterInventory(config.ProContext{APIKey: "key", Agent: *agent}, false),
				"a listener pushes the inventory in every mode")
		})
	}
}

// switchingState is a maintenance.State the test changes.
type switchingState struct{ mode atomic.Int32 }

func (s *switchingState) Mode() maintenance.Mode { return maintenance.Mode(s.mode.Load()) }

// Requirement: a runner that started read-only sends its startup refresh once the maintenance ends,
// so a rollout that changed its labels, group or capabilities still reaches the Control Plane.
func TestRefreshWhenWritable(t *testing.T) {
	state := &switchingState{}
	state.mode.Store(int32(maintenance.ReadOnly))
	var calls atomic.Int32
	failFirst := atomic.Bool{}
	failFirst.Store(true)
	refresh := func() ([]cloud.AgentCapability, error) {
		calls.Add(1)
		if failFirst.CompareAndSwap(true, false) {
			return nil, errors.New("unavailable")
		}
		return nil, nil
	}
	done := make(chan error, 1)
	go func() { done <- RefreshWhenWritable(context.Background(), state, time.Millisecond, refresh) }()

	// While read-only, nothing is sent. Several checks pass in this time.
	time.Sleep(20 * time.Millisecond)
	require.Zero(t, calls.Load(), "nothing is sent while read-only")

	state.mode.Store(int32(maintenance.None))
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("the refresh was not sent after the maintenance ended")
	}
	assert.Equal(t, int32(2), calls.Load(), "a failed refresh is sent again at the next check")
}

// Requirement: an agent that shuts down while still read-only stops waiting, without an error.
func TestRefreshWhenWritable_StopsWithTheAgent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- RefreshWhenWritable(ctx, maintenance.Static(maintenance.ReadOnly), time.Millisecond, func() ([]cloud.AgentCapability, error) {
			t.Error("nothing is sent while read-only")
			return nil, nil
		})
	}()
	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("RefreshWhenWritable did not return after the context ended")
	}
}
