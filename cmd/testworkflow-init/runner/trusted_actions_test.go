package runner_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/internal/test/framework"
)

// TKC-8236: a container with the service account token runs the actions of the pod annotation (_01_TKI_K), not the
// copy in the state file, which an earlier user step can write.
func TestTrustedActionsWinOverForgedState(t *testing.T) {
	cases := []struct {
		name    string
		trusted bool
		want    string
	}{
		{name: "container with trusted actions", trusted: true, want: "trusted\n"},
		{name: "container without trusted actions reads the state file", trusted: false, want: "forged\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "marker")
			actions, err := framework.NewActionBuilder().
				AddInitGroup("step").
				AddExecutionGroup("step", []string{"/bin/sh"}, []string{"-c", "echo trusted > " + marker}).
				Build()
			require.NoError(t, err)

			cleanup := framework.SetupTestEnvironmentWithOptions(framework.WorkflowOptions{
				Actions:   actions,
				StepRef:   "step",
				Signature: `[{"ref": "step", "name": "step"}]`,
			})
			t.Cleanup(cleanup)

			fw := framework.NewInitTestFramework()
			require.NoError(t, fw.Setup(t))
			t.Cleanup(func() { fw.Cleanup(t) })
			ctx := context.Background()

			// The setup container initializes the state from the pod annotation.
			require.NoError(t, fw.Run(ctx))

			// A user step rewrites the command of the next group in the shared state file.
			statePath := filepath.Join(fw.GetTempDir().Path(), ".tktw", "state")
			raw, err := os.ReadFile(statePath)
			require.NoError(t, err)
			var state map[string]any
			require.NoError(t, json.Unmarshal(raw, &state))
			forged, err := framework.NewActionBuilder().
				AddInitGroup("step").
				AddExecutionGroup("step", []string{"/bin/sh"}, []string{"-c", "echo forged > " + marker}).
				Build()
			require.NoError(t, err)
			var forgedGroups []any
			require.NoError(t, json.Unmarshal([]byte(forged), &forgedGroups))
			state["a"] = forgedGroups
			raw, err = json.Marshal(state)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(statePath, raw, 0o777))

			// A later container has no _01_TKI_I; a container with the token has _01_TKI_K.
			require.NoError(t, os.Unsetenv("_01_TKI_I"))
			if tc.trusted {
				require.NoError(t, os.Setenv("_01_TKI_K", actions))
				t.Cleanup(func() { _ = os.Unsetenv("_01_TKI_K") })
			}
			require.NoError(t, fw.RunGroup(ctx, 1))

			got, err := os.ReadFile(marker)
			require.NoError(t, err)
			assert.Equal(t, tc.want, string(got))
		})
	}
}
