package common

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func buildMixedTarball(t *testing.T, regContent string) *bytes.Buffer {
	t.Helper()

	buf := &bytes.Buffer{}
	gz := gzip.NewWriter(buf)
	tw := tar.NewWriter(gz)

	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name:     "sub/",
		Typeflag: tar.TypeDir,
		Mode:     0o755,
	}))

	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name:     "sub/file.txt",
		Typeflag: tar.TypeReg,
		Mode:     0o644,
		Size:     int64(len(regContent)),
	}))
	_, err := tw.Write([]byte(regContent))
	require.NoError(t, err)

	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name:     "sub/link.txt",
		Typeflag: tar.TypeSymlink,
		Linkname: "file.txt",
		Mode:     0o777,
	}))

	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return buf
}

func TestUnpackTarball_ExtractIsIdempotentOnRetry(t *testing.T) {
	dir := t.TempDir()

	require.NoError(t, UnpackTarball(dir, buildMixedTarball(t, "hello")))
	assert.NoError(t, UnpackTarball(dir, buildMixedTarball(t, "hello")))

	data, err := os.ReadFile(filepath.Join(dir, "sub", "file.txt"))
	require.NoError(t, err)
	assert.Equal(t, "hello", string(data))

	target, err := os.Readlink(filepath.Join(dir, "sub", "link.txt"))
	require.NoError(t, err)
	assert.Equal(t, "file.txt", target)
}

func TestUnpackTarball_ExtractOverwritesOnRetry(t *testing.T) {
	dir := t.TempDir()

	require.NoError(t, UnpackTarball(dir, buildMixedTarball(t, "first")))

	buf := &bytes.Buffer{}
	gz := gzip.NewWriter(buf)
	tw := tar.NewWriter(gz)

	require.NoError(t, tw.WriteHeader(&tar.Header{Name: "sub/", Typeflag: tar.TypeDir, Mode: 0o755}))
	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name: "sub/other.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 5,
	}))
	_, err := tw.Write([]byte("other"))
	require.NoError(t, err)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: "sub/file.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 6}))
	_, err = tw.Write([]byte("second"))
	require.NoError(t, err)
	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name: "sub/link.txt", Typeflag: tar.TypeSymlink, Linkname: "other.txt", Mode: 0o777,
	}))
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())

	require.NoError(t, UnpackTarball(dir, buf))

	got, err := os.ReadFile(filepath.Join(dir, "sub", "file.txt"))
	require.NoError(t, err)
	assert.Equal(t, "second", string(got))

	target, err := os.Readlink(filepath.Join(dir, "sub", "link.txt"))
	require.NoError(t, err)
	assert.Equal(t, "other.txt", target)
}

// tarballOf builds a gzipped tar from the given headers, writing body for regular
// files, so that each hostile-archive case reads as the archive it describes.
func tarballOf(t *testing.T, entries ...tar.Header) *bytes.Buffer {
	t.Helper()

	buf := &bytes.Buffer{}
	gz := gzip.NewWriter(buf)
	tw := tar.NewWriter(gz)
	for i := range entries {
		header := entries[i]
		body := make([]byte, header.Size)
		require.NoError(t, tw.WriteHeader(&header))
		if header.Typeflag == tar.TypeReg {
			_, err := tw.Write(body)
			require.NoError(t, err)
		}
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return buf
}

// TestUnpackTarball_SymlinkDirWriteThroughIsRefused is the important one.
//
// Neither entry's *name* is unsafe: "link" and "link/escaped.txt" contain no ".." and
// no leading slash, so the header checks pass both. The escape comes from resolving the
// second through the first. Before extraction went through os.Root this wrote outside
// the destination entirely, which is arbitrary file write from any archive - and a
// dependency cache is an archive an earlier, possibly different, workflow wrote.
func TestUnpackTarball_SymlinkDirWriteThroughIsRefused(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()

	err := UnpackTarball(dir, tarballOf(t,
		tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: outside, Mode: 0o777},
		tar.Header{Name: "link/escaped.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 5},
	))

	require.Error(t, err)
	_, statErr := os.Stat(filepath.Join(outside, "escaped.txt"))
	assert.True(t, os.IsNotExist(statErr), "the write escaped the destination directory")
}

func TestUnpackTarball_RejectsUnsafeEntryNames(t *testing.T) {
	for _, name := range []string{"../escape.txt", "/abs.txt", "sub/../../escape.txt", ".."} {
		t.Run(name, func(t *testing.T) {
			err := UnpackTarball(t.TempDir(), tarballOf(t,
				tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: 1},
			))
			assert.ErrorContains(t, err, "unsafe file path")
		})
	}
}

