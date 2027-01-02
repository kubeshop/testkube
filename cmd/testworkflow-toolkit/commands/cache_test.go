package commands

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/common"
	"github.com/kubeshop/testkube/pkg/executioncache"
	"github.com/kubeshop/testkube/pkg/executioncache/volume"
	"github.com/kubeshop/testkube/pkg/expressions"
)

// fakeCacheRepository stands in for the control plane.
type fakeCacheRepository struct {
	restore    executioncache.RestoreResult
	restoreErr error
	save       executioncache.SaveResult
	saveErr    error

	restoreCalls int
	restoredKey  string
	restoredKeys []string
	saveCalls    int
	savedKey     string
	savedSize    int64
}

func (f *fakeCacheRepository) Restore(_ context.Context, req executioncache.RestoreRequest) (executioncache.RestoreResult, error) {
	f.restoreCalls++
	f.restoredKey = req.Key
	f.restoredKeys = req.RestoreKeys
	return f.restore, f.restoreErr
}

func (f *fakeCacheRepository) Save(_ context.Context, req executioncache.SaveRequest) (executioncache.SaveResult, error) {
	f.saveCalls++
	f.savedKey = req.Key
	f.savedSize = req.Size
	return f.save, f.saveErr
}

func encodeCacheArgs(t *testing.T, args executioncache.Args) string {
	t.Helper()
	encoded, err := expressions.EncodeBase64JSON(args)
	require.NoError(t, err)
	return encoded
}

// cacheTarball builds an archive holding one file at the given root-relative path.
func cacheTarball(t *testing.T, name, contents string) []byte {
	t.Helper()

	buf := &bytes.Buffer{}
	gz := gzip.NewWriter(buf)
	tw := tar.NewWriter(gz)
	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(contents)),
	}))
	_, err := tw.Write([]byte(contents))
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return buf.Bytes()
}

// cacheTarballOf builds an archive of several entries, in order.
func cacheTarballOf(t *testing.T, entries ...[2]string) []byte {
	t.Helper()

	buf := &bytes.Buffer{}
	gz := gzip.NewWriter(buf)
	tw := tar.NewWriter(gz)
	for _, entry := range entries {
		name, contents := entry[0], entry[1]
		require.NoError(t, tw.WriteHeader(&tar.Header{
			Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(contents)),
		}))
		_, err := tw.Write([]byte(contents))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())
	return buf.Bytes()
}

// TestRunCacheRestore_DegradesToMiss is the contract that matters most: nothing the
// control plane or the network does may turn into a failed step.
func TestRunCacheRestore_DegradesToMiss(t *testing.T) {
	cases := []struct {
		name       string
		repository executioncache.Repository
		wantOutput string
	}{
		{
			name:       "capability absent",
			repository: executioncache.Unsupported("no capability here"),
			wantOutput: "no capability here",
		},
		{
			name: "control plane does not implement the method",
			repository: &fakeCacheRepository{
				restoreErr: status.Error(codes.Unimplemented, "unknown method"),
			},
			wantOutput: "cannot serve dependency caches",
		},
		{
			name: "control plane refuses the request",
			repository: &fakeCacheRepository{
				restoreErr: status.Error(codes.ResourceExhausted, "over quota"),
			},
			wantOutput: "over quota",
		},
		{
			name:       "plain miss",
			repository: &fakeCacheRepository{restore: executioncache.RestoreResult{Hit: false}},
			wantOutput: "cache: miss",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := &bytes.Buffer{}
			statePath := filepath.Join(t.TempDir(), "state.json")

			err := runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
				Key:   "npm-abc",
				Paths: []string{"/tmp/does-not-matter"},
				State: statePath,
			}), tc.repository, out)

			assert.NoError(t, err, "a cache problem must never surface as an error")
			assert.Contains(t, out.String(), tc.wantOutput)

			// A miss still records state, so the save stage can tell it apart from a
			// restore that never ran at all.
			state := readState(t, statePath)
			assert.Equal(t, executioncache.HitMiss, state.Hit)
		})
	}
}

// TestRunCacheRestore_UnresolvableKeyIsNotFatal covers the case the base64 payload
// exists for: a key hashing a lockfile that is not there.
func TestRunCacheRestore_UnresolvableKeyIsNotFatal(t *testing.T) {
	repository := &fakeCacheRepository{}
	out := &bytes.Buffer{}
	statePath := filepath.Join(t.TempDir(), "state.json")

	// hash_files over nothing yields "", which ValidateKey refuses - caching every
	// such step under one shared entry would be worse than not caching.
	err := runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   `{{ hash_files("definitely-absent-*.lock") }}`,
		Paths: []string{"/tmp/x"},
		State: statePath,
	}), repository, out)

	assert.Error(t, err, "the caller logs this without exiting; see NewCacheCmd")
	assert.Zero(t, repository.restoreCalls, "an unusable key must not reach the control plane")
	assert.Equal(t, executioncache.HitMiss, readState(t, statePath).Hit)
}

func TestRunCacheRestore_Hit(t *testing.T) {
	root := t.TempDir()
	// A cache is unpacked at "/", so the entry name and the declared cache path are both
	// derived from one POSIX form of the temp dir. On Linux that is the temp dir itself;
	// elsewhere the drive letter is dropped, which keeps the two consistent so the
	// allowlist is exercised rather than tripped by host path syntax.
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	archive := cacheTarball(t, strings.TrimPrefix(posix+"/restored.txt", "/"), "from-cache")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(archive)
	}))
	defer server.Close()

	statePath := filepath.Join(t.TempDir(), "state.json")
	out := &bytes.Buffer{}

	err := runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{posix},
		State: statePath,
	}), &fakeCacheRepository{
		restore: executioncache.RestoreResult{
			Hit: true, Exact: true, MatchedKey: "npm-abc", URL: server.URL, Size: int64(len(archive)),
		},
	}, out)

	require.NoError(t, err)
	assert.Contains(t, out.String(), "cache: hit")
	// The archive really was written, not merely reported: this also proves the
	// allowlist admits the paths the step declared.
	restored, readErr := os.ReadFile(filepath.Join(root, "restored.txt"))
	require.NoError(t, readErr)
	assert.Equal(t, "from-cache", string(restored))

	state := readState(t, statePath)
	assert.Equal(t, executioncache.HitExact, state.Hit)
	assert.Equal(t, "npm-abc", state.MatchedKey)
}

func TestRunCacheRestore_PartialHitIsRecordedSoSaveStillRuns(t *testing.T) {
	root := t.TempDir()
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	archive := cacheTarball(t, strings.TrimPrefix(posix+"/restored.txt", "/"), "older")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(archive)
	}))
	defer server.Close()

	statePath := filepath.Join(t.TempDir(), "state.json")
	out := &bytes.Buffer{}

	require.NoError(t, runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:         "npm-new",
		RestoreKeys: []string{"npm-"},
		Paths:       []string{posix},
		State:       statePath,
	}), &fakeCacheRepository{
		restore: executioncache.RestoreResult{
			Hit: true, Exact: false, MatchedKey: "npm-old", URL: server.URL, Size: int64(len(archive)),
		},
	}, out))

	assert.Contains(t, out.String(), "partial hit")
	assert.Equal(t, executioncache.HitPartial, readState(t, statePath).Hit)
}

