package commons

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/nats-io/nats.go"
	"github.com/pkg/errors"
	"github.com/pressly/goose/v3"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/emptypb"
	corev1 "k8s.io/api/core/v1"

	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/internal/config"
	mongomigrations "github.com/kubeshop/testkube/internal/db-migrations"
	parser "github.com/kubeshop/testkube/internal/template"
	"github.com/kubeshop/testkube/pkg/cache"
	"github.com/kubeshop/testkube/pkg/capabilities"
	"github.com/kubeshop/testkube/pkg/cloud"
	"github.com/kubeshop/testkube/pkg/configmap"
	postgresdb "github.com/kubeshop/testkube/pkg/database/postgres"
	postgresmigrations "github.com/kubeshop/testkube/pkg/database/postgres/migrations"
	"github.com/kubeshop/testkube/pkg/dbmigrator"
	"github.com/kubeshop/testkube/pkg/event"
	"github.com/kubeshop/testkube/pkg/event/bus"
	"github.com/kubeshop/testkube/pkg/executioncache"
	"github.com/kubeshop/testkube/pkg/executioncache/volume"
	"github.com/kubeshop/testkube/pkg/imageinspector"
	"github.com/kubeshop/testkube/pkg/log"
	"github.com/kubeshop/testkube/pkg/maintenance"
	configRepo "github.com/kubeshop/testkube/pkg/repository/config"
	"github.com/kubeshop/testkube/pkg/repository/storage"
	"github.com/kubeshop/testkube/pkg/secret"
	domainstorage "github.com/kubeshop/testkube/pkg/storage"
	"github.com/kubeshop/testkube/pkg/storage/minio"
)

// storageStartupTimeout bounds the object-store calls made while the API server is coming
// up. Generous, because a cold store can be slow to answer first time and none of this is
// worth refusing to start over - but finite, because the alternative is a process that
// never finishes starting and never says why.
const storageStartupTimeout = 60 * time.Second

func ExitOnError(title string, err error) {
	if err != nil {
		log.DefaultLogger.Errorw(title, "error", err)
		os.Exit(1)
	}
}

func GetEnvironmentVariables() map[string]string {
	list := os.Environ()
	envs := make(map[string]string, len(list))
	for _, env := range list {
		pair := strings.SplitN(env, "=", 2)
		if len(pair) != 2 {
			continue
		}

		envs[pair[0]] += pair[1]
	}
	return envs
}

func HandleCancelSignal(ctx context.Context) func() error {
	stopSignal := make(chan os.Signal, 1)
	signal.Notify(stopSignal, syscall.SIGINT, syscall.SIGTERM)
	return func() error {
		select {
		case <-ctx.Done():
			return nil
		case sig := <-stopSignal:
			go func() {
				<-stopSignal
				os.Exit(137)
			}()
			// Returning an error cancels the errgroup.
			return fmt.Errorf("received signal: %v", sig)
		}
	}
}

// Configuration

func MustGetConfig() *config.Config {
	cfg, err := config.Get()
	ExitOnError("error getting application config", err)
	return cfg
}

func MustFreePort(port int) {
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", fmt.Sprintf(":%d", port))
	ExitOnError(fmt.Sprintf("checking if port %d is free", port), err)
	_ = ln.Close()
	log.DefaultLogger.Debugw("TCP Port is available", "port", port)
}

func MustGetConfigMapConfig(ctx context.Context, name string, namespace string, defaultTelemetryEnabled bool) *configRepo.ConfigMapConfig {
	if name == "" {
		name = fmt.Sprintf("testkube-api-server-config-%s", namespace)
	}
	configMapConfig, err := configRepo.NewConfigMapConfig(name, namespace)
	ExitOnError("getting config map config", err)

	// Load the initial data
	err = configMapConfig.Load(ctx, defaultTelemetryEnabled)
	if err != nil {
		log.DefaultLogger.Warn("error upserting config ConfigMap", "error", err)
	}
	return configMapConfig
}

