package commands

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/spf13/cobra"

	initdata "github.com/kubeshop/testkube/cmd/testworkflow-init/data"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/common"
	"github.com/kubeshop/testkube/pkg/executioncache"
	"github.com/kubeshop/testkube/pkg/executioncache/volume"
	"github.com/kubeshop/testkube/pkg/expressions"
)

const (
	// cacheRetryMaxAttempts bounds transfer attempts. A failure past it is a miss, not
	// a failed step, so this only decides how hard the optimization tries.
	cacheRetryMaxAttempts = 5

	// cacheDefaultMaxSize caps the archive a save will write. The processor sizes the
	// staging volume from the same constant, so the two cannot drift into a limit the
	// volume is too small to hold.
	cacheDefaultMaxSize = executioncache.MaxArchiveSize

	// cacheMaxUnpackedSize bounds what a restore may expand into. The archive was
	// written by an earlier - possibly different - workflow, so its contents are not
	// this execution's own doing.
	cacheMaxUnpackedSize = 10 << 30 // 10 GiB

	cacheTransferTimeout = 30 * time.Minute
)

// cacheMaxEntries bounds how many files an entry may hold.
//
// It bounds the restore, and for that reason it also bounds the save: an entry over it
// would store happily and then be refused by every restore of it, under a key that is
// immutable. One number, read in both places, so the two cannot drift into a cache that
// can be written and never read.
//
// A variable rather than a constant only so a test can lower it; nothing else writes to
// it. Flipping an unexported seam is how stdinIsInteractive is tested too, and the
// alternative here is a test that creates half a million files.
var cacheMaxEntries = 500_000

// NewCacheCmd restores and saves a step's dependency cache.
//
// Neither subcommand ever exits non-zero. A cache is an optimization: a miss, an
// unreachable control plane, a corrupt archive or a refused upload all leave the step to
// install from the network exactly as it would have without any cache, and turning any
// of that into a failure would make caching strictly worse than not caching.
func NewCacheCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cache",
		Short: "Restore and save a step's dependency cache",
	}
	cmd.AddCommand(newCacheRestoreCmd())
	cmd.AddCommand(newCacheSaveCmd())
	return cmd
}

func newCacheRestoreCmd() *cobra.Command {
	var encoded string

	cmd := &cobra.Command{
		Use:   "restore",
		Short: "Restore a dependency cache before a step runs",

		Run: func(cmd *cobra.Command, _ []string) {
			out := cmd.OutOrStdout()
			if err := runCacheRestore(cmd.Context(), encoded, newCacheRepository(), out); err != nil {
				// Never a non-zero exit: see NewCacheCmd.
				fmt.Fprintf(out, "cache: not restored: %s\n", err.Error())
			}
		},
	}

	cmd.Flags().StringVar(&encoded, "base64", "", "base64-encoded cache specification")
	// Accepted and ignored: the processor passes the step's mounts to both stages, but a
	// restore is confined to the paths the step declared in its cache block, which is
	// narrower than its volumes - see downloadCache.
	cmd.Flags().StringArrayP("mount", "m", nil, "volume roots (unused by restore)")
	return cmd
}

func newCacheSaveCmd() *cobra.Command {
	var encoded string
	var mounts []string
	var statePath string
	var maxSize int64

	cmd := &cobra.Command{
		Use:   "save",
		Short: "Save a dependency cache after a step passes",

		Run: func(cmd *cobra.Command, _ []string) {
			out := cmd.OutOrStdout()
			if statePath == "" {
				statePath = os.Getenv("TK_CACHE_STATE")
			}
			if err := runCacheSave(cmd.Context(), encoded, mounts, statePath, maxSize, newCacheRepository(), out); err != nil {
				fmt.Fprintf(out, "cache: not saved: %s\n", err.Error())
			}
		},
	}

	cmd.Flags().StringVar(&encoded, "base64", "", "base64-encoded cache specification")
	cmd.Flags().StringArrayVarP(&mounts, "mount", "m", nil, "volume roots that may be read")
	cmd.Flags().StringVar(&statePath, "state", "", "path the restore stage recorded its key in")
	cmd.Flags().Int64Var(&maxSize, "max-size", cacheDefaultMaxSize, "largest archive to upload, in bytes")
	return cmd
}

// resolveCacheSpec decodes the payload and resolves its expressions in the pod.
//
// This is where a key like 'npm-{{ hash_files("package-lock.json") }}' actually becomes
// a value: the machine carries the filesystem functions and the working directory is
// already the step's, because testworkflow-init chdirs before running the command.
func resolveCacheSpec(encoded string) (spec executioncache.Args, resolved executioncache.Args, err error) {
	if encoded == "" {
		return spec, resolved, fmt.Errorf("no cache specification provided")
	}
	if err := expressions.DecodeBase64JSON(encoded, &spec); err != nil {
		return spec, resolved, fmt.Errorf("reading the cache specification: %w", err)
	}

	machine := initdata.GetBaseTestWorkflowMachine()

	resolved = executioncache.Args{Scope: spec.Scope, State: spec.State}

	key, err := expressions.CompileAndResolveTemplate(spec.Key, machine, expressions.FinalizerFail)
	if err != nil {
		return spec, resolved, fmt.Errorf("resolving the cache key: %w", err)
	}
	resolved.Key, _ = key.Static().StringValue()

	if err := checkKeyComponents(spec.Key, machine); err != nil {
		return spec, resolved, err
	}

	for _, restoreKey := range spec.RestoreKeys {
		value, err := expressions.CompileAndResolveTemplate(restoreKey, machine, expressions.FinalizerFail)
		if err != nil {
			// One unusable fallback should not discard the others.
			continue
		}
		if str, _ := value.Static().StringValue(); str != "" {
			resolved.RestoreKeys = append(resolved.RestoreKeys, str)
		}
	}

	for _, path := range spec.Paths {
		value, err := expressions.CompileAndResolveTemplate(path, machine, expressions.FinalizerFail)
		if err != nil {
			return spec, resolved, fmt.Errorf("resolving the cache path %q: %w", path, err)
		}
		str, _ := value.Static().StringValue()
		if str == "" {
			continue
		}
		resolved.Paths = append(resolved.Paths, absoluteCachePath(str))
	}

	return spec, resolved, nil
}