// TestRunCacheRestore_CorruptArchiveClearsPartialState: a half-restored tree fed to an
// installer is worse than an empty one, because the install would skip what is present.
// TestRunCacheRestore_CorruptArchiveLeavesTheInputsAlone covers the other half of the
// cleanup rule: a restore that created nothing has nothing to undo.
//
// A body that is not gzip at all fails before the first entry, so the declared paths hold
// exactly what the steps before this one put there. Clearing them here would delete a
// checkout, or a tree an earlier step built, because a cache lookup missed.
// TestRunCacheRestore_PartialExtractionClearsTheDeclaredPaths is the case that does clear.
func TestRunCacheRestore_CorruptArchiveLeavesTheInputsAlone(t *testing.T) {
	root := t.TempDir()
	// Container paths, as the code now resolves them: see TestRunCacheRestore_Hit.
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	// Produced by an earlier step, not by this restore.
	require.NoError(t, os.WriteFile(filepath.Join(root, "stale.txt"), []byte("x"), 0o644))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("this is not a gzip stream"))
	}))
	defer server.Close()

	statePath := filepath.Join(t.TempDir(), "state.json")
	out := &bytes.Buffer{}

	err := runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{posix},
		State: statePath,
	}), &fakeCacheRepository{
		restore: executioncache.RestoreResult{Hit: true, Exact: true, MatchedKey: "npm-abc", URL: server.URL},
	}, out)

	assert.NoError(t, err)
	assert.Contains(t, out.String(), "cache: miss")

	survived, readErr := os.ReadFile(filepath.Join(root, "stale.txt"))
	require.NoError(t, readErr, "a restore that wrote nothing must leave the declared paths alone")
	assert.Equal(t, "x", string(survived))
	assert.Equal(t, executioncache.HitMiss, readState(t, statePath).Hit)
}

// requireContainerPaths skips a test that packs real directories through the cache save.
//
// A cache is packed rooted at "/" with container-absolute paths, which is what the
// walker and the allowlist agree on. A Windows temp directory is "C:\..." - not rooted
// at "/" and not a valid io/fs path - so the walk finds nothing there and the test would
// report a failure about the host rather than about the cache. This code only ever runs
// in Linux containers.
func requireContainerPaths(t *testing.T, dir string) {
	t.Helper()
	if filepath.VolumeName(dir) != "" {
		t.Skip("test packs container-absolute paths; a Windows drive path cannot be walked from \"/\"")
	}
}

func TestRunCacheSave_SkipsOnExactHit(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	writeState(t, statePath, executioncache.State{Key: "npm-abc", Hit: executioncache.HitExact})

	repository := &fakeCacheRepository{}
	out := &bytes.Buffer{}

	require.NoError(t, runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{t.TempDir()},
	}), nil, statePath, saveLimits(cacheDefaultMaxSize), repository, out))

	assert.Contains(t, out.String(), "nothing to save")
	assert.Zero(t, repository.saveCalls, "an exact hit must not reach the control plane at all")
}

// TestRunCacheSave_UsesTheKeyRestoreResolved is the guard on the handshake. An install
// may rewrite the lockfile the key hashes, so recomputing it here could store the entry
// under a key no later run will search for.
func TestRunCacheSave_UsesTheKeyRestoreResolved(t *testing.T) {
	root := t.TempDir()
	requireContainerPaths(t, root)
	require.NoError(t, os.WriteFile(filepath.Join(root, "dep.txt"), []byte("installed"), 0o644))

	statePath := filepath.Join(t.TempDir(), "state.json")
	writeState(t, statePath, executioncache.State{
		Key: "npm-resolved-at-restore", Hit: executioncache.HitMiss, Paths: []string{root},
	})

	var uploaded bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		uploaded = true
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	repository := &fakeCacheRepository{save: executioncache.SaveResult{URL: server.URL}}
	out := &bytes.Buffer{}

	require.NoError(t, runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-recomputed-differently",
		Paths: []string{root},
	}), []string{root}, statePath, saveLimits(cacheDefaultMaxSize), repository, out))

	assert.Equal(t, "npm-resolved-at-restore", repository.savedKey)
	assert.True(t, uploaded)
	assert.Positive(t, repository.savedSize, "the size must be known before the upload is granted")
	assert.Contains(t, out.String(), "cache: saved")
}

func TestRunCacheSave_DegradesQuietly(t *testing.T) {
	root := t.TempDir()
	requireContainerPaths(t, root)
	require.NoError(t, os.WriteFile(filepath.Join(root, "dep.txt"), []byte("installed"), 0o644))

	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer refusing.Close()

	cases := []struct {
		name       string
		repository executioncache.Repository
		wantOutput string
	}{
		{
			name:       "capability absent",
			repository: executioncache.Unsupported("caching is off"),
			wantOutput: "caching is off",
		},
		{
			name:       "method missing",
			repository: &fakeCacheRepository{saveErr: status.Error(codes.Unimplemented, "nope")},
			wantOutput: "cannot serve dependency caches",
		},
		{
			name:       "quota refused",
			repository: &fakeCacheRepository{saveErr: status.Error(codes.ResourceExhausted, "over quota")},
			wantOutput: "over quota",
		},
		{
			name:       "already stored by a concurrent execution",
			repository: &fakeCacheRepository{save: executioncache.SaveResult{AlreadyExists: true}},
			wantOutput: "already stored",
		},
		{
			name:       "upload rejected",
			repository: &fakeCacheRepository{save: executioncache.SaveResult{URL: refusing.URL}},
			wantOutput: "cache: not saving",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := &bytes.Buffer{}
			err := runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
				Key:   "npm-abc",
				Paths: []string{root},
			}), []string{root}, "", saveLimits(cacheDefaultMaxSize), tc.repository, out)

			assert.NoError(t, err)
			assert.Contains(t, out.String(), tc.wantOutput)
		})
	}
}

func TestRunCacheSave_RefusesAnOversizedArchive(t *testing.T) {
	root := t.TempDir()
	requireContainerPaths(t, root)
	require.NoError(t, os.WriteFile(filepath.Join(root, "dep.txt"), bytes.Repeat([]byte("a"), 4096), 0o644))

	repository := &fakeCacheRepository{}
	out := &bytes.Buffer{}

	require.NoError(t, runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{root},
	}), []string{root}, "", saveLimits(1), repository, out))

	assert.Contains(t, out.String(), "over the")
	assert.Zero(t, repository.saveCalls, "an oversized archive must not be granted an upload")
}

// TestRunCacheSave_RefusesAnEmptyArchive guards the consequence of entries being
// immutable: storing nothing under a key can never be undone.
//
// An empty archive would answer every later run with a hit that restores nothing, and no
// rerun could displace it, so the key would be poisoned for the lifetime of the entry.
// Nothing to pack means the paths were never created - the install wrote somewhere else,
// or the step had nothing to do - and either way there is nothing worth a key.
func TestRunCacheSave_RefusesAnEmptyArchive(t *testing.T) {
	// Empty rather than missing, so this is about there being no content rather than
	// about a path that cannot be read. Directories are not archived, so both pack
	// nothing - on every host, which is why this one runs where the tests above cannot.
	root := t.TempDir()

	repository := &fakeCacheRepository{}
	out := &bytes.Buffer{}

	require.NoError(t, runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{root},
	}), []string{root}, "", saveLimits(cacheDefaultMaxSize), repository, out))

	assert.Contains(t, out.String(), "nothing was found")
	assert.Zero(t, repository.saveCalls, "an empty archive must not be granted an upload")
}

// TestCachePackPatterns pins what the cached paths are turned into before the walker
// sees them. A bare path matches only the directory, which the walker skips, so without
// the "/**" form the archive comes out empty and the cache silently does nothing; without
// the bare form a cached path naming a single file is never packed.
func TestCachePackPatterns(t *testing.T) {
	assert.Equal(t,
		[]string{"/data/node_modules", "/data/node_modules/**", "/root/.m2", "/root/.m2/**"},
		cachePackPatterns([]string{"/data/node_modules", "/root/.m2"}))

	assert.Empty(t, cachePackPatterns(nil))
}