func MustGetMinioClient(cfg *config.Config) domainstorage.Client {
	opts := minio.GetTLSOptions(cfg.StorageSSL, cfg.StorageSkipVerify, cfg.StorageCertFile, cfg.StorageKeyFile, cfg.StorageCAFile)
	if cfg.StorageUseVirtualHostedStyle {
		opts = append(opts, minio.VirtualHostedStyle())
	}
	minioClient := minio.NewClient(
		cfg.StorageEndpoint,
		cfg.StorageAccessKeyID,
		cfg.StorageSecretAccessKey,
		cfg.StorageRegion,
		cfg.StorageToken,
		cfg.StorageBucket,
		opts...,
	)
	err := minioClient.Connect()
	ExitOnError("Connecting to minio", err)
	// Every call below carries a deadline, because all of them run here, synchronously,
	// on the path that brings the API server up - and the object store's transport has
	// no overall timeout of its own. An endpoint that accepts the connection and then
	// stops answering would otherwise hold the process short of starting, with nothing
	// logged to say why. None of this is worth not starting for: a bucket that cannot be
	// prepared costs an expiration rule, not the server.
	storageCtx, cancelStorage := context.WithTimeout(context.Background(), storageStartupTimeout)
	defer cancelStorage()

	// Ensure the bucket exists before applying lifecycle rules. The controlplane service
	// creates buckets after this client is constructed, but expiration policies need the
	// bucket to exist to be set successfully.
	exists, err := minioClient.BucketExists(storageCtx, cfg.StorageBucket)
	if err == nil && !exists {
		if err := minioClient.CreateBucket(storageCtx, cfg.StorageBucket); err != nil && !strings.Contains(err.Error(), "already exists") {
			log.DefaultLogger.Warnw("failed to create bucket before applying expiration policies", "bucket", cfg.StorageBucket, "error", err)
		}
	}

	// The bucket-wide rule is unfiltered, so it covers cache objects too and the
	// earlier of the two expirations wins. Warn rather than silently applying a cache
	// TTL that the bucket-wide one overrides.
	if cfg.StorageExpiration > 0 && cfg.StorageCacheExpiration > cfg.StorageExpiration {
		log.DefaultLogger.Warnw("cache expiration is longer than the bucket expiration, so caches expire with the bucket",
			"cacheExpirationDays", cfg.StorageCacheExpiration, "storageExpirationDays", cfg.StorageExpiration)
	}
	if expErr := minioClient.SetExpirationPolicies(minio.ExpirationPolicy{
		Days:        cfg.StorageExpiration,
		CachePrefix: executioncache.ObjectPrefix,
		CacheDays:   cfg.StorageCacheExpiration,
	}); expErr != nil {
		log.DefaultLogger.Errorw("Error setting expiration policy", "error", expErr)
	} else if _, expires := volume.PointerLifetime(cfg.StorageCacheExpiration, cfg.StorageExpiration); expires {
		// Only now is a cache object known to expire: the call was accepted and the
		// settings it was given actually expire something. Failing it is not fatal -
		// reading the existing lifecycle needs a permission an upgrade may not have
		// granted - but it leaves the rule uninstalled, and anything that sweeps a
		// shared volume on the strength of these numbers would then delete entries
		// whose pointers are kept forever. See StepCacheVolumeEnabled.
		cacheExpirationConfirmed.Store(true)
	}

	// A stored cache entry is immutable only if the store applies the condition the
	// upload is signed with, and the stores this client can be pointed at do not agree
	// about that. One that ignores it answers 200 and overwrites, so there is nothing in
	// a log to tell "no races happened" apart from "the guarantee never held" - which is
	// why this asks once, out loud, instead of leaving an operator to assume.
	//
	// Never fatal. A cache is an optimization, and a control plane that cannot probe its
	// own bucket has something louder to report than this.
	switch support, probeErr := minioClient.ProbeConditionalWrite(
		storageCtx, cfg.StorageBucket, executioncache.ObjectPrefix,
	); support {
	case minio.ConditionalWriteEnforced:
		log.DefaultLogger.Infow("object store applies conditional writes, so cache entries are immutable",
			"bucket", cfg.StorageBucket)
	case minio.ConditionalWriteIgnored:
		log.DefaultLogger.Warnw(
			"object store ignores conditional writes, so a cache entry is NOT immutable: "+
				"two executions saving one key concurrently will both be stored and the later one wins. "+
				"Prefer scope: workflow over scope: environment on this store, because a workflow that "+
				"can write a shared scope can then replace what another workflow restores rather than "+
				"only seeding it",
			"bucket", cfg.StorageBucket)
	default:
		log.DefaultLogger.Warnw("could not determine whether the object store applies conditional writes, "+
			"so whether cache entries are immutable on it is unknown",
			"bucket", cfg.StorageBucket, "error", probeErr)
	}

	return minioClient
}

