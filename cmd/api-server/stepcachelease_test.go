package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/kubeshop/testkube/internal/config"
	"github.com/kubeshop/testkube/pkg/executioncache/volume"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
)

// The sweep decides what to keep from the leases it finds on the volume, and a leader
// that has just taken over has written none of them. If the first pass cannot say which
// executions are running, every live inbox looks abandoned - and the sweep that follows
// unlinks the directory a pod is writing through its subPath into, leaving it writing to
// an inode nothing can reach and then publishing a pointer naming a path that is gone.
//
// So the failure has to hold the sweep rather than pass through it.
func TestTheSweepDoesNotStartUntilTheLiveSetIsKnown(t *testing.T) {
	worker := executionworkertypes.NewMockWorker(gomock.NewController(t))
	worker.EXPECT().
		List(gomock.Any(), gomock.Any()).
		Return(nil, errors.New("the api server is unreachable")).
		AnyTimes()

	// Cancelled while it is still waiting, which is what a handover looks like: it
	// reports that the live set was never established, and the caller does not sweep.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	assert.False(t, awaitStepCacheLeases(ctx, worker, t.TempDir(), &liveInboxes{}, time.Minute),
		"nothing may be swept while it is unknown which executions are running")
}

// And it keeps trying rather than giving up, because giving up would leave the shared
// volume filling with no way back short of restarting the agent.
func TestTheSweepStartsOnceTheLiveSetCanBeRead(t *testing.T) {
	root := t.TempDir()
	inbox := volume.InboxFor("exec-1")
	require.NoError(t, os.MkdirAll(filepath.Join(root, filepath.FromSlash(inbox)), volume.SharedDirMode))

	worker := executionworkertypes.NewMockWorker(gomock.NewController(t))
	gomock.InOrder(
		worker.EXPECT().
			List(gomock.Any(), gomock.Any()).
			Return(nil, errors.New("the api server is unreachable")),
		worker.EXPECT().
			List(gomock.Any(), gomock.Any()).
			Return([]executionworkertypes.ListResultItem{}, nil),
	)

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	assert.True(t, awaitStepCacheLeases(ctx, worker, root, &liveInboxes{}, time.Millisecond),
		"a listing that recovers has to let the sweep start")
}

func TestStepCacheRetention(t *testing.T) {
	const day = 24 * time.Hour
	tests := map[string]struct {
		retention, cache, bucket int
		want                     time.Duration
	}{
		"as configured when nothing expires a pointer": {
			retention: 3,
			want:      3*day + stepCachePublicationGrace,
		},
		"as configured when it outlives the pointer": {
			retention: 30, cache: 7,
			want: 30*day + stepCachePublicationGrace,
		},
		"raised to how long the pointer may be served": {
			retention: 7, cache: 7,
			want: 7*day + stepCacheLifecycleMargin + stepCachePublicationGrace,
		},
		"raised for the bucket-wide rule too": {
			retention: 7, bucket: 20,
			want: 20*day + stepCacheLifecycleMargin + stepCachePublicationGrace,
		},
		"the default when it would disable the sweep": {
			retention: 0,
			want:      defaultStepCacheRetention + stepCachePublicationGrace,
		},
		"the default when it is negative": {
			retention: -1,
			want:      defaultStepCacheRetention + stepCachePublicationGrace,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.TestkubeStepCacheVolumeRetentionDays = tt.retention
			cfg.StorageCacheExpiration = tt.cache
			cfg.StorageExpiration = tt.bucket
			assert.Equal(t, tt.want, stepCacheRetention(cfg))
		})
	}
}

// makeInbox creates the inbox of an execution, last written to at the given time.
func makeInbox(t *testing.T, root, execution string, modified time.Time) string {
	t.Helper()
	dir := filepath.Join(root, filepath.FromSlash(volume.InboxFor(execution)))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "entry"), volume.SharedDirMode))
	require.NoError(t, os.Chtimes(dir, modified, modified))
	return dir
}