func TestRunCache_RejectsAMalformedPayload(t *testing.T) {
	out := &bytes.Buffer{}
	assert.Error(t, runCacheRestore(context.Background(), "not-base64!!", &fakeCacheRepository{}, out))
	assert.Error(t, runCacheRestore(context.Background(), "", &fakeCacheRepository{}, out))
	assert.Error(t, runCacheSave(context.Background(), "not-base64!!", nil, "", saveLimits(cacheDefaultMaxSize), &fakeCacheRepository{}, out))
}

// TestUnsupportedRepositoryNeverErrors pins the stand-in's behaviour, since it is what
// runs whenever caching is unavailable.
func TestUnsupportedRepositoryNeverErrors(t *testing.T) {
	repository := executioncache.Unsupported("because")

	restore, err := repository.Restore(context.Background(), executioncache.RestoreRequest{Key: "k"})
	assert.NoError(t, err)
	assert.False(t, restore.Hit)

	save, err := repository.Save(context.Background(), executioncache.SaveRequest{Key: "k"})
	assert.NoError(t, err)
	assert.True(t, save.AlreadyExists, "so the caller skips the upload without reporting a failure")

	assert.Equal(t, "because", executioncache.Reason(repository))
	assert.Empty(t, executioncache.Reason(&fakeCacheRepository{}))
}

func TestDegradedClassification(t *testing.T) {
	_, degraded := executioncache.Degraded(nil)
	assert.False(t, degraded)

	_, degraded = executioncache.Degraded(status.Error(codes.Unimplemented, "x"))
	assert.True(t, degraded)

	_, degraded = executioncache.Degraded(status.Error(codes.ResourceExhausted, "x"))
	assert.True(t, degraded)

	// An unexpected failure is not something a cache may swallow: it should surface so
	// that a genuine bug is visible rather than looking like a cold cache forever.
	_, degraded = executioncache.Degraded(errors.New("connection reset"))
	assert.False(t, degraded)

	_, degraded = executioncache.Degraded(status.Error(codes.Internal, "boom"))
	assert.False(t, degraded)
}

func readState(t *testing.T, path string) executioncache.State {
	t.Helper()
	contents, err := os.ReadFile(path)
	require.NoError(t, err)
	var state executioncache.State
	require.NoError(t, json.Unmarshal(contents, &state))
	return state
}

func writeState(t *testing.T, path string, state executioncache.State) {
	t.Helper()
	encoded, err := json.Marshal(state)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, encoded, 0o644))
}

// stubCacheClient is the control-plane client the repository wraps.
type stubCacheClient struct {
	restore    executioncache.RestoreResult
	restoreErr error
	save       executioncache.SaveResult
	saveErr    error

	sawEnvironment string
	sawExecution   string
	sawScope       executioncache.Scope
}

func (s *stubCacheClient) GetExecutionCachePresignedURL(_ context.Context, environmentId, executionId string, req executioncache.RestoreRequest) (executioncache.RestoreResult, error) {
	s.sawEnvironment, s.sawExecution, s.sawScope = environmentId, executionId, req.Scope
	return s.restore, s.restoreErr
}

func (s *stubCacheClient) SaveExecutionCacheGetPresignedURL(_ context.Context, environmentId, executionId string, req executioncache.SaveRequest) (executioncache.SaveResult, error) {
	s.sawEnvironment, s.sawExecution, s.sawScope = environmentId, executionId, req.Scope
	return s.save, s.saveErr
}

// TestControlPlaneCacheRepository checks the wiring between the commands and the
// control-plane client: the pod's own identity is carried, not taken per call, and the
// scope travels through untouched.
func TestControlPlaneCacheRepository(t *testing.T) {
	stub := &stubCacheClient{restore: executioncache.RestoreResult{Hit: true, Exact: true, URL: "https://storage/x"}}
	repository := controlPlaneCacheRepository{client: stub, environmentID: "env-1", executionID: "exec-1"}

	got, err := repository.Restore(context.Background(), executioncache.RestoreRequest{
		Key: "npm-abc", Scope: executioncache.ScopeEnvironment,
	})
	require.NoError(t, err)
	assert.True(t, got.Hit)
	assert.Equal(t, "env-1", stub.sawEnvironment)
	assert.Equal(t, "exec-1", stub.sawExecution)
	assert.Equal(t, executioncache.ScopeEnvironment, stub.sawScope)

	stub.save = executioncache.SaveResult{URL: "https://storage/put"}
	saved, err := repository.Save(context.Background(), executioncache.SaveRequest{
		Key: "npm-abc", Scope: executioncache.ScopeWorkflow, Size: 10,
	})
	require.NoError(t, err)
	assert.Equal(t, "https://storage/put", saved.URL)
	assert.Equal(t, executioncache.ScopeWorkflow, stub.sawScope)
}

// TestControlPlaneCacheRepositoryPropagatesForDegrading: the repository does not swallow
// errors itself. It hands them up so that runCacheRestore/runCacheSave classify them -
// Unimplemented and a refusal become a miss, anything else stays visible.
func TestControlPlaneCacheRepositoryPropagatesForDegrading(t *testing.T) {
	stub := &stubCacheClient{restoreErr: status.Error(codes.Unimplemented, "no such method")}
	repository := controlPlaneCacheRepository{client: stub, environmentID: "env-1", executionID: "exec-1"}

	_, err := repository.Restore(context.Background(), executioncache.RestoreRequest{Key: "npm-abc"})
	require.Error(t, err)
	assert.True(t, executioncache.IsUnsupported(err))

	// And the command layer turns exactly that into a miss rather than a failure.
	out := &bytes.Buffer{}
	assert.NoError(t, runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key: "npm-abc", Paths: []string{t.TempDir()},
	}), repository, out))
	assert.Contains(t, out.String(), "cannot serve dependency caches")
}

// TestRunCacheRestore_RejectsAnArchiveReachingOutsideTheDeclaredPaths is the command-level
// half of the allowlist.
//
// The archive is written by whoever populated the entry, and under an environment-scoped
// cache that is another workflow. An entry outside the paths this step declared must not
// be written - and because a filtered tree is not a tree the step asked for, the whole
// restore is abandoned: the declared paths are cleared and the step reports a miss so it
// rebuilds from scratch.
func TestRunCacheRestore_RejectsAnArchiveReachingOutsideTheDeclaredPaths(t *testing.T) {
	root := t.TempDir()
	// Container paths, as the code now resolves them: see TestRunCacheRestore_Hit.
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	declaredPosix := posix + "/deps"
	declared := filepath.Join(root, "deps")
	require.NoError(t, os.MkdirAll(declared, 0o755))
	// Something the previous step left behind. The archive is refused at its first entry,
	// so this restore creates nothing and the file is not this restore's to delete.
	require.NoError(t, os.WriteFile(filepath.Join(declared, "stale.txt"), []byte("x"), 0o644))

	elsewhere := filepath.Join(root, "elsewhere")
	require.NoError(t, os.MkdirAll(elsewhere, 0o755))

	// Names are relative to "/", which is where a cache archive is unpacked.
	outside := strings.TrimPrefix(filepath.ToSlash(filepath.Join(elsewhere, "planted.txt")), "/")
	archive := cacheTarball(t, outside, "planted-by-another-workflow")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(archive)
	}))
	defer server.Close()

	statePath := filepath.Join(t.TempDir(), "state.json")
	out := &bytes.Buffer{}

	err := runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{declaredPosix},
		State: statePath,
	}), &fakeCacheRepository{
		restore: executioncache.RestoreResult{Hit: true, Exact: true, MatchedKey: "npm-abc", URL: server.URL},
	}, out)

	assert.NoError(t, err, "a hostile archive is a miss, not a failed step")
	assert.Contains(t, out.String(), "cache: miss")

	_, statErr := os.Stat(filepath.Join(elsewhere, "planted.txt"))
	assert.True(t, os.IsNotExist(statErr), "the archive wrote outside the declared paths")

	survived, readErr := os.ReadFile(filepath.Join(declared, "stale.txt"))
	require.NoError(t, readErr, "a refusal before the first entry must not clear the declared paths")
	assert.Equal(t, "x", string(survived))

	assert.Equal(t, executioncache.HitMiss, readState(t, statePath).Hit)
}

