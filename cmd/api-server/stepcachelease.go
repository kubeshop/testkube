package main

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/kubeshop/testkube/cmd/api-server/commons"
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/internal/config"
	"github.com/kubeshop/testkube/pkg/coordination/leader"
	"github.com/kubeshop/testkube/pkg/executioncache/volume"
	"github.com/kubeshop/testkube/pkg/log"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
)

// defaultStepCacheRetention stands in for a retention that is not a positive number of
// days, which would otherwise disable the sweep and let the shared volume fill. It is
// the charts' own default, so the substitution lands where an unset value would have.
const defaultStepCacheRetention = 7 * 24 * time.Hour

// stepCacheLifecycleMargin allows for how much longer than its configured days an
// object store may go on serving a pointer.
//
// **It narrows the window rather than closing it, and cannot close it.** Nothing in the
// lifecycle contract bounds how late a removal may be, so a store slow enough will
// still be serving a pointer when the sweep takes the entry it names - and that key
// then answers every run with a hit that restores nothing, immutably, until the object
// finally goes. Closing it needs a positive signal that the object is gone, which this
// process cannot get: attached to a Control Plane it has no access to the bucket its
// pointers are written to. The fix is the Control Plane's - deleting or replacing a
// pointer when a restore reports its entry missing, or reporting removals an agent can
// act on - and until then this is a mitigation, chosen because erring long costs only
// an entry kept past its usefulness.
//
// A day-based lifecycle rule is not a deadline. S3, and the stores that follow it, add
// the days to the object's creation time and then round up to the next UTC midnight -
// so a one-day rule keeps an object for up to two days - and the removal after that is
// asynchronous, with no bound promised on the lag. Twenty-four hours covers the
// rounding and twenty-four more the removal, erring where the only cost is an entry
// kept past its usefulness rather than a key that misses until its object goes.
const stepCacheLifecycleMargin = 48 * time.Hour

// stepCachePublicationGrace covers the gap between committing an entry and storing the
// pointer that names it, which is what keeps retention genuinely longer than a
// pointer's life rather than merely equal to it. Generous on purpose: the toolkit's
// upload allows five attempts of up to thirty minutes, and the only cost of being wrong
// in this direction is an entry outliving its usefulness.
const stepCachePublicationGrace = 6 * time.Hour

// stepCacheLeaseInterval is how often a running execution's inbox is kept alive.
//
// Well under stepCacheLeaseTTL below, so that one failed pass - an API server blip, a
// rollout - cannot expose a live inbox to the sweep.
const stepCacheLeaseInterval = 5 * time.Minute

// stepCacheLeaseTTL is how long an inbox survives without a refresh.
const stepCacheLeaseTTL = 30 * time.Minute

// stepCacheLeaseStartupRetry is how long the sweep waits before trying again to
// establish which executions are running. Shorter than the renewal interval because
// nothing is being swept until it succeeds, so there is no reason to be patient.
const stepCacheLeaseStartupRetry = 30 * time.Second

// refreshStepCacheLeases keeps the inbox of every running execution from being swept.
//
// The set of live executions is read back from the cluster rather than tracked in
// memory, which is what makes it trustworthy: a registration that is never cleared -
// a crash, a lost watch, a replica that went away - would pin an inbox for good, while
// a listing simply stops returning what is no longer running.
//
// liveInboxes remembers the executions the last successful listing found running, so
// that this agent's own sweep does not have to read that back off the volume to believe
// it.
//
// The lease files remain how one agent tells *another* - an api and a runner sharing a
// volume hold separate leader elections and know only their own executions - but within
// one agent they are an indirection that can fail. The step holds its inbox's mount and
// can create .lease as its own user, so the agent may be unable to write it; TouchLease
// replaces such a lease, and this is what covers the renewal failing anyway. A live
// inbox swept out from under its pod leaves it writing through a subPath to an inode
// nothing can reach, and then publishing a pointer naming a path that is gone.
type liveInboxes struct {
	mu    sync.RWMutex
	names map[string]struct{}
}

