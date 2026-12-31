package controlplane

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/cloud"
	"github.com/kubeshop/testkube/pkg/executioncache"
	"github.com/kubeshop/testkube/pkg/log"
	"github.com/kubeshop/testkube/pkg/repository/testworkflow"
	"github.com/kubeshop/testkube/pkg/storage"
	"github.com/kubeshop/testkube/pkg/storage/minio"
)

const (
	cacheTestEnv      = "env-1"
	cacheTestWorkflow = "wf-a"
	cacheTestBucket   = "artifacts"
)

func newCacheServer(t *testing.T) (*Server, *storage.MockClient, *testworkflow.MockRepository) {
	t.Helper()
	ctrl := gomock.NewController(t)
	storageClient := storage.NewMockClient(ctrl)
	repository := testworkflow.NewMockRepository(ctrl)
	return &Server{
		storageClient:     storageClient,
		resultsRepository: repository,
		cfg:               Config{StorageBucket: cacheTestBucket, Logger: log.DefaultLogger},
		envID:             cacheTestEnv,
	}, storageClient, repository
}

// expectExecution makes the repository answer with a running execution of the named
// workflow, which is what the handlers derive the cache scope from.
func expectExecution(repository *testworkflow.MockRepository, workflowName string) {
	repository.EXPECT().Get(gomock.Any(), "exec-1").Return(testkube.TestWorkflowExecution{
		Id:       "exec-1",
		Workflow: &testkube.TestWorkflow{Name: workflowName},
	}, nil).AnyTimes()
}

// cacheObject is where an entry for the given key belongs, computed the same way the
// agent and the commercial control plane compute it.
func cacheObject(scope executioncache.Scope, key string) string {
	return executioncache.ObjectName(cacheTestEnv, cacheTestWorkflow, scope, executioncache.BaseNamespace, key, executioncache.FormatGzip)
}

func cacheZstdObject(key string) string {
	return executioncache.ObjectName(cacheTestEnv, cacheTestWorkflow, executioncache.ScopeWorkflow, executioncache.BaseNamespace, key, executioncache.FormatZstd)
}

// expectExactProbe mirrors the handler's direct lookup of the exact key.
//
// It asks for the one object directly rather than looking for it among the restore
// keys' candidates, so the key a workflow actually asked for is answered by a single
// lookup and never depends on a search. Passing no entries makes the probe a miss, and
// the restore keys below are then what answer.
func expectExactProbe(storageClient *storage.MockClient, objectName string, entries ...storage.ObjectInfo) {
	storageClient.EXPECT().
		ListObjectsFromBucket(gomock.Any(), cacheTestBucket, objectName, 1).
		Return(entries, nil)
}

// expectScopeListing mirrors the stream of everything under a restore key's prefix, which
// is what that key's candidate is chosen from.
//
// Unbounded on purpose: a store lists lexically while the choice is made on recency, so
// any cap could hide the newest entry behind ones that merely sort earlier.
func expectScopeListing(storageClient *storage.MockClient, entries []storage.ObjectInfo, err error) *gomock.Call {
	return storageClient.EXPECT().
		StreamObjectsFromBucket(gomock.Any(), cacheTestBucket, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, visit func(storage.ObjectInfo) error) error {
			if err != nil {
				return err
			}
			for _, entry := range entries {
				if visitErr := visit(entry); visitErr != nil {
					return visitErr
				}
			}
			return nil
		})
}