// TestRunCacheRestore_PartialExtractionClearsTheDeclaredPaths is why the cleanup exists.
//
// The archive is admitted long enough to write one entry inside a declared path and is
// then refused, so the step is left holding half a dependency tree that the restore has
// already reported as a miss. That half tree has to go: the step would otherwise build
// against a set of dependencies no cache entry ever held.
func TestRunCacheRestore_PartialExtractionClearsTheDeclaredPaths(t *testing.T) {
	root := t.TempDir()
	// Container paths, as the code now resolves them: see TestRunCacheRestore_Hit.
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	declaredPosix := posix + "/deps"
	declared := filepath.Join(root, "deps")
	require.NoError(t, os.MkdirAll(declared, 0o755))

	elsewhere := filepath.Join(root, "elsewhere")
	require.NoError(t, os.MkdirAll(elsewhere, 0o755))

	// Names are relative to "/", which is where a cache archive is unpacked. The first
	// entry lands inside the declared path and is written; the second does not, and stops
	// the extraction after the tree has been touched.
	inside := strings.TrimPrefix(declaredPosix+"/half.txt", "/")
	outside := strings.TrimPrefix(filepath.ToSlash(filepath.Join(elsewhere, "planted.txt")), "/")
	archive := cacheTarballOf(t,
		[2]string{inside, "half-a-tree"},
		[2]string{outside, "planted-by-another-workflow"},
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(archive)
	}))
	defer server.Close()

	statePath := filepath.Join(t.TempDir(), "state.json")
	out := &bytes.Buffer{}

	err := runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{declaredPosix},
		State: statePath,
	}), &fakeCacheRepository{
		restore: executioncache.RestoreResult{Hit: true, Exact: true, MatchedKey: "npm-abc", URL: server.URL},
	}, out)

	assert.NoError(t, err, "a hostile archive is a miss, not a failed step")
	assert.Contains(t, out.String(), "cache: miss")

	_, statErr := os.Stat(filepath.Join(elsewhere, "planted.txt"))
	assert.True(t, os.IsNotExist(statErr), "the archive wrote outside the declared paths")

	entries, readErr := os.ReadDir(declared)
	require.NoError(t, readErr)
	assert.Empty(t, entries, "a restore that wrote part of a tree must clear what it wrote")

	assert.Equal(t, executioncache.HitMiss, readState(t, statePath).Hit)
}

func TestDownloadCache_FetchesAnArchiveOverTheLimitOnce(t *testing.T) {
	root := t.TempDir()
	// Container paths: see TestRunCacheRestore_Hit.
	declaredPosix := filepath.ToSlash(root[len(filepath.VolumeName(root)):]) + "/deps"
	archive := cacheTarball(t, strings.TrimPrefix(declaredPosix+"/big.txt", "/"), "more than eight bytes")

	var fetches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetches.Add(1)
		_, _ = w.Write(archive)
	}))
	t.Cleanup(server.Close)

	_, _, err := downloadCache(context.Background(), nil, server.URL, []string{declaredPosix}, 8)

	require.ErrorAs(t, err, new(*common.UnpackLimitError))
	assert.Equal(t, int32(1), fetches.Load(), "each fetch of a large archive costs minutes")
}

func TestDownloadCache_RetriesAnArchiveCutOffMidTransfer(t *testing.T) {
	root := t.TempDir()
	// Container paths: see TestRunCacheRestore_Hit.
	declaredPosix := filepath.ToSlash(root[len(filepath.VolumeName(root)):]) + "/deps"
	archive := cacheTarball(t, strings.TrimPrefix(declaredPosix+"/dep.txt", "/"), "restored")

	var fetches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if fetches.Add(1) == 1 {
			_, _ = w.Write(archive[:len(archive)/2])
			return
		}
		_, _ = w.Write(archive)
	}))
	t.Cleanup(server.Close)

	_, _, err := downloadCache(context.Background(), nil, server.URL, []string{declaredPosix}, cacheMaxUnpackedSize)

	require.NoError(t, err)
	restored, readErr := os.ReadFile(filepath.Join(root, "deps", "dep.txt"))
	require.NoError(t, readErr)
	assert.Equal(t, "restored", string(restored))
}

// TestRunCacheSave_SendsTheConditionalHeaders is what makes an entry immutable.
//
// The control plane signs the condition into the upload, so the agent has to send the
// headers verbatim: an upload without them is rejected rather than silently becoming a
// plain overwrite.
func TestRunCacheSave_SendsTheConditionalHeaders(t *testing.T) {
	root := t.TempDir()
	requireContainerPaths(t, root)
	require.NoError(t, os.WriteFile(filepath.Join(root, "dep.txt"), []byte("installed"), 0o644))

	var seen http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Clone()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	out := &bytes.Buffer{}
	require.NoError(t, runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{root},
	}), []string{root}, "", saveLimits(cacheDefaultMaxSize), &fakeCacheRepository{
		save: executioncache.SaveResult{
			URL:     server.URL,
			Headers: map[string]string{"If-None-Match": "*"},
		},
	}, out))

	assert.Equal(t, "*", seen.Get("If-None-Match"), "the signed condition must reach the store")
	assert.Contains(t, out.String(), "cache: saved")
	// Packing and uploading are reported separately, because timing only the transfer
	// reported a number with little to do with how long the step actually waited.
	assert.Contains(t, out.String(), "packing and")
	assert.Contains(t, out.String(), "uploading")
}

// TestRunCacheSave_ARefusedUploadIsNotAFailure covers losing the race the condition
// creates: exactly one of two executions saving a key can succeed, and the loser is
// refused. That is a normal outcome, because the winner stored an equivalent tree under
// the same content-derived key.
func TestRunCacheSave_ARefusedUploadIsNotAFailure(t *testing.T) {
	root := t.TempDir()
	requireContainerPaths(t, root)
	require.NoError(t, os.WriteFile(filepath.Join(root, "dep.txt"), []byte("installed"), 0o644))

	for _, refusal := range []int{http.StatusPreconditionFailed, http.StatusConflict} {
		t.Run(http.StatusText(refusal), func(t *testing.T) {
			var attempts int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				attempts++
				w.WriteHeader(refusal)
			}))
			defer server.Close()

			out := &bytes.Buffer{}
			err := runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
				Key:   "npm-abc",
				Paths: []string{root},
			}), []string{root}, "", saveLimits(cacheDefaultMaxSize), &fakeCacheRepository{
				save: executioncache.SaveResult{
					URL:     server.URL,
					Headers: map[string]string{"If-None-Match": "*"},
				},
			}, out)

			assert.NoError(t, err)
			assert.Contains(t, out.String(), "stored by another execution first")
			assert.Equal(t, 1, attempts, "a refused condition will refuse again, so it must not be retried")
		})
	}
}

