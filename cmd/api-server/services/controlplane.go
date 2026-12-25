package services

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/kubeshop/testkube/cmd/api-server/commons"
	"github.com/kubeshop/testkube/internal/config"
	"github.com/kubeshop/testkube/pkg/controlplane"
	"github.com/kubeshop/testkube/pkg/controlplane/scheduling"
	database "github.com/kubeshop/testkube/pkg/database/postgres"
	"github.com/kubeshop/testkube/pkg/event"
	"github.com/kubeshop/testkube/pkg/k8sclient"
	"github.com/kubeshop/testkube/pkg/log"
	"github.com/kubeshop/testkube/pkg/newclients/testworkflowclient"
	"github.com/kubeshop/testkube/pkg/newclients/testworkflowtemplateclient"
	kubeclient "github.com/kubeshop/testkube/pkg/operator/client"
	"github.com/kubeshop/testkube/pkg/repository"
	"github.com/kubeshop/testkube/pkg/repository/storage"
	testworkflowrepo "github.com/kubeshop/testkube/pkg/repository/testworkflow"
	miniorepo "github.com/kubeshop/testkube/pkg/repository/testworkflow/minio"
	nonerepo "github.com/kubeshop/testkube/pkg/repository/testworkflow/none"
	"github.com/kubeshop/testkube/pkg/retry"
	domainstorage "github.com/kubeshop/testkube/pkg/storage"
	"github.com/kubeshop/testkube/pkg/storage/minio"
)

func CreateControlPlane(ctx context.Context, cfg *config.Config, eventsEmitter *event.Emitter, envID string) *controlplane.Server {
	// PostgreSQL only: MongoDB is no longer supported
	ignoresMongo, err := checkDatabaseConfig(cfg)
	commons.ExitOnError("Checking the database configuration", err)
	if ignoresMongo {
		log.DefaultLogger.Warn(mongoIgnoredWarning)
	}

	// Connect to the cluster
	kubeConfig, err := k8sclient.GetK8sClientConfig()
	commons.ExitOnError("Getting kubernetes config", err)
	kubeClient, err := kubeclient.GetClient()
	commons.ExitOnError("Getting kubernetes client", err)

	// Connect to storages
	postgresDb := commons.MustGetPostgresDatabase(ctx, cfg, !cfg.DisablePostgresMigrations)
	factory, err := CreatePostgresFactory(postgresDb)
	commons.ExitOnError("Creating factory for database", err)

	testWorkflowsClient, err := testworkflowclient.NewKubernetesTestWorkflowClient(kubeClient, kubeConfig, cfg.TestkubeNamespace)
	commons.ExitOnError("Creating test workflow client", err)
	testWorkflowTemplatesClient, err := testworkflowtemplateclient.NewKubernetesTestWorkflowTemplateClient(kubeClient, kubeConfig, cfg.TestkubeNamespace,
		cfg.DisableOfficialTemplates, cfg.GlobalWorkflowTemplateInline)
	commons.ExitOnError("Creating test workflow templates client", err)

	// Build repositories
	repoManager := repository.NewRepositoryManager(factory)
	testWorkflowResultsRepository := repoManager.TestWorkflow()
	storageClient := commons.MustGetMinioClient(cfg)

	var testWorkflowOutputRepository testworkflowrepo.OutputRepository
	if cfg.LogsStorage == "none" {
		log.DefaultLogger.Infow("Log persistence is disabled", "logs.storage", cfg.LogsStorage)
		testWorkflowOutputRepository = nonerepo.NewNoneOutputRepository()
	} else {
		testWorkflowOutputRepository = miniorepo.NewMinioOutputRepository(storageClient, testWorkflowResultsRepository, cfg.LogsBucket)
	}
	artifactStorage := minio.NewMinIOArtifactClient(storageClient)
	commands := controlplane.CreateCommands(cfg.StorageBucket, storageClient, testWorkflowOutputRepository, testWorkflowResultsRepository, artifactStorage)

	enqueuer := scheduling.NewEnqueuer(log.DefaultLogger, testWorkflowsClient, testWorkflowTemplatesClient, testWorkflowResultsRepository, eventsEmitter,
		envID, cfg.GlobalWorkflowTemplateName, cfg.GlobalWorkflowTemplateInline != "")

	executionController := factory.NewExecutionController()
	executionQuerier := factory.NewExecutionQuerier()

	// Ensure the buckets exist (retry in background until they do).
	go ensureBucketsWithRetry(ctx, storageClient, buildBuckets(cfg))

	return controlplane.New(controlplane.Config{
		Port:                             cfg.GRPCServerPort,
		Logger:                           log.DefaultLogger,
		Verbose:                          false,
		StorageBucket:                    cfg.StorageBucket,
		FeatureTestWorkflowsCloudStorage: cfg.FeatureCloudStorage,
		MaxConnectionAge:                 cfg.GRPCMaxConnectionAge,
		MaxConnectionAgeGrace:            cfg.GRPCMaxConnectionAgeGrace,
		DispatchBatchSize:                cfg.ExecutionDispatchBatchSize,
		RedispatchAfter:                  cfg.ExecutionRedispatchAfter,
		StartTimeout:                     cfg.ExecutionStartTimeout,
		ReaperInterval:                   cfg.ExecutionReaperInterval,
	}, enqueuer, executionController, executionQuerier, eventsEmitter, storageClient, testWorkflowsClient, testWorkflowTemplatesClient,
		testWorkflowResultsRepository, testWorkflowOutputRepository, repoManager, envID, commands...)
}