func TestGetExecutionCachePresigned(t *testing.T) {
	t.Run("exact hit is signed at the key that was asked for", func(t *testing.T) {
		server, storageClient, repository := newCacheServer(t)
		expectExecution(repository, cacheTestWorkflow)

		wanted := cacheObject(executioncache.ScopeWorkflow, "npm-abc")
		// The probe answers, so the scope is never listed at all.
		expectExactProbe(storageClient, wanted, storage.ObjectInfo{Key: wanted, Size: 42, LastModified: time.Now()})
		storageClient.EXPECT().
			StreamObjectsFromBucket(gomock.Any(), cacheTestBucket, gomock.Any(), gomock.Any()).
			Times(0)
		storageClient.EXPECT().
			PresignDownloadFileFromBucket(gomock.Any(), cacheTestBucket, "", wanted, CachePresignedURLExpiration).
			Return("https://storage/entry", nil)

		res, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
			Id: "exec-1", Key: "npm-abc",
		})

		require.NoError(t, err)
		assert.True(t, res.Hit)
		assert.True(t, res.Exact)
		assert.Equal(t, "npm-abc", res.MatchedKey, "the key is reported as the author wrote it, not encoded")
		assert.Equal(t, "https://storage/entry", res.Url)
		assert.EqualValues(t, 42, res.Size)
	})

	t.Run("restore key falls back to the newest match", func(t *testing.T) {
		server, storageClient, repository := newCacheServer(t)
		expectExecution(repository, cacheTestWorkflow)

		older := cacheObject(executioncache.ScopeWorkflow, "npm-old")
		newer := cacheObject(executioncache.ScopeWorkflow, "npm-new")
		expectExactProbe(storageClient, cacheObject(executioncache.ScopeWorkflow, "npm-absent"))
		expectScopeListing(storageClient, []storage.ObjectInfo{
			{Key: older, LastModified: time.Now().Add(-time.Hour)},
			{Key: newer, LastModified: time.Now()},
		}, nil)
		storageClient.EXPECT().
			PresignDownloadFileFromBucket(gomock.Any(), cacheTestBucket, "", newer, CachePresignedURLExpiration).
			Return("https://storage/newer", nil)

		res, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
			Id: "exec-1", Key: "npm-absent", RestoreKeys: []string{"npm-"},
		})

		require.NoError(t, err)
		assert.True(t, res.Hit)
		assert.False(t, res.Exact, "a fallback must be reported as inexact so the step still saves its own key")
		assert.Equal(t, "npm-new", res.MatchedKey)
	})

	t.Run("an empty restore key is ignored rather than matching the whole scope", func(t *testing.T) {
		server, storageClient, repository := newCacheServer(t)
		expectExecution(repository, cacheTestWorkflow)

		expectExactProbe(storageClient, cacheObject(executioncache.ScopeWorkflow, "npm-absent"))
		// With the only restore key dropped there is no prefix left to search, so
		// nothing is listed at all - which is a stronger statement of the same claim.
		storageClient.EXPECT().
			StreamObjectsFromBucket(gomock.Any(), cacheTestBucket, gomock.Any(), gomock.Any()).
			Times(0)

		res, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
			Id: "exec-1", Key: "npm-absent", RestoreKeys: []string{""},
		})

		require.NoError(t, err)
		assert.False(t, res.Hit)
	})

	t.Run("a miss is an empty response, not an error", func(t *testing.T) {
		server, storageClient, repository := newCacheServer(t)
		expectExecution(repository, cacheTestWorkflow)

		expectExactProbe(storageClient, cacheObject(executioncache.ScopeWorkflow, "npm-abc"))

		res, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
			Id: "exec-1", Key: "npm-abc",
		})

		require.NoError(t, err)
		assert.False(t, res.Hit)
		assert.Empty(t, res.Url)
	})

	t.Run("a bucket that does not exist yet is a miss", func(t *testing.T) {
		// A cold cache is the normal first state, so it must not surface as a fault.
		server, storageClient, repository := newCacheServer(t)
		expectExecution(repository, cacheTestWorkflow)

		// Both lookups meet the missing bucket, and neither may surface as a fault.
		storageClient.EXPECT().
			ListObjectsFromBucket(gomock.Any(), cacheTestBucket, gomock.Any(), 1).
			Return(nil, minio.ErrArtifactsNotFound)
		expectScopeListing(storageClient, nil, minio.ErrArtifactsNotFound)

		res, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
			// A restore key, so that the prefix listing is reached at all - without one
			// the exact probe is the only lookup there is.
			Id: "exec-1", Key: "npm-abc", RestoreKeys: []string{"npm-"},
		})

		require.NoError(t, err)
		assert.False(t, res.Hit)
	})

	// The scope is what the whole feature's isolation rests on, so assert the paths
	// rather than trusting them.
	t.Run("the environment scope reaches a different place from the workflow scope", func(t *testing.T) {
		server, storageClient, repository := newCacheServer(t)
		expectExecution(repository, cacheTestWorkflow)

		var listed string
		expectExactProbe(storageClient, cacheObject(executioncache.ScopeEnvironment, "npm-abc"))
		storageClient.EXPECT().
			StreamObjectsFromBucket(gomock.Any(), cacheTestBucket, gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _, prefix string, _ func(storage.ObjectInfo) error) error {
				listed = prefix
				return nil
			})

		_, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
			Id:          "exec-1",
			Key:         "npm-abc",
			RestoreKeys: []string{"npm-"},
			Scope:       cloud.ExecutionCacheScope_EXECUTION_CACHE_SCOPE_ENVIRONMENT,
		})

		require.NoError(t, err)
		assert.Contains(t, listed, "/e", "an environment-scoped lookup must not read a workflow's folder")
		assert.NotContains(t, listed, cacheTestWorkflow,
			"the workflow name must not appear in a shared scope")
	})

	t.Run("a hostile key never reaches storage", func(t *testing.T) {
		// The strongest form of the confinement claim: an over-long or empty key is
		// refused before any object name is derived from it at all.
		for _, key := range []string{"", string(make([]byte, executioncache.MaxKeyBytes+1))} {
			server, _, repository := newCacheServer(t)
			repository.EXPECT().Get(gomock.Any(), gomock.Any()).Times(0)

			_, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
				Id: "exec-1", Key: key,
			})

			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
		}
	})

	t.Run("requires an execution id", func(t *testing.T) {
		server, _, _ := newCacheServer(t)
		_, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{Key: "k"})
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	t.Run("an unknown execution is refused", func(t *testing.T) {
		server, _, repository := newCacheServer(t)
		repository.EXPECT().Get(gomock.Any(), "exec-1").Return(testkube.TestWorkflowExecution{}, errors.New("nope"))

		_, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
			Id: "exec-1", Key: "npm-abc",
		})
		assert.Equal(t, codes.NotFound, status.Code(err))
	})

	t.Run("a finished execution is refused", func(t *testing.T) {
		// A cache write from a completed execution is either a bug or an attempt to
		// reach a scope the caller should no longer hold.
		server, _, repository := newCacheServer(t)
		finishedAt := time.Now()
		repository.EXPECT().Get(gomock.Any(), "exec-1").Return(testkube.TestWorkflowExecution{
			Id:       "exec-1",
			Workflow: &testkube.TestWorkflow{Name: cacheTestWorkflow},
			Result: &testkube.TestWorkflowResult{
				Status:     common.Ptr(testkube.PASSED_TestWorkflowStatus),
				FinishedAt: finishedAt,
			},
		}, nil)

		_, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
			Id: "exec-1", Key: "npm-abc",
		})
		assert.Equal(t, codes.FailedPrecondition, status.Code(err))
	})
}