// TestUnpackTarball_KeepsRelativeSymlinks guards the feature's usefulness: node_modules
// under pnpm and yarn workspaces is built out of symlinks, so rejecting them outright
// would be a safe but useless unpacker.
func TestUnpackTarball_KeepsRelativeSymlinks(t *testing.T) {
	dir := t.TempDir()

	require.NoError(t, UnpackTarball(dir, tarballOf(t,
		tar.Header{Name: "pkg", Typeflag: tar.TypeDir, Mode: 0o755},
		tar.Header{Name: "pkg/real.js", Typeflag: tar.TypeReg, Mode: 0o644, Size: 3},
		tar.Header{Name: "bin", Typeflag: tar.TypeDir, Mode: 0o755},
		tar.Header{Name: "bin/cli", Typeflag: tar.TypeSymlink, Linkname: "../pkg/real.js", Mode: 0o777},
	)))

	target, err := os.Readlink(filepath.Join(dir, "bin", "cli"))
	require.NoError(t, err)
	// Readlink reports the target with the host's separators, so compare in one form.
	assert.Equal(t, "../pkg/real.js", filepath.ToSlash(target))
	// Reachable through the link, which is the point of keeping it.
	_, err = os.Stat(filepath.Join(dir, "bin", "cli"))
	assert.NoError(t, err)
}

func TestUnpackTarball_DropsSetuidBit(t *testing.T) {
	dir := t.TempDir()

	require.NoError(t, UnpackTarball(dir, tarballOf(t,
		tar.Header{Name: "payload", Typeflag: tar.TypeReg, Mode: 0o4755, Size: 2},
	)))

	stat, err := os.Stat(filepath.Join(dir, "payload"))
	require.NoError(t, err)
	assert.Zero(t, stat.Mode()&os.ModeSetuid, "setuid bit survived extraction")
	assert.Zero(t, stat.Mode()&os.ModeSetgid, "setgid bit survived extraction")
}

func TestUnpackTarball_EnforcesLimits(t *testing.T) {
	t.Run("total bytes", func(t *testing.T) {
		err := UnpackTarball(t.TempDir(), tarballOf(t,
			tar.Header{Name: "big.bin", Typeflag: tar.TypeReg, Mode: 0o644, Size: 4096},
		), WithMaxTotalBytes(1024))
		assert.ErrorContains(t, err, "expands to more than")
		assert.ErrorAs(t, err, new(*UnpackLimitError))
	})

	t.Run("total bytes across entries", func(t *testing.T) {
		err := UnpackTarball(t.TempDir(), tarballOf(t,
			tar.Header{Name: "a.bin", Typeflag: tar.TypeReg, Mode: 0o644, Size: 600},
			tar.Header{Name: "b.bin", Typeflag: tar.TypeReg, Mode: 0o644, Size: 600},
		), WithMaxTotalBytes(1024))
		assert.ErrorContains(t, err, "expands to more than")
		assert.ErrorAs(t, err, new(*UnpackLimitError))
	})

	t.Run("entry count", func(t *testing.T) {
		err := UnpackTarball(t.TempDir(), tarballOf(t,
			tar.Header{Name: "a", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1},
			tar.Header{Name: "b", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1},
			tar.Header{Name: "c", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1},
		), WithMaxEntries(2))
		assert.ErrorContains(t, err, "more than 2 entries")
		assert.ErrorAs(t, err, new(*UnpackLimitError))
	})

	t.Run("within limits", func(t *testing.T) {
		assert.NoError(t, UnpackTarball(t.TempDir(), tarballOf(t,
			tar.Header{Name: "a.bin", Typeflag: tar.TypeReg, Mode: 0o644, Size: 600},
		), WithMaxTotalBytes(1024), WithMaxEntries(10)))
	})

	t.Run("unlimited by default", func(t *testing.T) {
		assert.NoError(t, UnpackTarball(t.TempDir(), tarballOf(t,
			tar.Header{Name: "big.bin", Typeflag: tar.TypeReg, Mode: 0o644, Size: 8192},
		)))
	})
}