func runMongoMigrations(ctx context.Context, db *mongo.Database) error {
	migrationsCollectionName := "__migrations"
	activeMigrations, err := dbmigrator.GetDbMigrationsFromFs(mongomigrations.MongoMigrationsFs)
	if err != nil {
		return errors.Wrap(err, "failed to obtain MongoDB migrations from disk")
	}
	dbMigrator := dbmigrator.NewDbMigrator(dbmigrator.NewDatabase(db, migrationsCollectionName), activeMigrations)
	plan, err := dbMigrator.Plan(ctx)
	if err != nil {
		return errors.Wrap(err, "failed to plan MongoDB migrations")
	}
	if plan.Total == 0 {
		log.DefaultLogger.Info("no MongoDB migrations to apply.")
	} else {
		log.DefaultLogger.Info(fmt.Sprintf("applying MongoDB migrations: %d rollbacks and %d ups.", len(plan.Downs), len(plan.Ups)))
	}
	err = dbMigrator.Apply(ctx)
	return errors.Wrap(err, "failed to apply MongoDB migrations")
}

func MustGetMongoDatabase(ctx context.Context, cfg *config.Config, secretClient secret.Interface, migrate bool) *mongo.Database {
	mongoSSLConfig := getMongoSSLConfig(cfg, secretClient)
	db, err := storage.GetMongoDatabase(cfg.APIMongoDSN, cfg.APIMongoDB, cfg.APIMongoDBType, cfg.APIMongoAllowTLS, mongoSSLConfig)
	ExitOnError("getting mongo database", err)
	if migrate {
		if err = runMongoMigrations(ctx, db); err != nil {
			log.DefaultLogger.Warnf("failed to apply MongoDB migrations: %v", err)
		}
	}
	return db
}

// getMongoSSLConfig builds the necessary SSL connection info from the settings in the environment variables
// and the given secret reference
func getMongoSSLConfig(cfg *config.Config, secretClient secret.Interface) *storage.MongoSSLConfig {
	if cfg.APIMongoSSLCert == "" {
		return nil
	}

	clientCertPath := "/tmp/mongodb.pem"
	rootCAPath := "/tmp/mongodb-root-ca.pem"
	mongoSSLSecret, err := secretClient.Get(cfg.APIMongoSSLCert)
	ExitOnError(fmt.Sprintf("Could not get secret %s for MongoDB connection", cfg.APIMongoSSLCert), err)

	var keyFile, caFile, pass string
	var ok bool
	if keyFile, ok = mongoSSLSecret[cfg.APIMongoSSLClientFileKey]; !ok {
		log.DefaultLogger.Warnf("could not find sslClientCertificateKeyFile with key %s in secret %s", cfg.APIMongoSSLClientFileKey, cfg.APIMongoSSLCert)
	}
	if caFile, ok = mongoSSLSecret[cfg.APIMongoSSLCAFileKey]; !ok {
		log.DefaultLogger.Warnf("could not find sslCertificateAuthorityFile with key %s in secret %s", cfg.APIMongoSSLCAFileKey, cfg.APIMongoSSLCert)
	}
	if pass, ok = mongoSSLSecret[cfg.APIMongoSSLClientFilePass]; !ok {
		log.DefaultLogger.Warnf("could not find sslClientCertificateKeyFilePassword with key %s in secret %s", cfg.APIMongoSSLClientFilePass, cfg.APIMongoSSLCert)
	}

	err = os.WriteFile(clientCertPath, []byte(keyFile), 0644)
	ExitOnError("could not place mongodb certificate key file", err)

	err = os.WriteFile(rootCAPath, []byte(caFile), 0644)
	ExitOnError("could not place mongodb ssl ca file: %s", err)

	return &storage.MongoSSLConfig{
		SSLClientCertificateKeyFile:         clientCertPath,
		SSLClientCertificateKeyFilePassword: pass,
		SSLCertificateAuthoritiyFile:        rootCAPath,
	}
}