func (l *liveInboxes) replace(names map[string]struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.names = names
}

// contains reports an execution the last listing found running. Keyed by the inbox's
// own directory name, which is what the sweep walks.
func (l *liveInboxes) contains(name string) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	_, ok := l.names[name]
	return ok
}

// Failing to list is reported to the caller rather than logged here, because the two
// callers owe it different things: a pass on the ticker has the previous pass's leases
// to fall back on and only needs to say so, where the first pass has none and must stop
// the sweep until it succeeds.
//
// Failing to renew an individual inbox is not reported, only logged. The live set is
// known in that case, and holding the sweep for one inbox that cannot be touched would
// mean a single stuck directory stops the volume ever being reclaimed.
func refreshStepCacheLeases(ctx context.Context, worker executionworkertypes.Worker, mountPath string, live *liveInboxes) error {
	running, err := worker.List(ctx, executionworkertypes.ListOptions{Finished: common.Ptr(false)})
	if err != nil {
		return err
	}

	// Several resources of one execution share the root's inbox, so the same name
	// arrives repeatedly - a parallel fan-out is the usual reason.
	seen := make(map[string]struct{}, len(running))

	// Keyed by the inbox's own directory name, which is what the sweep walks, and
	// published before the first lease is written rather than after the pass: the
	// renewals below are what can fail, and this is what covers them when they do.
	roots := make(map[string]struct{}, len(running))
	defer func() { live.replace(roots) }()

	var (
		failed     int
		firstErr   error
		firstInbox string
	)
	for _, item := range running {
		root := item.Resource.EffectiveRootId()
		if root == "" {
			continue
		}
		inbox := volume.InboxFor(root)
		if _, done := seen[inbox]; done {
			continue
		}
		seen[inbox] = struct{}{}
		roots[root] = struct{}{}

		// A missing inbox is the ordinary case - an execution that predates the volume
		// being configured, or one already swept - and is not worth a line each time
		// round. Anything else is the protection failing silently: a volume remounted
		// read-only, a permission the agent lost, an I/O error. The lease then goes
		// stale while the execution is still running, and the sweep takes an inbox its
		// pod is still writing to, so an operator has to hear about it while there is
		// still time to act.
		if err := volume.TouchLease(mountPath, inbox); err != nil && !os.IsNotExist(err) {
			failed++
			if firstErr == nil {
				firstErr, firstInbox = err, inbox
			}
		}
	}

	// One line for the pass rather than one per execution: a volume that has gone
	// read-only fails every inbox, and a hundred identical lines every five minutes
	// buries the thing it is reporting.
	if failed > 0 {
		log.DefaultLogger.Errorw(
			"could not renew step cache leases; the inboxes of running executions may be swept while their pods still write to them, and the pointers they publish would then name entries that are gone",
			"failed", failed, "of", len(seen), "inbox", firstInbox, "error", firstErr)
	}
	return nil
}

// awaitStepCacheLeases establishes the live set before anything is swept, and keeps
// trying until it can.
//
// The sweep decides what to keep from the leases it finds on the volume, and a leader
// that has just taken over has written none of them: every inbox of every running
// execution looks abandoned to it until the first pass lands. Sweeping anyway would
// unlink the directory a pod is writing through its subPath into - leaving it writing
// to an inode nothing can reach, and then publishing a pointer naming a path that is
// gone, which is a key that misses for as long as the object lives and that nothing can
// replace.
//
// So a failure here holds the sweep rather than passing it through. Not sweeping costs
// space on a shared volume, which is recovered on the next pass; sweeping without the
// live set costs running executions their caches, permanently. The wait is reported once
// and then kept quiet, because the API server being unreachable for an hour should not
// be a hundred identical lines about the cache.
//
// It tries again every retryDelay, and reports whether the live set was established. False
// means the context ended first, and the caller must not sweep: an error would be the wrong
// answer there, because the coordinator cancels this on losing leadership and that is a
// handover, not a failure.
func awaitStepCacheLeases(ctx context.Context, worker executionworkertypes.Worker, mountPath string, live *liveInboxes, retryDelay time.Duration) bool {
	for attempt := 0; ; attempt++ {
		err := refreshStepCacheLeases(ctx, worker, mountPath, live)
		if err == nil {
			if attempt > 0 {
				log.DefaultLogger.Infow("step cache leases established; the volume sweep is starting", "attempts", attempt+1)
			}
			return true
		}
		if attempt == 0 {
			log.DefaultLogger.Warnw("could not list running executions, so nothing on the step cache volume will be swept until that succeeds; the volume may fill meanwhile", "error", err)
		}

		select {
		case <-ctx.Done():
			return false
		case <-time.After(retryDelay):
		}
	}
}