// TestUploadCache_RetriesAfterAFailedAttempt covers the retry actually being able to
// happen. http.Client.Do closes the request body, and the body here is the archive
// file itself, so a second attempt found it closed and the upload died with
// "file already closed" - masking whatever the first attempt had really failed with.
func TestUploadCache_RetriesAfterAFailedAttempt(t *testing.T) {
	archive := writeTempArchive(t, "cache-contents")

	var attempts int
	var received []int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		received = append(received, len(body))
		if attempts == 1 {
			// Retryable: not one of the statuses that mean "this grant will never work".
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	stat, err := archive.Stat()
	require.NoError(t, err)

	err = uploadCache(context.Background(), server.URL, map[string]string{"If-None-Match": "*"}, archive, stat.Size())
	require.NoError(t, err, "a retryable failure must not end the upload")
	assert.Equal(t, 2, attempts)
	// Both attempts have to send the whole archive: a body the first attempt consumed
	// without rewinding would upload a truncated entry, which is worse than not caching.
	assert.Equal(t, []int{len("cache-contents"), len("cache-contents")}, received)
}

// TestUploadCache_ReportsTheRealFailure keeps the cause visible when every attempt
// fails. Returning whatever the last rewind happened to produce hid the status the store
// actually answered with.
func TestUploadCache_ReportsTheRealFailure(t *testing.T) {
	archive := writeTempArchive(t, "cache-contents")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotImplemented)
	}))
	defer server.Close()

	stat, err := archive.Stat()
	require.NoError(t, err)

	err = uploadCache(context.Background(), server.URL, nil, archive, stat.Size())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "501", "the status the store answered with is the whole diagnosis")
}

func writeTempArchive(t *testing.T, contents string) *os.File {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "cache-*.tar.gz")
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	_, err = file.WriteString(contents)
	require.NoError(t, err)
	return file
}

func TestUploadRefused(t *testing.T) {
	assert.True(t, executioncache.UploadRefused(http.StatusPreconditionFailed))
	assert.True(t, executioncache.UploadRefused(http.StatusConflict))
	assert.False(t, executioncache.UploadRefused(http.StatusOK))
	assert.False(t, executioncache.UploadRefused(http.StatusForbidden))
	assert.False(t, executioncache.UploadRefused(http.StatusInternalServerError))
}

// TestRunCacheRestore_RefusesAKeyWithAnEmptyComponent covers the shape ValidateKey does
// not catch.
//
// npm-v3-{{ hash_files("package-lock.json") }} with the lockfile absent resolves to
// "npm-v3-", which is a perfectly valid key and identifies nothing. Every step in that
// state would share one entry - and because that key sits exactly where its own
// restoreKeys prefix points, the entry becomes a candidate for lookups that did have a
// lockfile.
func TestRunCacheRestore_RefusesAKeyWithAnEmptyComponent(t *testing.T) {
	repository := &fakeCacheRepository{}
	out := &bytes.Buffer{}

	// No lockfile exists here, so hash_files() matches nothing and yields "".
	err := runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   `npm-v3-{{ hash_files("no-such-lockfile-*.json") }}`,
		Paths: []string{"/root/.npm"},
	}), repository, out)

	// A refusal, not a failure: the caller prints it and the step installs from the
	// network exactly as it would with no cache configured.
	require.Error(t, err)
	assert.Contains(t, err.Error(), "evaluated to nothing")
	assert.Zero(t, repository.restoreCalls, "a key that identifies nothing must not be looked up")
}

// TestRunCacheSave_RefusesAKeyWithAnEmptyComponent is the half that matters most: the
// restore only wastes a lookup, where the save is what publishes the shared entry - and
// entries are immutable, so the first one to do it fixes that content for the key's
// lifetime.
func TestRunCacheSave_RefusesAKeyWithAnEmptyComponent(t *testing.T) {
	repository := &fakeCacheRepository{}
	out := &bytes.Buffer{}

	err := runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   `npm-v3-{{ hash_files("no-such-lockfile-*.json") }}`,
		Paths: []string{"/root/.npm"},
	}), nil, "", saveLimits(cacheDefaultMaxSize), repository, out)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "evaluated to nothing")
	assert.Zero(t, repository.saveCalls, "a key that identifies nothing must not be granted an upload")
}

// TestRunCacheRestore_AcceptsAKeyWhoseComponentsResolve is the other side, so the check
// cannot pass by refusing everything. A key with no expressions at all is fine too -
// a static key identifies exactly one thing, which is the point.
func TestRunCacheRestore_AcceptsAKeyWhoseComponentsResolve(t *testing.T) {
	for _, key := range []string{
		"npm-v3-static",
		`npm-v3-{{ "abc" }}`,
	} {
		repository := &fakeCacheRepository{}
		out := &bytes.Buffer{}

		require.NoError(t, runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
			Key:   key,
			Paths: []string{"/root/.npm"},
		}), repository, out), "%s", key)
		assert.Equal(t, 1, repository.restoreCalls, "%s should have been looked up", key)
	}
}

// mountCacheVolume wires a pod's two views of a shared cache volume the way the
// processor does, and returns the volume root.
func mountCacheVolume(t *testing.T, resourceID string) string {
	t.Helper()
	mount := t.TempDir()
	inbox := filepath.Join(mount, volume.InboxDir, resourceID)
	require.NoError(t, os.MkdirAll(inbox, 0o777))
	t.Setenv(volume.EnvStorePath, mount)
	t.Setenv(volume.EnvInboxPath, inbox)
	t.Setenv(volume.EnvInboxName, volume.InboxFor(resourceID))
	return mount
}

// writeEntry puts a committed entry on the volume holding one file at an absolute path,
// and returns the pointer naming it.
func writeEntry(t *testing.T, mount, resourceID, absPath, contents string) volume.Pointer {
	t.Helper()
	name := "entry"
	dir := filepath.Join(mount, volume.InboxDir, resourceID, name, volume.EntryRoot)
	target := filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(absPath, "/")))
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o777))
	require.NoError(t, os.WriteFile(target, []byte(contents), 0o666))
	return volume.Pointer{
		Path: volume.InboxDir + "/" + resourceID + "/" + name,
		Size: int64(len(contents)),
	}
}

// pointerServer serves a cache object whose body is a pointer rather than an archive.
func pointerServer(t *testing.T, p volume.Pointer) *httptest.Server {
	t.Helper()
	body := volume.Encode(p)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestRunCacheRestore_FollowsAPointerToTheSharedVolume(t *testing.T) {
	root := t.TempDir()
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	mount := mountCacheVolume(t, "exec-1")
	pointer := writeEntry(t, mount, "exec-1", posix+"/restored.txt", "from-volume")
	server := pointerServer(t, pointer)

	statePath := filepath.Join(t.TempDir(), "state.json")
	out := &bytes.Buffer{}

	err := runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{posix},
		State: statePath,
	}), &fakeCacheRepository{
		restore: executioncache.RestoreResult{
			Hit: true, Exact: true, MatchedKey: "npm-abc", URL: server.URL, Size: 128,
		},
	}, out)

	require.NoError(t, err)
	assert.Contains(t, out.String(), "cache: hit")
	restored, readErr := os.ReadFile(filepath.Join(root, "restored.txt"))
	require.NoError(t, readErr)
	assert.Equal(t, "from-volume", string(restored))

	// The object is a few hundred bytes now, so the size reported has to come from the
	// pointer or the line would describe the pointer rather than the entry.
	assert.Contains(t, out.String(), "11 B")
	assert.Equal(t, executioncache.HitExact, readState(t, statePath).Hit)
}

// An entry written before the volume existed, or by a cluster that has none, is the
// archive itself - and must keep restoring even where a volume is mounted.
func TestRunCacheRestore_StillRestoresAnArchiveWithAVolumeMounted(t *testing.T) {
	root := t.TempDir()
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	mountCacheVolume(t, "exec-1")
	archive := cacheTarball(t, strings.TrimPrefix(posix+"/restored.txt", "/"), "from-archive")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(archive)
	}))
	defer server.Close()

	out := &bytes.Buffer{}
	err := runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{posix},
		State: filepath.Join(t.TempDir(), "state.json"),
	}), &fakeCacheRepository{
		restore: executioncache.RestoreResult{Hit: true, Exact: true, MatchedKey: "npm-abc", URL: server.URL},
	}, out)

	require.NoError(t, err)
	restored, readErr := os.ReadFile(filepath.Join(root, "restored.txt"))
	require.NoError(t, readErr)
	assert.Equal(t, "from-archive", string(restored))
}

