package commons

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kubeshop/testkube/internal/config"
)

// The claim alone decides it. An expiration this process could not confirm is warned
// about, and must not turn the volume off.
func TestStepCacheVolumeEnabled(t *testing.T) {
	cfg := &config.Config{}
	assert.False(t, StepCacheVolumeEnabled(cfg))

	cfg.TestkubeStepCacheVolumeClaim = "shared-cache"
	assert.True(t, StepCacheVolumeEnabled(cfg))
}