// checkKeyComponents refuses a key in which some part of the template evaluated to
// nothing.
//
// ValidateKey catches a key that is empty outright, which is what an unmatched
// hash_files() produces on its own. It does not catch the far commoner shape: a key of
// npm-v3-{{ hash_files("package-lock.json") }} with the lockfile absent resolves to the
// perfectly valid-looking "npm-v3-", and every step in that state then shares one entry.
//
// That is worse than the empty key it slips past, not better, because it looks like a
// working cache. Three things compound it. The degenerate key sits exactly where its own
// restoreKeys prefix points, so the entry is a candidate for every lookup under that
// prefix and not only for the runs that produced it - and the most recently saved match
// wins, so one such save can become the preferred fallback for runs that do have a
// lockfile. Entries are immutable, so whatever the first such run stored is what the key
// holds for its lifetime. And under scope: environment it crosses workflows.
//
// The rule is any empty component, not specifically an empty hash_files(), because what
// matters is that every part of a key distinguishes something: npm-{{ hash_files("a")
// }}-{{ hash_files("b") }} with b absent silently stops distinguishing b's state, and an
// empty config value does the same. It applies to the key alone and deliberately not to
// restoreKeys - a restore key is a prefix, and the whole defect here is a key that has
// become indistinguishable from one.
//
// Refusing is a miss, not a failure: the caller reports it and the step installs from the
// network exactly as it would with no cache configured. hash_files() returns "" rather
// than an error precisely so the caller can make this decision, which until now it only
// half made.
func checkKeyComponents(template string, machine expressions.Machine) error {
	parts, err := expressions.TemplateExpressions(template)
	if err != nil {
		// The key already resolved, so this cannot be a syntax error the caller has not
		// seen. Nothing to add.
		return nil
	}

	for _, part := range parts {
		value, err := expressions.CompileAndResolve(part, machine, expressions.FinalizerFail)
		if err != nil {
			// Same reasoning: resolving the whole key succeeded, so a part that will not
			// resolve on its own is this check's problem and not the key's.
			continue
		}
		if str, _ := value.Static().StringValue(); str == "" {
			return fmt.Errorf(
				"cache key %q: %s evaluated to nothing, so the key no longer identifies what it was derived from - every run in this state would share one entry",
				template, part)
		}
	}

	return nil
}

// absoluteCachePath resolves a path against the step's working directory, matching how
// the processor decided which volume to mount for it.
// Resolved with `path`, not `filepath`: a cache path names a directory inside a Linux
// container, and it has to agree byte for byte with the allowlist the unpacker checks
// entries against, which is expressed the same way.
func absoluteCachePath(declared string) string {
	if strings.HasPrefix(declared, "/") {
		return path.Clean(declared)
	}
	wd, err := os.Getwd()
	if err != nil {
		wd = "/"
	}
	return path.Clean(path.Join(filepath.ToSlash(wd), declared))
}

