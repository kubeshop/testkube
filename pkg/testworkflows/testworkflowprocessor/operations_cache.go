package testworkflowprocessor

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/pkg/executioncache"
	"github.com/kubeshop/testkube/pkg/executioncache/volume"
	"github.com/kubeshop/testkube/pkg/expressions"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/constants"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/stage"
)

// cacheStateEnvName points both cache stages at the file they hand over through.
const cacheStateEnvName = "TK_CACHE_STATE"

const (
	// cacheTempDirEnvName tells the save stage where to stage the archive it uploads.
	cacheTempDirEnvName = "TK_CACHE_TMP_DIR"

	// cacheTempDirPath is a volume of its own rather than the /tmp every container
	// already has.
	//
	// Sharing /tmp would put a multi-gigabyte archive under the same size limit as
	// whatever the step itself writes there, and exceeding a volume's size limit evicts
	// the pod - so a large cache and a chatty step would combine to kill the execution,
	// which is the one thing a cache must never do. On its own volume the archive is
	// bounded by the cache's own limit and by nothing else.
	cacheTempDirPath = "/.tktw-cache"

	// cacheTempDirHeadroom covers filesystem overhead on top of the archive itself. The
	// pack stops at the limit, so the archive cannot exceed it, but the volume is
	// accounted with its metadata and a limit of exactly the archive size would leave no
	// room for that.
	cacheTempDirHeadroom = 64 << 20
)

const (
	// cacheVolumePath is the whole volume, mounted read-only, so a restore can read an
	// entry any earlier execution wrote.
	cacheVolumePath = "/.tktw-cachestore"

	// cacheInboxPath is this execution's own directory on that volume, reached through
	// a subPath mount so the pod holds that directory and nothing else.
	//
	// Which directory that is comes from the intermediate, which knows the execution.
	// It is resolved at bundle time rather than written as an expression because only
	// volume mounts are finalized with the pod spec - a container's env is not - and
	// the toolkit needs the same answer in both places.
	cacheInboxPath = "/.tktw-cacheinbox"
)

