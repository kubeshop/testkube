package stage

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/expressions"
)

// A step's workingDir is read against the workingDir it inherits: an absolute one
// replaces it, a relative one is joined onto it, and an empty one keeps it.
func TestContainerWorkingDirNested(t *testing.T) {
	cases := []struct {
		name   string
		parent string
		child  string
		want   string
	}{
		{name: "absolute child replaces the parent", parent: "/data/repo", child: "/data/artifacts", want: "/data/artifacts"},
		{name: "relative child joins the parent", parent: "/data/repo", child: "e2e", want: "/data/repo/e2e"},
		{name: "empty child keeps the parent", parent: "/data/repo", child: "", want: "/data/repo"},
		{name: "no parent", parent: "", child: "e2e", want: "e2e"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent := NewContainer().ApplyCR(&testworkflowsv1.ContainerConfig{WorkingDir: common.Ptr(tc.parent)})
			child := parent.CreateChild().ApplyCR(&testworkflowsv1.ContainerConfig{WorkingDir: common.Ptr(tc.child)})

			got, err := expressions.EvalTemplate(child.WorkingDir())
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}
