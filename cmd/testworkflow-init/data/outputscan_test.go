package data

import (
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refuseUnlink gives the result of os.RemoveAll when the parent refuses to unlink the directory:
// the entries are gone and the directory stays. A sticky parent gives EPERM, a mount point EBUSY.
func refuseUnlink(errno syscall.Errno) func(string) error {
	return func(dir string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
				return err
			}
		}
		return &os.PathError{Op: "unlinkat", Path: dir, Err: errno}
	}
}

// refuseAll removes nothing, as os.RemoveAll does when it cannot open the parent.
func refuseAll(dir string) error {
	return &os.PathError{Op: "open", Path: filepath.Dir(dir), Err: syscall.EACCES}
}

func TestPrepareOutputsDir(t *testing.T) {
	needsPermissionError := func(t *testing.T) {
		t.Helper()
		if runtime.GOOS == "windows" || os.Geteuid() == 0 {
			t.Skip("the case needs a permission error from the file system")
		}
	}
	stale := func(t *testing.T, _, dir string) {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "nested"), 0o777))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "token"), []byte("stale"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "nested", "file"), []byte("stale"), 0o644))
	}
	link := func(t *testing.T, parent, dir string) {
		target := filepath.Join(parent, "target")
		require.NoError(t, os.Mkdir(target, 0o777))
		require.NoError(t, os.WriteFile(filepath.Join(target, "keep"), []byte("x"), 0o644))
		require.NoError(t, os.Symlink(target, dir))
	}
	keptBehindLink := func(t *testing.T, parent string) {
		assert.FileExists(t, filepath.Join(parent, "target", "keep"))
	}

	tests := []struct {
		name      string
		setup     func(t *testing.T, parent, dir string)
		removeAll func(string) error
		keepsDir  bool
		wantErr   string
		check     func(t *testing.T, parent string)
	}{
		{name: "a missing directory is created", removeAll: os.RemoveAll},
		{name: "a directory that the step can remove loses its stale entries", setup: stale, removeAll: os.RemoveAll},
		{name: "a symbolic link is replaced and the files behind it stay", setup: link, removeAll: os.RemoveAll, check: keptBehindLink},
		{name: "a sticky parent refuses the unlink and the directory is used in place", setup: stale, removeAll: refuseUnlink(syscall.EPERM), keepsDir: true},
		{name: "a mount point refuses the unlink and the directory is used in place", setup: stale, removeAll: refuseUnlink(syscall.EBUSY), keepsDir: true},
		{name: "the removal removes nothing and the directory is emptied in place", setup: stale, removeAll: refuseAll, keepsDir: true},
		{
			name: "a read-only parent refuses the unlink on a real file system",
			setup: func(t *testing.T, parent, dir string) {
				needsPermissionError(t)
				stale(t, parent, dir)
				require.NoError(t, os.Chmod(parent, 0o555))
				t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })
			},
			removeAll: os.RemoveAll,
			keepsDir:  true,
		},
		{name: "a symbolic link that stays fails and the files behind it stay", setup: link, removeAll: refuseAll, wantErr: "is not a directory", check: keptBehindLink},
		{
			name: "a file that stays at the path fails",
			setup: func(t *testing.T, _, dir string) {
				require.NoError(t, os.WriteFile(dir, []byte("x"), 0o644))
			},
			removeAll: refuseAll,
			wantErr:   "is not a directory",
		},
		{
			name: "an entry that the step cannot remove fails",
			setup: func(t *testing.T, parent, dir string) {
				needsPermissionError(t)
				stale(t, parent, dir)
				nested := filepath.Join(dir, "nested")
				require.NoError(t, os.Chmod(nested, 0o555))
				t.Cleanup(func() { _ = os.Chmod(nested, 0o755) })
			},
			removeAll: os.RemoveAll,
			wantErr:   "nested",
		},
		{
			name: "an empty directory that the step cannot write fails",
			setup: func(t *testing.T, _, dir string) {
				needsPermissionError(t)
				require.NoError(t, os.Mkdir(dir, 0o555))
				t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
			},
			removeAll: refuseUnlink(syscall.EPERM),
			wantErr:   ".write-check-",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, "outputs")
			if tt.setup != nil {
				tt.setup(t, parent, dir)
			}
			before, _ := os.Lstat(dir)

			err := prepareOutputsDir(dir, tt.removeAll)

			if tt.check != nil {
				tt.check(t, parent)
			}
			if tt.wantErr != "" {
				require.ErrorContains(t, err, "failed to clear outputs directory")
				assert.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			after, err := os.Lstat(dir)
			require.NoError(t, err)
			require.True(t, after.IsDir())
			if tt.keepsDir {
				assert.True(t, os.SameFile(before, after), "the directory must stay")
			}
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			assert.Empty(t, entries)
			assert.NoError(t, os.WriteFile(filepath.Join(dir, "token"), []byte("new"), 0o644))
		})
	}
}