// runStepCacheLeaseRenewal renews the leases on a ticker until the context is
// cancelled.
//
// The first pass is the caller's, and has to be: Sweeper.Run sweeps as soon as it
// starts, and an agent that has just taken over holds no leases yet, so every live
// inbox would look abandoned to it.
//
// A pass that cannot list falls back on the leases the previous one wrote, which is why
// the interval is well under the TTL. Reported each time, because by now the sweep is
// running and a long enough outage does expose a live inbox to it.
func runStepCacheLeaseRenewal(ctx context.Context, worker executionworkertypes.Worker, mountPath string, live *liveInboxes) {
	ticker := time.NewTicker(stepCacheLeaseInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := refreshStepCacheLeases(ctx, worker, mountPath, live); err != nil {
				log.DefaultLogger.Warnw("could not list running executions to renew step cache leases; an execution quiet for longer than the lease may have its inbox swept while it still holds it", "error", err)
			}
		}
	}
}

// stepCacheRetention is how long the sweep keeps an inbox after its last write.
//
// Retention is raised to however long a pointer can still be served, rather
// than warned about and used as given.
//
// The ordering is not a preference: the object store decides when a pointer
// stops being served, and an entry deleted while its pointer is still stored
// turns every hit on that key into a miss the restore cannot explain - and the
// key is immutable, so no later run can replace it for as long as the pointer
// survives. Wasting space until the next sweep is the strictly recoverable
// direction, so a misconfiguration is resolved that way instead of being left
// to produce a cache that answers wrongly.
//
// Both lifecycle rules decide that, not just the cache one: the bucket-wide
// rule is deliberately left unfiltered and so covers cache objects too, which
// SetExpirationPolicies documents. With STORAGE_CACHE_EXPIRATION disabled a
// pointer therefore still lives STORAGE_EXPIRATION days, and comparing against
// the cache rule alone would sweep entries weeks ahead of their pointers.
//
// Where nothing expires a pointer at all, there is no lifetime to raise retention
// to and PointerLifetime says so by returning zero, which no retention is below.
// StepCacheVolumeEnabled has already warned in that case.
func stepCacheRetention(cfg *config.Config) time.Duration {
	retention := time.Duration(cfg.TestkubeStepCacheVolumeRetentionDays) * 24 * time.Hour

	// A retention of zero or less disables the sweep outright - Sweeper.Sweep
	// returns at once for it - and the chart takes this number without validating
	// it, so one rendering would leave a volume the whole cluster shares growing
	// with nothing ever reclaiming it. The default is used instead of refusing to
	// start, because a cache setting is not worth withholding the agent over.
	if retention <= 0 {
		log.DefaultLogger.Warnw(
			"step cache volume retention is not a positive number of days, which would leave the volume unswept; using the default instead",
			"configuredRetentionDays", cfg.TestkubeStepCacheVolumeRetentionDays,
			"retention", defaultStepCacheRetention,
		)
		retention = defaultStepCacheRetention
	}

	if pointerTTL, bounded := volume.PointerLifetime(cfg.StorageCacheExpiration, cfg.StorageExpiration); bounded {
		// The configured days are not a deadline. S3 and the stores that follow it
		// add them to the object's creation time and then round up to the next UTC
		// midnight, so a one-day rule keeps an object for up to two days, and the
		// removal after that is asynchronous and may lag further still. Sweeping on
		// the configured number alone would take the entry while its pointer was
		// still being served.
		served := pointerTTL + stepCacheLifecycleMargin
		if retention < served {
			log.DefaultLogger.Warnw(
				"step cache volume retention is shorter than the object store may go on serving cache pointers for; raising it, because deleting an entry whose pointer is still stored turns hits into unexplained misses",
				"configuredRetentionDays", cfg.TestkubeStepCacheVolumeRetentionDays,
				"cacheExpirationDays", cfg.StorageCacheExpiration,
				"bucketExpirationDays", cfg.StorageExpiration,
				"retention", served,
			)
			retention = served
		}
	}

	// Matching the pointer's lifetime is not enough on its own, because the two
	// clocks do not start together. The sweep ages an inbox from the rename that
	// commits an entry, while the pointer naming it only exists once the upload
	// after that rename has succeeded - a grant, then up to five attempts of up to
	// thirty minutes each. Retention equal to the pointer's lifetime therefore
	// lets the entry go first, by however long publishing took, and a pointer
	// naming an entry that is gone is a key that misses until the object expires,
	// which nothing can shorten because the object is immutable.
	return retention + stepCachePublicationGrace
}

