//go:build unix

package volume

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// skipAsRoot leaves out a test that relies on a permission being refused, which it never
// is for root.
func skipAsRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root is refused nothing")
	}
}

// withMode sets a mode for the length of the test, so the temporary directory can still be
// removed afterwards.
func withMode(t *testing.T, name string, mode fs.FileMode) {
	t.Helper()
	require.NoError(t, os.Chmod(name, mode))
	t.Cleanup(func() { _ = os.Chmod(name, 0o755) })
}

// savedEntry saves one declared path into a new entry and opens it as a restore does.
func savedEntry(t *testing.T, declared string) (entry *os.Root, dir string) {
	t.Helper()
	dir = t.TempDir()
	tree := filepath.Join(dir, EntryRoot)
	require.NoError(t, os.Mkdir(tree, 0o777))
	_, _, err := SaveTree(tree, []string{declared}, CopyLimits{})
	require.NoError(t, err)
	entry, err = os.OpenRoot(dir)
	require.NoError(t, err)
	t.Cleanup(func() { entry.Close() })
	return entry, dir
}

// A pipe or a socket carries nothing a restore could reproduce, and must not stop the rest
// of the tree being kept.
func TestSaveAndRestoreLeaveOutWhatCannotBeReproduced(t *testing.T) {
	src := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(src, "kept"), []byte("kept"), 0o644))
	require.NoError(t, syscall.Mkfifo(filepath.Join(src, "pipe"), 0o644))

	entry, dir := savedEntry(t, src)
	stored := filepath.Join(dir, EntryRoot, src)
	assert.NoFileExists(t, filepath.Join(stored, "pipe"))

	// An entry on the volume need not be one this code wrote.
	require.NoError(t, syscall.Mkfifo(filepath.Join(stored, "pipe"), 0o644))
	require.NoError(t, os.RemoveAll(src))
	_, err := RestoreTree(entry, []string{src}, CopyLimits{})
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(src, "kept"))
	_, err = os.Lstat(filepath.Join(src, "pipe"))
	assert.ErrorIs(t, err, fs.ErrNotExist)
}

// A tree that could not be read whole must not be published as though it had been.
func TestSaveReportsASourceItCannotRead(t *testing.T) {
	skipAsRoot(t)

	t.Run("a file", func(t *testing.T) {
		src := t.TempDir()
		secret := filepath.Join(src, "secret")
		require.NoError(t, os.WriteFile(secret, []byte("x"), 0o600))
		withMode(t, secret, 0)
		_, _, err := SaveTree(t.TempDir(), []string{src}, CopyLimits{})
		assert.ErrorIs(t, err, fs.ErrPermission)
	})

	t.Run("a directory", func(t *testing.T) {
		src := t.TempDir()
		closed := filepath.Join(src, "closed")
		require.NoError(t, os.Mkdir(closed, 0o755))
		withMode(t, closed, 0)
		_, _, err := SaveTree(t.TempDir(), []string{src}, CopyLimits{})
		assert.ErrorIs(t, err, fs.ErrPermission)
	})
}

func TestSaveReportsAVolumeThatWillNotTakeTheEntry(t *testing.T) {
	skipAsRoot(t)
	src := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(src, "file"), []byte("x"), 0o644))

	t.Run("the tree", func(t *testing.T) {
		dst := t.TempDir()
		withMode(t, dst, 0o555)
		_, content, err := SaveTree(dst, []string{src}, CopyLimits{})
		assert.ErrorIs(t, err, fs.ErrPermission)
		assert.Zero(t, content)
	})

	t.Run("the recorded modes", func(t *testing.T) {
		private := filepath.Join(src, "private")
		require.NoError(t, os.WriteFile(private, []byte("x"), 0o600))
		entry := t.TempDir()
		tree := filepath.Join(entry, EntryRoot)
		require.NoError(t, os.Mkdir(tree, 0o777))
		withMode(t, entry, 0o555)
		_, _, err := SaveTree(tree, []string{src}, CopyLimits{})
		assert.ErrorIs(t, err, fs.ErrPermission, "restoring without them would widen a private file")
	})
}

func TestSaveStopsAtTheEntryLimitForLinksAndFiles(t *testing.T) {
	t.Run("links", func(t *testing.T) {
		src := t.TempDir()
		require.NoError(t, os.Symlink("a", filepath.Join(src, "one")))
		_, _, err := SaveTree(t.TempDir(), []string{src}, CopyLimits{MaxEntries: 1})
		assert.ErrorIs(t, err, ErrTooManyEntries)
	})
	t.Run("files", func(t *testing.T) {
		src := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(src, "one"), nil, 0o644))
		_, _, err := SaveTree(t.TempDir(), []string{src}, CopyLimits{MaxEntries: 1})
		assert.ErrorIs(t, err, ErrTooManyEntries)
	})
}