func runCacheRestore(ctx context.Context, encoded string, repository executioncache.Repository, out io.Writer) error {
	_, spec, err := resolveCacheSpec(encoded)
	state := executioncache.State{Hit: executioncache.HitMiss, Scope: spec.Scope}
	// The state file is written on every path, including the failures, so that the save
	// stage can tell "restore decided not to" from "restore never ran".
	defer func() {
		state.Key = spec.Key
		state.Paths = spec.Paths
		writeCacheState(spec.State, state, out)
	}()

	if err != nil {
		return err
	}
	if err := validateScopedCacheKey(spec.Key); err != nil {
		// Most often an unmatched hash_files(), which yields "". Caching every such
		// step under one shared entry would be worse than not caching at all.
		return err
	}
	if reason := executioncache.Reason(repository); reason != "" {
		fmt.Fprintf(out, "cache: miss for %q: %s\n", spec.Key, reason)
		return nil
	}

	// Partitioned by the volume these entries live on, because the scope a key resolves
	// to carries no runner or volume and an entry on a volume is reachable only from it.
	// Applied to the restore keys too, and as a prefix, so prefix matching cannot stray
	// onto another volume's entry. See volume.EnsureID.
	//
	// Each one is checked after scoping, as the exact key is: the prefix comes out of
	// the same budget, so a restore key the author kept inside the limit can be over it
	// by the time it is sent. One that is dropped here would otherwise take the whole
	// lookup with it - and a restore key is a fallback, so losing one is a worse cache
	// rather than a failure. Said out loud, because a silently ignored fallback looks
	// exactly like one that simply did not match.
	restoreKeys := make([]string, 0, len(spec.RestoreKeys))
	for _, k := range spec.RestoreKeys {
		scoped := scopedCacheKey(k)
		if scoped != "" {
			if err := executioncache.ValidateKey(scoped); err != nil {
				fmt.Fprintf(out, "cache: ignoring the restore key %q: %s\n", k, err.Error())
				continue
			}
		}
		restoreKeys = append(restoreKeys, scoped)
	}

	entry, err := repository.Restore(ctx, executioncache.RestoreRequest{
		Key:         scopedCacheKey(spec.Key),
		RestoreKeys: restoreKeys,
		Scope:       executioncache.ParseScope(spec.Scope),
	})
	if err != nil {
		if reason, degraded := executioncache.Degraded(err); degraded {
			fmt.Fprintf(out, "cache: miss for %q: %s\n", spec.Key, reason)
			return nil
		}
		return err
	}
	if !entry.Hit {
		fmt.Fprintf(out, "cache: miss for %q\n", spec.Key)
		return nil
	}

	started := time.Now()
	restored := entry.Size
	// Closed explicitly: the store holds an open handle on the mount, and a restore is
	// one of several stages sharing a container.
	store := cacheStore(out)
	defer store.Close()

	wrote, size, err := downloadCache(ctx, store, entry.URL, spec.Paths, cacheMaxUnpackedSize)
	if size > 0 {
		// The object was a pointer, so its own size says nothing about what was
		// restored; the pointer carries what the entry holds.
		restored = size
	}
	if err != nil {
		// A half-unpacked node_modules is worse than none: an install would find some
		// of what it needs and skip the rest. Clear what was written and report a miss.
		//
		// Only when something actually was written, though. A failure that wrote
		// nothing - an unreachable store, an expired grant, a 404 for an entry that
		// expired between the grant and the fetch, a body that is not a gzip stream at
		// all, a first entry rejected for landing outside the declared paths - has
		// nothing to undo. And the declared paths are not necessarily empty to begin
		// with: one under `mount: false` lives in a volume somebody else populated, and
		// one inside the repository checkout holds the checkout. Clearing on those
		// turned a cache miss, which is meant to leave the step exactly as it would have
		// been with no cache configured, into deleting the step's own inputs.
		if wrote {
			clearCachePaths(spec.Paths, out)
		}
		fmt.Fprintf(out, "cache: miss for %q: could not restore the entry: %s\n", spec.Key, err.Error())
		return nil
	}

	state.Hit = executioncache.HitExact
	if !entry.Exact {
		state.Hit = executioncache.HitPartial
	}
	// Reported as the workflow wrote it. The repository was asked for a key with this
	// volume's id in front of it, and answers with the same - an internal partition the
	// author never chose, which has no business in their log line or in the state the
	// save stage reads back.
	state.MatchedKey = unscopedCacheKey(entry.MatchedKey)

	if entry.Exact {
		fmt.Fprintf(out, "cache: hit for %q (%s in %s)\n",
			spec.Key, humanize.Bytes(uint64(restored)), time.Since(started).Truncate(time.Millisecond))
	} else {
		fmt.Fprintf(out, "cache: partial hit for %q from %q (%s in %s)\n",
			spec.Key, state.MatchedKey, humanize.Bytes(uint64(restored)), time.Since(started).Truncate(time.Millisecond))
	}
	return nil
}

func runCacheSave(ctx context.Context, encoded string, mounts []string, statePath string, maxSize int64, repository executioncache.Repository, out io.Writer) error {
	_, spec, err := resolveCacheSpec(encoded)
	if err != nil {
		return err
	}

	save := &cacheSave{
		key:        spec.Key,
		scope:      spec.Scope,
		paths:      spec.Paths,
		maxSize:    maxSize,
		repository: repository,
		out:        out,
	}
	if state, ok := readCacheState(statePath); ok {
		if state.Hit == executioncache.HitExact {
			fmt.Fprintf(out, "cache: hit for %q, nothing to save\n", state.Key)
			return nil
		}
		save.prefer(state)
	}

	if err := validateScopedCacheKey(save.key); err != nil {
		return err
	}
	if reason := executioncache.Reason(repository); reason != "" {
		fmt.Fprintf(out, "cache: not saving %q: %s\n", save.key, reason)
		return nil
	}

	// The shared volume replaces the archive entirely: the tree is copied to it and the
	// object holds a pointer. Kept in its own function so the object-store path below
	// is exactly what it was, which is what a pod with no volume - or one whose volume
	// turned out to be unusable - still runs.
	if inbox := cacheInbox(out); inbox != nil {
		done, err := save.toVolume(ctx, inbox)
		inbox.Close()
		if done {
			return err
		}
		// The volume could not take the entry - it filled while the tree was being
		// copied, or went away mid-write. The probe at open time cannot predict that,
		// because a volume with room for a probe file can still run out during a copy
		// that is gigabytes long.
		//
		// So fall through to the object store rather than leave the key cold: the step
		// has already installed what it needed, and a save that lands somewhere is
		// worth more than one that lands nowhere until an operator notices the volume
		// is full.
		fmt.Fprintf(out, "cache: storing %q in the object store instead\n", save.key)
	}
	return save.toObjectStore(ctx, mounts)
}

// cacheSave is one save of the cached paths: what to store, under which key, and where to
// ask for the grant.
type cacheSave struct {
	key, scope string
	paths      []string
	maxSize    int64
	repository executioncache.Repository
	out        io.Writer
}

// prefer takes the key and the paths that the restore stage resolved.
//
// An install may have rewritten the lockfile the key hashes, so recomputing it here could
// store the entry under a key no later run will look for.
func (c *cacheSave) prefer(state executioncache.State) {
	if state.Key != "" {
		c.key = state.Key
	}
	if len(state.Paths) > 0 {
		c.paths = state.Paths
	}
}

// grant asks the control plane where to upload an object of this size. It returns nil when
// there is nothing to upload, having said why unless it also returns an error.
func (c *cacheSave) grant(ctx context.Context, size int64) (*executioncache.SaveResult, error) {
	// Partitioned by volume exactly as the restore is, including on the object-store
	// path: a key stored there is looked up by a runner that does have the volume.
	upload, err := c.repository.Save(ctx, executioncache.SaveRequest{
		Key:   scopedCacheKey(c.key),
		Scope: executioncache.ParseScope(c.scope),
		Size:  size,
	})
	if err != nil {
		if reason, degraded := executioncache.Degraded(err); degraded {
			fmt.Fprintf(c.out, "cache: not saving %q: %s\n", c.key, reason)
			return nil, nil
		}
		return nil, err
	}
	if upload.AlreadyExists {
		// Another execution stored this key between our restore and now. Entries are
		// immutable, so there is nothing to do and nothing wrong.
		fmt.Fprintf(c.out, "cache: %q is already stored, nothing to save\n", c.key)
		return nil, nil
	}
	return &upload, nil
}