// The bytes only ever existed on the volume, so a pod without it has nothing to fall
// back to. That is a miss - and one that says why, because the likeliest cause is an
// operator misconfiguration rather than a cold cache.
func TestRunCacheRestore_PointerWithoutAVolumeIsAnExplainedMiss(t *testing.T) {
	server := pointerServer(t, volume.Pointer{Path: "inbox/exec-1/entry", Size: 10})
	out := &bytes.Buffer{}

	err := runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{"/data/node_modules"},
		State: filepath.Join(t.TempDir(), "state.json"),
	}), &fakeCacheRepository{
		restore: executioncache.RestoreResult{Hit: true, Exact: true, MatchedKey: "npm-abc", URL: server.URL},
	}, out)

	require.NoError(t, err, "a pointer that cannot be followed must never fail the step")
	assert.Contains(t, out.String(), "cache: miss")
	assert.Contains(t, out.String(), "has not mounted")
}

// A pointer outliving the entry it names is the shape a retention misconfiguration
// takes, so it has to be a miss that says so rather than a silent one.
func TestRunCacheRestore_PointerToAMissingEntryIsAMiss(t *testing.T) {
	mountCacheVolume(t, "exec-1")
	server := pointerServer(t, volume.Pointer{Path: "inbox/exec-1/swept-away", Size: 10})
	out := &bytes.Buffer{}

	err := runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{"/data/node_modules"},
		State: filepath.Join(t.TempDir(), "state.json"),
	}), &fakeCacheRepository{
		restore: executioncache.RestoreResult{Hit: true, Exact: true, MatchedKey: "npm-abc", URL: server.URL},
	}, out)

	require.NoError(t, err)
	assert.Contains(t, out.String(), "cache: miss")
}

// A pointer is written by a pod, so one naming something outside an inbox must be
// refused - and must leave the declared paths alone, because a miss is meant to leave
// the step exactly as it would have been with no cache at all.
func TestRunCacheRestore_RefusesAPointerThatEscapesTheInbox(t *testing.T) {
	root := t.TempDir()
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	require.NoError(t, os.WriteFile(filepath.Join(root, "theirs.txt"), []byte("untouched"), 0o666))
	mountCacheVolume(t, "exec-1")
	server := pointerServer(t, volume.Pointer{Path: "../../etc/passwd", Size: 10})

	out := &bytes.Buffer{}
	err := runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{posix},
		State: filepath.Join(t.TempDir(), "state.json"),
	}), &fakeCacheRepository{
		restore: executioncache.RestoreResult{Hit: true, Exact: true, MatchedKey: "npm-abc", URL: server.URL},
	}, out)

	require.NoError(t, err)
	assert.Contains(t, out.String(), "cache: miss")
	body, readErr := os.ReadFile(filepath.Join(root, "theirs.txt"))
	require.NoError(t, readErr)
	assert.Equal(t, "untouched", string(body), "a refused pointer must not disturb the declared paths")
}

func TestRunCacheSave_CopiesToTheVolumeAndStoresAPointer(t *testing.T) {
	root := t.TempDir()
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	require.NoError(t, os.WriteFile(filepath.Join(root, "dep.txt"), []byte("installed"), 0o666))
	mount := mountCacheVolume(t, "exec-1")

	var uploaded []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uploaded, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	repo := &fakeCacheRepository{save: executioncache.SaveResult{URL: server.URL}}
	out := &bytes.Buffer{}
	err := runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{posix},
	}), nil, "", saveLimits(1<<20), repo, out)

	require.NoError(t, err)
	assert.Contains(t, out.String(), "cache: saved")

	// What was stored is a pointer, not the tree.
	pointer, ok := volume.Decode(uploaded)
	require.True(t, ok, "the object must hold a pointer: %q", string(uploaded))
	require.NoError(t, volume.ValidatePath(pointer.Path))
	assert.EqualValues(t, len("installed"), pointer.Size)

	// SaveRequest.Size is what the bucket is about to receive, which here is the
	// pointer rather than the tree - the tree is on a volume the control plane neither
	// provisions nor can measure. Sending the tree's size would let a quota refuse a
	// save that stores a few hundred bytes in it.
	assert.EqualValues(t, len(uploaded), repo.savedSize)
	assert.Less(t, repo.savedSize, int64(volume.MaxPointerBytes))

	// And the tree really is on the volume, under the path the pointer names.
	stored, readErr := os.ReadFile(filepath.Join(
		mount, filepath.FromSlash(pointer.Path), volume.EntryRoot,
		filepath.FromSlash(strings.TrimPrefix(posix, "/")), "dep.txt"))
	require.NoError(t, readErr)
	assert.Equal(t, "installed", string(stored))
}

// An entry is reachable only through its pointer, so one left behind after a lost race
// is invisible until the volume fills - and it can be gigabytes.
func TestRunCacheSave_DiscardsTheEntryWhenAnotherExecutionWon(t *testing.T) {
	root := t.TempDir()
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	require.NoError(t, os.WriteFile(filepath.Join(root, "dep.txt"), []byte("installed"), 0o666))
	mount := mountCacheVolume(t, "exec-1")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusPreconditionFailed)
	}))
	defer server.Close()

	out := &bytes.Buffer{}
	err := runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{posix},
	}), nil, "", saveLimits(1<<20), &fakeCacheRepository{save: executioncache.SaveResult{URL: server.URL}}, out)

	require.NoError(t, err)
	assert.Contains(t, out.String(), "stored by another execution first")
	assertInboxEmpty(t, mount, "exec-1")
}

func TestRunCacheSave_DiscardsTheEntryWhenTheKeyAlreadyExists(t *testing.T) {
	root := t.TempDir()
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	require.NoError(t, os.WriteFile(filepath.Join(root, "dep.txt"), []byte("installed"), 0o666))
	mount := mountCacheVolume(t, "exec-1")

	out := &bytes.Buffer{}
	err := runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{posix},
	}), nil, "", saveLimits(1<<20), &fakeCacheRepository{save: executioncache.SaveResult{AlreadyExists: true}}, out)

	require.NoError(t, err)
	assert.Contains(t, out.String(), "already stored")
	assertInboxEmpty(t, mount, "exec-1")
}

// Storing nothing under a key is worse than storing nothing at all: an entry is
// immutable, so an empty one answers every later run with a hit that restores nothing.
func TestRunCacheSave_RefusesToStoreAnEmptyEntry(t *testing.T) {
	root := t.TempDir()
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	mount := mountCacheVolume(t, "exec-1")

	repo := &fakeCacheRepository{}
	out := &bytes.Buffer{}
	err := runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{posix},
	}), nil, "", saveLimits(1<<20), repo, out)

	require.NoError(t, err)
	assert.Contains(t, out.String(), "nothing was found")
	assert.Zero(t, repo.saveCalls, "an empty entry must not even ask for a grant")
	assertInboxEmpty(t, mount, "exec-1")
}

func assertInboxEmpty(t *testing.T, mount, resourceID string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(mount, volume.InboxDir, resourceID))
	require.NoError(t, err)
	assert.Empty(t, entries, "an entry whose pointer was never published must not be left behind")
}

