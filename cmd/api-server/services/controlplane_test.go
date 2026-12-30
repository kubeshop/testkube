package services

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/kubeshop/testkube/internal/config"
	domainstorage "github.com/kubeshop/testkube/pkg/storage"
)

func TestBuildBuckets(t *testing.T) {
	artifacts := bucketSpec{name: "testkube-artifacts", label: "storage"}
	logs := bucketSpec{name: "testkube-logs", label: "logs"}

	tests := []struct {
		name             string
		artifactsStorage string
		logsStorage      string
		want             []bucketSpec
	}{
		{name: "both storages enabled", want: []bucketSpec{artifacts, logs}},
		{name: "artifacts storage disabled", artifactsStorage: "none", want: []bucketSpec{logs}},
		{name: "logs storage disabled", logsStorage: "none", want: []bucketSpec{artifacts}},
		{name: "both storages disabled", artifactsStorage: "none", logsStorage: "none"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.ArtifactsStorage = tt.artifactsStorage
			cfg.LogsStorage = tt.logsStorage
			cfg.StorageBucket = artifacts.name
			cfg.LogsBucket = logs.name

			assert.Equal(t, tt.want, buildBuckets(cfg))
		})
	}
}

// TestEnsureBucketsWithRetry_NoBuckets confirms that when both ARTIFACTS_STORAGE=none and
// LOGS_STORAGE=none produce an empty bucket list, ensureBucketsWithRetry makes no
// storage calls whatsoever.
func TestEnsureBucketsWithRetry_NoBuckets(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	// No BucketExists or CreateBucket calls are expected.
	mockClient := domainstorage.NewMockClient(ctrl)

	cfg := &config.Config{}
	cfg.ArtifactsStorage = "none"
	cfg.LogsStorage = "none"
	cfg.StorageBucket = "testkube-artifacts"
	cfg.LogsBucket = "testkube-logs"

	buckets := buildBuckets(cfg)
	assert.Empty(t, buckets)

	ctx := context.Background()
	ensureBucketsWithRetry(ctx, mockClient, buckets)
}

// TestEnsureBucketsWithRetry_BucketAlreadyExists verifies that when a bucket
// already exists, CreateBucket is not called.
func TestEnsureBucketsWithRetry_BucketAlreadyExists(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := domainstorage.NewMockClient(ctrl)
	mockClient.EXPECT().BucketExists(gomock.Any(), "my-bucket").Return(true, nil)

	ctx := context.Background()
	ensureBucketsWithRetry(ctx, mockClient, []bucketSpec{{name: "my-bucket", label: "storage"}})
}

// TestEnsureBucketsWithRetry_CreatesBucket verifies that CreateBucket is called
// when the bucket does not yet exist.
func TestEnsureBucketsWithRetry_CreatesBucket(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockClient := domainstorage.NewMockClient(ctrl)
	mockClient.EXPECT().BucketExists(gomock.Any(), "my-bucket").Return(false, nil)
	mockClient.EXPECT().CreateBucket(gomock.Any(), "my-bucket").Return(nil)

	ctx := context.Background()
	ensureBucketsWithRetry(ctx, mockClient, []bucketSpec{{name: "my-bucket", label: "storage"}})
}

// TestEnsureBucketsWithRetry_ContextCancelled verifies that the retry loop
// stops when the context is cancelled.
func TestEnsureBucketsWithRetry_ContextCancelled(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	ctx, cancel := context.WithCancel(context.Background())

	mockClient := domainstorage.NewMockClient(ctrl)
	mockClient.EXPECT().BucketExists(gomock.Any(), "my-bucket").
		DoAndReturn(func(_ context.Context, _ string) (bool, error) {
			cancel() // cancel the context on first attempt
			return false, errors.New("connection refused")
		})

	ensureBucketsWithRetry(ctx, mockClient, []bucketSpec{{name: "my-bucket", label: "storage"}})
}

func TestCheckDatabaseConfig(t *testing.T) {
	const (
		mongoDSN    = "mongodb://testkube-mongodb:27017"
		postgresDSN = "postgres://testkube-postgresql:5432/backend"
	)
	tests := []struct {
		name         string
		mongo        string
		postgres     string
		ignoresMongo bool
		err          error
	}{
		{name: "PostgreSQL only", postgres: postgresDSN},
		{name: "both, MongoDB ignored", mongo: mongoDSN, postgres: postgresDSN, ignoresMongo: true},
		{name: "MongoDB only is refused", mongo: mongoDSN, err: errMongoUnsupported},
		{name: "neither", err: errNoDatabase},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{}
			cfg.APIMongoDSN = tt.mongo
			cfg.APIPostgresDSN = tt.postgres

			ignoresMongo, err := checkDatabaseConfig(cfg)

			assert.ErrorIs(t, err, tt.err)
			if tt.err == nil {
				assert.NoError(t, err)
			}
			assert.Equal(t, tt.ignoresMongo, ignoresMongo)
		})
	}
}