// reportFailedUpload says why an upload stored nothing. A cache that could not be saved is
// not a failure of the step.
func (c *cacheSave) reportFailedUpload(err error) {
	if errors.Is(err, errCacheEntryWon) {
		// Losing the race is not a failure. Both executions reached the same
		// content-derived key, so the entry now stored is the one this step would
		// have written, and the next run will hit it.
		fmt.Fprintf(c.out, "cache: %q was stored by another execution first, nothing to save\n", c.key)
		return
	}
	fmt.Fprintf(c.out, "cache: not saving %q: %s\n", c.key, err.Error())
}

// toObjectStore packs the cached paths into an archive and uploads it.
func (c *cacheSave) toObjectStore(ctx context.Context, mounts []string) error {
	// Timed from here, not from the upload. Packing reads and compresses the whole tree
	// and is usually the larger half of a save, so timing only the transfer reported a
	// number that had little to do with how long the step waited.
	started := time.Now()

	archive, size, entries, err := packCache(c.paths, mounts, c.maxSize)
	if err != nil {
		if errors.Is(err, errArchiveTooLarge) {
			fmt.Fprintf(c.out, "cache: not saving %q: the archive is over the %s limit\n",
				c.key, humanize.Bytes(uint64(c.maxSize)))
			return nil
		}
		return fmt.Errorf("packing the cache: %w", err)
	}
	packed := time.Since(started)
	defer func() {
		_ = archive.Close()
		_ = os.Remove(archive.Name())
	}()

	// Storing nothing under a key is worse than storing nothing at all: an entry is
	// immutable for its lifetime, so an empty archive would answer every later run with
	// a hit that restores nothing, and no rerun could displace it. Nothing to pack means
	// the paths were never created - the install put its output somewhere else, or the
	// step did not need to install - and either way there is nothing to cache.
	if entries == 0 {
		fmt.Fprintf(c.out, "cache: not saving %q: nothing was found under %s\n", c.key, strings.Join(c.paths, ", "))
		return nil
	}

	// The pack is bounded by size but not by count, where the unpack is bounded by
	// both. An archive over the entry limit would therefore store happily and then be
	// refused by every restore of it - and the key is immutable, so no later run could
	// replace it: the step would reinstall on every execution until the entry expired,
	// with nothing to say why. Refusing to publish it leaves a plain miss instead,
	// which is the same outcome without the mystery.
	if entries > cacheMaxEntries {
		fmt.Fprintf(c.out, "cache: not saving %q: it holds more than %d files\n", c.key, cacheMaxEntries)
		return nil
	}

	upload, err := c.grant(ctx, size)
	if upload == nil {
		return err
	}

	uploadStarted := time.Now()
	if err := uploadCache(ctx, upload.URL, upload.Headers, archive, size); err != nil {
		c.reportFailedUpload(err)
		return nil
	}

	// Both halves are reported separately: they scale with different things - packing
	// with the size and file count of the tree, the upload with the archive and the
	// link - so one total hides which of them to do something about.
	fmt.Fprintf(c.out, "cache: saved %q (%s in %s, %s packing and %s uploading)\n",
		c.key, humanize.Bytes(uint64(size)), time.Since(started).Truncate(time.Millisecond),
		packed.Truncate(time.Millisecond), time.Since(uploadStarted).Truncate(time.Millisecond))
	return nil
}

// cachePackPatterns turns the cached paths into the patterns the walker matches against.
//
// A cached path names a directory, but the walker tests every candidate against the
// patterns with doublestar and skips directories - and "/data/node_modules" matches only
// the directory itself, so a bare path matches nothing whatsoever. The archive then comes
// out empty, the save succeeds, and the next run gets a hit that restores nothing: the
// cache appears to work and quietly does not.
//
// Appending "/**" is what makes the contents match. The bare path is kept alongside it
// because "/x/**" does not match "/x", and a cached path is allowed to be a single file.
func cachePackPatterns(paths []string) []string {
	patterns := make([]string, 0, len(paths)*2)
	for _, declared := range paths {
		patterns = append(patterns, declared, path.Join(declared, "**"))
	}
	return patterns
}

// packCache writes the cached paths into a temporary archive and returns it with its
// size, which a presigned PUT needs up front as a Content-Length, and the number of
// entries it holds.
//
// A real file rather than a streaming buffer, so that a retried upload can rewind.
// errArchiveTooLarge stops a pack that has reached the size limit.
//
// The limit is enforced while writing rather than checked afterwards, because the
// archive is staged on a volume sized from the same limit: writing the whole thing and
// then refusing it would overrun that volume first, and exceeding a volume's size limit
// evicts the pod. A cache that cannot be stored has to skip, not take the step down.
var errArchiveTooLarge = errors.New("archive is over the size limit")

// boundedWriter fails the write once more than limit bytes have gone through it.
type boundedWriter struct {
	w       io.Writer
	limit   int64
	written int64
}

func (b *boundedWriter) Write(p []byte) (int, error) {
	if b.limit > 0 && b.written+int64(len(p)) > b.limit {
		return 0, errArchiveTooLarge
	}
	n, err := b.w.Write(p)
	b.written += int64(n)
	return n, err
}