// errMongoUnsupported stops an API server that is given only a MongoDB DSN: it no longer stores
// data in MongoDB, and the data there has to be moved to PostgreSQL first.
var errMongoUnsupported = errors.New("the API server no longer supports MongoDB (API_MONGO_DSN): " +
	"set API_POSTGRES_DSN and move the data from MongoDB to PostgreSQL with the convert tool, " +
	"which the testkube Helm chart runs as the convert Job (convert.enabled=true)")

// errNoDatabase stops an API server that is given no PostgreSQL DSN at all.
var errNoDatabase = errors.New("API_POSTGRES_DSN is required: the API server stores its data in PostgreSQL")

// mongoIgnoredWarning is logged when a MongoDB DSN is set next to the PostgreSQL one.
const mongoIgnoredWarning = "API_MONGO_DSN is set but ignored: MongoDB is no longer supported and the API server uses PostgreSQL (API_POSTGRES_DSN). " +
	"Remove API_MONGO_DSN once its data has been moved to PostgreSQL with the convert tool."

// checkDatabaseConfig checks that the API server has the PostgreSQL DSN it stores its data in.
// A MongoDB DSN on its own is an installation that still has to move its data, so it is an
// error; next to a PostgreSQL DSN it is ignored, and ignoresMongo says so.
func checkDatabaseConfig(cfg *config.Config) (ignoresMongo bool, err error) {
	switch {
	case cfg.APIPostgresDSN != "":
		return cfg.APIMongoDSN != "", nil
	case cfg.APIMongoDSN != "":
		return false, errMongoUnsupported
	default:
		return false, errNoDatabase
	}
}

type bucketSpec struct {
	name  string
	label string
}

// buildBuckets lists the buckets that the control plane needs. A storage that is set to "none" needs no bucket.
func buildBuckets(cfg *config.Config) []bucketSpec {
	var buckets []bucketSpec
	if cfg.ArtifactsStorage != "none" {
		buckets = append(buckets, bucketSpec{name: cfg.StorageBucket, label: "storage"})
	} else {
		log.DefaultLogger.Infow("Skipping artifact bucket ensure (ARTIFACTS_STORAGE=none)", "artifacts.storage", cfg.ArtifactsStorage, "bucket", cfg.StorageBucket)
	}
	if cfg.LogsStorage != "none" {
		buckets = append(buckets, bucketSpec{name: cfg.LogsBucket, label: "logs"})
	}
	return buckets
}

func ensureBucketsWithRetry(ctx context.Context, storageClient domainstorage.Client, buckets []bucketSpec) {
	var active []bucketSpec
	for _, bucket := range buckets {
		if bucket.name != "" {
			active = append(active, bucket)
		}
	}
	if len(active) == 0 {
		return
	}

	err := ensureBucketsPolicy.Do(ctx, func() error {
		ready := true
		for _, bucket := range active {
			ready = ensureBucket(ctx, storageClient, bucket) && ready
		}
		if !ready {
			return errBucketsNotReady
		}
		return nil
	})
	if err != nil && ctx.Err() == nil {
		log.DefaultLogger.Errorw("Failed to ensure buckets after max retries", "attempts", ensureBucketsPolicy.Attempts)
	}
}

// ensureBucketsPolicy waits for a storage that starts next to the agent and can be late, so the
// wait doubles after each attempt.
var ensureBucketsPolicy = retry.Policy{Attempts: 10, Delay: time.Second, Growth: retry.Exponential, MaxDelay: 30 * time.Second}

// errBucketsNotReady is the error of an attempt that left a bucket that does not exist.
var errBucketsNotReady = errors.New("a bucket is not ready")

func ensureBucket(ctx context.Context, storageClient domainstorage.Client, bucket bucketSpec) bool {
	exists, err := storageClient.BucketExists(ctx, bucket.name)
	if err != nil {
		log.DefaultLogger.Warnw("Failed to check if the bucket exists; will retry", "bucket", bucket.name, "label", bucket.label, "error", err)
		return false
	}
	if exists {
		return true
	}
	if err := storageClient.CreateBucket(ctx, bucket.name); err != nil {
		if strings.Contains(err.Error(), "already exists") {
			return true
		}
		log.DefaultLogger.Warnw("Creating bucket failed; will retry", "bucket", bucket.name, "label", bucket.label, "error", err)
		return false
	}
	log.DefaultLogger.Infow("Created bucket", "bucket", bucket.name, "label", bucket.label)
	return true
}

func CreateMongoFactory(_ context.Context, cfg *config.Config, db *mongo.Database) (repository.RepositoryFactory, error) {

	factory, err := repository.NewFactoryBuilder().WithMongoDB(repository.MongoDBFactoryConfig{
		Database:     db,
		AllowDiskUse: cfg.APIMongoAllowDiskUse,
		IsDocDb:      cfg.APIMongoDBType == storage.TypeDocDB,
	}).Build()
	if err != nil {
		return nil, err
	}

	return factory, nil
}

func CreatePostgresFactory(db *pgxpool.Pool) (repository.RepositoryFactory, error) {
	schedulerDb, err := database.NewForScheduler(db)
	if err != nil {
		return nil, err
	}

	factory, err := repository.NewFactoryBuilder().WithPostgreSQL(repository.PostgreSQLFactoryConfig{
		Database:    db,
		SchedulerDb: schedulerDb,
	}).Build()
	if err != nil {
		return nil, err
	}

	return factory, nil
}