func MustGetPostgresDatabase(ctx context.Context, cfg *config.Config, migrate bool) *pgxpool.Pool {
	if migrate && !cfg.SkipDBCreation {
		err := postgresdb.CreateDatabaseIfNotExists(ctx, cfg.APIPostgresDSN)
		ExitOnError("Creating Postgres database if needed", err)
	}

	// Connect to PostgreSQL
	pool, err := pgxpool.New(ctx, cfg.APIPostgresDSN)
	ExitOnError("Getting Postgres database", err)

	if migrate {
		db := stdlib.OpenDBFromPool(pool)
		if err := runPostgresMigrations(ctx, db); err != nil {
			log.DefaultLogger.Warnf("failed to apply Postgres migrations: %v", err)
		}
	}

	return pool
}

func runPostgresMigrations(ctx context.Context, db *sql.DB) error {
	provider, err := goose.NewProvider(goose.DialectPostgres, db, postgresmigrations.Fs, goose.WithAllowOutofOrder(true))
	if err != nil {
		return errors.Wrap(err, "failed to initialize Postgres migrations provider")
	}

	results, err := provider.Up(ctx)
	if err != nil {
		return errors.Wrap(err, "failed to apply Postgres migrations")
	}

	if len(results) == 0 {
		log.DefaultLogger.Info("No Postgres migrations to apply.")
	} else {
		log.DefaultLogger.Info(fmt.Sprintf("Applied Postgres migrations with results %v", results))
	}

	return nil
}