func packCache(paths []string, mounts []string, maxSize int64) (file *os.File, size int64, entries int, err error) {
	file, err = os.CreateTemp(cacheTempDir(), "cache-*.tar.gz")
	if err != nil {
		return nil, 0, 0, err
	}
	discard := func() {
		_ = file.Close()
		_ = os.Remove(file.Name())
	}

	// Root at "/" with the absolute paths as patterns: cached paths may live in several
	// volumes at once and have no common ancestor below the root.
	entries, err = common.WriteTarballFrom(&boundedWriter{w: file, limit: maxSize}, "/", cachePackPatterns(paths), mounts)
	if err != nil {
		discard()
		return nil, 0, 0, err
	}

	stat, err := file.Stat()
	if err != nil {
		discard()
		return nil, 0, 0, err
	}
	return file, stat.Size(), entries, nil
}

func cacheTempDir() string {
	if dir := os.Getenv("TK_CACHE_TMP_DIR"); dir != "" {
		return dir
	}
	return os.TempDir()
}

// cacheStore opens the shared cache volume for reading, or returns nil.
//
// Nil is not a failure: an entry stored as an archive restores without it, and one
// stored as a pointer reports a miss that names the reason. The reason is printed here
// rather than swallowed because a pod that was meant to have the volume and does not is
// an operator's problem, and an unexplained cold cache would be the only symptom.
func cacheStore(out io.Writer) *volume.Store {
	mountPath := os.Getenv(volume.EnvStorePath)
	if mountPath == "" {
		return nil
	}
	store, reason := volume.OpenStore(mountPath)
	if store == nil {
		fmt.Fprintf(out, "cache: not using the shared volume: %s\n", reason)
	}
	return store
}

// cacheInbox opens this execution's own directory on the shared cache volume, or
// returns nil to save to the object store instead.
func cacheInbox(out io.Writer) *volume.Inbox {
	mountPath := os.Getenv(volume.EnvInboxPath)
	if mountPath == "" {
		return nil
	}
	inbox, reason := volume.OpenInbox(mountPath, os.Getenv(volume.EnvInboxName))
	if inbox == nil {
		fmt.Fprintf(out, "cache: not using the shared volume: %s\n", reason)
	}
	return inbox
}

// downloadCache fetches an entry and unpacks it at the root.
//
// The archive holds paths relative to "/", because a cache may span several volumes and
// so has no single destination directory to extract into. That makes os.Root's
// confinement to "/" no confinement at all, so the paths this step asked to restore are
// passed as an allowlist: an archive is written by whoever populated the cache, and
// under an environment-scoped cache that is another workflow, which must not be able to
// write anywhere else in this container.
//
// The step's own mount roots would be a weaker allowlist - they cover every volume the
// step has, including the repository checkout - so the declared cache paths are used
// instead. A rejection is treated like any other failed restore: the paths are cleared
// and the step reports a miss, rather than running against a tree that was filtered.
// wrote reports whether extraction created anything, which is what tells the caller
// whether a failure left something to clean up. It is not "extraction was attempted": a
// transfer can succeed and the archive still be rejected before the first entry is
// created. It is sticky across retries, because an attempt that wrote part of a tree
// leaves that tree behind even if a later attempt fails earlier.
// size reports how much the entry held, for the line the restore prints. It is zero
// for an archive, whose compressed size the caller already knows from the grant.
func downloadCache(ctx context.Context, store *volume.Store, url string, allowedPaths []string, maxUnpackedSize int64) (wrote bool, size int64, err error) {
	d := &cacheDownload{
		client:          &http.Client{Timeout: cacheTransferTimeout},
		store:           store,
		url:             url,
		allowedPaths:    allowedPaths,
		maxUnpackedSize: maxUnpackedSize,
	}

	var lastErr error
	for attempt := 1; attempt <= cacheRetryMaxAttempts; attempt++ {
		size, retry, err := d.attempt(ctx)
		if !retry {
			return d.wrote, size, err
		}
		lastErr = err
	}
	return d.wrote, 0, lastErr
}

// cacheDownload is one entry being restored, across the attempts to fetch it.
type cacheDownload struct {
	client          *http.Client
	store           *volume.Store
	url             string
	allowedPaths    []string
	maxUnpackedSize int64

	// wrote reports whether any attempt created something. See downloadCache.
	wrote bool
}

// attempt fetches the entry once and restores it. retry reports that it failed in a way
// another attempt may not.
func (d *cacheDownload) attempt(ctx context.Context) (size int64, retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.url, nil)
	if err != nil {
		return 0, false, err
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return 0, true, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// An entry may have been evicted between the grant and the fetch, and a
		// grant may have expired. Neither is worth retrying.
		settled := resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusForbidden
		return 0, !settled, fmt.Errorf("status code %d", resp.StatusCode)
	}

	// An object either points at an entry on the shared volume or is the
	// archive itself. Which one it is, is decided by its first bytes rather
	// than by configuration, so an entry written before the volume existed -
	// or by a cluster that has none - restores with nothing to get wrong.
	body := bufio.NewReaderSize(resp.Body, volume.MaxPointerBytes)
	head, err := body.Peek(len(volume.Magic))
	if err == nil && bytes.Equal(head, []byte(volume.Magic)) {
		return d.followPointer(body)
	}
	return d.unpack(body)
}

// followPointer restores the entry on the shared volume that the object points at.
func (d *cacheDownload) followPointer(body io.Reader) (size int64, retry bool, err error) {
	wrote, size, err := restoreFromVolume(d.store, body, d.allowedPaths, d.maxUnpackedSize)
	d.wrote = d.wrote || wrote

	// A pointer that was read and could not be followed will not start
	// working on a retry: the bytes only ever existed on the volume, and
	// fetching the same few hundred bytes again answers the same.
	//
	// Failing to read it is a different thing, though. The magic is only
	// the first bytes; the rest arrives over the same connection an
	// archive would, and a reset part-way through is what the retries
	// in downloadCache exist for. Treating every pointer outcome as final
	// gave the pointer path less resilience than the archive path it
	// replaced, for a failure that has nothing to do with pointers.
	return size, errors.Is(err, errPointerUnread), err
}

