package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPartialCheckout(t *testing.T) {
	uri, firstCommit := newTestRepository(t)

	tests := []struct {
		name    string
		branch  string
		commit  string
		content string
	}{
		{name: "default branch", content: "second"},
		{name: "other branch", branch: "other", content: "other"},
		{name: "specific commit", commit: firstCommit, content: "first"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()

			path, err := PartialCheckout(uri, "", "small", tt.branch, tt.commit, dir)

			require.NoError(t, err)
			assert.Equal(t, dir+"/repo/small", path)
			content, err := os.ReadFile(filepath.Join(path, "file.txt"))
			require.NoError(t, err)
			assert.Equal(t, tt.content, string(content))
			assert.NoDirExists(t, filepath.Join(dir, "repo", "big"))
		})
	}
}

// newTestRepository creates a repository with the directories "small" and "big".
// The file in each directory contains "first" and then "second" on the default
// branch, and "other" on the branch "other".
func newTestRepository(t *testing.T) (uri, firstCommit string) {
	t.Helper()

	// The Git configuration of the user can change the result, for example with commit signing.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	dir := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	commit := func(content string) string {
		for _, name := range []string{"small", "big"} {
			require.NoError(t, os.MkdirAll(filepath.Join(dir, name), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(dir, name, "file.txt"), []byte(content), 0o600))
		}
		git("add", ".")
		git("-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-m", content)
		return git("rev-parse", "HEAD")
	}

	git("init", "--initial-branch=main")
	firstCommit = commit("first")
	commit("second")
	git("checkout", "-b", "other")
	commit("other")
	git("checkout", "main")

	// A plain path makes Git ignore --depth and --filter, a file URI does not.
	return "file://" + filepath.ToSlash(dir), firstCommit
}