func TestGetExecutionCachePresigned_Formats(t *testing.T) {
	gzipExact, zstdExact := cacheObject(executioncache.ScopeWorkflow, "npm-abc"), cacheZstdObject("npm-abc")
	gzipOld, zstdNew := cacheObject(executioncache.ScopeWorkflow, "npm-old"), cacheZstdObject("npm-new")
	acceptsZstd := []cloud.ExecutionCacheFormat{cloud.ExecutionCacheFormat_EXECUTION_CACHE_FORMAT_ZSTD}

	tests := []struct {
		name     string
		accepted []cloud.ExecutionCacheFormat
		stored   []string // oldest first
		want     string
		exact    bool
	}{
		{name: "an exact zstd entry goes to an agent that accepts it", accepted: acceptsZstd, stored: []string{gzipExact, zstdExact}, want: zstdExact, exact: true},
		{name: "an exact gzip entry goes to an agent that accepts zstd", accepted: acceptsZstd, stored: []string{gzipExact, zstdNew}, want: gzipExact, exact: true},
		{name: "an agent that names no format gets the exact gzip entry", stored: []string{gzipExact, zstdExact}, want: gzipExact, exact: true},
		{name: "a restore key finds a zstd entry for an agent that accepts it", accepted: acceptsZstd, stored: []string{gzipOld, zstdNew}, want: zstdNew},
		{name: "a restore key finds a newer gzip entry before a zstd entry", accepted: acceptsZstd, stored: []string{zstdNew, gzipOld}, want: gzipOld},
		{name: "a restore key finds an older gzip entry for an agent that names no format", stored: []string{gzipOld, zstdNew}, want: gzipOld},
		{name: "a scope with only zstd entries is a miss for an agent that names no format", stored: []string{zstdExact}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, storageClient, repository := newCacheServer(t)
			expectExecution(repository, cacheTestWorkflow)

			var objects []storage.ObjectInfo
			for i, key := range tt.stored {
				objects = append(objects, storage.ObjectInfo{Key: key, LastModified: time.Unix(int64(i), 0)})
			}
			storageClient.EXPECT().ListObjectsFromBucket(gomock.Any(), cacheTestBucket, gomock.Any(), 1).
				DoAndReturn(func(_ context.Context, _, name string, _ int) ([]storage.ObjectInfo, error) {
					for _, object := range objects {
						if object.Key == name {
							return []storage.ObjectInfo{object}, nil
						}
					}
					return nil, nil
				}).AnyTimes()
			storageClient.EXPECT().StreamObjectsFromBucket(gomock.Any(), cacheTestBucket, gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, _, prefix string, visit func(storage.ObjectInfo) error) error {
					for _, object := range objects {
						if strings.HasPrefix(object.Key, prefix) {
							if err := visit(object); err != nil {
								return err
							}
						}
					}
					return nil
				}).AnyTimes()
			storageClient.EXPECT().
				PresignDownloadFileFromBucket(gomock.Any(), cacheTestBucket, "", gomock.Any(), CachePresignedURLExpiration).
				DoAndReturn(func(_ context.Context, _, _, name string, _ time.Duration) (string, error) { return name, nil }).
				AnyTimes()

			res, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
				Id: "exec-1", Key: "npm-abc", RestoreKeys: []string{"npm-"}, AcceptedFormats: tt.accepted,
			})

			require.NoError(t, err)
			assert.Equal(t, tt.want, res.Url)
			assert.Equal(t, tt.exact, res.Exact)
		})
	}
}

func TestSaveExecutionCachePresigned_Formats(t *testing.T) {
	t.Run("a zstd archive gets a name of its own beside a gzip entry", func(t *testing.T) {
		server, storageClient, repository := newCacheServer(t)
		expectExecution(repository, cacheTestWorkflow)
		wanted := cacheZstdObject("npm-abc")
		expectExactProbe(storageClient, wanted)
		storageClient.EXPECT().
			PresignCreateFileToBucket(gomock.Any(), cacheTestBucket, "", wanted, CachePresignedURLExpiration).
			Return("https://storage/put", nil, nil)

		res, err := server.SaveExecutionCachePresigned(context.Background(), &cloud.SaveExecutionCachePresignedRequest{
			Id: "exec-1", Key: "npm-abc", Format: cloud.ExecutionCacheFormat_EXECUTION_CACHE_FORMAT_ZSTD,
		})

		require.NoError(t, err)
		assert.Equal(t, "https://storage/put", res.Url)
		assert.Equal(t, cloud.ExecutionCacheFormat_EXECUTION_CACHE_FORMAT_ZSTD, res.Format)
	})

	t.Run("an unknown format is refused before the storage", func(t *testing.T) {
		server, _, _ := newCacheServer(t)

		_, err := server.SaveExecutionCachePresigned(context.Background(), &cloud.SaveExecutionCachePresignedRequest{
			Id: "exec-1", Key: "npm-abc", Format: 99,
		})

		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})
}