// unpack restores an object that is the archive itself.
func (d *cacheDownload) unpack(body io.Reader) (size int64, retry bool, err error) {
	err = common.UnpackTarball("/", body,
		common.WithMaxTotalBytes(d.maxUnpackedSize),
		common.WithMaxEntries(cacheMaxEntries),
		common.WithAllowedRoots(d.allowedPaths...),
		// Tools may trim their caches by modification time.
		common.WithModTimes(),
		common.WithWriteObserver(func() { d.wrote = true }))
	// A stored entry never changes, so retrying one over a limit cannot succeed.
	var limitErr *common.UnpackLimitError
	return 0, err != nil && !errors.As(err, &limitErr), err
}

// restoreFromVolume copies an entry off the shared volume onto the filesystem.
//
// Every failure here is a miss rather than an error the step sees, which is the same
// contract the archive path has - but the reasons are worth naming separately, because
// "the pointer is there and the entry is not" is a retention misconfiguration, and a
// silent miss would hide it behind a cold cache.
func restoreFromVolume(store *volume.Store, body io.Reader, allowedPaths []string, maxUnpackedSize int64) (bool, int64, error) {
	head, err := io.ReadAll(io.LimitReader(body, volume.MaxPointerBytes))
	if err != nil {
		// Marked retryable: the magic was only the first bytes, and the rest of the
		// body still arrives over the same connection an archive would. A reset
		// part-way through is exactly what a second GET recovers from, where
		// everything below this point is a settled answer about the volume that no
		// amount of fetching will change.
		return false, 0, fmt.Errorf("%w: reading the cache pointer: %w", errPointerUnread, err)
	}
	pointer, ok := volume.Decode(head)
	if !ok {
		// A truncated body can look like this too - the magic matched and what
		// followed did not parse - so it is retried for the same reason.
		return false, 0, fmt.Errorf("%w: the entry is a cache pointer this agent cannot read", errPointerUnread)
	}
	if store == nil {
		return false, 0, errors.New("the entry is on a shared cache volume this pod has not mounted")
	}

	root, err := store.OpenEntry(pointer)
	if err != nil {
		return false, 0, fmt.Errorf("opening the cache entry on the shared volume: %w", err)
	}
	defer root.Close()

	wrote, err := volume.RestoreTree(root, allowedPaths, volume.CopyLimits{
		MaxTotalBytes: maxUnpackedSize,
		MaxEntries:    cacheMaxEntries,
	})
	if err != nil {
		return wrote, pointer.Size, err
	}
	return wrote, pointer.Size, nil
}

// errPointerUnread marks a pointer whose body could not be read or parsed, as opposed
// to one that was read and led nowhere.
//
// The first is a transport failure like any other - the magic is only the opening bytes
// and the rest comes over the same connection an archive would - so it is retried. The
// second is a settled answer about the volume, which fetching the same few hundred
// bytes again cannot change.
var errPointerUnread = errors.New("the cache pointer could not be read")

// errCacheEntryWon reports that another execution stored this key first.
//
// The control plane signs the upload with a condition - only if the object is absent -
// so of two executions racing on one key exactly one upload is applied and the other is
// refused. That is the mechanism keeping a stored entry immutable, and being the loser
// is a normal outcome: the winner stored an equivalent tree under the same
// content-derived key.
var errCacheEntryWon = errors.New("another execution stored this key first")

// errUploadMayHaveLanded marks a failed upload that is not evidence the object was not
// stored, so that a caller holding something the object would name does not throw it
// away.
//
// A PUT whose response is lost has still been applied. The retry then finds the object
// present and the condition refuses it, which is indistinguishable from losing a race
// to another execution - except that the object now stored is this execution's own, and
// names this execution's entry. Deleting that entry leaves a pointer to nothing under a
// key that is immutable, so every later run misses it and no run can replace it.
//
// A store that answers an error after applying the write is the same case. Only a
// refusal on the first attempt, with nothing sent before it, is evidence of nothing
// stored.
var errUploadMayHaveLanded = errors.New("the upload may have reached the store")

// uploadCache sends the archive, with whatever headers the grant requires.
//
// The headers are covered by the signature, so they are not optional decoration: an
// upload that omits them is rejected, which is deliberate - it means the condition
// cannot be dropped to turn the request back into a plain overwrite.
func uploadCache(ctx context.Context, url string, headers map[string]string, archive io.ReadSeeker, size int64) error {
	client := &http.Client{Timeout: cacheTransferTimeout}

	// Whether an earlier attempt could already have been applied, which decides whether
	// a refusal below means "another execution stored this" or "we did, and lost the
	// answer". See errUploadMayHaveLanded.
	var mayHaveLanded bool
	ambiguous := func(err error) error {
		if mayHaveLanded {
			return fmt.Errorf("%w: %w", err, errUploadMayHaveLanded)
		}
		return err
	}

	var lastErr error
	for attempt := 1; attempt <= cacheRetryMaxAttempts; attempt++ {
		if err := rewindArchive(archive, lastErr); err != nil {
			return err
		}
		req, err := newUploadRequest(ctx, url, headers, archive, size)
		if err != nil {
			return err
		}

		status, err := sendUpload(client, req)
		switch {
		case err != nil:
			// No answer at all: the request may have been applied and the response lost.
			lastErr = err
		case status >= 200 && status < 300:
			return nil
		case executioncache.UploadRefused(status):
			// The condition refused the write, so the entry is already there. Retrying
			// would only be refused again.
			return ambiguous(errCacheEntryWon)
		case uploadRejected(status):
			return ambiguous(fmt.Errorf("status code %d", status))
		default:
			// Any other status is retried, and the store answering one does not prove
			// it did not apply the write first - a proxy can turn a stored object into
			// a 502 on the way back.
			lastErr = fmt.Errorf("status code %d", status)
		}
		mayHaveLanded = true
	}
	return ambiguous(lastErr)
}