// The two backends measure different things - the volume weighs the tree, the archive
// weighs the gzip of it - so a tree the volume refuses can still fit as an archive, and
// a dependency tree of text compresses well. Settling the save on the volume's refusal
// would drop a cache the object store would have taken, and every later run would
// reinstall.
//
// This also covers the volume filling mid-copy, which arrives at the same branch: the
// probe at open time cannot predict a volume that runs out during a copy of gigabytes.
func TestRunCacheSave_FallsBackWhenTheVolumeRefusesTheTree(t *testing.T) {
	root := t.TempDir()
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	// Highly compressible, so it is over the raw limit but well under it once gzipped.
	require.NoError(t, os.WriteFile(filepath.Join(root, "big.txt"), bytes.Repeat([]byte("a"), 4096), 0o666))
	mountCacheVolume(t, "exec-1")

	var uploaded []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uploaded, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	repo := &fakeCacheRepository{save: executioncache.SaveResult{URL: server.URL}}
	out := &bytes.Buffer{}
	err := runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{posix},
	}), []string{posix}, "", saveLimits(2048), repo, out)

	require.NoError(t, err)
	assert.Contains(t, out.String(), "would not take", "the volume must refuse the tree")
	assert.Contains(t, out.String(), "object store instead", "and the save must not stop there")

	if runtime.GOOS == "windows" {
		// What the archive half then does cannot be exercised here: its walker needs
		// the host's own absolute form, where the volume half needs the POSIX one a
		// cached path actually is, and on Windows those are not the same string. The
		// decision above - the finding this test exists for - is checked either way.
		return
	}

	// The archive was stored, not a pointer: the volume never took the entry.
	_, isPointer := volume.Decode(uploaded)
	assert.False(t, isPointer, "the fallback must store the archive itself")
	assert.NotEmpty(t, uploaded)
	assert.Less(t, len(uploaded), 2048, "the tree compresses to well under the limit the volume refused")
}

// saveLimits are the limits of a save of at most maxSize, with the entry limit of the command.
func saveLimits(maxSize int64) volume.CopyLimits {
	return volume.CopyLimits{MaxTotalBytes: maxSize, MaxEntries: cacheMaxEntries}
}

// twoEntries lowers the entry limit, because the alternative is creating half a million files.
func twoEntries() volume.CopyLimits {
	return volume.CopyLimits{MaxTotalBytes: cacheDefaultMaxSize, MaxEntries: 2}
}

// An entry holding more files than a restore will accept must not reach either backend.
//
// The pack bounds size but not count, where the unpack bounds both, so such an archive
// would store happily and then be refused by every restore of it - under a key that is
// immutable, so no later run could replace it. The step would reinstall on every
// execution until the entry expired, with nothing to say why.
//
// Tested through the object-store path, which is where the archive is built. The volume
// path refuses the same count before it gets there, and settles rather than falling
// back for exactly this reason - the next test pins that.
func TestRunCacheSave_RefusesATreeWithTooManyFilesToRestore(t *testing.T) {
	root := t.TempDir()
	requireContainerPaths(t, root)
	for i := 0; i < 3; i++ {
		require.NoError(t, os.WriteFile(filepath.Join(root, "f"+strconv.Itoa(i)), []byte("x"), 0o666))
	}

	repo := &fakeCacheRepository{}
	out := &bytes.Buffer{}
	err := runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{root},
	}), []string{root}, "", twoEntries(), repo, out)

	require.NoError(t, err, "refusing to publish must never fail the step")
	assert.Contains(t, out.String(), "more than 2 files")
	assert.Zero(t, repo.saveCalls, "an entry nothing could restore must not even ask for a grant")
}

// The count does change between the backends - the volume counts every directory,
// where the archive's walker emits only files and links - so a tree refused here can be
// one the archive would hold, and settling on it would drop a cache the object store
// had room for.
//
// Falling back is safe because the archive path enforces its own count before asking
// for a grant, which is what keeps an entry no restore would accept out of the store.
// Here that second count refuses it too, so nothing is published either way.
func TestRunCacheSave_FallsBackWhenTheVolumeRefusesTheEntryCount(t *testing.T) {
	root := t.TempDir()
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	for i := 0; i < 3; i++ {
		require.NoError(t, os.WriteFile(filepath.Join(root, "f"+strconv.Itoa(i)), []byte("x"), 0o666))
	}
	mountCacheVolume(t, "exec-1")

	repo := &fakeCacheRepository{}
	out := &bytes.Buffer{}
	err := runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{posix},
	}), []string{posix}, "", twoEntries(), repo, out)

	require.NoError(t, err)
	assert.Contains(t, out.String(), "object store instead",
		"the archive counts differently, so it gets its own say")

	// What the archive then decides is its own business, and
	// TestRunCacheSave_RefusesATreeWithTooManyFilesToRestore pins it. Asserting the
	// outcome here as well would tie this test to whether the walker can see the
	// declared path, which is a different thing and platform-dependent.
	assert.Zero(t, repo.saveCalls, "an entry nothing could restore must not even ask for a grant")
}

// A PUT whose response is lost has still been applied, and the retry then finds the
// object present and is refused - which is indistinguishable from losing a race, except
// that the object now stored is this execution's own and names this execution's entry.
//
// Discarding the entry there would leave a pointer to nothing under a key that is
// immutable: every later run would hit it, restore nothing, and be unable to replace
// it. Keeping an entry nothing names only wastes space until the sweep collects it, so
// that is the direction to err in.
func TestRunCacheSave_KeepsTheEntryWhenTheUploadMayHaveLanded(t *testing.T) {
	root := t.TempDir()
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	require.NoError(t, os.WriteFile(filepath.Join(root, "dep.txt"), []byte("installed"), 0o666))
	mount := mountCacheVolume(t, "exec-1")

	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			// Applied, and the answer lost on the way back.
			if conn, _, err := w.(http.Hijacker).Hijack(); err == nil {
				_ = conn.Close()
			}
			return
		}
		// The retry meets this execution's own object, already in place.
		w.WriteHeader(http.StatusPreconditionFailed)
	}))
	defer server.Close()

	out := &bytes.Buffer{}
	err := runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{posix},
	}), nil, "", saveLimits(1<<20), &fakeCacheRepository{save: executioncache.SaveResult{URL: server.URL}}, out)

	require.NoError(t, err)
	entries, readErr := os.ReadDir(filepath.Join(mount, volume.InboxDir, "exec-1"))
	require.NoError(t, readErr)
	assert.NotEmpty(t, entries, "the pointer that may be stored names this entry")
}

// A cache key is shared by every runner in an environment, but an entry on a volume is
// reachable only from that volume - executions pick a runner through spec.target, and
// the scope a key resolves to carries no runner or volume.
//
// Unpartitioned, whichever runner saved first owned the key for its whole lifetime:
// every runner on a different volume got an exact hit it could not follow, and could
// not publish a replacement either, because the object is immutable. In a two-runner
// environment that is about half of all runs caching nothing, silently, because an
// unfollowable pointer degrades to a plain miss.
func TestRunCacheRestore_AsksForAKeyPartitionedByVolume(t *testing.T) {
	t.Setenv(volume.EnvVolumeID, "vol1234")

	repo := &fakeCacheRepository{}
	out := &bytes.Buffer{}
	err := runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:         "npm-abc",
		RestoreKeys: []string{"npm-", ""},
		Paths:       []string{t.TempDir()},
	}), repo, out)

	require.NoError(t, err)
	assert.Equal(t, "vol1234/npm-abc", repo.restoredKey)

	// A prefix, not a suffix: "npm-" must not match another volume's "npm-abc".
	//
	// The empty one reaches the repository as nothing at all. It must never arrive as
	// "vol1234/", which is a prefix every entry on this volume matches - a workflow
	// carrying an empty restore key would then restore whichever entry happened to be
	// newest. Resolution drops it first (see the `str != ""` filter in
	// resolveCacheSpec) and volume.ScopedKey refuses to scope one even if it did not,
	// so this holds if either changes.
	assert.Equal(t, []string{"vol1234/npm-"}, repo.restoredKeys)
	assert.NotContains(t, repo.restoredKeys, "vol1234/")
}