// validateCache rejects a cache block that cannot work, at bundle time.
//
// These are the only cache failures that are fatal, and deliberately so: they are
// authoring mistakes with no sensible runtime fallback, and failing here surfaces them
// before a pod is ever created. Everything that can go wrong at runtime - a miss, a
// corrupt archive, unreachable storage - degrades to an uncached run instead.
func validateCache(cache *testworkflowsv1.StepCache) error {
	if cache.Key == "" {
		return errors.New("cache: a key is required")
	}
	if len(cache.Paths) == 0 {
		return errors.New("cache: there needs to be at least one path to cache")
	}
	for i, declared := range cache.Paths {
		if declared == "" {
			return fmt.Errorf("cache.paths[%d]: path is empty", i)
		}

		cleaned := path.Clean(declared)
		if cleaned == "/" {
			return fmt.Errorf("cache.paths[%d]: %q: caching the container root is not supported", i, declared)
		}
		for _, seg := range strings.Split(declared, "/") {
			if seg == ".." {
				return fmt.Errorf("cache.paths[%d]: %q: cache path must not contain '..' segments", i, declared)
			}
		}

		// A path still holding an expression cannot be honoured, and failing quietly
		// would be the worst outcome. mountCachePaths has to decide here, before the pod
		// exists, which paths need a volume of their own; the toolkit resolves the same
		// paths later, inside the pod. If the two disagree, a volume is mounted at the
		// literal template while the restore writes to whatever it resolved to - so the
		// cache would appear to work and quietly do nothing, which is the exact failure
		// the mandatory mounting exists to prevent.
		//
		// Everything resolvable before scheduling - config, workflow and execution
		// values - has already been substituted by the time this runs, so this only
		// rejects paths that depend on the pod itself.
		if !expressions.IsTemplateStringWithoutExpressions(declared) {
			return fmt.Errorf("cache.paths[%d]: %q: a cache path cannot contain an expression that is only resolvable inside the pod, because the volume to mount has to be decided before it starts; use a config value, or write the path out", i, declared)
		}

		// A cached path is a directory, not a pattern, and the two halves of this
		// feature already disagree about that: mountCachePaths mounts a volume at the
		// literal path, while the toolkit hands the same string to the walker, which
		// reads it as a glob and derives a search root from it. "/data/c*" therefore
		// mounts a directory actually named "c*" and packs whatever else under /data
		// happens to match - publishing files nobody asked to cache, into a scope that
		// under `environment` other workflows read.
		//
		// Checked after the expression rule, not before it: "{" and "}" are both glob
		// syntax and the delimiters of a template, so a path carrying an unresolved
		// expression would otherwise be turned away for being a pattern, which is true
		// but not the useful thing to say about it.
		if idx := strings.IndexAny(declared, `*?[]{}\`); idx >= 0 {
			return fmt.Errorf("cache.paths[%d]: %q: cache path must name a directory, not a pattern: "+
				"%q is matched as a glob when the archive is packed, which would cache paths that were never declared",
				i, declared, declared[idx:idx+1])
		}
	}

	// The working directory is the base a relative cached path is resolved against, so
	// it has to be decidable here for the same reason. mountCachePaths only uses it when
	// it evaluates, and would otherwise fall back to a different base than the toolkit
	// ends up with - the same silent disagreement, one level up.
	if cache.WorkingDir != nil && !expressions.IsTemplateStringWithoutExpressions(*cache.WorkingDir) {
		return fmt.Errorf("cache.workingDir: %q: a cache working directory cannot contain an expression that is only resolvable inside the pod, because the paths to mount are resolved against it before it starts; use a config value, or write the path out", *cache.WorkingDir)
	}
	return nil
}

// isAbsContainerPath reports whether p is absolute inside the container.
//
// Not filepath.IsAbs: that answers for the host the processor happens to run on, and on
// Windows it rejects "/root/.m2". Container paths are always POSIX.
func isAbsContainerPath(p string) bool {
	return strings.HasPrefix(p, "/")
}

// mountCachePaths gives every cached path a volume shared across the step's containers.
//
// This is not an optimization, it is what makes the feature work at all. Each stage of a
// step becomes its own container, and containers in a pod share volumes but not their
// root filesystems. A path restored outside any volume would land in the restore
// container's own filesystem, where the container that runs the install cannot see it -
// so the cache would appear to work and silently do nothing.
//
// The mount is appended to the parent container so that every sibling stage of the step
// sees it, including the save stage that a later operation creates.
func mountCachePaths(layer Intermediate, container stage.Container, selfContainer stage.Container, cache *testworkflowsv1.StepCache) error {
	for i, declared := range cache.Paths {
		explicit := cache.Mount != nil
		wanted := !explicit || *cache.Mount

		// Resolve against the working directory when it is already known, so that the
		// volume check and the mount below deal in one unambiguous path.
		//
		// Resolved with `path`, not `filepath`: these are paths inside a Linux
		// container, and on a Windows host filepath.IsAbs("/root/.m2") is false, which
		// would misclassify a perfectly good absolute path as relative.
		//
		// A working directory that is not known yet is not an error. It is the common
		// case - the default container config sets none, so an image's own WORKDIR
		// decides - and a relative path left as declared is resolved against the
		// container's working directory when the volume mounts are finalized, exactly as
		// it is for the artifacts and tarball steps.
		cachePath := declared
		if !isAbsContainerPath(cachePath) {
			if wd, err := expressions.EvalTemplate(selfContainer.WorkingDir(), expressions.StdLibMachine); err == nil && isAbsContainerPath(wd) {
				cachePath = path.Join(wd, declared)
			}
		}
		cachePath = path.Clean(cachePath)

		// Checked again here, on the resolved path, because validateCache only ever sees
		// the declared one. A relative path reaches the root through the working
		// directory without ever looking like it: "." under a workingDir of "/" cleans
		// to "." there and to "/" here. Mounting an empty volume at "/" would hide the
		// image's own filesystem from the step, which is the thing that prohibition
		// exists to prevent, so it has to be caught wherever the root is arrived at.
		if cachePath == "/" {
			return fmt.Errorf("cache.paths[%d]: %q resolves to the container root, which cannot be cached: "+
				"an empty volume mounted there would hide the image's own filesystem from the step", i, declared)
		}

		if wanted && selfContainer.HasVolumeAt(cachePath) {
			// Already inside a volume - the repository clone, or the default /data -
			// so reusing it keeps the cache alongside the content it belongs to.
			continue
		}
		if !wanted {
			if !selfContainer.HasVolumeAt(cachePath) {
				return fmt.Errorf("cache.paths[%d]: %s: is not part of any volume: should be mounted", i, cachePath)
			}
			continue
		}

		volumeMount := layer.AddEmptyDirVolume(nil, cachePath)
		container.AppendVolumeMounts(volumeMount)
	}
	return nil
}

// cacheToolkitCommand builds the toolkit invocation, passing the step's volume mounts so
// the walker knows which roots it may read and write.
func cacheToolkitCommand(container stage.Container, verb string) []string {
	cmd := []string{constants.DefaultToolkitPath, "cache", verb}
	for _, mount := range container.VolumeMounts() {
		if mount.MountPath == constants.DefaultInternalPath {
			continue
		}
		cmd = append(cmd, "-m", strings.TrimRight(mount.MountPath, `/\`))
	}
	return cmd
}

// ProcessCacheRestore restores the cache before the step's own operations run.
//
// Registered after the content operations so that the repository is already checked out
// when the toolkit resolves the key: a key derived from a lockfile cannot be computed
// before the file exists.
func ProcessCacheRestore(_ InternalProcessor, layer Intermediate, container stage.Container, step testworkflowsv1.Step) (stage.Stage, error) {
	if step.Cache == nil {
		return nil, nil
	}
	if err := validateCache(step.Cache); err != nil {
		return nil, err
	}

	selfContainer := container.CreateChild().
		ApplyCR(&testworkflowsv1.ContainerConfig{WorkingDir: step.Cache.WorkingDir})
	self := stage.NewContainerStage(layer.NextRef(), selfContainer)
	self.SetCategory("Restore cache")

	// Pure: it only writes into mounted volumes, so it may share a container with a
	// neighbouring stage. mountCachePaths is what makes that claim true.
	self.SetPure(true)

	if err := mountCachePaths(layer, container, selfContainer, step.Cache); err != nil {
		return nil, err
	}

	// Read-only, and the whole volume: a restore legitimately reads what an earlier,
	// unrelated execution saved, so there is no subPath that would still answer. That
	// is why reads across the volume are the accepted cost of sharing one, and why the
	// mount must stay read-only - this stage is pure, so it is merged into the step's
	// own container and the step's own command holds it.
	if mount, ok := layer.StepCacheVolumeMount(cacheVolumePath, "", true); ok {
		selfContainer.
			AppendVolumeMounts(mount).
			AppendEnv(corev1.EnvVar{Name: volume.EnvStorePath, Value: cacheVolumePath}).
			AppendEnv(corev1.EnvVar{Name: volume.EnvVolumeID, Value: layer.StepCacheVolumeID()})
	}

	// The two stages are separate containers, so the save stage cannot simply
	// recompute the key: an install may rewrite the very lockfile the key hashes -
	// npm ci does - and the entry would then be stored under a key nothing ever looks
	// up. The restore stage records what it resolved, and the save stage reads it back.
	// Setting the variable on the parent container shares it with every sibling.
	stateFile := filepath.ToSlash(filepath.Join(constants.DefaultTestkubePath, ".cache", self.Ref()+".json"))
	container.AppendEnv(corev1.EnvVar{Name: cacheStateEnvName, Value: stateFile})
	encoded, err := expressions.EncodeBase64JSON(executioncache.Args{
		Key:         step.Cache.Key,
		RestoreKeys: step.Cache.RestoreKeys,
		Paths:       step.Cache.Paths,
		Scope:       string(executioncache.ParseScope(string(step.Cache.Scope))),
		State:       stateFile,
	})
	if err != nil {
		return nil, fmt.Errorf("cache: encoding the restore arguments: %w", err)
	}

	selfContainer.
		SetImage(constants.DefaultToolkitImage).
		SetImagePullPolicy(corev1.PullIfNotPresent).
		SetCommand(cacheToolkitCommand(container, "restore")...).
		SetArgs("--base64", encoded).
		EnableToolkit(self.Ref())

	return self, nil
}

// ProcessCacheSave stores the cache once the step's operations have passed.
//
// Note that no condition is set. An empty condition inherits the step group's, which is
// "passed", and that is exactly right: a failed install must not be published under a
// content-hash key, because every later run would restore the broken tree and no user
// could invalidate it. This is the one place the behaviour deliberately differs from the
// artifacts stage, which runs on "always".
func ProcessCacheSave(_ InternalProcessor, layer Intermediate, container stage.Container, step testworkflowsv1.Step) (stage.Stage, error) {
	if step.Cache == nil {
		return nil, nil
	}
	if err := validateCache(step.Cache); err != nil {
		return nil, err
	}

	selfContainer := container.CreateChild().
		ApplyCR(&testworkflowsv1.ContainerConfig{WorkingDir: step.Cache.WorkingDir})
	self := stage.NewContainerStage(layer.NextRef(), selfContainer)
	self.SetCategory("Save cache")
	self.SetPure(true)

	// Saved only when everything before it in the step passed, stated here rather than
	// left to the group.
	//
	// A step with no condition of its own gets a group condition of "passed", which
	// already means this. A step that declares one gets a group of "true" instead, with
	// the declared condition pushed down onto every child - so a cached step written
	// with `condition: always` would publish whatever the failed command left behind,
	// under a key that can never be rewritten, and every later run would restore it.
	//
	// AppendConditions joins with &&, so where the processor pushes the step's own
	// condition down this becomes "(<declared>)&&(passed)" rather than replacing either.
	self.SetCondition("passed")

	// The cached paths' volumes already exist: the restore stage added them to the
	// shared parent, and mounting them again here would allocate a second, empty
	// emptyDir over the top.
	//
	// The staging volume is this stage's own, because it is the only stage that writes
	// an archive. Putting it on the parent would hand the step's own container a mount
	// it has no use for, and would put the staging directory among the roots the walker
	// is told it may read - so the archive would be a candidate for packing into itself.
	stagingLimit := resource.NewQuantity(executioncache.MaxArchiveSize+cacheTempDirHeadroom, resource.BinarySI)
	selfContainer.
		AppendVolumeMounts(layer.AddEmptyDirVolume(&corev1.EmptyDirVolumeSource{SizeLimit: stagingLimit}, cacheTempDirPath)).
		AppendEnv(corev1.EnvVar{Name: cacheTempDirEnvName, Value: cacheTempDirPath})

	// Writable, and only this execution's own directory on the volume. The subPath is
	// what confines it: kubelet resolves it at mount time, so the pod holds that
	// directory and nothing else however the step behaves.
	//
	// The staging emptyDir above stays mounted even when there is a volume. A save that
	// cannot use the volume falls back to the object store, and that fallback is
	// decided in the pod, after the pod spec is fixed - so the archive needs somewhere
	// to be packed either way. An emptyDir's sizeLimit reserves nothing, so an unused
	// one costs nothing.
	if mount, ok := layer.StepCacheVolumeMount(cacheInboxPath, layer.StepCacheInboxName(), false); ok {
		selfContainer.
			AppendVolumeMounts(mount).
			AppendEnv(corev1.EnvVar{Name: volume.EnvInboxPath, Value: cacheInboxPath}).
			AppendEnv(corev1.EnvVar{Name: volume.EnvInboxName, Value: layer.StepCacheInboxName()}).
			// Carried on the save side too: the key a save publishes under has to match
			// the one a restore looks for, and this stage cannot read the volume root.
			AppendEnv(corev1.EnvVar{Name: volume.EnvVolumeID, Value: layer.StepCacheVolumeID()})
	}

	encoded, err := expressions.EncodeBase64JSON(executioncache.Args{
		Key:         step.Cache.Key,
		RestoreKeys: step.Cache.RestoreKeys,
		Paths:       step.Cache.Paths,
		Scope:       string(executioncache.ParseScope(string(step.Cache.Scope))),
	})
	if err != nil {
		return nil, fmt.Errorf("cache: encoding the save arguments: %w", err)
	}

	selfContainer.
		SetImage(constants.DefaultToolkitImage).
		SetImagePullPolicy(corev1.PullIfNotPresent).
		SetCommand(cacheToolkitCommand(container, "save")...).
		SetArgs("--base64", encoded, "--max-size", strconv.FormatInt(executioncache.MaxArchiveSize, 10)).
		EnableToolkit(self.Ref())

	return self, nil
}