func ReadProContext(ctx context.Context, cfg *config.Config, grpcClient cloud.TestKubeCloudAPIClient) (config.ProContext, error) {
	proContext := config.ProContext{
		APIKey:                              cfg.TestkubeProAPIKey,
		URL:                                 cfg.TestkubeProURL,
		TLSInsecure:                         cfg.TestkubeProTLSInsecure,
		SkipVerify:                          cfg.TestkubeProSkipVerify,
		EnvID:                               cfg.TestkubeProEnvID,
		EnvSlug:                             cfg.TestkubeProEnvID,
		EnvName:                             cfg.TestkubeProEnvID,
		OrgID:                               cfg.TestkubeProOrgID,
		OrgSlug:                             cfg.TestkubeProOrgID,
		OrgName:                             cfg.TestkubeProOrgID,
		ConnectionTimeout:                   cfg.TestkubeProConnectionTimeout,
		WorkerCount:                         cfg.TestkubeProWorkerCount,
		Migrate:                             cfg.TestkubeProMigrate,
		DashboardURI:                        cfg.TestkubeDashboardURI,
		CloudStorage:                        false,
		CloudStorageSupportedInControlPlane: false,
	}
	proContext.Agent.ID = cfg.TestkubeProAgentID
	proContext.Agent.Name = cfg.TestkubeProAgentID

	cloudUiUrl := os.Getenv("TESTKUBE_PRO_UI_URL")
	if proContext.DashboardURI == "" && cloudUiUrl != "" {
		proContext.DashboardURI = cloudUiUrl
	}
	proContext.DashboardURI = strings.TrimRight(proContext.DashboardURI, "/")

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)

	if proContext.APIKey != "" {
		ctx = metadata.NewOutgoingContext(ctx, metadata.New(map[string]string{
			"api-key":         proContext.APIKey,
			"organization-id": proContext.OrgID,
			"agent-id":        proContext.Agent.ID,
		}))
	}
	defer cancel()
	foundProContext, err := grpcClient.GetProContext(ctx, &emptypb.Empty{})
	if err != nil {
		log.DefaultLogger.Warnf("cannot fetch pro-context from cloud: %s", err)
		return proContext, fmt.Errorf("cannot get pro context: %v", err)
	}

	if proContext.EnvID == "" {
		proContext.EnvID = foundProContext.EnvId
	}
	proContext.TokenEnvID = foundProContext.EnvId
	if proContext.TokenEnvID == "" {
		proContext.TokenEnvID = proContext.EnvID
	}

	if proContext.Agent.ID == "" && strings.HasPrefix(proContext.APIKey, "tkcagnt_") {
		proContext.Agent.ID = strings.Replace(foundProContext.EnvId, "tkcenv_", "tkcroot_", 1)
	}

	if proContext.OrgID == "" {
		proContext.OrgID = foundProContext.OrgId
	}

	if foundProContext.OrgName != "" {
		proContext.OrgName = foundProContext.OrgName
	}

	if foundProContext.OrgSlug != "" {
		proContext.OrgSlug = foundProContext.OrgSlug
	}

	proContext.MaintenanceMode = foundProContext.MaintenanceMode

	foundDashboardUrl := strings.TrimRight(foundProContext.PublicDashboardUrl, "/")
	if foundDashboardUrl != "" {
		proContext.DashboardURI = foundDashboardUrl
	}

	if foundProContext.Agent != nil && foundProContext.Agent.Id != "" {
		proContext.Agent.ID = foundProContext.Agent.Id
		proContext.Agent.Name = foundProContext.Agent.Name
		proContext.Agent.Labels = foundProContext.Agent.Labels
		proContext.Agent.Disabled = foundProContext.Agent.Disabled
		proContext.Agent.IsSuperAgent = foundProContext.Agent.IsSuperAgent
		proContext.Agent.MaintenanceMode = foundProContext.Agent.MaintenanceMode
		proContext.Agent.Environments = common.MapSlice(foundProContext.Agent.Environments, func(env *cloud.ProContextEnvironment) config.ProContextAgentEnvironment {
			return config.ProContextAgentEnvironment{
				ID:   env.Id,
				Slug: env.Slug,
				Name: env.Name,
			}
		})

		for _, env := range foundProContext.Agent.Environments {
			if env.Id == proContext.EnvID {
				proContext.EnvName = env.Name
				proContext.EnvSlug = env.Slug
			}
		}
	}

	if capabilities.Enabled(foundProContext.Capabilities, capabilities.CapabilityCloudStorage) {
		proContext.CloudStorageSupportedInControlPlane = true
		if cfg.FeatureCloudStorage {
			proContext.CloudStorage = true
		}
	}

	if capabilities.Enabled(foundProContext.Capabilities, capabilities.CapabilitySourceOfTruth) {
		proContext.HasSourceOfTruthCapability = true
	}

	for _, c := range []capabilities.Capability{
		capabilities.CapabilityControlPlaneResources,
		capabilities.CapabilityControlPlaneResourcesAI,
		capabilities.CapabilityControlPlaneResourcesSkills,
		capabilities.CapabilityControlPlaneResourcesQualityGates,
	} {
		if capabilities.Enabled(foundProContext.Capabilities, c) {
			proContext.ControlPlaneResourceCapabilities = append(proContext.ControlPlaneResourceCapabilities, c)
		}
	}

	if capabilities.Enabled(foundProContext.Capabilities, capabilities.CapabilityMultiNamespaceSync) {
		proContext.MultiNamespaceSyncSupportedInControlPlane = true
	}

	return proContext, nil
}

// ApplyStartupCapabilities sets the capabilities of the agent at startup. It first sets fallback,
// the set the agent's own flags give, so the capability gates (the inventory push among them) have
// an answer even when the Control Plane cannot be asked; GetProContext does not return the stored
// set. Then, unless the runner is read-only, it calls refresh (UpdateAgentCapabilitiesOnStartup,
// which also writes labels and runner policy) and takes the set it returns; refresh logs its own
// errors. A read-only runner writes nothing, so it keeps fallback, and ApplyStartupCapabilities
// returns true: the caller sends the refresh later with RefreshWhenWritable.
func ApplyStartupCapabilities(agent *config.ProContextAgent, fallback []cloud.AgentCapability, state maintenance.State, refresh func() ([]cloud.AgentCapability, error)) (deferred bool) {
	agent.Capabilities = fallback
	if mode := maintenance.Current(state); !mode.AllowsWrites() {
		log.DefaultLogger.Infow("holding back the startup capability refresh until the maintenance ends; using the agent's own capabilities",
			"mode", mode.String())
		return true
	}
	if stored, err := refresh(); err == nil {
		agent.Capabilities = stored
	}
	return false
}