func TestSaveExecutionCachePresigned(t *testing.T) {
	t.Run("grants an upload at the derived key", func(t *testing.T) {
		server, storageClient, repository := newCacheServer(t)
		expectExecution(repository, cacheTestWorkflow)

		wanted := cacheObject(executioncache.ScopeWorkflow, "npm-abc")
		storageClient.EXPECT().
			ListObjectsFromBucket(gomock.Any(), cacheTestBucket, wanted, 1).
			Return(nil, nil)
		storageClient.EXPECT().
			PresignCreateFileToBucket(gomock.Any(), cacheTestBucket, "", wanted, CachePresignedURLExpiration).
			Return("https://storage/put", map[string]string{"If-None-Match": "*"}, nil)

		res, err := server.SaveExecutionCachePresigned(context.Background(), &cloud.SaveExecutionCachePresignedRequest{
			Id: "exec-1", Key: "npm-abc", Size: 1024,
		})

		require.NoError(t, err)
		assert.Equal(t, "https://storage/put", res.Url)
		assert.False(t, res.AlreadyExists)
	})

	// Deduplication, not immutability: this skips the upload for a key that is already
	// there, but the lookup and the grant are two steps, so it cannot stop two
	// executions racing on the same key. See SaveExecutionCachePresigned.
	t.Run("an existing key is not granted a second write", func(t *testing.T) {
		server, storageClient, repository := newCacheServer(t)
		expectExecution(repository, cacheTestWorkflow)

		wanted := cacheObject(executioncache.ScopeWorkflow, "npm-abc")
		storageClient.EXPECT().
			ListObjectsFromBucket(gomock.Any(), cacheTestBucket, wanted, 1).
			Return([]storage.ObjectInfo{{Key: wanted}}, nil)
		storageClient.EXPECT().PresignCreateFileToBucket(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

		res, err := server.SaveExecutionCachePresigned(context.Background(), &cloud.SaveExecutionCachePresignedRequest{
			Id: "exec-1", Key: "npm-abc",
		})

		require.NoError(t, err)
		assert.True(t, res.AlreadyExists)
		assert.Empty(t, res.Url)
	})

	t.Run("a hostile key never reaches storage", func(t *testing.T) {
		server, _, repository := newCacheServer(t)
		repository.EXPECT().Get(gomock.Any(), gomock.Any()).Times(0)

		_, err := server.SaveExecutionCachePresigned(context.Background(), &cloud.SaveExecutionCachePresignedRequest{
			Id: "exec-1", Key: "",
		})
		assert.Equal(t, codes.InvalidArgument, status.Code(err))
	})
}

// TestCacheObjectNamesAreConfined pins that whatever a workflow puts in a key, the
// object name the handlers derive stays inside that workflow's own folder. The
// derivation lives in pkg/executioncache and is tested there too; this asserts the
// handlers actually use it.
func TestCacheObjectNamesAreConfined(t *testing.T) {
	for _, key := range []string{"../../e/shared", "a/b", "/abs", "..", "npm-你好"} {
		server, storageClient, repository := newCacheServer(t)
		expectExecution(repository, cacheTestWorkflow)

		scopePrefix := executioncache.ScopePrefix(cacheTestEnv, cacheTestWorkflow, executioncache.ScopeWorkflow, executioncache.BaseNamespace)
		storageClient.EXPECT().
			ListObjectsFromBucket(gomock.Any(), cacheTestBucket, gomock.Any(), 1).
			DoAndReturn(func(_ context.Context, _, objectName string, _ int) ([]storage.ObjectInfo, error) {
				assert.True(t, len(objectName) > len(scopePrefix) && objectName[:len(scopePrefix)] == scopePrefix,
					"key %q escaped its scope: %s", key, objectName)
				return nil, nil
			})
		storageClient.EXPECT().
			PresignCreateFileToBucket(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			Return("https://storage/put", nil, nil)

		_, err := server.SaveExecutionCachePresigned(context.Background(), &cloud.SaveExecutionCachePresignedRequest{
			Id: "exec-1", Key: key,
		})
		require.NoError(t, err)
	}
}

// TestSaveExecutionCachePresignedRejectsANegativeSize guards a value nothing acts on
// yet, which is the reason to reject it now: the size is what a quota would be enforced
// against, so once enforcement exists a negative one would compare below every limit.
func TestSaveExecutionCachePresignedRejectsANegativeSize(t *testing.T) {
	server, storageClient, repository := newCacheServer(t)
	// Refused before the execution is even looked up, let alone storage touched.
	repository.EXPECT().Get(gomock.Any(), gomock.Any()).Times(0)
	storageClient.EXPECT().ListObjectsFromBucket(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

	_, err := server.SaveExecutionCachePresigned(context.Background(), &cloud.SaveExecutionCachePresignedRequest{
		Id: "exec-1", Key: "npm-abc", Size: -1,
	})

	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	assert.Contains(t, err.Error(), "cannot be negative")
}

// TestSaveExecutionCachePresignedAcceptsAZeroSize: an empty cached directory is a
// legitimate thing to store, so zero is not the same as negative.
func TestSaveExecutionCachePresignedAcceptsAZeroSize(t *testing.T) {
	server, storageClient, repository := newCacheServer(t)
	expectExecution(repository, cacheTestWorkflow)

	wanted := cacheObject(executioncache.ScopeWorkflow, "npm-abc")
	storageClient.EXPECT().ListObjectsFromBucket(gomock.Any(), cacheTestBucket, wanted, 1).Return(nil, nil)
	storageClient.EXPECT().
		PresignCreateFileToBucket(gomock.Any(), cacheTestBucket, "", wanted, CachePresignedURLExpiration).
		Return("https://storage/put", map[string]string{"If-None-Match": "*"}, nil)

	res, err := server.SaveExecutionCachePresigned(context.Background(), &cloud.SaveExecutionCachePresignedRequest{
		Id: "exec-1", Key: "npm-abc", Size: 0,
	})

	require.NoError(t, err)
	assert.Equal(t, "https://storage/put", res.Url)
}

// TestSaveExecutionCachePresignedReturnsTheCondition is what makes a stored entry
// immutable rather than merely deduplicated.
//
// The grant must be a conditional write and must hand the agent the headers carrying
// that condition: they are covered by the signature, so an upload that omits them is
// rejected instead of becoming a plain overwrite, and of two executions racing on one
// key exactly one upload can be applied.
func TestSaveExecutionCachePresignedReturnsTheCondition(t *testing.T) {
	server, storageClient, repository := newCacheServer(t)
	expectExecution(repository, cacheTestWorkflow)

	wanted := cacheObject(executioncache.ScopeWorkflow, "npm-abc")
	storageClient.EXPECT().ListObjectsFromBucket(gomock.Any(), cacheTestBucket, wanted, 1).Return(nil, nil)
	// The unconditional presign must not be used for a cache entry at all.
	storageClient.EXPECT().PresignUploadFileToBucket(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
	storageClient.EXPECT().
		PresignCreateFileToBucket(gomock.Any(), cacheTestBucket, "", wanted, CachePresignedURLExpiration).
		Return("https://storage/put", map[string]string{"If-None-Match": "*"}, nil)

	res, err := server.SaveExecutionCachePresigned(context.Background(), &cloud.SaveExecutionCachePresignedRequest{
		Id: "exec-1", Key: "npm-abc", Size: 10,
	})

	require.NoError(t, err)
	assert.Equal(t, "https://storage/put", res.Url)
	assert.Equal(t, map[string]string{"If-None-Match": "*"}, res.RequiredHeaders,
		"the agent cannot satisfy a signed condition it was not told about")
}

// expectPullRequestExecution makes the repository answer with a running execution that
// the trigger recorded git metadata on, which is how a pull request's run is recognised.
//
// The config is written server-side when the execution is scheduled. That is the whole
// reason it can be trusted for this: the author of a pull request controls the code its
// run executes, so anything that travelled with the agent's request would let them pick
// the namespace they write into.
func expectPullRequestExecution(repository *testworkflow.MockRepository, prNumber string) {
	repository.EXPECT().Get(gomock.Any(), "exec-1").Return(testkube.TestWorkflowExecution{
		Id:       "exec-1",
		Workflow: &testkube.TestWorkflow{Name: cacheTestWorkflow},
		ConfigParams: map[string]testkube.TestWorkflowExecutionConfigValue{
			executioncache.ConfigKeyPRNumber: {Value: prNumber},
			executioncache.ConfigKeyPRURL:    {Value: cacheTestPRRepository + prNumber},
		},
	}, nil).AnyTimes()
}

// cacheTestPRRepository is where the pull request URL the trigger records points. The
// namespace is derived from it as well as from the number, because a number is unique
// only within the repository that issued it.
const cacheTestPRRepository = "https://github.com/acme/api/pull/"

func prCacheObject(prNumber string, scope executioncache.Scope, key string) string {
	return executioncache.ObjectName(cacheTestEnv, cacheTestWorkflow, scope,
		executioncache.PullRequestNamespace(cacheTestPRRepository+prNumber, prNumber), key, executioncache.FormatGzip)
}

// TestResolveNamespaces pins which runs are treated as a pull request's.
//
// Everything that is not one shares the base namespace - a push to any branch, a tag, a
// schedule, a manual run - so the ordinary case keeps a single cache rather than
// fragmenting into one per branch, which is what would quietly destroy the hit rate.
func TestResolveNamespaces(t *testing.T) {
	base := executioncache.BaseNamespace

	t.Run("a run with no git metadata is trusted", func(t *testing.T) {
		namespace, readOnly := executioncache.ResolveNamespaces(nil)
		assert.Equal(t, base, namespace)
		assert.Empty(t, readOnly, "a trusted run already writes the namespace it would fall back to")
	})

	t.Run("a push is trusted", func(t *testing.T) {
		namespace, readOnly := executioncache.ResolveNamespaces(map[string]testkube.TestWorkflowExecutionConfigValue{
			"TESTKUBE_GIT_BRANCH": {Value: "main"},
			"TESTKUBE_GIT_COMMIT": {Value: "abc123"},
		})
		assert.Equal(t, base, namespace)
		assert.Empty(t, readOnly)
	})

	t.Run("a pull request writes its own namespace and reads the base one", func(t *testing.T) {
		namespace, readOnly := executioncache.ResolveNamespaces(map[string]testkube.TestWorkflowExecutionConfigValue{
			executioncache.ConfigKeyPRNumber: {Value: "42"},
			// The repository too, because a number is unique only within one.
			executioncache.ConfigKeyPRURL: {Value: cacheTestPRRepository + "42"},
		})
		assert.Equal(t, executioncache.PullRequestNamespace(cacheTestPRRepository+"42", "42"), namespace)
		assert.Equal(t, base, readOnly)
	})

	t.Run("the head ref identifies it when no number was reported", func(t *testing.T) {
		namespace, _ := executioncache.ResolveNamespaces(map[string]testkube.TestWorkflowExecutionConfigValue{
			executioncache.ConfigKeyPRHeadRef: {Value: "feature/login"},
		})
		assert.Equal(t, executioncache.PullRequestNamespace("", "feature/login"), namespace)
	})

	t.Run("an empty value is not a pull request", func(t *testing.T) {
		namespace, readOnly := executioncache.ResolveNamespaces(map[string]testkube.TestWorkflowExecutionConfigValue{
			executioncache.ConfigKeyPRNumber:  {Value: ""},
			executioncache.ConfigKeyPRHeadRef: {Value: ""},
		})
		assert.Equal(t, base, namespace)
		assert.Empty(t, readOnly)
	})
}

// TestPullRequestCannotWriteWhereATrustedRunReads is the property the namespaces exist
// for, and the only one worth breaking the layout over.
//
// A pull request's run executes code its author wrote. Before this, everything a workflow
// had ever stored sat in one namespace, so that run could store an entry which a later
// run for the default branch restored through a restoreKeys prefix - and for a build
// cache, whose contents are trusted on a key match rather than verified, that is code
// that then runs.
func TestPullRequestCannotWriteWhereATrustedRunReads(t *testing.T) {
	t.Run("a pull request's save is granted in its own namespace", func(t *testing.T) {
		server, storageClient, repository := newCacheServer(t)
		expectPullRequestExecution(repository, "42")

		wanted := prCacheObject("42", executioncache.ScopeWorkflow, "npm-abc")
		require.NotEqual(t, wanted, cacheObject(executioncache.ScopeWorkflow, "npm-abc"),
			"the fixture has to differ from the base namespace or this asserts nothing")

		expectExactProbe(storageClient, wanted)
		storageClient.EXPECT().
			PresignCreateFileToBucket(gomock.Any(), cacheTestBucket, "", wanted, CachePresignedURLExpiration).
			Return("https://storage/put", map[string]string{"If-None-Match": "*"}, nil)

		res, err := server.SaveExecutionCachePresigned(context.Background(), &cloud.SaveExecutionCachePresignedRequest{
			Id: "exec-1", Key: "npm-abc", Size: 1024,
		})

		require.NoError(t, err)
		assert.Equal(t, "https://storage/put", res.Url)
	})

	t.Run("a trusted run never lists a pull request's namespace", func(t *testing.T) {
		server, storageClient, repository := newCacheServer(t)
		expectExecution(repository, cacheTestWorkflow)

		basePrefix := executioncache.ObjectNamePrefix(cacheTestEnv, cacheTestWorkflow,
			executioncache.ScopeWorkflow, executioncache.BaseNamespace, "npm-", executioncache.FormatGzip)
		require.Contains(t, basePrefix, "/"+executioncache.BaseNamespace+"/",
			"the restore key is searched under the base namespace, not across the scope")

		expectExactProbe(storageClient, cacheObject(executioncache.ScopeWorkflow, "npm-abc"))
		// The listing is rooted inside the base namespace, so a restore key however
		// broad cannot reach an entry a pull request stored.
		storageClient.EXPECT().
			StreamObjectsFromBucket(gomock.Any(), cacheTestBucket, basePrefix, gomock.Any()).
			Return(nil)

		res, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
			Id: "exec-1", Key: "npm-abc", RestoreKeys: []string{"npm-", ""},
		})

		require.NoError(t, err)
		assert.False(t, res.Hit)
	})
}

// TestPullRequestFallsBackToTheBaseNamespace covers the half that keeps the feature worth
// having: a pull request starts from what the default branch already built, rather than
// from nothing, and still cannot change what the default branch will later restore.
func TestPullRequestFallsBackToTheBaseNamespace(t *testing.T) {
	t.Run("its own namespace is consulted first", func(t *testing.T) {
		server, storageClient, repository := newCacheServer(t)
		expectPullRequestExecution(repository, "42")

		own := prCacheObject("42", executioncache.ScopeWorkflow, "npm-abc")
		expectExactProbe(storageClient, own, storage.ObjectInfo{Key: own, Size: 7, LastModified: time.Now()})
		storageClient.EXPECT().
			PresignDownloadFileFromBucket(gomock.Any(), cacheTestBucket, "", own, CachePresignedURLExpiration).
			Return("https://storage/own", nil)

		res, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
			Id: "exec-1", Key: "npm-abc",
		})

		require.NoError(t, err)
		assert.True(t, res.Hit)
		assert.Equal(t, "https://storage/own", res.Url, "its own entry wins over the base one, being fresher")
	})

	t.Run("the base namespace answers when its own holds nothing", func(t *testing.T) {
		server, storageClient, repository := newCacheServer(t)
		expectPullRequestExecution(repository, "42")

		own := prCacheObject("42", executioncache.ScopeWorkflow, "npm-abc")
		base := cacheObject(executioncache.ScopeWorkflow, "npm-abc")

		ownPrefix := executioncache.ObjectNamePrefix(cacheTestEnv, cacheTestWorkflow,
			executioncache.ScopeWorkflow,
			executioncache.PullRequestNamespace(cacheTestPRRepository+"42", "42"), "npm-", executioncache.FormatGzip)

		// Its own namespace: nothing, either exactly or by prefix.
		expectExactProbe(storageClient, own)
		storageClient.EXPECT().
			StreamObjectsFromBucket(gomock.Any(), cacheTestBucket, ownPrefix, gomock.Any()).
			Return(nil)

		// Then the base one, which has it.
		expectExactProbe(storageClient, base, storage.ObjectInfo{Key: base, Size: 9, LastModified: time.Now()})
		storageClient.EXPECT().
			PresignDownloadFileFromBucket(gomock.Any(), cacheTestBucket, "", base, CachePresignedURLExpiration).
			Return("https://storage/base", nil)

		res, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
			Id: "exec-1", Key: "npm-abc", RestoreKeys: []string{"npm-"},
		})

		require.NoError(t, err)
		assert.True(t, res.Hit)
		assert.Equal(t, "https://storage/base", res.Url)
	})

	t.Run("a trusted run has nothing to fall back to", func(t *testing.T) {
		scope := cacheScope{namespace: executioncache.BaseNamespace}
		_, ok := scope.readOnly()
		assert.False(t, ok, "a trusted run already writes the namespace it would read")
	})
}

