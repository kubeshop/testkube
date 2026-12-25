package testworkflowconfig

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEffectiveRootId(t *testing.T) {
	assert.Equal(t, "root", ResourceConfig{Id: "worker", RootId: "root"}.EffectiveRootId())
	assert.Equal(t, "self", ResourceConfig{Id: "self"}.EffectiveRootId())
	assert.Empty(t, ResourceConfig{}.EffectiveRootId())
}