// RefreshWhenWritable sends the startup refresh that ApplyStartupCapabilities held back, once the
// runner may write again, so labels, runner policy and capabilities changed by a rollout during
// maintenance still reach the Control Plane. It asks state every interval (DefaultPollInterval when
// interval is not positive) and retries a failed refresh at the next check, so a mode that turns
// read-only again in between costs only a retry. It returns nil once the refresh succeeds or ctx
// ends. The set the refresh returns is not applied: the agent made its startup decisions from the
// fallback set, and other goroutines read it.
func RefreshWhenWritable(ctx context.Context, state maintenance.State, interval time.Duration, refresh func() ([]cloud.AgentCapability, error)) error {
	if interval <= 0 {
		interval = maintenance.DefaultPollInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if maintenance.Current(state).AllowsWrites() {
			if _, err := refresh(); err == nil {
				log.DefaultLogger.Infow("sent the startup capability refresh held back during maintenance")
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// NewMaintenanceWatcher returns the maintenance State of the agent. It starts in the modes read at
// startup and, once run, refreshes them from GetProContext every MAINTENANCE_POLL_INTERVAL.
// See pkg/maintenance.
func NewMaintenanceWatcher(cfg *config.Config, proContext config.ProContext, grpcClient cloud.TestKubeCloudAPIClient) *maintenance.Watcher {
	var md metadata.MD
	if proContext.APIKey != "" {
		md = metadata.New(map[string]string{
			"api-key":         proContext.APIKey,
			"organization-id": proContext.OrgID,
			"agent-id":        proContext.Agent.ID,
		})
	}
	initial := maintenance.Max(
		maintenance.FromProto(proContext.MaintenanceMode),
		maintenance.FromProto(proContext.Agent.MaintenanceMode),
	)
	if initial != maintenance.None {
		log.DefaultLogger.Warnw("starting in maintenance mode", "mode", initial.String())
	}
	return maintenance.NewWatcher(
		maintenance.NewProContextSource(grpcClient, md),
		initial,
		cfg.MaintenancePollInterval,
		log.DefaultLogger,
	)
}

// MustCreateNATSConnection returns both the encoded connection and the
// ConnectionConfig it was built from, so callers can pass the config on to
// NATSBus without constructing it a second time (which risks drift when new
// fields are added to ConnectionConfig).
func MustCreateNATSConnection(cfg *config.Config) (*nats.EncodedConn, bus.ConnectionConfig) { //nolint:staticcheck
	// if embedded NATS server is enabled, we'll replace connection with one to the embedded server
	if cfg.NatsEmbedded {
		_, nc, err := event.ServerWithConnection(cfg.NatsEmbeddedStoreDir)
		ExitOnError("creating NATS connection", err)

		log.DefaultLogger.Info("started embedded NATS server")

		conn, err := nats.NewEncodedConn(nc, nats.JSON_ENCODER) //nolint:staticcheck
		ExitOnError("creating NATS connection", err)
		// Embedded connections have no external URI; return empty config.
		return conn, bus.ConnectionConfig{}
	}

	natsCfg := bus.ConnectionConfig{
		NatsURI:            cfg.NatsURI,
		NatsSecure:         cfg.NatsSecure,
		NatsSkipVerify:     cfg.NatsSkipVerify,
		NatsCertFile:       cfg.NatsCertFile,
		NatsKeyFile:        cfg.NatsKeyFile,
		NatsCAFile:         cfg.NatsCAFile,
		NatsConnectTimeout: cfg.NatsConnectTimeout,
	}
	conn, err := bus.NewNATSEncodedConnection(natsCfg)
	ExitOnError("creating NATS connection", err)
	return conn, natsCfg
}

// Components

func TrimAndFilterRegistries(csv string) []string {
	var result []string
	for _, r := range strings.Split(csv, ",") {
		if r = strings.TrimSpace(r); r != "" {
			result = append(result, r)
		}
	}
	return result
}

func CreateImageInspector(cfg *config.ImageInspectorConfig, configMapClient configmap.Interface, secretClient secret.Interface) imageinspector.Inspector {
	inspectorStorages := []imageinspector.Storage{imageinspector.NewMemoryStorage()}
	if cfg.EnableImageDataPersistentCache {
		configmapStorage := imageinspector.NewConfigMapStorage(configMapClient, cfg.ImageDataPersistentCacheKey, true)
		_ = configmapStorage.CopyTo(context.Background(), inspectorStorages[0].(imageinspector.StorageTransfer))
		inspectorStorages = append(inspectorStorages, configmapStorage)
	}
	return imageinspector.NewInspector(
		cfg.TestkubeRegistry,
		imageinspector.NewCraneFetcher(TrimAndFilterRegistries(cfg.InsecureRegistries)...),
		imageinspector.NewSecretFetcher(secretClient, cache.NewInMemoryCache[*corev1.Secret](), imageinspector.WithSecretCacheTTL(cfg.TestkubeImageCredentialsCacheTTL)),
		inspectorStorages...,
	)
}

func CronJobsEnabled(cfg *config.Config) bool {
	enableCronJobs := cfg.EnableCronJobs
	if enableCronJobs == "" {
		var err error
		enableCronJobs, err = parser.LoadConfigFromFile(
			cfg.TestkubeConfigDir,
			"enable-cron-jobs",
			"enable cron jobs",
		)
		if err != nil {
			return false
		}
	}

	if enableCronJobs == "" {
		return false
	}

	result, err := strconv.ParseBool(enableCronJobs)
	if err != nil {
		return false
	}

	return result
}

// cacheExpirationConfirmed records that this process installed a lifecycle rule which
// expires cache objects, and saw the store accept it.
//
// It is deliberately not "the operator configured one". SetExpirationPolicies has to
// read the bucket's existing lifecycle before replacing it, which is a permission
// earlier versions did not need, so a perfectly well configured installation can fail
// to install the rule and carry on - the failure is logged and startup continues,
// because a retention policy is not worth refusing to serve over.
var (
	cacheExpirationConfirmed atomic.Bool
	// stepCacheVolumeWarning keeps the explanation below to one line in the log.
	stepCacheVolumeWarning sync.Once
)

// StepCacheVolumeEnabled reports whether step dependency caches are kept on a shared
// volume, which is a question of the claim being configured and nothing else.
//
// Deliberately not conditional on the object store's expiration being confirmed. The
// volume is the agent's own disk: it is written to in every mode, so it has to be
// bounded in every mode, and the sweep answers to this same question for that reason.
// A mode that filled a shared volume without limit would take the cluster's storage
// down with it, which is worse than a cache that occasionally misses.
//
// What cannot be confirmed in every mode is the other half - that the object pointing
// at an entry also goes away. This process installs that rule only where it owns the
// bucket, which is standalone mode: an agent attached to a Control Plane does not own
// it, never calls SetExpirationPolicies, and holds expiration settings with no bearing
// on the store its pointers are written to. Where an entry is swept before its pointer
// expires, that key restores nothing until the object goes. That is stated once at
// startup, with the setting that avoids it, rather than resolved by refusing to cache.
func StepCacheVolumeEnabled(cfg *config.Config) bool {
	if cfg.TestkubeStepCacheVolumeClaim == "" {
		return false
	}
	if !cacheExpirationConfirmed.Load() {
		// Once, because both the mounts and the sweep ask, and an operator reading two
		// identical warnings looks for two problems.
		stepCacheVolumeWarning.Do(func() {
			log.DefaultLogger.Warnw(
				"this process has not installed a lifecycle rule that expires cache objects, so an entry swept off the shared volume may leave a pointer that outlives it, and that key will restore nothing until the object expires; an agent attached to a Control Plane can neither install nor read that rule, so set the cache expiration on the Control Plane and keep the volume retention at least as long",
				"claim", cfg.TestkubeStepCacheVolumeClaim,
				"retentionDays", cfg.TestkubeStepCacheVolumeRetentionDays,
				"cacheExpirationDays", cfg.StorageCacheExpiration,
				"storageExpirationDays", cfg.StorageExpiration,
			)
		})
	}
	return true
}
