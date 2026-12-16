package services

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/internal/config"
)

func TestStepCacheVolumeConfig(t *testing.T) {
	t.Run("no claim means no volume", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.TestkubeStepCacheVolumeMountPath = t.TempDir()
		assert.Nil(t, stepCacheVolumeConfig(cfg))
	})

	t.Run("a claim carries the identity of its volume", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.TestkubeStepCacheVolumeClaim = "shared-cache"
		cfg.TestkubeStepCacheVolumeMountPath = t.TempDir()

		first := stepCacheVolumeConfig(cfg)
		require.NotNil(t, first)
		assert.Equal(t, "shared-cache", first.ClaimName)
		assert.NotEmpty(t, first.ID)
		assert.Equal(t, first, stepCacheVolumeConfig(cfg), "the identity belongs to the volume, not to the process")
	})

	// Unpartitioned keys would be ones a runner on another volume can neither follow nor
	// replace, so a volume with no identity is not used at all.
	t.Run("a volume whose identity cannot be read is not used", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.TestkubeStepCacheVolumeClaim = "shared-cache"
		cfg.TestkubeStepCacheVolumeMountPath = filepath.Join(t.TempDir(), "not-mounted")
		assert.Nil(t, stepCacheVolumeConfig(cfg))
	})

	t.Run("a volume with no mount path is not used", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.TestkubeStepCacheVolumeClaim = "shared-cache"
		assert.Nil(t, stepCacheVolumeConfig(cfg))
	})
}