func TestUnpackTarball_RejectsHardLinks(t *testing.T) {
	err := UnpackTarball(t.TempDir(), tarballOf(t,
		tar.Header{Name: "a", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1},
		tar.Header{Name: "b", Typeflag: tar.TypeLink, Linkname: "a", Mode: 0o644},
	))
	assert.ErrorContains(t, err, "unknown entry type")
}

func TestUnpackTarball_FreshExtract(t *testing.T) {
	dir := t.TempDir()

	require.NoError(t, UnpackTarball(dir, buildMixedTarball(t, "payload")))

	data, err := os.ReadFile(filepath.Join(dir, "sub", "file.txt"))
	require.NoError(t, err)
	assert.Equal(t, "payload", string(data))

	_, err = os.Lstat(filepath.Join(dir, "sub", "link.txt"))
	require.NoError(t, err)
}

// TestUnpackTarball_AllowedRootsConfineACacheArchive guards the case that makes an
// environment-scoped cache safe to read.
//
// A cache is unpacked at "/", because its entries name paths across several volumes, so
// os.Root bounds the extraction to the whole filesystem - which bounds nothing. The
// paths the step asked to restore are what actually confine it, so an archive reaching
// beyond them is refused rather than partly written.
//
// The roots here are expressed relative to a temporary destination so the assertions
// describe the check itself rather than the host's idea of an absolute path.
func TestUnpackTarball_AllowedRootsConfineACacheArchive(t *testing.T) {
	rootIn := func(dir, name string) string {
		return path.Join(path.Clean(filepath.ToSlash(dir)), name)
	}

	t.Run("an entry outside the declared paths is refused", func(t *testing.T) {
		dir := t.TempDir()

		err := UnpackTarball(dir, tarballOf(t,
			tar.Header{Name: "elsewhere/planted.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 5},
		), WithAllowedRoots(rootIn(dir, "deps")))

		require.ErrorContains(t, err, "outside the paths this step asked to restore")
		_, statErr := os.Stat(filepath.Join(dir, "elsewhere", "planted.txt"))
		assert.True(t, os.IsNotExist(statErr), "a refused entry must not be written")
	})

	t.Run("entries inside the declared paths are written", func(t *testing.T) {
		dir := t.TempDir()

		require.NoError(t, UnpackTarball(dir, tarballOf(t,
			tar.Header{Name: "deps/pkg/index.js", Typeflag: tar.TypeReg, Mode: 0o644, Size: 4},
		), WithAllowedRoots(rootIn(dir, "deps"))))

		_, err := os.Stat(filepath.Join(dir, "deps", "pkg", "index.js"))
		assert.NoError(t, err)
	})

	t.Run("a sibling sharing a prefix is not allowed", func(t *testing.T) {
		// "deps-evil" must not pass a check for "deps".
		dir := t.TempDir()

		err := UnpackTarball(dir, tarballOf(t,
			tar.Header{Name: "deps-evil/planted.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1},
		), WithAllowedRoots(rootIn(dir, "deps")))

		assert.ErrorContains(t, err, "outside the paths this step asked to restore")
	})

	t.Run("several declared paths are all allowed", func(t *testing.T) {
		dir := t.TempDir()

		require.NoError(t, UnpackTarball(dir, tarballOf(t,
			tar.Header{Name: "node_modules/a.js", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1},
			tar.Header{Name: "m2/b.jar", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1},
		), WithAllowedRoots(rootIn(dir, "node_modules"), rootIn(dir, "m2"))))

		_, err := os.Stat(filepath.Join(dir, "node_modules", "a.js"))
		assert.NoError(t, err)
		_, err = os.Stat(filepath.Join(dir, "m2", "b.jar"))
		assert.NoError(t, err)
	})

	t.Run("no roots leaves the transfer path unrestricted", func(t *testing.T) {
		// The pod-to-pod transfer archive comes from a sibling container in the same
		// execution, so it is the caller's own doing and needs no allowlist.
		assert.NoError(t, UnpackTarball(t.TempDir(), tarballOf(t,
			tar.Header{Name: "anywhere/file.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1},
		)))
	})

	// The other half: an archive cannot smuggle a write past the allowlist by planting a
	// symlink inside an allowed path and writing through it. The link's target is not
	// what is checked - os.Root refuses the traversal.
	t.Run("a symlink inside an allowed path is not a way out", func(t *testing.T) {
		dir := t.TempDir()
		outside := t.TempDir()

		err := UnpackTarball(dir, tarballOf(t,
			tar.Header{Name: "deps/link", Typeflag: tar.TypeSymlink, Linkname: outside, Mode: 0o777},
			tar.Header{Name: "deps/link/planted.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1},
		), WithAllowedRoots(rootIn(dir, "deps")))

		require.Error(t, err)
		_, statErr := os.Stat(filepath.Join(outside, "planted.txt"))
		assert.True(t, os.IsNotExist(statErr), "the write escaped through a symlink inside an allowed path")
	})
}

// TestWriteTarballFrom_RoundTripsThroughTheAllowlist is the regression guard on the
// allowlist: an archive this code actually produces for a cache must still restore in
// full. If the walker emitted anything outside the packed paths - a parent directory
// entry, say - the allowlist would refuse the whole archive and every cache would miss.
//
// The packed files are deleted before unpacking, which is the whole point. Reading them
// back without deleting them proves nothing: they were already there, so the assertions
// passed against an empty archive for as long as this test existed in that form.
func TestWriteTarballFrom_RoundTripsThroughTheAllowlist(t *testing.T) {
	source := t.TempDir()
	if filepath.VolumeName(source) != "" {
		t.Skip("test assumes POSIX-rooted absolute paths; Windows drive paths won't match the '/'-rooted walker")
	}
	first := filepath.Join(source, "node_modules")
	second := filepath.Join(source, "m2")
	require.NoError(t, os.MkdirAll(filepath.Join(first, "pkg"), 0o755))
	require.NoError(t, os.MkdirAll(second, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(first, "pkg", "index.js"), []byte("module"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(second, "dep.jar"), []byte("jar"), 0o644))

	firstPath := filepath.ToSlash(first)
	secondPath := filepath.ToSlash(second)

	// Packed exactly as the cache save does: rooted at "/", with the cached paths as
	// both the patterns and the readable mounts.
	buf := &bytes.Buffer{}
	entries, err := WriteTarballFrom(buf, "/", cachePatternsFor(firstPath, secondPath), []string{firstPath, secondPath})
	require.NoError(t, err)
	require.Equal(t, 2, entries, "both cached files have to be in the archive")

	require.NoError(t, os.RemoveAll(first))
	require.NoError(t, os.RemoveAll(second))

	// Restored exactly as the cache restore does, with those same paths as the allowlist.
	require.NoError(t, UnpackTarball("/", buf, WithAllowedRoots(firstPath, secondPath)))

	restored, err := os.ReadFile(filepath.Join(first, "pkg", "index.js"))
	require.NoError(t, err)
	assert.Equal(t, "module", string(restored))

	restored, err = os.ReadFile(filepath.Join(second, "dep.jar"))
	require.NoError(t, err)
	assert.Equal(t, "jar", string(restored))
}

// cachePatternsFor mirrors cachePackPatterns in the toolkit's cache command, which is
// what turns a cached directory into patterns the walker can match. Duplicated rather
// than imported because that package imports this one.
func cachePatternsFor(paths ...string) []string {
	patterns := make([]string, 0, len(paths)*2)
	for _, declared := range paths {
		patterns = append(patterns, declared, path.Join(declared, "**"))
	}
	return patterns
}

// TestWriteTarballFrom_ABarePathMatchesNothing pins the walker behaviour that made the
// cache silently store empty archives, so that the workaround above is not mistaken for
// belt-and-braces and quietly dropped.
//
// The walker matches candidates against the patterns with doublestar and skips
// directories. A pattern naming a directory therefore matches the directory and nothing
// else - not one file inside it - so packing a cached path as written produces an empty
// archive with no error at all.
func TestWriteTarballFrom_ABarePathMatchesNothing(t *testing.T) {
	source := t.TempDir()
	if filepath.VolumeName(source) != "" {
		t.Skip("test assumes POSIX-rooted absolute paths; Windows drive paths won't match the '/'-rooted walker")
	}
	cached := filepath.Join(source, "cache-probe")
	require.NoError(t, os.MkdirAll(filepath.Join(cached, "sub"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(cached, "marker"), []byte("m"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(cached, "sub", "deep"), []byte("d"), 0o644))

	cachedPath := filepath.ToSlash(cached)

	buf := &bytes.Buffer{}
	entries, err := WriteTarballFrom(buf, "/", []string{cachedPath}, []string{cachedPath})
	require.NoError(t, err, "the bare path fails silently rather than loudly, which is what made this hard to see")
	assert.Zero(t, entries, "a bare directory path matches only the directory, which is skipped")

	// With the pattern the cache actually uses, everything under the path is packed, at
	// any depth.
	buf = &bytes.Buffer{}
	entries, err = WriteTarballFrom(buf, "/", cachePatternsFor(cachedPath), []string{cachedPath})
	require.NoError(t, err)
	assert.Equal(t, 2, entries)

	names := tarballEntryNames(t, buf)
	assert.Contains(t, names, strings.TrimPrefix(cachedPath, "/")+"/marker")
	assert.Contains(t, names, strings.TrimPrefix(cachedPath, "/")+"/sub/deep")
}

// TestWriteTarballFrom_PacksASingleCachedFile is why the bare path is kept alongside
// "/**": that pattern does not match the path itself, so a cached path that names one
// file would otherwise pack nothing.
func TestWriteTarballFrom_PacksASingleCachedFile(t *testing.T) {
	source := t.TempDir()
	if filepath.VolumeName(source) != "" {
		t.Skip("test assumes POSIX-rooted absolute paths; Windows drive paths won't match the '/'-rooted walker")
	}
	cached := filepath.Join(source, "one.jar")
	require.NoError(t, os.WriteFile(cached, []byte("jar"), 0o644))

	cachedPath := filepath.ToSlash(cached)

	buf := &bytes.Buffer{}
	entries, err := WriteTarballFrom(buf, "/", cachePatternsFor(cachedPath), []string{filepath.ToSlash(source)})
	require.NoError(t, err)
	assert.Equal(t, 1, entries)
	assert.Contains(t, tarballEntryNames(t, buf), strings.TrimPrefix(cachedPath, "/"))
}

func tarballEntryNames(t *testing.T, buf *bytes.Buffer) []string {
	t.Helper()

	gz, err := gzip.NewReader(buf)
	require.NoError(t, err)
	defer gz.Close()

	var names []string
	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if err != nil {
			break
		}
		names = append(names, header.Name)
	}
	return names
}

// TestNormalizeEntryName pins the check that decides what an archive may name.
//
// The backslash cases are the ones that matter, and they are why this judges the name
// with `path` and never rewrites it with ToSlash. A tar entry name is slash-separated by
// the format, whatever host wrote the archive, so a backslash in it is a character in a
// filename rather than a separator - and it has to be read that way everywhere, or the
// same archive is judged differently depending on where it is unpacked.
func TestNormalizeEntryName(t *testing.T) {
	t.Run("accepted", func(t *testing.T) {
		for raw, want := range map[string]string{
			"file.txt":          "file.txt",
			"sub/file.txt":      "sub/file.txt",
			"sub//file.txt":     "sub/file.txt",
			"./sub/file.txt":    "sub/file.txt",
			"sub/./file.txt":    "sub/file.txt",
			"deps/pkg/index.js": "deps/pkg/index.js",

			// One segment each, whose name merely contains backslashes. Refusing these
			// would refuse legitimate POSIX filenames; accepting them on one host and
			// not another is the inconsistency this check exists to remove.
			"\\abs.txt":      "\\abs.txt",
			"..\\escape.txt": "..\\escape.txt",
			"\\\\server\\x":  "\\\\server\\x",
		} {
			got, err := normalizeEntryName(raw)
			assert.NoError(t, err, "%q should be accepted", raw)
			assert.Equal(t, want, got, "%q", raw)
		}
	})

	t.Run("rejected", func(t *testing.T) {
		for _, raw := range []string{
			"",
			"/abs.txt",
			"C:/abs.txt",
			"C:\\abs.txt", // drive-qualified, which is not a relative path anywhere
			"..",
			"../escape.txt",
			"sub/../../escape.txt",
			"sub/..",
			".",
		} {
			_, err := normalizeEntryName(raw)
			assert.ErrorContains(t, err, "unsafe file path", "%q should be rejected", raw)
		}
	})

	t.Run("the decision does not depend on the host", func(t *testing.T) {
		// The point of the change: the answer for a name is a property of the name. Run
		// through filepath, these two disagreed across platforms.
		_, err := normalizeEntryName("/abs.txt")
		assert.Error(t, err, "a slash-absolute name is absolute everywhere")

		got, err := normalizeEntryName("\\abs.txt")
		assert.NoError(t, err, "a backslash name is one filename everywhere")
		assert.Equal(t, "\\abs.txt", got, "and is passed on exactly as it was validated")
	})
}

// TestUnpackTarball_BackslashNamesPassTheNameCheck is the end-to-end form: a name holding
// backslashes is not rejected as a path, because it is not one.
//
// It asserts only that the name check let it through, not what landed on disk. What a
// backslash means to the filesystem is genuinely host-dependent - one filename on a
// POSIX host, a separator on Windows, where os.Root then refuses it - and that is the
// one part of this the validation deliberately does not try to paper over.
func TestUnpackTarball_BackslashNamesPassTheNameCheck(t *testing.T) {
	err := UnpackTarball(t.TempDir(), tarballOf(t,
		tar.Header{Name: "weird\\name.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 1},
	))
	if err != nil {
		assert.NotContains(t, err.Error(), "unsafe file path",
			"a backslash in a tar name is a character, not a path to refuse")
	}
}

// TestUnpackTarball_RejectsDriveQualifiedNames covers the one backslash-adjacent form
// that is refused: a drive-qualified name is not relative on any host, and path.Join
// would quietly treat it as one.
func TestUnpackTarball_RejectsDriveQualifiedNames(t *testing.T) {
	for _, name := range []string{"C:\\abs.txt", "C:/abs.txt"} {
		t.Run(name, func(t *testing.T) {
			err := UnpackTarball(t.TempDir(), tarballOf(t,
				tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: 1},
			))
			assert.ErrorContains(t, err, "unsafe file path")
		})
	}
}

// failingWriter accepts a fixed number of bytes and then refuses everything, which is how
// a bounded archive behaves when it reaches its size limit.
type failingWriter struct {
	remaining int
	err       error
}

func (w *failingWriter) Write(p []byte) (int, error) {
	if len(p) <= w.remaining {
		w.remaining -= len(p)
		return len(p), nil
	}
	n := w.remaining
	w.remaining = 0
	return n, w.err
}

// TestWriteTarballFromReportsFinalizationFailures covers the window that closing in a
// defer hid entirely.
//
// tar writes its end-of-archive marker and gzip its CRC and length during Close, so a
// writer can fail after the last entry has been handed over and everything looks done.
// Discarding those errors meant the caller was told the archive was complete, stored it
// under a key that can never be rewritten, and served the truncated result to every later
// hit for it.
func TestWriteTarballFromReportsFinalizationFailures(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644))

	boom := errors.New("archive is over the size limit")

	// Enough room for the entries, not enough for what Close still has to write. The
	// exact figure does not matter: any writer that fails only at the end reproduces it.
	for _, budget := range []int{600, 800, 1024} {
		w := &failingWriter{remaining: budget, err: boom}
		_, err := WriteTarballFrom(w, dir, []string{"**"}, nil)
		if err != nil {
			assert.ErrorIs(t, err, boom, "budget %d: the writer's failure has to reach the caller", budget)
		}
	}

	// And a writer that fails immediately is still reported, so the test above is not
	// simply never failing.
	immediate := &failingWriter{remaining: 0, err: boom}
	_, err := WriteTarballFrom(immediate, dir, []string{"**"}, nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, boom)
}

// writeLargeFile creates a file that spans many compressed blocks and compresses badly.
func writeLargeFile(t *testing.T, dir string) []byte {
	t.Helper()

	content := make([]byte, 6*compressBlockSize+123)
	rand.New(rand.NewSource(1)).Read(content)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "large.bin"), content, 0o644))
	return content
}

// TestWriteTarballFrom_WritesOneStandardGzipStream guards the runners of older versions,
// which unpack the archives of this one with an ordinary gzip reader.
func TestWriteTarballFrom_WritesOneStandardGzipStream(t *testing.T) {
	dir := t.TempDir()
	content := writeLargeFile(t, dir)

	buf := &bytes.Buffer{}
	entries, err := WriteTarballFrom(buf, dir, []string{"**"}, nil)
	require.NoError(t, err)
	require.Equal(t, 1, entries)

	stream, err := gzip.NewReader(buf)
	require.NoError(t, err)
	stream.Multistream(false)
	reader := tar.NewReader(stream)
	header, err := reader.Next()
	require.NoError(t, err)
	assert.Equal(t, "large.bin", path.Base(header.Name))
	got, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.True(t, bytes.Equal(content, got), "the content changed on the way through the archive")
	_, err = io.Copy(io.Discard, stream)
	assert.NoError(t, err, "the checksum of the stream has to match")
}

// packFormats are the options of WriteTarballFrom for each compression format.
var packFormats = map[string][]PackOption{"gzip": nil, "zstd": {WithZstd()}}

// packLargeFile returns an archive that spans many compressed blocks.
func packLargeFile(t *testing.T, opts ...PackOption) (archive, content []byte) {
	t.Helper()

	dir := t.TempDir()
	content = writeLargeFile(t, dir)
	buf := &bytes.Buffer{}
	_, err := WriteTarballFrom(buf, dir, []string{"**"}, nil, opts...)
	require.NoError(t, err)
	return buf.Bytes(), content
}

func TestUnpackTarball_RestoresEachFormat(t *testing.T) {
	for format, opts := range packFormats {
		t.Run(format, func(t *testing.T) {
			archive, content := packLargeFile(t, opts...)
			dir := t.TempDir()
			require.NoError(t, UnpackTarball(dir, bytes.NewReader(archive)))
			got, err := os.ReadFile(filepath.Join(dir, "large.bin"))
			require.NoError(t, err)
			assert.True(t, bytes.Equal(content, got), "the content changed on the way through the archive")
		})
	}
}

func TestWriteTarballFrom_ReportsAWriterThatFailsBetweenBlocks(t *testing.T) {
	dir := t.TempDir()
	writeLargeFile(t, dir)
	boom := errors.New("archive is over the size limit")

	for format, opts := range packFormats {
		for _, budget := range []int{0, 10, compressBlockSize / 2, 3 * compressBlockSize, 6 * compressBlockSize} {
			t.Run(fmt.Sprintf("%s after %d bytes", format, budget), func(t *testing.T) {
				_, err := WriteTarballFrom(&failingWriter{remaining: budget, err: boom}, dir, []string{"**"}, nil, opts...)
				assert.ErrorIs(t, err, boom)
			})
		}
	}
}

func TestUnpackTarball_RefusesADamagedArchive(t *testing.T) {
	for format, opts := range packFormats {
		archive, _ := packLargeFile(t, opts...)
		tests := []struct {
			name    string
			archive []byte
			opts    []UnpackOption
			want    string
		}{
			{name: "the stream ends in the middle", archive: archive[:len(archive)/2], want: "unexpected EOF"},
			{name: "the stream ends after the header", archive: archive[:10], want: "unexpected EOF"},
			{name: "the content is over the limit", archive: archive, opts: []UnpackOption{WithMaxTotalBytes(1024)}, want: "expands to more than 1024 bytes"},
		}
		for _, tt := range tests {
			t.Run(format+", "+tt.name, func(t *testing.T) {
				assert.ErrorContains(t, UnpackTarball(t.TempDir(), bytes.NewReader(tt.archive), tt.opts...), tt.want)
			})
		}
	}
}

// TestUnpackTarball_ReturnsWhileTheStreamStandsStill guards a transfer that stops in the
// middle: the caller gets the error first and only then closes the stream.
func TestUnpackTarball_ReturnsWhileTheStreamStandsStill(t *testing.T) {
	for format, opts := range packFormats {
		t.Run(format, func(t *testing.T) {
			archive, _ := packLargeFile(t, opts...)
			reader, writer := io.Pipe()
			t.Cleanup(func() { _ = reader.Close() })
			// Enough for the first entry, but not enough to fill the read-ahead.
			go func() { _, _ = writer.Write(archive[:2*readAheadBlockSize]) }()

			result := make(chan error, 1)
			destination := t.TempDir()
			go func() { result <- UnpackTarball(destination, reader, WithMaxTotalBytes(1024)) }()

			select {
			case err := <-result:
				assert.ErrorContains(t, err, "expands to more than 1024 bytes")
			case <-time.After(10 * time.Second):
				t.Fatal("the unpack waits for a stream that sends no more data")
			}
		})
	}
}

// TestUnpackTarballReportsWhenItStartsWriting pins the difference between "extraction was
// attempted" and "extraction created something".
//
// A restore that fails has to undo what it wrote, and must not touch anything when it
// wrote nothing: the declared cache paths can hold a repository checkout or a volume
// another step populated, so clearing them on a failure that created nothing deletes the
// step's own inputs. A transfer can succeed and the archive still be refused before the
// first entry - a body that is not gzip, or an entry outside the allowed roots.
func TestUnpackTarballReportsWhenItStartsWriting(t *testing.T) {
	t.Run("a body that is not gzip never writes", func(t *testing.T) {
		wrote := false
		err := UnpackTarball(t.TempDir(), strings.NewReader("this is not a gzip stream"),
			WithWriteObserver(func() { wrote = true }))
		require.Error(t, err)
		assert.False(t, wrote, "the archive was rejected before any entry was created")
	})

	t.Run("an entry outside the allowed roots never writes", func(t *testing.T) {
		dir := t.TempDir()
		wrote := false
		err := UnpackTarball(dir, tarballOf(t, tar.Header{Name: "elsewhere/x.txt", Typeflag: tar.TypeReg, Size: 2, Mode: 0o644}),
			WithAllowedRoots(filepath.Join(dir, "allowed")),
			WithWriteObserver(func() { wrote = true }))
		require.Error(t, err)
		assert.False(t, wrote, "the first entry was refused, so nothing was created")
	})

	t.Run("a good archive does write", func(t *testing.T) {
		// Without this the observer could simply never fire and the assertions above
		// would hold for the wrong reason.
		wrote := false
		require.NoError(t, UnpackTarball(t.TempDir(), buildMixedTarball(t, "hello"),
			WithWriteObserver(func() { wrote = true })))
		assert.True(t, wrote)
	})
}

func TestUnpackTarball_ModTimes(t *testing.T) {
	old := time.Now().Add(-10 * 24 * time.Hour).Truncate(time.Second)
	archive := func() *bytes.Buffer {
		buf := &bytes.Buffer{}
		gz := gzip.NewWriter(buf)
		tw := tar.NewWriter(gz)
		require.NoError(t, tw.WriteHeader(&tar.Header{
			Name: "go-build/ab/abcdef-d", Typeflag: tar.TypeReg, Mode: 0o644, Size: 6, ModTime: old,
		}))
		_, err := tw.Write([]byte("object"))
		require.NoError(t, err)
		require.NoError(t, tw.Close())
		require.NoError(t, gz.Close())
		return buf
	}

	t.Run("kept when asked for", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, UnpackTarball(dir, archive(), WithModTimes()))
		info, err := os.Stat(filepath.Join(dir, "go-build", "ab", "abcdef-d"))
		require.NoError(t, err)
		assert.True(t, old.Equal(info.ModTime()), "got %s", info.ModTime())
	})

	t.Run("left at extraction time otherwise", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, UnpackTarball(dir, archive()))
		info, err := os.Stat(filepath.Join(dir, "go-build", "ab", "abcdef-d"))
		require.NoError(t, err)
		assert.True(t, info.ModTime().After(old.Add(time.Hour)), "got %s", info.ModTime())
	})
}
