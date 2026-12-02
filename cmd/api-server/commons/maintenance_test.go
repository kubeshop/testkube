package commons

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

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
		{name: "drain still writes", state: maintenance.Static(maintenance.Drain), wantRefresh: true, want: stored},
		{name: "read-only", state: maintenance.Static(maintenance.ReadOnly), wantRefresh: false, want: fallback},
		{name: "refresh fails", state: nil, refreshErr: errors.New("unavailable"), wantRefresh: true, want: fallback},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			agent := &config.ProContextAgent{}
			refreshed := false
			ApplyStartupCapabilities(agent, fallback, c.state, func() ([]cloud.AgentCapability, error) {
				refreshed = true
				if c.refreshErr != nil {
					return nil, c.refreshErr
				}
				return stored, nil
			})

			assert.Equal(t, c.wantRefresh, refreshed)
			assert.Equal(t, c.want, agent.Capabilities)
			assert.True(t, config.ShouldPushClusterInventory(config.ProContext{APIKey: "key", Agent: *agent}, false),
				"a listener pushes the inventory in every mode")
		})
	}
}