// TestRestoreListsUnderEachKeyRatherThanTheScope pins where a restore looks.
//
// The candidate limit applies to each listing, and a store returns that page in lexical
// order. Listing the whole scope and filtering afterwards therefore spent the entire
// budget on keys that could not match, and in a scope with many entries the matches sat
// past the end of the page - surfacing as a miss, or as an older entry winning over a
// newer one that was never listed at all. Entries are immutable and leave only on expiry,
// so a busy scope reaches that size as a matter of course.
func TestRestoreListsUnderEachKeyRatherThanTheScope(t *testing.T) {
	t.Run("one listing per restore key, rooted at that key", func(t *testing.T) {
		server, storageClient, repository := newCacheServer(t)
		expectExecution(repository, cacheTestWorkflow)

		scopePrefix := executioncache.ScopePrefix(cacheTestEnv, cacheTestWorkflow,
			executioncache.ScopeWorkflow, executioncache.BaseNamespace) + "/"
		npm := executioncache.ObjectNamePrefix(cacheTestEnv, cacheTestWorkflow,
			executioncache.ScopeWorkflow, executioncache.BaseNamespace, "npm-", executioncache.FormatGzip)
		yarn := executioncache.ObjectNamePrefix(cacheTestEnv, cacheTestWorkflow,
			executioncache.ScopeWorkflow, executioncache.BaseNamespace, "yarn-", executioncache.FormatGzip)
		require.NotEqual(t, scopePrefix, npm, "the fixture asserts nothing if these are the same")

		var listed []string
		expectExactProbe(storageClient, cacheObject(executioncache.ScopeWorkflow, "npm-abc"))
		storageClient.EXPECT().
			StreamObjectsFromBucket(gomock.Any(), cacheTestBucket, gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, _, prefix string, _ func(storage.ObjectInfo) error) error {
				listed = append(listed, prefix)
				return nil
			}).Times(2)

		_, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
			Id: "exec-1", Key: "npm-abc", RestoreKeys: []string{"npm-", "yarn-"},
		})

		require.NoError(t, err)
		assert.ElementsMatch(t, []string{npm, yarn}, listed)
		assert.NotContains(t, listed, scopePrefix,
			"listing the scope spends the candidate limit on keys that cannot match")
	})

	t.Run("a later restore key is never read once an earlier one matches", func(t *testing.T) {
		// The declared order is the author saying which fallback they prefer, so the
		// first key with any match wins even when a later one holds something newer.
		// Streaming each key separately is what makes that observable: the second
		// prefix is not merely ignored, it is never asked for - which also means the
		// same object arriving under two nested keys can no longer compete with itself.
		server, storageClient, repository := newCacheServer(t)
		expectExecution(repository, cacheTestWorkflow)

		shared := cacheObject(executioncache.ScopeWorkflow, "npm-v3-abc")
		narrow := executioncache.ObjectNamePrefix(cacheTestEnv, cacheTestWorkflow,
			executioncache.ScopeWorkflow, executioncache.BaseNamespace, "npm-v3-", executioncache.FormatGzip)

		expectExactProbe(storageClient, cacheObject(executioncache.ScopeWorkflow, "npm-absent"))
		storageClient.EXPECT().
			StreamObjectsFromBucket(gomock.Any(), cacheTestBucket, narrow, gomock.Any()).
			DoAndReturn(func(_ context.Context, _, _ string, visit func(storage.ObjectInfo) error) error {
				return visit(storage.ObjectInfo{Key: shared, LastModified: time.Now()})
			}).Times(1)
		storageClient.EXPECT().
			PresignDownloadFileFromBucket(gomock.Any(), cacheTestBucket, "", shared, CachePresignedURLExpiration).
			Return("https://storage/shared", nil)

		res, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
			Id: "exec-1", Key: "npm-absent", RestoreKeys: []string{"npm-v3-", "npm-"},
		})

		require.NoError(t, err)
		assert.True(t, res.Hit)
		assert.Equal(t, "npm-v3-abc", res.MatchedKey)
	})
}