func runningExecution(id, rootID string) executionworkertypes.ListResultItem {
	return executionworkertypes.ListResultItem{
		Resource: testworkflowconfig.ResourceConfig{Id: id, RootId: rootID},
	}
}

func TestStepCacheLeaderTasks(t *testing.T) {
	cfg := &config.Config{}
	assert.Empty(t, stepCacheLeaderTasks(cfg, nil), "there is nothing to sweep without a volume")

	cfg.TestkubeStepCacheVolumeClaim = "shared-cache"
	tasks := stepCacheLeaderTasks(cfg, nil)
	require.Len(t, tasks, 1)
	assert.Equal(t, "step-cache-volume-sweeper", tasks[0].Name)
}

func TestStepCacheSweepTaskKeepsRunningExecutionsAndRemovesExpiredOnes(t *testing.T) {
	root := t.TempDir()
	longAgo := time.Now().Add(-365 * 24 * time.Hour)
	running := makeInbox(t, root, "running", longAgo)
	finished := makeInbox(t, root, "finished", longAgo)

	worker := executionworkertypes.NewMockWorker(gomock.NewController(t))
	worker.EXPECT().
		List(gomock.Any(), gomock.Any()).
		Return([]executionworkertypes.ListResultItem{runningExecution("running", "running")}, nil)

	cfg := &config.Config{}
	cfg.TestkubeStepCacheVolumeMountPath = root
	cfg.TestkubeStepCacheVolumeRetentionDays = 1
	cfg.TestkubeStepCacheVolumeSweepInterval = time.Hour

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	task := stepCacheSweepTask(cfg, worker)
	go func() { done <- task.Start(ctx) }()

	require.Eventually(t, func() bool {
		_, err := os.Stat(finished)
		return os.IsNotExist(err)
	}, 10*time.Second, 5*time.Millisecond, "an expired inbox has to be removed")
	cancel()
	require.NoError(t, <-done, "losing leadership is not a failure")
	assert.DirExists(t, running)
}

func TestStepCacheSweepTaskSweepsNothingWhenItNeverLearnsWhatIsRunning(t *testing.T) {
	root := t.TempDir()
	inbox := makeInbox(t, root, "unknown", time.Now().Add(-365*24*time.Hour))

	worker := executionworkertypes.NewMockWorker(gomock.NewController(t))
	worker.EXPECT().
		List(gomock.Any(), gomock.Any()).
		Return(nil, errors.New("the api server is unreachable"))

	cfg := &config.Config{}
	cfg.TestkubeStepCacheVolumeMountPath = root
	cfg.TestkubeStepCacheVolumeRetentionDays = 1

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.NoError(t, stepCacheSweepTask(cfg, worker).Start(ctx))
	assert.DirExists(t, inbox)
}

func TestRefreshStepCacheLeases(t *testing.T) {
	root := t.TempDir()
	parent := makeInbox(t, root, "parent", time.Now())

	// The lease of this one cannot be written: a file stands where its inbox should be.
	broken := filepath.Join(root, filepath.FromSlash(volume.InboxFor("broken")))
	require.NoError(t, os.WriteFile(broken, nil, 0o600))

	worker := executionworkertypes.NewMockWorker(gomock.NewController(t))
	worker.EXPECT().List(gomock.Any(), gomock.Any()).Return([]executionworkertypes.ListResultItem{
		runningExecution("", ""),
		runningExecution("broken", ""),
		runningExecution("worker-1", "parent"),
		runningExecution("worker-2", "parent"),
		runningExecution("no-inbox", ""),
	}, nil)

	live := &liveInboxes{}
	require.NoError(t, refreshStepCacheLeases(context.Background(), worker, root, live),
		"one inbox that cannot be renewed must not hold the sweep")

	assert.FileExists(t, filepath.Join(parent, volume.LeaseName))
	assert.True(t, live.contains("parent"))
	assert.True(t, live.contains("broken"), "an inbox whose lease failed is what the live set covers")
	assert.False(t, live.contains("worker-1"), "a worker shares the inbox of its root")
	assert.False(t, live.contains(""))
}
