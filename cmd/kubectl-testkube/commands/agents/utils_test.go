package agents

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The CLI installs the latest chart, so images from before the narrowed job role need the Secrets rights back.
func TestCreateRunnerHelmOptions_LegacyJobSecretsAccess(t *testing.T) {
	tests := map[string]bool{
		"":            false,
		"latest":      false,
		"2.16.3":      true,
		"2.17.0":      true,
		"v2.17.0":     true,
		"2.18.0-rc.0": false,
		"2.18.0":      false,
	}
	for version, want := range tests {
		t.Run(version, func(t *testing.T) {
			options := CreateRunnerHelmOptions(ControlPlaneConfig{}, "testkube", version, false, nil)
			_, set := options.Values["legacyJobSecretsAccess"]
			assert.Equal(t, want, set)
		})
	}
}