// TestRestoreIsNotBoundedByAPage is the property the streaming lookup exists for.
//
// A store lists lexically; this policy selects on recency. Any cap on the listing could
// therefore hide the newest entry behind entries that merely sort before it, and the
// restore would resolve to an older dependency set rather than miss - silently, and for
// every run until the entry expired. Cache entries are immutable and have no cardinality
// limit, so a prefix reaches any fixed cap in the ordinary course of things.
func TestRestoreIsNotBoundedByAPage(t *testing.T) {
	server, storageClient, repository := newCacheServer(t)
	expectExecution(repository, cacheTestWorkflow)

	// Far more than any page the old lookup would have taken, with the newest entry
	// sorting last so that a cap of any size would miss it.
	const count = 5000
	newest := cacheObject(executioncache.ScopeWorkflow, "npm-zzzz-newest")

	expectExactProbe(storageClient, cacheObject(executioncache.ScopeWorkflow, "npm-absent"))
	storageClient.EXPECT().
		StreamObjectsFromBucket(gomock.Any(), cacheTestBucket, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, visit func(storage.ObjectInfo) error) error {
			base := time.Now().Add(-24 * time.Hour)
			for i := 0; i < count; i++ {
				// Older, and sorting before the newest one.
				if err := visit(storage.ObjectInfo{
					Key:          cacheObject(executioncache.ScopeWorkflow, "npm-aaaa-"+strconv.Itoa(i)),
					LastModified: base.Add(time.Duration(i) * time.Second),
				}); err != nil {
					return err
				}
			}
			return visit(storage.ObjectInfo{Key: newest, LastModified: time.Now()})
		})
	storageClient.EXPECT().
		PresignDownloadFileFromBucket(gomock.Any(), cacheTestBucket, "", newest, CachePresignedURLExpiration).
		Return("https://storage/newest", nil)

	res, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
		Id: "exec-1", Key: "npm-absent", RestoreKeys: []string{"npm-"},
	})

	require.NoError(t, err)
	require.True(t, res.Hit)
	assert.Equal(t, "npm-zzzz-newest", res.MatchedKey,
		"the newest entry has to win however far into the listing it appears")
}

