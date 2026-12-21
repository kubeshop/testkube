package protectedpaths

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/expressions"
	"github.com/kubeshop/testkube/pkg/expressions/libs"
)

func TestInsideAndOverlaps(t *testing.T) {
	assert.True(t, Inside("/var/run/secrets/kubernetes.io/serviceaccount/token", Secret))
	assert.True(t, Inside("/proc/self/root/var/run/secrets", Secret))
	assert.False(t, Inside("/var/run", Secret))
	assert.True(t, Overlaps("/var/run", Secret), "a parent covers it")
	assert.True(t, Overlaps("/", System))
	assert.True(t, Overlaps("/toolkit", System))
	assert.False(t, Overlaps("/data/repo", System))
	assert.True(t, Inside("../../var/run/secrets", Secret), "cleaned before the check")
}

func TestRootFSRefusesSecretPaths(t *testing.T) {
	base := fstest.MapFS{
		"var/run/secrets/kubernetes.io/serviceaccount/token": {Data: []byte("t0ken")},
		"data/report.txt": {Data: []byte("ok")},
	}
	restricted := NewFS(base)
	_, err := fs.ReadFile(restricted, "var/run/secrets/kubernetes.io/serviceaccount/token")
	assert.True(t, errors.Is(err, fs.ErrPermission))
	_, err = fs.ReadFile(restricted, "proc/self/root/var/run/secrets/kubernetes.io/serviceaccount/token")
	assert.True(t, errors.Is(err, fs.ErrPermission))
	data, err := fs.ReadFile(restricted, "data/report.txt")
	require.NoError(t, err)
	assert.Equal(t, "ok", string(data))
}

// A symlink in a shared volume that points at a secret path is refused too.
func TestRefusedFollowsSymlinks(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink("/proc/self/environ", link))
	assert.True(t, Refused(link))
	assert.False(t, Refused(filepath.Join(dir, "plain")))
}

// The expression engine of the toolkit reads files through RootFS: file() of the token, or of a symlink to it, fails.
func TestFileExpressionThroughRootFS(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Symlink("/var/run/secrets/kubernetes.io/serviceaccount/token", filepath.Join(dir, "token")))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plain"), []byte("hello"), 0o600))
	machine := libs.NewFsMachine(RootFS(), "/")

	for _, p := range []string{"/var/run/secrets/kubernetes.io/serviceaccount/token", "/proc/self/environ", filepath.Join(dir, "token")} {
		_, err := expressions.EvalTemplate(`{{file("`+p+`")}}`, machine)
		require.Errorf(t, err, "file(%s)", p)
		assert.Contains(t, err.Error(), "permission denied", p)
	}
	v, err := expressions.EvalTemplate(`{{file("`+filepath.Join(dir, "plain")+`")}}`, machine)
	require.NoError(t, err)
	assert.Equal(t, "hello", v)
}

func TestOverlapsSystem(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Symlink("/toolkit", filepath.Join(dir, "bin")))
	assert.True(t, OverlapsSystem(filepath.Join(dir, "bin")), "a symlink to /toolkit")
	assert.False(t, OverlapsSystem("/var/lib/data"), "a sibling of /var/run/secrets")
	assert.False(t, OverlapsSystem(filepath.Join(dir, "plain")))
	assert.True(t, OverlapsSystem("/var/run"))
}