func TestRunCacheSave_PublishesUnderAKeyPartitionedByVolume(t *testing.T) {
	t.Setenv(volume.EnvVolumeID, "vol1234")

	root := t.TempDir()
	requireContainerPaths(t, root)
	require.NoError(t, os.WriteFile(filepath.Join(root, "dep.txt"), []byte("installed"), 0o644))

	statePath := filepath.Join(t.TempDir(), "state.json")
	writeState(t, statePath, executioncache.State{
		Key: "npm-abc", Hit: executioncache.HitMiss, Paths: []string{root},
	})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	repo := &fakeCacheRepository{save: executioncache.SaveResult{URL: server.URL}}
	out := &bytes.Buffer{}
	require.NoError(t, runCacheSave(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{root},
	}), []string{root}, statePath, saveLimits(cacheDefaultMaxSize), repo, out))

	assert.Equal(t, "vol1234/npm-abc", repo.savedKey,
		"a save has to publish under the key a restore on this volume will ask for")
}

// With no volume the keys are untouched, so an installation that never enables one -
// and every entry stored before this existed - behaves exactly as before.
func TestRunCacheRestore_LeavesTheKeyAloneWithoutAVolume(t *testing.T) {
	repo := &fakeCacheRepository{}
	out := &bytes.Buffer{}
	err := runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:         "npm-abc",
		RestoreKeys: []string{"npm-"},
		Paths:       []string{t.TempDir()},
	}), repo, out)

	require.NoError(t, err)
	assert.Equal(t, "npm-abc", repo.restoredKey)
	assert.Equal(t, []string{"npm-"}, repo.restoredKeys)
}

// The volume prefix is spent out of the same budget the author's key is checked
// against, and the API checks what it is actually sent. Validating the author's key and
// then adding bytes to it left a key just inside the limit passing here and refused
// there, on every restore and every save - a cache that never works, failing in a place
// nobody is reading.
func TestValidateScopedCacheKey_CountsTheVolumePrefix(t *testing.T) {
	t.Setenv(volume.EnvVolumeID, "vol1234abcd")
	justInside := strings.Repeat("k", executioncache.MaxKeyBytes)

	require.NoError(t, executioncache.ValidateKey(justInside), "the author's key is inside the limit")
	err := validateScopedCacheKey(justInside)

	require.Error(t, err, "but the key the API is sent is not")
	assert.Contains(t, err.Error(), "prefixes every key")
}

func TestValidateScopedCacheKey_AcceptsWhatFitsWithThePrefix(t *testing.T) {
	t.Setenv(volume.EnvVolumeID, "vol1234abcd")

	assert.NoError(t, validateScopedCacheKey(strings.Repeat("k", 300)))
}

// Without a volume the budget is the author's whole limit, as it always was.
func TestValidateScopedCacheKey_LeavesTheLimitAloneWithoutAVolume(t *testing.T) {
	assert.NoError(t, validateScopedCacheKey(strings.Repeat("k", executioncache.MaxKeyBytes)))
}

// The magic is only the opening bytes of a pointer; the rest arrives over the same
// connection an archive would, so a reset part-way through is an ordinary transport
// failure and a second GET recovers from it.
//
// Treating every pointer outcome as final gave the pointer path less resilience than
// the archive path it replaced, for a failure that has nothing to do with pointers.
func TestRunCacheRestore_RetriesAPointerBodyItCouldNotRead(t *testing.T) {
	root := t.TempDir()
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	mount := mountCacheVolume(t, "exec-1")

	// A real entry, so the retry has something to find.
	entryDir := filepath.Join(mount, volume.InboxDir, "exec-1", "entry")
	stored := filepath.Join(entryDir, volume.EntryRoot, filepath.FromSlash(strings.TrimPrefix(posix, "/")))
	require.NoError(t, os.MkdirAll(stored, 0o777))
	require.NoError(t, os.WriteFile(filepath.Join(stored, "dep.txt"), []byte("cached"), 0o666))
	pointer := volume.Encode(volume.Pointer{Path: volume.InboxFor("exec-1") + "/entry", Size: 6})

	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if atomic.AddInt32(&calls, 1) == 1 {
			// The magic arrives and what follows it does not parse, which is what a
			// body cut short delivers once the length happens to line up. The
			// connection-reset form of this is the same branch, reached by the same
			// sentinel; it just cannot be staged deterministically, because the reset
			// usually lands before the client has buffered the magic at all and then
			// the transport retry below catches it instead.
			_, _ = w.Write([]byte(volume.Magic))
			_, _ = w.Write([]byte("not a pointer"))
			return
		}
		_, _ = w.Write(pointer)
	}))
	defer server.Close()

	out := &bytes.Buffer{}
	err := runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:   "npm-abc",
		Paths: []string{posix},
	}), &fakeCacheRepository{
		restore: executioncache.RestoreResult{Hit: true, Exact: true, MatchedKey: "npm-abc", URL: server.URL},
	}, out)

	require.NoError(t, err)
	assert.Greater(t, atomic.LoadInt32(&calls), int32(1), "the truncated body must be fetched again")
	body, readErr := os.ReadFile(filepath.Join(root, "dep.txt"))
	require.NoError(t, readErr, "and the second attempt restores it")
	assert.Equal(t, "cached", string(body))
}

// The volume prefix comes out of the same budget the author's keys are checked against,
// so a restore key they kept inside the limit can be over it by the time it is sent.
// Unchecked it would take the whole lookup with it - including the exact key, which
// passed - so the one that no longer fits is dropped and the rest still go.
func TestRunCacheRestore_DropsARestoreKeyTheVolumePrefixPushesOverTheLimit(t *testing.T) {
	t.Setenv(volume.EnvVolumeID, "vol1234abcd")
	tooLong := strings.Repeat("k", executioncache.MaxKeyBytes)
	require.NoError(t, executioncache.ValidateKey(tooLong), "the author's own key is inside the limit")

	repo := &fakeCacheRepository{}
	out := &bytes.Buffer{}
	err := runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:         "npm-abc",
		RestoreKeys: []string{tooLong, "npm-"},
		Paths:       []string{t.TempDir()},
	}), repo, out)

	require.NoError(t, err)
	assert.Equal(t, []string{"vol1234abcd/npm-"}, repo.restoredKeys,
		"the fallback that still fits must survive the one that does not")
	assert.Contains(t, out.String(), "ignoring the restore key",
		"a silently dropped fallback looks exactly like one that did not match")
}

// The repository is asked for a key with this volume's id in front of it and answers
// with the same. That partition is internal - the author never chose it - so it has no
// business in their log line, nor in the state the save stage reads back, where
// MatchedKey means the key as it was written.
func TestRunCacheRestore_ReportsTheMatchedKeyAsItWasAuthored(t *testing.T) {
	t.Setenv(volume.EnvVolumeID, "vol1234")

	root := t.TempDir()
	statePath := filepath.Join(t.TempDir(), "state.json")
	posix := filepath.ToSlash(root[len(filepath.VolumeName(root)):])
	archive := cacheTarball(t, strings.TrimPrefix(posix+"/restored.txt", "/"), "older")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(archive)
	}))
	defer server.Close()

	out := &bytes.Buffer{}
	require.NoError(t, runCacheRestore(context.Background(), encodeCacheArgs(t, executioncache.Args{
		Key:         "npm-abc",
		RestoreKeys: []string{"npm-"},
		Paths:       []string{posix},
		State:       statePath,
	}), &fakeCacheRepository{
		restore: executioncache.RestoreResult{
			Hit: true, Exact: false, MatchedKey: "vol1234/npm-older", URL: server.URL,
		},
	}, out))

	assert.Contains(t, out.String(), `from "npm-older"`, "the volume's id is not part of the key")
	assert.NotContains(t, out.String(), "vol1234")
	assert.Equal(t, "npm-older", readState(t, statePath).MatchedKey)
}