// rewindArchive returns to the start of the archive before an attempt to send it. lastErr
// is what stopped the previous attempt, if there was one.
func rewindArchive(archive io.Seeker, lastErr error) error {
	_, err := archive.Seek(0, io.SeekStart)
	if err != nil && lastErr != nil {
		// Whatever stopped the previous attempt is the useful half. Returning
		// the rewind failure on its own reported a symptom of retrying and hid
		// the reason there was anything to retry.
		return fmt.Errorf("%w (and the archive could not be rewound to retry: %s)", lastErr, err)
	}
	return err
}

func newUploadRequest(ctx context.Context, url string, headers map[string]string, archive io.Reader, size int64) (*http.Request, error) {
	// io.NopCloser, because http.Client.Do closes the request body and the body here
	// is the archive itself - so a plain *os.File left every attempt after the first
	// to fail on the rewind above with "file already closed", whatever the store had
	// actually answered.
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, io.NopCloser(archive))
	if err != nil {
		return nil, err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/gzip")
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	return req, nil
}

// sendUpload sends the request and returns the status the store answered.
func sendUpload(client *http.Client, req *http.Request) (int, error) {
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

// uploadRejected reports a status that a second attempt would not change.
//
// The first two are a grant the store will not honour, and the others are the store
// saying it does not implement what the request asked of it - most likely the condition
// that makes the write conditional at all.
func uploadRejected(status int) bool {
	switch status {
	case http.StatusForbidden, http.StatusBadRequest,
		http.StatusNotImplemented, http.StatusMethodNotAllowed:
		return true
	}
	return false
}

// clearCachePaths empties the cached directories without removing them, because an
// auto-mounted path is a mount point and cannot be unlinked.
//
// A cached path that is a plain file is removed outright instead. Nothing stops a
// workflow naming one, and it is the case that matters most here: os.ReadDir answers
// ENOTDIR for it, so treating a read failure as "nothing to clean" left the restored
// file in place. The step would then have gone on to consume cache content after the
// restore had already reported a miss - the one outcome the cleanup exists to prevent,
// reached by the one path that never looked like a failure.
func clearCachePaths(paths []string, out io.Writer) {
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil {
			// Absent, which is nothing to clean rather than a problem: a restore that
			// failed before creating anything is the ordinary case.
			continue
		}

		if !info.IsDir() {
			if err := os.Remove(path); err != nil {
				fmt.Fprintf(out, "cache: could not remove %s after a failed restore: %s\n", path, err.Error())
			}
			continue
		}

		entries, err := os.ReadDir(path)
		if err != nil {
			fmt.Fprintf(out, "cache: could not read %s to clean it after a failed restore: %s\n", path, err.Error())
			continue
		}
		for _, entry := range entries {
			if err := os.RemoveAll(filepath.Join(path, entry.Name())); err != nil {
				fmt.Fprintf(out, "cache: could not clean %s after a failed restore: %s\n", path, err.Error())
			}
		}
	}
}

func writeCacheState(path string, state executioncache.State, out io.Writer) {
	if path == "" {
		return
	}
	encoded, err := json.Marshal(state)
	if err != nil {
		fmt.Fprintf(out, "cache: could not record the cache state: %s\n", err.Error())
		return
	}
	// Group-writable, and so is the directory: the stages may run as different users.
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		fmt.Fprintf(out, "cache: could not record the cache state: %s\n", err.Error())
		return
	}
	if err := os.WriteFile(path, encoded, 0o666); err != nil {
		fmt.Fprintf(out, "cache: could not record the cache state: %s\n", err.Error())
	}
}

func readCacheState(path string) (executioncache.State, bool) {
	if path == "" {
		return executioncache.State{}, false
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		return executioncache.State{}, false
	}
	var state executioncache.State
	if err := json.Unmarshal(contents, &state); err != nil {
		return executioncache.State{}, false
	}
	return state, true
}