// TestRestoreRefusesAnOverlyBroadKey covers the bound on the reading.
//
// A restore must not be able to scan an unbounded number of objects, so the stream stops
// at MaxRestoreCandidates. It must not answer from what it managed to read either: the
// store lists lexically and the choice is on recency, so the best of a truncated run is
// not the best of the prefix. A miss costs a reinstall; a wrong hit costs a build against
// dependencies nobody asked for, and it lasts until that entry expires.
func TestRestoreRefusesAnOverlyBroadKey(t *testing.T) {
	server, storageClient, repository := newCacheServer(t)
	expectExecution(repository, cacheTestWorkflow)

	// The newest entry sorts last, so a truncated read would answer with an older one.
	newest := cacheObject(executioncache.ScopeWorkflow, "npm-zzzz")

	var offered int
	expectExactProbe(storageClient, cacheObject(executioncache.ScopeWorkflow, "npm-absent"))
	storageClient.EXPECT().
		StreamObjectsFromBucket(gomock.Any(), cacheTestBucket, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, visit func(storage.ObjectInfo) error) error {
			base := time.Now().Add(-24 * time.Hour)
			for i := 0; i < executioncache.MaxRestoreCandidates+1000; i++ {
				offered++
				if err := visit(storage.ObjectInfo{
					Key:          cacheObject(executioncache.ScopeWorkflow, "npm-aaaa-"+strconv.Itoa(i)),
					LastModified: base,
				}); err != nil {
					return err
				}
			}
			return visit(storage.ObjectInfo{Key: newest, LastModified: time.Now()})
		})
	// Nothing is signed: there is no answer to sign.
	storageClient.EXPECT().
		PresignDownloadFileFromBucket(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Times(0)

	res, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
		Id: "exec-1", Key: "npm-absent", RestoreKeys: []string{"npm-"},
	})

	require.NoError(t, err, "an over-broad key is a miss, not a failed restore")
	assert.False(t, res.Hit, "a truncated read must not be answered from")
	assert.LessOrEqual(t, offered, executioncache.MaxRestoreCandidates+1,
		"the listing has to stop at the cap rather than run to the end")
}