// Every kind of entry has to report that the destination refused it: a restore that went on
// would be taken for an exact hit, and the save stage would never repair it.
func TestRestoreReportsADestinationItCannotWrite(t *testing.T) {
	skipAsRoot(t)
	tests := map[string]func(t *testing.T, src string){
		"a directory": func(t *testing.T, src string) {
			require.NoError(t, os.Mkdir(filepath.Join(src, "dir"), 0o755))
		},
		"a link": func(t *testing.T, src string) {
			require.NoError(t, os.Symlink("target", filepath.Join(src, "link")))
		},
		"a file": func(t *testing.T, src string) {
			require.NoError(t, os.WriteFile(filepath.Join(src, "file"), []byte("x"), 0o644))
		},
	}
	for name, create := range tests {
		t.Run(name, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), "deps")
			require.NoError(t, os.Mkdir(src, 0o755))
			create(t, src)
			entry, _ := savedEntry(t, src)

			require.NoError(t, os.RemoveAll(src))
			require.NoError(t, os.Mkdir(src, 0o755))
			withMode(t, src, 0o555)
			_, err := RestoreTree(entry, []string{src}, CopyLimits{})
			assert.ErrorIs(t, err, fs.ErrPermission)
		})
	}
}

func TestRestoreReportsAnEntryItCannotRead(t *testing.T) {
	skipAsRoot(t)
	newEntry := func(t *testing.T) (src string, entry *os.Root, dir string) {
		src = filepath.Join(t.TempDir(), "deps")
		require.NoError(t, os.Mkdir(src, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(src, "private"), []byte("x"), 0o600))
		entry, dir = savedEntry(t, src)
		require.NoError(t, os.RemoveAll(src))
		return src, entry, dir
	}

	t.Run("its tree", func(t *testing.T) {
		src, entry, dir := newEntry(t)
		require.NoError(t, os.RemoveAll(filepath.Join(dir, EntryRoot)))
		wrote, err := RestoreTree(entry, []string{src}, CopyLimits{})
		assert.ErrorIs(t, err, fs.ErrNotExist)
		assert.False(t, wrote)
	})

	t.Run("its recorded modes", func(t *testing.T) {
		src, entry, dir := newEntry(t)
		withMode(t, filepath.Join(dir, ModesName), 0)
		wrote, err := RestoreTree(entry, []string{src}, CopyLimits{})
		assert.ErrorIs(t, err, fs.ErrPermission)
		assert.False(t, wrote, "nothing may be written before the modes are known")
	})

	t.Run("one of its files", func(t *testing.T) {
		src, entry, dir := newEntry(t)
		withMode(t, filepath.Join(dir, EntryRoot, src, "private"), 0)
		_, err := RestoreTree(entry, []string{src}, CopyLimits{})
		assert.ErrorIs(t, err, fs.ErrPermission)
	})

	t.Run("one of its directories", func(t *testing.T) {
		src, entry, dir := newEntry(t)
		withMode(t, filepath.Join(dir, EntryRoot, src), 0)
		_, err := RestoreTree(entry, []string{src}, CopyLimits{})
		assert.ErrorIs(t, err, fs.ErrPermission)
	})
}

func TestRestoreRefusesADeclaredPathUnderAFile(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "parent")
	src := filepath.Join(parent, "deps")
	require.NoError(t, os.MkdirAll(src, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(src, "file"), []byte("x"), 0o644))
	entry, _ := savedEntry(t, src)

	require.NoError(t, os.RemoveAll(parent))
	require.NoError(t, os.WriteFile(parent, nil, 0o644))
	wrote, err := RestoreTree(entry, []string{src}, CopyLimits{})
	assert.ErrorContains(t, err, "is not a directory")
	assert.False(t, wrote)
}

func TestRestoreOfASingleLinkCountsAndReportsFailure(t *testing.T) {
	skipAsRoot(t)
	parent := filepath.Join(t.TempDir(), "parent")
	require.NoError(t, os.Mkdir(parent, 0o755))
	first, second := filepath.Join(parent, "first"), filepath.Join(parent, "second")
	require.NoError(t, os.Symlink("a", first))
	require.NoError(t, os.Symlink("b", second))
	dir := t.TempDir()
	tree := filepath.Join(dir, EntryRoot)
	require.NoError(t, os.Mkdir(tree, 0o777))
	_, _, err := SaveTree(tree, []string{first, second}, CopyLimits{})
	require.NoError(t, err)
	entry, err := os.OpenRoot(dir)
	require.NoError(t, err)
	t.Cleanup(func() { entry.Close() })

	_, err = RestoreTree(entry, []string{first, second}, CopyLimits{MaxEntries: 1})
	assert.ErrorIs(t, err, ErrTooManyEntries)

	withMode(t, parent, 0o555)
	wrote, err := RestoreTree(entry, []string{first}, CopyLimits{})
	assert.Error(t, err)
	assert.True(t, wrote, "what was at the path may be gone, so the caller has to clear up")
}

