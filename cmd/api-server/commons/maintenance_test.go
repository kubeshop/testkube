package commons

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kubeshop/testkube/pkg/maintenance"
)

// Requirement: restarting a read-only runner sends no capabilities, labels or runner policy.
func TestStartupCapabilityRefreshAllowed(t *testing.T) {
	assert.True(t, StartupCapabilityRefreshAllowed(nil))
	assert.True(t, StartupCapabilityRefreshAllowed(maintenance.Static(maintenance.None)))
	assert.True(t, StartupCapabilityRefreshAllowed(maintenance.Static(maintenance.Drain)), "drain still writes")
	assert.False(t, StartupCapabilityRefreshAllowed(maintenance.Static(maintenance.ReadOnly)))
}
