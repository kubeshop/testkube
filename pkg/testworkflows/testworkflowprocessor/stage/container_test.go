package stage

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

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

// A workingDir may mix text with expressions on any level, and the env of the container is only
// known when the container is resolved.
func TestContainerWorkingDirExpressions(t *testing.T) {
	cases := []struct {
		name   string
		parent string
		child  string
		want   string
	}{
		{name: "whole child", parent: "/data", child: "{{ env.DIR }}", want: "/data/repo"},
		{name: "text before the expression in the child", child: "/data/{{ env.DIR }}", want: "/data/repo"},
		{name: "text before the expression in the parent", parent: "/data/{{ env.DIR }}", want: "/data/repo"},
		{name: "text after the expression", child: "{{ env.DIR }}/e2e", want: "repo/e2e"},
		{name: "two expressions in the child", parent: "/data", child: "{{ env.DIR }}/{{ env.SUITE }}", want: "/data/repo/smoke"},
		{name: "two expressions in the parent", parent: "{{ env.DIR }}/{{ env.SUITE }}", want: "repo/smoke"},
		{name: "both levels", parent: "/data/{{ env.DIR }}", child: "tests-{{ env.SUITE }}", want: "/data/repo/tests-smoke"},
		{name: "characters that JSON escapes", parent: "/data/a&b", child: "<{{ env.DIR }}>", want: "/data/a&b/<repo>"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent := NewContainer().ApplyCR(&testworkflowsv1.ContainerConfig{
				WorkingDir: common.Ptr(tc.parent),
				Env: []testworkflowsv1.EnvVar{
					{EnvVar: corev1.EnvVar{Name: "DIR", Value: "repo"}},
					{EnvVar: corev1.EnvVar{Name: "SUITE", Value: "smoke"}},
				},
			})
			child := parent.CreateChild().ApplyCR(&testworkflowsv1.ContainerConfig{WorkingDir: common.Ptr(tc.child)}).Detach()

			require.NoError(t, child.Resolve())
			assert.Equal(t, tc.want, child.WorkingDir())
		})
	}
}