// TestRestoreRefusesTooManyRestoreKeys keeps one request from becoming any number of
// listings.
//
// Each restore key is listed separately, and a pull request repeats the whole lookup in
// the base namespace, so the work this request costs the store is set by a field the
// agent fills in. The schema already bounds it at ten; without this the bound applies
// only to workflows a cluster validated, not to what actually arrives over the wire.
//
// The mocks carry no expectations on purpose: the refusal has to come before the
// execution is read and before any listing, so any call at all fails this test.
func TestRestoreRefusesTooManyRestoreKeys(t *testing.T) {
	server, _, _ := newCacheServer(t)

	restoreKeys := make([]string, executioncache.MaxRestoreKeys+1)
	for i := range restoreKeys {
		restoreKeys[i] = "npm-" + strconv.Itoa(i)
	}

	res, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
		Id: "exec-1", Key: "npm-absent", RestoreKeys: restoreKeys,
	})

	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	assert.Nil(t, res)
}

// TestRestoreAcceptsTheFullAllowanceOfRestoreKeys is the other half of the bound: the
// limit is the schema's, so a workflow declaring the most it may must still be served.
func TestRestoreAcceptsTheFullAllowanceOfRestoreKeys(t *testing.T) {
	server, storageClient, repository := newCacheServer(t)
	expectExecution(repository, cacheTestWorkflow)

	restoreKeys := make([]string, executioncache.MaxRestoreKeys)
	for i := range restoreKeys {
		restoreKeys[i] = "npm-" + strconv.Itoa(i)
	}

	expectExactProbe(storageClient, cacheObject(executioncache.ScopeWorkflow, "npm-absent"))
	// One listing per key, all of them empty.
	storageClient.EXPECT().
		StreamObjectsFromBucket(gomock.Any(), cacheTestBucket, gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _, _ string, _ func(storage.ObjectInfo) error) error {
			return nil
		}).
		Times(executioncache.MaxRestoreKeys)

	res, err := server.GetExecutionCachePresigned(context.Background(), &cloud.GetExecutionCachePresignedRequest{
		Id: "exec-1", Key: "npm-absent", RestoreKeys: restoreKeys,
	})

	require.NoError(t, err, "the largest list the schema admits is not too large to answer")
	assert.False(t, res.Hit)
}
