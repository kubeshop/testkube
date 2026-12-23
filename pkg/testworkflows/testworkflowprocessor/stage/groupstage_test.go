package stage

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestContainerStage(ref string) ContainerStage {
	return NewContainerStage(ref, NewContainer())
}

// An id names one stage. The only stage of a step becomes the step and gets its id. A step with
// more than one stage keeps its id on the group, and its stages name the group as their step.
func TestGroupStageFlattenPropagatesId(t *testing.T) {
	t.Run("single child, group merged away", func(t *testing.T) {
		group := NewGroupStage("group-ref", false)
		child := newTestContainerStage("child-ref")
		group.SetId("mystep")
		group.Add(child)

		flattened := group.Flatten()
		require.Len(t, flattened, 1)
		assert.Equal(t, "mystep", flattened[0].Id())
	})

	t.Run("operation plus artifacts, group kept", func(t *testing.T) {
		// This is the shell-plus-artifacts shape: two stages, so the group is not merged.
		group := NewGroupStage("group-ref", false)
		operation := newTestContainerStage("operation-ref")
		artifacts := newTestContainerStage("artifacts-ref")
		group.SetId("mystep")
		group.Add(operation, artifacts)

		flattened := group.Flatten()
		require.Len(t, flattened, 1, "the group survives rather than merging into a child")

		assert.Equal(t, "mystep", flattened[0].Id(), "the group is the step")
		assert.Empty(t, operation.Id(), "a stage must not repeat the id of its step")
		assert.Empty(t, artifacts.Id(), "a stage must not repeat the id of its step")
	})

	t.Run("a child with its own id keeps it", func(t *testing.T) {
		group := NewGroupStage("group-ref", false)
		operation := newTestContainerStage("operation-ref")
		operation.SetId("own")
		artifacts := newTestContainerStage("artifacts-ref")
		group.SetId("mystep")
		group.Add(operation, artifacts)

		group.Flatten()
		assert.Equal(t, "own", operation.Id())
	})
}