func TestStageReportsAnInboxThatWentReadOnly(t *testing.T) {
	skipAsRoot(t)
	_, in, mount := openBoth(t)
	withMode(t, filepath.Join(mount, InboxDir, "exec-1"), 0o555)
	_, _, err := in.Stage()
	assert.ErrorIs(t, err, fs.ErrPermission)
}

func TestCommitReportsAStagedEntryThatIsGone(t *testing.T) {
	_, in, _ := openBoth(t)
	_, err := in.Commit("never-staged.tmp", 1)
	assert.ErrorIs(t, err, fs.ErrNotExist)
}

// Discarding has to take the whole tree: whatever it leaves sits on the shared volume until
// the sweep, and an entry is the size of a dependency tree.
func TestDiscardRemovesANestedEntry(t *testing.T) {
	_, in, mount := openBoth(t)
	dir, staged, err := in.Stage()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "a", "b"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a", "b", "file"), []byte("x"), 0o644))
	require.NoError(t, os.Symlink("nowhere", filepath.Join(dir, "a", "link")))

	in.DiscardStaged(staged)
	assert.NoDirExists(t, filepath.Join(mount, InboxDir, "exec-1", staged))
}

func TestDiscardLeavesWhatItCannotRemoveToTheSweep(t *testing.T) {
	skipAsRoot(t)
	_, in, mount := openBoth(t)
	dir, staged, err := in.Stage()
	require.NoError(t, err)
	stuck := filepath.Join(dir, "stuck")
	require.NoError(t, os.Mkdir(stuck, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(stuck, "file"), nil, 0o644))
	withMode(t, stuck, 0o555)

	in.DiscardStaged(staged)
	assert.DirExists(t, filepath.Join(mount, InboxDir, "exec-1", staged))
}

func TestClosingNothingIsSafe(t *testing.T) {
	var s *Store
	var in *Inbox
	assert.NoError(t, s.Close())
	assert.NoError(t, in.Close())
}

func TestSweepReportsAVolumeItCannotList(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, InboxDir), nil, 0o644))
	err := (&Sweeper{Root: root, Retention: time.Hour}).Sweep(t.Context())
	assert.Error(t, err)
}

func TestSweepReportsAndKeepsAnInboxItCannotLookInto(t *testing.T) {
	skipAsRoot(t)
	root := t.TempDir()
	inbox := filepath.Join(root, InboxDir, "exec-1")
	require.NoError(t, os.MkdirAll(inbox, 0o755))
	quiet := time.Now().Add(-2 * time.Hour)
	require.NoError(t, os.Chtimes(inbox, quiet, quiet))
	// Enterable, so its lease can be looked for, but not listable.
	withMode(t, inbox, 0o111)

	err := (&Sweeper{Root: root, Retention: 24 * time.Hour, LeaseTTL: time.Hour}).Sweep(t.Context())
	assert.ErrorContains(t, err, "exec-1: reading it")
	assert.DirExists(t, inbox, "an inbox that may hold an entry is kept until its retention")
}

func TestRunReportsAFailedSweepAndCarriesOn(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, InboxDir), nil, 0o644))
	failures := make(chan error)
	s := &Sweeper{Root: root, Retention: time.Hour, Interval: time.Millisecond, OnError: func(err error) { failures <- err }}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	for range 2 {
		select {
		case err := <-failures:
			assert.Error(t, err)
		case <-time.After(10 * time.Second):
			t.Fatal("a failed sweep was not retried")
		}
	}
	cancel()
	// A sweep already under way when the context ends may still report.
	for {
		select {
		case <-failures:
		case err := <-done:
			assert.NoError(t, err)
			return
		}
	}
}

func TestTouchLeaseReportsWhatItCannotRenew(t *testing.T) {
	skipAsRoot(t)
	mount := t.TempDir()
	inbox := filepath.Join(mount, filepath.FromSlash(InboxFor("exec-1")))
	require.NoError(t, os.MkdirAll(inbox, 0o755))

	t.Run("no volume", func(t *testing.T) {
		assert.Error(t, TouchLease("", InboxFor("exec-1")))
	})
	t.Run("an inbox it cannot write", func(t *testing.T) {
		withMode(t, inbox, 0o555)
		assert.ErrorIs(t, TouchLease(mount, InboxFor("exec-1")), fs.ErrPermission)
	})
	t.Run("a link it cannot replace", func(t *testing.T) {
		require.NoError(t, os.Chmod(inbox, 0o755))
		require.NoError(t, os.Symlink("elsewhere", filepath.Join(inbox, LeaseName)))
		withMode(t, inbox, 0o555)
		assert.ErrorIs(t, TouchLease(mount, InboxFor("exec-1")), fs.ErrPermission)
	})
}

// failingWriter refuses everything.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("the volume is full") }

func TestModesReportAVolumeThatIsFull(t *testing.T) {
	assert.Error(t, Modes{"private": 0o600}.EncodeTo(failingWriter{}))
}