// stepCacheLeaderTasks are the leader tasks of the shared step-cache volume, none when there
// is no volume.
//
// The shared step-cache volume needs its own expiry. The object store expires the
// pointers through the bucket lifecycle rule the cache prefix already carries, but
// a volume has no lifecycle rules and, unlike a bucket, a fixed capacity - so
// without this it fills once and then every save fails forever.
//
// Leader-gated because one agent sweeping is enough and the work is idempotent, and
// run here rather than in the control plane because the control plane is not
// necessarily in this cluster and so cannot reach the volume at all.
//
// It runs wherever the volume is mounted, in every mode: the disk is written to in
// every mode, so it has to be bounded in every mode. What differs by mode is whether
// the objects pointing at these entries are known to expire too, which
// StepCacheVolumeEnabled warns about rather than gates on.
func stepCacheLeaderTasks(cfg *config.Config, worker executionworkertypes.Worker) []leader.Task {
	if !commons.StepCacheVolumeEnabled(cfg) {
		return nil
	}
	return []leader.Task{stepCacheSweepTask(cfg, worker)}
}

// stepCacheSweepTask is the leader task that expires the shared step-cache volume.
func stepCacheSweepTask(cfg *config.Config, worker executionworkertypes.Worker) leader.Task {
	// What this agent knows about its own running executions, so that its sweep
	// does not depend on reading that back out of a lease file the step's own
	// container may have made unwritable.
	live := &liveInboxes{}

	sweeper := &volume.Sweeper{
		Root:      cfg.TestkubeStepCacheVolumeMountPath,
		Retention: stepCacheRetention(cfg),
		Interval:  cfg.TestkubeStepCacheVolumeSweepInterval,
		LeaseTTL:  stepCacheLeaseTTL,
		Protected: live.contains,
		OnError: func(err error) {
			log.DefaultLogger.Errorw("failed to sweep the step cache volume", "error", err)
		},
	}
	return leader.Task{
		Name: "step-cache-volume-sweeper",
		Start: func(taskCtx context.Context) error {
			// Renewed before the first sweep, not alongside it, and the sweep does
			// not start until it succeeds: Sweeper.Run sweeps as soon as it starts,
			// and an agent that has just taken over holds no leases yet - every live
			// inbox would look abandoned, and be unlinked from under the pod still
			// writing to it.
			if !awaitStepCacheLeases(taskCtx, worker, cfg.TestkubeStepCacheVolumeMountPath, live, stepCacheLeaseStartupRetry) {
				return nil
			}
			go runStepCacheLeaseRenewal(taskCtx, worker, cfg.TestkubeStepCacheVolumeMountPath, live)
			return sweeper.Run(taskCtx)
		},
	}
}