// toVolume copies the cached tree onto the shared volume and stores a pointer to it.
//
// The ordering is what keeps an entry from ever being half-published, and it is the
// same ordering the archive path has, with the copy standing in for the pack:
//
//	copy    - into a staging directory under a name no reader follows
//	Commit  - rename, so the entry appears whole or not at all
//	Save    - the control plane decides whether this execution may store this key
//	upload  - the pointer, conditionally, which is what resolves a race on one key
//
// Commit comes before Save, unlike the archive path where the pack does, because what
// gets uploaded here is the pointer and the pointer does not exist until the entry has
// a published name. SaveRequest.Size is the size about to be uploaded, so it has to be
// the pointer's few hundred bytes rather than the tree's - a control plane enforcing a
// quota against the tree would refuse saves that store almost nothing in its bucket.
// A committed entry no pointer names is invisible either way, and every path below
// that does not publish discards it.
//
// Everything that does not end in a published pointer discards what it staged. An entry
// is reachable only through its pointer, so one left behind is invisible until the
// volume fills, and it can be gigabytes.
//
// done reports whether the save was settled here. It is false only when the volume
// itself could not take the entry - it filled mid-copy, or went away - which the caller
// answers by storing in the object store instead. Every other outcome, including the
// ordinary ones where nothing is stored, is settled: falling back on those would store
// a second copy of something the control plane has already ruled on.
func (c *cacheSave) toVolume(ctx context.Context, inbox *volume.Inbox) (done bool, err error) {
	started := time.Now()

	dir, staged, err := inbox.Stage()
	if err != nil {
		fmt.Fprintf(c.out, "cache: the shared volume would not take %q: %s\n", c.key, err.Error())
		return false, nil
	}
	committed := false
	defer func() {
		if !committed {
			inbox.DiscardStaged(staged)
		}
	}()

	size, entries, err := volume.SaveTree(dir, c.paths, volume.CopyLimits{
		MaxTotalBytes: c.maxSize,
		MaxEntries:    cacheMaxEntries,
	})
	if err != nil {
		// Both limits measure different things on the two backends, so a tree refused
		// here can still be one the object store would take.
		//
		// The count does: this one counts every directory, where the archive's walker
		// emits only files and links, so a directory holding two files is three entries
		// here and two there. The archive path enforces its own count before asking for
		// a grant, which is what keeps an entry no restore would accept from being
		// published - so falling back cannot publish one, and settling here would drop
		// a cache the archive could hold.
		//
		// The size does too: this one weighs the tree where the archive weighs the gzip
		// of it, and a dependency tree of text compresses well.
		//
		// The volume filling mid-copy lands here too. The probe at open time cannot
		// predict it, because a volume with room for a probe file can still run out
		// during a copy of gigabytes.
		fmt.Fprintf(c.out, "cache: the shared volume would not take %q: %s\n", c.key, err.Error())
		return false, nil
	}
	copied := time.Since(started)

	// Storing nothing under a key is worse than storing nothing at all: an entry is
	// immutable for its lifetime, so an empty one would answer every later run with a
	// hit that restores nothing, and no rerun could displace it.
	if entries == 0 {
		fmt.Fprintf(c.out, "cache: not saving %q: nothing was found under %s\n", c.key, strings.Join(c.paths, ", "))
		return true, nil
	}

	pointer, err := inbox.Commit(staged, size)
	if err != nil {
		// A rename within one directory failing means the volume is sick, not that
		// this entry is unwelcome - so this is the other case worth falling back on.
		fmt.Fprintf(c.out, "cache: the shared volume would not take %q: %s\n", c.key, err.Error())
		return false, nil
	}
	committed = true
	published := false
	// Set when an upload failed in a way that does not prove the pointer was not
	// stored. Keeping an entry nothing names only wastes space until the sweep
	// collects it; deleting one a stored pointer does name breaks that key for as long
	// as the object lives, and the object is immutable, so nothing can repair it.
	mayBePublished := false
	defer func() {
		if !published && !mayBePublished {
			inbox.Discard(pointer)
		}
	}()

	// Taken once: bytes.Reader.Len reports what is left to read, not the whole body.
	body := bytes.NewReader(volume.Encode(pointer))
	bodyLen := int64(body.Len())

	// The pointer is the object, so this is what the bucket is about to receive.
	// The tree itself is on a volume the control plane does not provision and
	// cannot measure; it is bounded by maxSize above and reclaimed by the agent's
	// sweep, not by a quota.
	upload, err := c.grant(ctx, bodyLen)
	if upload == nil {
		return true, err
	}

	uploadStarted := time.Now()
	if err := uploadCache(ctx, upload.URL, upload.Headers, body, bodyLen); err != nil {
		// The entry stays where it is unless it is certain nothing names it. A refusal
		// after an attempt that may already have been applied is this execution's own
		// pointer being refused, not another execution's winning, and that pointer
		// names this entry.
		mayBePublished = errors.Is(err, errUploadMayHaveLanded)
		c.reportFailedUpload(err)
		return true, nil
	}
	published = true

	// Both halves are reported separately for the same reason the archive path reports
	// them separately: the copy scales with the tree, the upload with the control
	// plane, and one total hides which of them to do something about.
	fmt.Fprintf(c.out, "cache: saved %q to the shared volume (%s in %s, %s copying and %s storing)\n",
		c.key, humanize.Bytes(uint64(size)), time.Since(started).Truncate(time.Millisecond),
		copied.Truncate(time.Millisecond), time.Since(uploadStarted).Truncate(time.Millisecond))
	return true, nil
}

// scopedCacheKey is the key as the control plane will see it, partitioned by the volume
// these entries are stored on. See volume.EnsureID.
func scopedCacheKey(key string) string {
	return volume.ScopedKey(os.Getenv(volume.EnvVolumeID), key)
}

// validateScopedCacheKey checks the key that will actually be sent, not the one the
// author wrote.
//
// The prefix is spent out of the same budget: validating the author's key here and then
// adding bytes to it left a key of 388 bytes or more passing locally and refused by the
// API on every restore and save, which is a cache that never works and says so in a
// place nobody is reading. The limit the author has to meet is therefore smaller when a
// volume is configured, and the message says so rather than naming a limit their key
// appears to be inside.
func validateScopedCacheKey(key string) error {
	scoped := scopedCacheKey(key)
	err := executioncache.ValidateKey(scoped)
	if err == nil || scoped == key {
		return err
	}
	return fmt.Errorf("%w; the shared cache volume prefixes every key with %d bytes naming the volume, so the key itself has that much less room",
		err, len(scoped)-len(key))
}

// unscopedCacheKey is a key as the workflow wrote it, with this volume's partition
// taken back off.
//
// Only this volume's own prefix: a key that does not carry it is returned untouched, so
// an entry stored before the partition existed, or by an installation without a volume,
// still reads as itself.
func unscopedCacheKey(key string) string {
	id := os.Getenv(volume.EnvVolumeID)
	if id == "" {
		return key
	}
	unscoped, found := strings.CutPrefix(key, id+"/")
	if !found {
		return key
	}
	return unscoped
}
