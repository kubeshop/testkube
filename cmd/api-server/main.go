package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"strings"
	"time"
	_ "time/tzdata" // Import timezone database to be used in case the host OS does not have a tzdb available.

	"github.com/go-logr/zapr"
	"github.com/gofiber/fiber/v2/middleware/cors"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	apiextclient "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/cmd/api-server/commons"
	"github.com/kubeshop/testkube/cmd/api-server/services"
	"github.com/kubeshop/testkube/internal/app/api/debug"
	"github.com/kubeshop/testkube/internal/app/api/metrics"
	apiv1 "github.com/kubeshop/testkube/internal/app/api/v1"
	"github.com/kubeshop/testkube/internal/common"
	intconfig "github.com/kubeshop/testkube/internal/config"
	"github.com/kubeshop/testkube/internal/cronjob/robfig"
	cronjobtestworkflow "github.com/kubeshop/testkube/internal/cronjob/testworkflow"
	inventorycontroller "github.com/kubeshop/testkube/internal/inventory/controller"
	inventorygrpc "github.com/kubeshop/testkube/internal/inventory/grpc"
	"github.com/kubeshop/testkube/internal/startuphealth"
	syncagent "github.com/kubeshop/testkube/internal/sync"
	synccontroller "github.com/kubeshop/testkube/internal/sync/controller"
	syncgrpc "github.com/kubeshop/testkube/internal/sync/grpc"
	"github.com/kubeshop/testkube/pkg/agent"
	agentclient "github.com/kubeshop/testkube/pkg/agent/client"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/cloud"
	cloudartifacts "github.com/kubeshop/testkube/pkg/cloud/data/artifact"
	cloudtestworkflow "github.com/kubeshop/testkube/pkg/cloud/data/testworkflow"
	cloudwebhook "github.com/kubeshop/testkube/pkg/cloud/data/webhook"
	"github.com/kubeshop/testkube/pkg/clusterdiscovery"
	"github.com/kubeshop/testkube/pkg/configmap"
	"github.com/kubeshop/testkube/pkg/controller"
	"github.com/kubeshop/testkube/pkg/controlplane"
	"github.com/kubeshop/testkube/pkg/controlplane/scheduling"
	"github.com/kubeshop/testkube/pkg/controlplaneclient"
	"github.com/kubeshop/testkube/pkg/coordination/leader"
	"github.com/kubeshop/testkube/pkg/cronjob"
	"github.com/kubeshop/testkube/pkg/event"
	"github.com/kubeshop/testkube/pkg/event/bus"
	"github.com/kubeshop/testkube/pkg/event/kind/cdevent"
	"github.com/kubeshop/testkube/pkg/event/kind/k8sevent"
	"github.com/kubeshop/testkube/pkg/event/kind/testworkflowexecutionmetrics"
	"github.com/kubeshop/testkube/pkg/event/kind/testworkflowexecutions"
	"github.com/kubeshop/testkube/pkg/event/kind/testworkflowexecutiontelemetry"
	"github.com/kubeshop/testkube/pkg/event/kind/webhook"
	ws "github.com/kubeshop/testkube/pkg/event/kind/websocket"
	"github.com/kubeshop/testkube/pkg/executioncache/volume"
	gitinformer "github.com/kubeshop/testkube/pkg/git/informer"
	"github.com/kubeshop/testkube/pkg/k8sclient"
	"github.com/kubeshop/testkube/pkg/log"
	"github.com/kubeshop/testkube/pkg/newclients/testtriggerclient"
	"github.com/kubeshop/testkube/pkg/newclients/testworkflowclient"
	"github.com/kubeshop/testkube/pkg/newclients/testworkflowtemplateclient"
	cloudwebhookclient "github.com/kubeshop/testkube/pkg/newclients/webhookclient"
	"github.com/kubeshop/testkube/pkg/newclients/workflowtriggerclient"
	observtracing "github.com/kubeshop/testkube/pkg/observability/tracing"
	kubeclient "github.com/kubeshop/testkube/pkg/operator/client"
	executorsclientv1 "github.com/kubeshop/testkube/pkg/operator/client/executors/v1"
	testtriggersclientv1 "github.com/kubeshop/testkube/pkg/operator/client/testtriggers/v1"
	testworkflowsclientv1 "github.com/kubeshop/testkube/pkg/operator/client/testworkflows/v1"
	testkubeclientset "github.com/kubeshop/testkube/pkg/operator/clientset/versioned"
	"github.com/kubeshop/testkube/pkg/repository/leasebackend"
	leasebackendk8s "github.com/kubeshop/testkube/pkg/repository/leasebackend/k8s"
	runner2 "github.com/kubeshop/testkube/pkg/runner"
	runnergrpc "github.com/kubeshop/testkube/pkg/runner/grpc"
	"github.com/kubeshop/testkube/pkg/secret"
	"github.com/kubeshop/testkube/pkg/secretmanager"
	"github.com/kubeshop/testkube/pkg/server"
	"github.com/kubeshop/testkube/pkg/tcl/schedulertcl"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowexecutor"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/presets"
	"github.com/kubeshop/testkube/pkg/triggers"
	"github.com/kubeshop/testkube/pkg/version"
)

func main() {
	// Parsed here rather than from an init, which ran before testing registered its own
	// flags and so made the whole package refuse to be tested: every `go test` of it
	// died on "flag provided but not defined: -test.testlogfile". Nothing between init
	// and here reads a flag, so the binary behaves as it always did.
	flag.Parse()

	startTime := time.Now()
	log.DefaultLogger.Info("starting Testkube API Server")
	log.DefaultLogger.Infow("version info", "version", version.Version, "commit", version.Commit)

	cfg := commons.MustGetConfig()
	mode := common.ModeAgent
	if cfg.TestkubeProAPIKey == "" && cfg.TestkubeProAgentRegToken == "" {
		mode = common.ModeStandalone
		cfg.TestkubeProURL = fmt.Sprintf("%s:%d", cfg.APIServerFullname, cfg.GRPCServerPort)
		cfg.TestkubeProTLSInsecure = true
	}

	log.DefaultLogger.Infow("configuration loaded",
		"mode", mode,
		"namespace", cfg.TestkubeNamespace,
		"apiServerPort", cfg.APIServerPort,
		"grpcPort", cfg.GRPCServerPort,
	)

	shutdownTracing, err := observtracing.Init(context.Background(), observtracing.Config{
		Enabled:       cfg.TracingEnabled,
		Endpoint:      cfg.OTLPEndpoint,
		ServiceName:   cfg.OTLPServiceName,
		SamplingRatio: cfg.TracingSampleRate,
		Version:       version.Version,
		Commit:        version.Commit,
	})
	commons.ExitOnError("initializing tracing", err)
	defer func() { _ = shutdownTracing(context.Background()) }()

	// Run services within an errgroup to propagate errors between services.
	g, ctx := errgroup.WithContext(context.Background())

	// Cancel the errgroup context on SIGINT and SIGTERM,
	// which shuts everything down gracefully.
	g.Go(commons.HandleCancelSignal(ctx))

	commons.MustFreePort(cfg.APIServerPort)
	commons.MustFreePort(cfg.GRPCServerPort)

	log.DefaultLogger.Info("initializing...")
	configMapConfig := commons.MustGetConfigMapConfig(ctx, cfg.APIServerConfig, cfg.TestkubeNamespace, cfg.TestkubeAnalyticsEnabled)
	log.DefaultLogger.Info("ConfigMap configuration loaded successfully")

	// k8s
	log.DefaultLogger.Info("connecting to Kubernetes cluster...")
	kubeClient, err := kubeclient.GetClient()
	commons.ExitOnError("getting Kubernetes client", err)
	kubeConfig, err := k8sclient.GetK8sClientConfig()
	commons.ExitOnError("getting Kubernetes config", err)
	clientset, err := kubernetes.NewForConfig(kubeConfig)
	commons.ExitOnError("creating k8s clientset", err)
	dynamicClient, err := dynamic.NewForConfig(kubeConfig)
	commons.ExitOnError("creating k8s dynamic client", err)
	apiextClient, err := apiextclient.NewForConfig(kubeConfig)
	commons.ExitOnError("creating k8s apiextensions client", err)

	log.DefaultLogger.Infow("connected to Kubernetes cluster successfully", "namespace", cfg.TestkubeNamespace)

	// TODO: Make granular environment variables, yet backwards compatible
	secretConfig := testkube.SecretConfig{
		Prefix:     cfg.SecretCreationPrefix,
		List:       cfg.EnableSecretsEndpoint,
		ListAll:    cfg.EnableSecretsEndpoint && cfg.EnableListingAllSecrets,
		Create:     cfg.EnableSecretsEndpoint && !cfg.DisableSecretCreation,
		Modify:     cfg.EnableSecretsEndpoint && !cfg.DisableSecretCreation,
		Delete:     cfg.EnableSecretsEndpoint && !cfg.DisableSecretCreation,
		AutoCreate: !cfg.DisableSecretCreation,
	}
	secretManager := secretmanager.New(clientset, secretConfig)

	metrics := metrics.NewMetrics()

	log.DefaultLogger.Info("connecting to NATS...")
	nc, natsCfg := commons.MustCreateNATSConnection(cfg)
	log.DefaultLogger.Infow("connected to NATS successfully", "embedded", cfg.NatsEmbedded, "uri", cfg.NatsURI)

	eventBus := bus.NewNATSBus(nc, natsCfg)
	if cfg.Trace {
		eventBus.TraceEvents()
	}
	// Resolve the lease check interval once and reuse it across all lease consumers
	// (events emitter, triggers, leader coordinator). Clamps unsafe values.
	leaseCheckInterval := resolveLeaseCheckInterval(cfg.LeaseCheckInterval)
	eventEmitterReconcileInterval := resolveEventEmitterReconcileInterval(cfg.EventEmitterReconcileInterval)

	// TODO(emil): do we need a mongo/postgres backend for leases like for test triggers?
	eventsEmitterLeaseBackend := leasebackendk8s.NewK8sLeaseBackend(clientset, "testkube-agent-"+cfg.APIServerFullname, cfg.TestkubeNamespace)
	eventsEmitter := event.NewEmitter(eventBus, eventsEmitterLeaseBackend, "agentevents", cfg.TestkubeClusterName, event.DefaultEventTTL, event.DefaultEventCacheCapacity,
		event.WithLeaseCheckInterval(leaseCheckInterval),
		event.WithReconcileInterval(eventEmitterReconcileInterval),
		event.WithLeaderElectionDisabled(cfg.LeaderElectionDisabled))

	// Answer the startup probe while we wait for the Control Plane, otherwise the
	// retries below just postpone the restart instead of preventing it.
	stopStartupHealth := startuphealth.Start(cfg.APIServerPort)

	// Connect to the Control Plane
	var grpcConn *grpc.ClientConn
	var controlPlane *controlplane.Server
	if mode == common.ModeStandalone {
		log.DefaultLogger.Info("starting embedded Control Plane service...")
		// In standalone mode, use environment ID from config (empty if not set)
		controlPlane = services.CreateControlPlane(ctx, cfg, eventsEmitter, cfg.TestkubeProEnvID)

		var lc net.ListenConfig
		ln, err := lc.Listen(ctx, "tcp", fmt.Sprintf(":%d", cfg.GRPCServerPort))
		commons.ExitOnError("cannot listen to gRPC port", err)
		g.Go(func() error {
			return controlPlane.Start(ctx, ln)
		})
		grpcConn, err = agentclient.NewGRPCConnectionWithTracing(ctx, true, true, fmt.Sprintf("127.0.0.1:%d", cfg.GRPCServerPort), "", log.DefaultLogger, cfg.TracingEnabled)
		commons.ExitOnError("connecting to embedded Control Plane", err)
		log.DefaultLogger.Infow("connected to embedded control plane successfully", "port", cfg.GRPCServerPort)
	} else {
		log.DefaultLogger.Infow("connecting to remote control plane...", "url", cfg.TestkubeProURL)
		var err error
		grpcConn, err = connectToRemoteControlPlane(ctx, cfg)
		commons.ExitOnError("connecting to remote Control Plane", err)
		log.DefaultLogger.Infow("connected to remote control plane successfully", "url", cfg.TestkubeProURL)
	}
	grpcClient := cloud.NewTestKubeCloudAPIClient(grpcConn)

	var leaderLeaseBackend leasebackend.Repository
	if controlPlane != nil {
		leaderLeaseBackend = controlPlane.GetRepositoryManager().LeaseBackend()
	} else {
		leaderLeaseBackend = leasebackendk8s.NewK8sLeaseBackend(
			clientset,
			"testkube-core",
			cfg.TestkubeNamespace,
			leasebackendk8s.WithLeaseName(cfg.TestkubeLeaseName),
		)
	}

	leaderTasks := make([]leader.Task, 0)

	// If we don't have an API key but we do have a token for registration then attempt to register the runner.
	if cfg.TestkubeProAPIKey == "" && cfg.TestkubeProAgentRegToken != "" {
		runnerName := cfg.RunnerName
		if runnerName == "" {
			// Fallback to a set name, but this is unlikely to be unique.
			runnerName = cfg.APIServerFullname
		}
		log.DefaultLogger.Infow("registering runner", "runner_name", runnerName)

		// Check for required fields.
		if cfg.TestkubeProOrgID == "" {
			log.DefaultLogger.Fatalw("cannot register runner without org id", "error", "org id must be set to register a runner")
		}
		if cfg.SelfRegistrationSecret == "" {
			log.DefaultLogger.Fatalw("cannot register runner without self registration secret", "error", "self registration secret must be set to register a runner")
		}
		// If not configured to store secrets then registering the runner could cause severe issues such as
		// the runner registering on every restart creating new runner IDs in the Control Plane.
		if !cfg.EnableSecretsEndpoint || cfg.DisableSecretCreation {
			log.DefaultLogger.Fatalw("cannot register runner without secrets enabled", "error", "secrets must be enabled to register a runner")
		}

		// Pre-flight: prove the credentials secret is writable before creating any Control Plane state.
		// Failing here needs only the RBAC/secret fix; failing after Register also needs the runner
		// deleted in the Control Plane UI.
		selfRegistrationOpts := commons.SelfRegistrationOptions{
			Backoff:      commons.DefaultSelfRegistrationSecretBackoff(),
			SecretPrefix: cfg.SecretCreationPrefix,
		}
		if err := commons.CheckSelfRegistrationSecretWritable(ctx, log.DefaultLogger, secretManager,
			cfg.TestkubeNamespace, cfg.SelfRegistrationSecret, selfRegistrationOpts); err != nil {
			log.DefaultLogger.Fatalw("cannot write the self-registration secret; the runner was not registered, "+
				"fix the secret or the service account permissions (create/update on secrets) and restart",
				"runner_name", runnerName,
				"namespace", cfg.TestkubeNamespace,
				"secret", cfg.SecretCreationPrefix+cfg.SelfRegistrationSecret,
				"error", err.Error(),
			)
		}

		capabilities := buildStartupCapabilities(cfg)
		log.DefaultLogger.Infow("runner capabilities", "capabilities", stringifyCapabilities(capabilities))

		// Get all labels that matches with prefix. On a failed Deployment lookup we proceed with
		// just the self-registration marker; first-time Register has no prior label set to clobber.
		runnerLabels, _, err := collectRunnerRegistrationLabels(ctx, clientset, cfg)
		if err != nil {
			runnerLabels = map[string]string{"registration": "self"}
		}

		// Debug labels found
		log.DefaultLogger.Debugw("labels to be configured", "labels", runnerLabels)

		res, err := grpcClient.Register(ctx, &cloud.RegisterRequest{
			RegistrationToken: cfg.TestkubeProAgentRegToken,
			RunnerName:        runnerName,
			OrganizationId:    cfg.TestkubeProOrgID,
			Floating:          cfg.FloatingRunner,
			Capabilities:      capabilities,
			RunnerGroup:       cfg.RunnerGroup,
			IsGlobal:          cfg.IsGlobal,
			Labels:            runnerLabels,
		})
		if err != nil {
			switch status.Code(err) {
			case codes.AlreadyExists:
				// Re-registering under the same name is refused by the Control Plane on purpose. This usually
				// means an earlier start registered the runner but its credentials secret is missing.
				log.DefaultLogger.Fatalw("runner already registered; use a different name, or check that the "+
					"self-registration secret holds non-empty TESTKUBE_PRO_API_KEY and TESTKUBE_PRO_AGENT_ID (an empty secret means "+
					"the credentials were never saved); "+
					"if the secret is lost, delete the runner in the Control Plane UI so it can register again",
					"runner_name", runnerName,
					"organization_id", cfg.TestkubeProOrgID,
					"namespace", cfg.TestkubeNamespace,
					"secret", cfg.SecretCreationPrefix+cfg.SelfRegistrationSecret,
					"error", err.Error(),
				)
			default:
				log.DefaultLogger.Fatalw("error registering runner", "error", err.Error())
			}
		}

		// Add the new values to the current configuration.
		cfg.TestkubeProAPIKey = res.RunnerKey
		cfg.TestkubeProAgentID = res.RunnerId

		// Store the values in a Kubernetes secret for consumption next startup (mounted via envFrom).
		if err := commons.PersistSelfRegistrationSecret(ctx, log.DefaultLogger, secretManager, cfg.TestkubeNamespace, cfg.SelfRegistrationSecret, map[string]string{
			"TESTKUBE_PRO_API_KEY":  res.RunnerKey,
			"TESTKUBE_PRO_AGENT_ID": res.RunnerId,
		}, selfRegistrationOpts); err != nil {
			// Exit instead of running on in-memory credentials. The runner is now registered, so every later
			// start without the secret fails with AlreadyExists. Running on would only hide that until the next
			// restart or rollout (possibly days later, on every replica); failing now surfaces it at install
			// time, while the operator is watching. Recovery is the same either way.
			log.DefaultLogger.Fatalw("runner registered but its credentials could not be saved; it will not start again "+
				"until the runner is deleted in the Control Plane UI and the secret can be written",
				"runner_name", runnerName,
				"runner_id", res.RunnerId,
				"organization_id", cfg.TestkubeProOrgID,
				"namespace", cfg.TestkubeNamespace,
				"secret", cfg.SecretCreationPrefix+cfg.SelfRegistrationSecret,
				"error", err.Error(),
			)
		}
	}

	clusterId, _ := configMapConfig.GetUniqueClusterId(ctx)
	telemetryEnabled, _ := configMapConfig.GetTelemetryEnabled(ctx)

	// k8s clients
	var webhooksClient executorsclientv1.WebhooksInterface = executorsclientv1.NewWebhooksClient(kubeClient, cfg.TestkubeNamespace)
	var webhooksLoaderClient webhook.WebhookClient = webhooksClient
	webhookTemplatesClient := executorsclientv1.NewWebhookTemplatesClient(kubeClient, cfg.TestkubeNamespace)

	envs := commons.GetEnvironmentVariables()

	inspector := commons.CreateImageInspector(&cfg.ImageInspectorConfig, configmap.NewClientFor(clientset, cfg.TestkubeNamespace), secret.NewClientFor(clientset, cfg.TestkubeNamespace))
	var proContext intconfig.ProContext
	for {
		proContext, err = commons.ReadProContext(ctx, cfg, grpcClient)
		if err == nil {
			break
		}
		log.DefaultLogger.Errorw("cannot fetch pro-context from Control Plane, retrying", "error", err)
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			commons.ExitOnError("cannot connect to control plane", ctx.Err())
		case <-timer.C:
		}
	}

	// The maintenance mode (cordon, read-only) gates every place that starts new work or writes.
	maintenanceState := commons.NewMaintenanceWatcher(cfg, proContext, grpcClient)
	g.Go(func() error {
		return maintenanceState.Run(ctx)
	})

	gitopsNamespaces, err := intconfig.ParseGitOpsNamespaces(cfg.GitOpsNamespaces, cfg.TestkubeNamespace)
	commons.ExitOnError("parsing GITOPS_NAMESPACES", err)
	if cfg.GitOpsSyncKubernetesToCloudEnabled {
		commons.ExitOnError("checking GITOPS_NAMESPACES against the Control Plane", intconfig.ValidateGitOpsNamespaces(gitopsNamespaces, cfg.TestkubeNamespace, proContext))
	}

	// Scope the emitter lease to the AgentID so that agents for different
	// environments sharing the same namespace each get their own emitter leader.
	if proContext.Agent.ID != "" {
		emitterClusterID := fmt.Sprintf("%s-%s", event.DefaultLeaseClusterID, proContext.Agent.ID)
		eventsEmitter.SetLeaseClusterID(leasebackend.SanitizeForK8sName(emitterClusterID))
	}

	grpcTLSEnabled := !cfg.TestkubeProTLSInsecure

	// Configure SyncStore here as it is required for the SuperAgent migration.
	// This setup can be moved back down to just before the controller initialisation
	// when the SuperAgent migration has been removed.
	syncStore := syncgrpc.NewClient(grpcConn, log.DefaultLogger, proContext.APIKey, proContext.OrgID, proContext.TokenEnvID, grpcTLSEnabled)
	// A Control Plane that reads the environment-id header gets it on every call, so that an agent
	// of several Environments (GITOPS_NAMESPACES mappings) names the one of each call.
	syncStore.SendTokenEnvironment = proContext.MultiNamespaceSyncSupportedInControlPlane
	inventoryClient := inventorygrpc.NewClient(grpcConn, log.DefaultLogger, proContext.APIKey, proContext.OrgID, grpcTLSEnabled)
	// SUPER AGENT DEPRECATION MIGRATION
	// Run the migration function blocking further processing. We want the migration to run and succeed or to fail and
	// kill the program before any additional processing occurs to avoid any conflicts with the migration process and
	// to force migration of Agents.
	migrateSuperAgent(ctx, log.DefaultLogger,
		superAgentMigrationConfig{
			agentId: proContext.Agent.ID,
			apiKey:  proContext.APIKey,
			proContextControlPlaneHasSourceOfTruthCapability: proContext.HasSourceOfTruthCapability,
			proContextAgentIsSuperAgent:                      proContext.Agent.IsSuperAgent,
			forceSuperAgentMode:                              cfg.ForceSuperAgentMode,
			terminationLogPath:                               cfg.TerminationLogPath,
			namespace:                                        cfg.TestkubeNamespace,
		},
		grpcClient,
		kubeClient,
		syncStore,
		maintenanceState,
	)

	// Keep startup-time capabilities in sync with runtime flags.
	// The control plane enforces that the execution entitlement (runner/execution)
	// cannot be changed via this path. A read-only runner skips it (pkg/maintenance).
	if proContext.APIKey != "" {
		startupCapabilities := buildStartupCapabilities(cfg)
		// The agent's own flags decide every capability except execution, which
		// the Control Plane owns. Start from that list so the gates below have
		// an answer even when the Control Plane cannot be asked (or the runner is
		// read-only), and replace it with the stored set once the update succeeds.
		refreshStartupCapabilities := func() ([]cloud.AgentCapability, error) {
			updateCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			updateCtx = metadata.NewOutgoingContext(updateCtx, metadata.New(map[string]string{
				controlplaneclient.AgentSecretKeyMetadataName: proContext.APIKey,
				controlplaneclient.OrganizationIdMetadataName: proContext.OrgID,
				controlplaneclient.AgentIdMetadataName:        proContext.Agent.ID,
				controlplaneclient.EnvironmentIdMetadataName:  proContext.EnvID,
			}))
			// Read labels under the same 5s budget as the RPC so a stalled K8s lookup cannot
			// block startup. Label collection failure only suppresses the label refresh; the
			// runner-policy fields (runner_group, is_global) come from cfg and propagate
			// regardless so cluster-scope/routing changes still reach the control plane.
			//
			// We also suppress the label refresh when the Deployment exposes no user-configured
			// labels (only the synthetic "registration" marker would survive). Without this guard,
			// upgrading a runner whose labels were managed via `testkube update agent -l ...` and
			// never copied into Helm would silently overwrite those labels with an empty set on
			// the first reconnect. To opt back in, set runner.register.labels in the Helm values
			// (or annotate the Deployment with cfg.RunnerLabelsPrefix-prefixed keys).
			//
			// Likewise, we only refresh runner policy (runner_group / is_global) when the runner
			// has an explicit policy configured. An all-zero policy snapshot is indistinguishable
			// from "Independent" mode and from "unset", so without this guard we would silently
			// downgrade a Global or Grouped agent whose policy was set via the CLI but not in
			// Helm. Mode changes through Helm therefore require setting at least one of
			// runner.register.global / runner.register.groupName; demoting to Independent must be
			// done explicitly via `testkube update agent`.
			runnerLabels, hasUserLabels, labelsErr := collectRunnerRegistrationLabels(updateCtx, clientset, cfg)
			updateLabels := labelsErr == nil && hasUserLabels
			if labelsErr != nil {
				log.DefaultLogger.Warnw("skipping label refresh; cannot read deployment labels",
					"error", labelsErr.Error(),
				)
			} else if !hasUserLabels {
				log.DefaultLogger.Infow("skipping label refresh; runner deployment has no user-configured labels under prefix",
					"labelPrefix", cfg.RunnerLabelsPrefix,
				)
			}
			updateRunnerPolicy := cfg.RunnerGroup != "" || cfg.IsGlobal
			if !updateRunnerPolicy {
				log.DefaultLogger.Infow("skipping runner policy refresh; runner has no explicit policy configured",
					"runnerGroup", cfg.RunnerGroup,
					"isGlobal", cfg.IsGlobal,
				)
			}
			resp, err := grpcClient.UpdateAgentCapabilitiesOnStartup(updateCtx, &cloud.UpdateAgentCapabilitiesOnStartupRequest{
				Capabilities:       startupCapabilities,
				Labels:             runnerLabels,
				RunnerGroup:        cfg.RunnerGroup,
				IsGlobal:           cfg.IsGlobal,
				UpdateLabels:       updateLabels,
				UpdateRunnerPolicy: updateRunnerPolicy,
			})
			cancel()
			if err != nil {
				if status.Code(err) == codes.Unimplemented {
					log.DefaultLogger.Warnw("control plane does not support startup capability update endpoint",
						"capabilities", stringifyCapabilities(startupCapabilities),
						"error", err.Error(),
					)
				} else {
					log.DefaultLogger.Errorw("failed to update startup capabilities in control plane",
						"capabilities", stringifyCapabilities(startupCapabilities),
						"error", err.Error(),
					)
				}
				return nil, err
			}
			log.DefaultLogger.Infow("updated startup capabilities in control plane",
				"capabilities", stringifyCapabilities(resp.Capabilities),
			)
			return resp.Capabilities, nil
		}
		if commons.ApplyStartupCapabilities(&proContext.Agent, startupCapabilities, maintenanceState, refreshStartupCapabilities) {
			// Read-only at startup: send the refresh once the runner may write again.
			g.Go(func() error {
				return commons.RefreshWhenWritable(ctx, maintenanceState, cfg.MaintenancePollInterval, refreshStartupCapabilities)
			})
		}
	}

	testWorkflowResultsRepository := cloudtestworkflow.NewCloudRepository(grpcClient, &proContext)
	testWorkflowOutputRepository := cloudtestworkflow.NewCloudOutputRepository(grpcClient, cfg.StorageSkipVerify, &proContext)
	webhookRepository := cloudwebhook.NewCloudRepository(grpcClient, &proContext)
	artifactStorage := cloudartifacts.NewCloudArtifactsStorage(grpcClient, &proContext)
	// Build new client
	client := controlplaneclient.New(grpcClient, proContext, controlplaneclient.ClientOptions{
		StorageSkipVerify: cfg.StorageSkipVerify,
		Runtime: controlplaneclient.RuntimeConfig{
			Namespace: cfg.TestkubeNamespace,
		},
		SendTimeout: cfg.TestkubeProSendTimeout,
		RecvTimeout: cfg.TestkubeProRecvTimeout,
	}, log.DefaultLogger)

	cloudTestTriggersClient := testtriggerclient.NewCloudTestTriggerClient(client)

	var (
		testWorkflowsClient         testworkflowclient.TestWorkflowClient
		testWorkflowTemplatesClient testworkflowtemplateclient.TestWorkflowTemplateClient
		testTriggersClient          testtriggerclient.TestTriggerClient
		useCloudTestTriggers        bool
	)
	if proContext.CloudStorage {
		log.DefaultLogger.Info("using cloud storage clients for test workflows and test workflow templates")
		testWorkflowsClient = testworkflowclient.NewCloudTestWorkflowClient(client)
		testWorkflowTemplatesClient = testworkflowtemplateclient.NewCloudTestWorkflowTemplateClient(client, cfg.DisableOfficialTemplates)
		testTriggersClient = cloudTestTriggersClient
		useCloudTestTriggers = true
	} else {
		log.DefaultLogger.Info("using kubernetes clients for test workflows and test workflow templates")
		testWorkflowsClient, err = testworkflowclient.NewKubernetesTestWorkflowClient(kubeClient, kubeConfig, cfg.TestkubeNamespace)
		commons.ExitOnError("creating test workflow client", err)
		testWorkflowTemplatesClient, err = testworkflowtemplateclient.NewKubernetesTestWorkflowTemplateClient(kubeClient, kubeConfig, cfg.TestkubeNamespace,
			cfg.DisableOfficialTemplates, cfg.GlobalWorkflowTemplateInline)
		commons.ExitOnError("creating test workflow templates client", err)

		legacyTestTriggersClientForAPI := testtriggersclientv1.NewClient(kubeClient, cfg.TestkubeNamespace)
		testTriggersClient = testtriggerclient.NewKubernetesTestTriggerClient(legacyTestTriggersClientForAPI)
	}

	var workflowTriggersClient workflowtriggerclient.WorkflowTriggerClient
	if useCloudTestTriggers {
		// Cloud-connected mode: poll control plane for v2 triggers, same as TestTrigger.
		workflowTriggersClient = workflowtriggerclient.NewCloudWorkflowTriggerClient(client)
	} else {
		workflowTriggersClient = workflowtriggerclient.NewKubernetesWorkflowTriggerClient(kubeClient, cfg.TestkubeNamespace)
	}

	if !useCloudTestTriggers && !cfg.DisableTestTriggers && shouldUseCloudTestTriggers(proContext) {
		log.DefaultLogger.Infow("control plane is source of truth, using cloud test trigger client")
		testTriggersClient = cloudTestTriggersClient
		workflowTriggersClient = workflowtriggerclient.NewCloudWorkflowTriggerClient(client)
		useCloudTestTriggers = true
	}
	useTestTriggerControlPlane := cfg.TestTriggerControlPlane || useCloudTestTriggers

	err = testworkflowtemplateclient.CleanUpOldHelmTemplates(ctx, kubeClient, kubeConfig, cfg.TestkubeNamespace)
	if err != nil {
		log.DefaultLogger.Warnw("cannot clean up old helm templates", "error", err.Error())
	}

	defaultExecutionNamespace := cfg.TestkubeNamespace
	if cfg.DefaultExecutionNamespace != "" {
		defaultExecutionNamespace = cfg.DefaultExecutionNamespace
	}
	serviceAccountNames := map[string]string{
		defaultExecutionNamespace: cfg.JobServiceAccountName,
	}
	// Pro edition only (tcl protected code)
	if cfg.TestkubeExecutionNamespaces != "" {
		if mode != common.ModeAgent {
			commons.ExitOnError("execution namespaces", common.ErrNotSupported)
		}

		serviceAccountNames = schedulertcl.GetServiceAccountNamesFromConfig(serviceAccountNames, cfg.TestkubeExecutionNamespaces)
	}

	// Transfer common environment variables
	commonEnvVariables := make([]corev1.EnvVar, 0)
	for _, envName := range cfg.TransferEnvVariables {
		if value := os.Getenv(envName); value != "" {
			commonEnvVariables = append(commonEnvVariables, corev1.EnvVar{Name: envName, Value: value})
		}
	}

	// Build internal execution worker
	testWorkflowProcessor := presets.NewOpenSource(inspector)
	// Pro edition only (tcl protected code)
	if mode == common.ModeAgent {
		testWorkflowProcessor = presets.NewPro(inspector)
	}
	executionWorker := services.CreateExecutionWorker(clientset, cfg, clusterId, proContext.Agent.ID, serviceAccountNames, testWorkflowProcessor, map[string]string{
		testworkflowconfig.FeatureFlagCloudStorage: fmt.Sprintf("%v", cfg.FeatureCloudStorage),
	}, commonEnvVariables, true, defaultExecutionNamespace)

	runnerOpts := runner2.Options{
		ClusterID:           clusterId,
		DefaultNamespace:    defaultExecutionNamespace,
		ServiceAccountNames: serviceAccountNames,
		StorageSkipVerify:   cfg.StorageSkipVerify,
	}
	if cfg.GlobalWorkflowTemplateInline != "" {
		runnerOpts.GlobalTemplate = runner2.GlobalTemplateInline(cfg.GlobalWorkflowTemplateInline)
	} else if cfg.GlobalWorkflowTemplateName != "" {
		runnerOpts.GlobalTemplate = runner2.GlobalTemplateSourced(testWorkflowTemplatesClient, cfg.GlobalWorkflowTemplateName)
	}
	runner := runner2.New(
		executionWorker,
		configMapConfig,
		client,
		eventsEmitter,
		metrics,
		proContext,
		cfg.DisableDefaultAgent,
		runnerOpts.StorageSkipVerify,
		cfg.TestWorkflowLogArchiveRequired,
		runnerOpts.GlobalTemplate,
	)
	runnerService := runner2.NewService(
		log.DefaultLogger,
		eventsEmitter,
		client,
		testworkflowconfig.ControlPlaneConfig{
			DashboardUrl:   proContext.DashboardURI,
			CDEventsTarget: cfg.CDEventsTarget,
		},
		proContext,
		executionWorker,
		runnerOpts,
		runner,
	)

	runnerClient := runnergrpc.NewClient(
		grpcConn,
		log.DefaultLogger,
		runner,
		proContext.APIKey,
		proContext.OrgID,
		grpcTLSEnabled,
		testworkflowconfig.ControlPlaneConfig{
			DashboardUrl:   proContext.DashboardURI,
			CDEventsTarget: cfg.CDEventsTarget,
		},
		testWorkflowsClient,
		runnergrpc.WithPollInterval(cfg.RunnerPollInterval),
		runnergrpc.WithCallTimeout(cfg.RunnerCallTimeout),
		runnergrpc.WithMaxPollBackoff(cfg.RunnerPollMaxBackoff),
		runnergrpc.WithStartConcurrency(cfg.RunnerStartConcurrency),
		runnergrpc.WithMaintenance(maintenanceState),
	)

	if !cfg.DisableRunner {
		g.Go(func() error {
			log.DefaultLogger.Info("starting runner RPC client for execution updates.")
			var eg errgroup.Group
			eg.Go(func() error {
				// Start the older service but without the legacy execution RPC loop.
				return runnerService.Start(ctx, false)
			})
			eg.Go(func() error {
				return runnerClient.Start(ctx, proContext.EnvID)
			})
			return eg.Wait()
		})
	}

	testWorkflowExecutor := testworkflowexecutor.New(
		grpcClient,
		cfg.TestkubeProAPIKey,
		eventsEmitter,
		runnerService,
		proContext.OrgID,
		proContext.EnvID,
		proContext.Agent.ID,
		testworkflowexecutor.WithMaintenance(maintenanceState),
	)

	// Initialize event handlers
	if !cfg.DisableWebhooks {
		if (cfg.WebhookControlPlane || shouldUseCloudWebhooks(proContext)) && !cfg.EnableCloudWebhooks {
			agentLabels := make(map[string]string, len(proContext.Agent.Labels)+2)
			for k, v := range proContext.Agent.Labels {
				agentLabels[k] = v
			}
			if proContext.Agent.ID != "" {
				agentLabels["id"] = proContext.Agent.ID
			}
			if proContext.Agent.Name != "" {
				agentLabels["name"] = proContext.Agent.Name
			}
			webhooksLoaderClient = cloudwebhookclient.NewCloudWebhookClient(client, proContext.EnvID, cfg.TestkubeNamespace, agentLabels, log.DefaultLogger)
			log.DefaultLogger.Infow("webhooks control plane sync enabled", "envID", proContext.EnvID)
		}
		log.DefaultLogger.Infow("registering webhook loader", "envID", proContext.EnvID, "orgID", proContext.OrgID)
		secretClient := secret.NewClientFor(clientset, cfg.TestkubeNamespace)
		webhookLoader := webhook.NewWebhookLoader(
			webhooksLoaderClient,
			webhook.WithTestWorkflowResultsRepository(testWorkflowResultsRepository),
			webhook.WithWebhookResultsRepository(webhookRepository),
			webhook.WithWebhookTemplateClient(webhookTemplatesClient),
			webhook.WithSecretClient(secretClient),
			webhook.WithMetrics(metrics),
			webhook.WithEnvs(envs),
			webhook.WithDashboardURI(proContext.DashboardURI),
			webhook.WithOrgID(proContext.OrgID),
			webhook.WithEnvID(proContext.EnvID),
			webhook.WithGRPCClient(grpcClient),
			webhook.WithAPIKey(proContext.APIKey),
			webhook.WithAgentID(proContext.Agent.ID),
			webhook.WithMaintenance(maintenanceState))
		eventsEmitter.RegisterLoader(webhookLoader)
		log.DefaultLogger.Infow("webhook loader registered")
	} else {
		log.DefaultLogger.Infow("webhooks disabled", "DISABLE_WEBHOOKS", cfg.DisableWebhooks)
	}
	websocketLoader := ws.NewWebsocketLoader()
	eventsEmitter.RegisterLoader(websocketLoader)
	if cfg.CDEventsTarget != "" {
		cdeventLoader, err := cdevent.NewCDEventLoader(cfg.CDEventsTarget, clusterId, cfg.TestkubeNamespace, proContext.DashboardURI, testkube.AllEventTypes)
		if err == nil {
			eventsEmitter.RegisterLoader(cdeventLoader)
		} else {
			log.DefaultLogger.Debugw("cdevents init error", "error", err.Error())
		}
	}
	if cfg.EnableK8sEvents {
		eventsEmitter.RegisterLoader(k8sevent.NewK8sEventLoader(clientset, cfg.TestkubeNamespace, testkube.AllEventTypes))
	}

	// Update the Prometheus metrics regarding the Test Workflow Execution
	eventsEmitter.RegisterLoader(testworkflowexecutionmetrics.NewLoader(ctx, metrics, proContext.DashboardURI))

	// Send the telemetry data regarding the Test Workflow Execution
	// TODO: Disable it if Control Plane does that
	eventsEmitter.RegisterLoader(testworkflowexecutiontelemetry.NewLoader(ctx, configMapConfig))

	// Update TestWorkflowExecution Kubernetes resource objects on status change
	eventsEmitter.RegisterLoader(testworkflowexecutions.NewLoader(ctx, cfg.TestkubeNamespace, kubeClient))

	g.Go(func() error {
		eventsEmitter.Listen(ctx)
		return nil
	})

	/////////////////////////////////
	// KUBERNETES CONTROLLER SETUP
	// The Control Plane resources the GitOps runner syncs, counted for the telemetry heartbeat.
	gitOpsSynced := synccontroller.NewSyncedResources()
	if cfg.EnableK8sControllers || cfg.GitOpsSyncKubernetesToCloudEnabled {
		// Initialise the controller runtime with our logger.
		ctrl.SetLogger(zapr.NewLogger(log.DefaultLogger.Desugar()))

		// Configure a scheme to include the required resource definitions.
		scheme, err := services.NewControllerScheme()
		commons.ExitOnError("configure kubernetes runtime scheme", err)

		// Configure the manager to use the defined scheme and to watch the namespaces of
		// GITOPS_NAMESPACES. A nil DefaultNamespaces watches every namespace.
		var watchedNamespaces map[string]cache.Config
		var loggedNamespaces any = []string{intconfig.GitOpsAllNamespaces}
		if !gitopsNamespaces.WatchesAll() {
			watchedNamespaces = make(map[string]cache.Config)
			for _, name := range gitopsNamespaces.Names() {
				watchedNamespaces[name] = cache.Config{}
			}
			loggedNamespaces = gitopsNamespaces.Names()
		}
		log.DefaultLogger.Infow("kubernetes controller manager", "namespaces", loggedNamespaces, "leaderElection", !cfg.LeaderElectionDisabled)

		// Executions run only in the agent namespace, whatever GITOPS_NAMESPACES watches. The
		// manager resolves every object listed here when it is created, so a kind is listed only
		// when its controller runs: a GitOps-only agent may lack the TestWorkflowExecution CRD.
		cachedByObject := map[ctrlclient.Object]cache.ByObject{}
		if cfg.EnableK8sControllers {
			cachedByObject[&testworkflowsv1.TestWorkflowExecution{}] = cache.ByObject{
				Namespaces: map[string]cache.Config{cfg.TestkubeNamespace: {}},
			}
		}
		mgr, err := manager.New(kubeConfig, manager.Options{
			Scheme: scheme,
			Cache: cache.Options{
				DefaultNamespaces: watchedNamespaces,
				ByObject:          cachedByObject,
			},
			LeaderElection:          !cfg.LeaderElectionDisabled,
			LeaderElectionNamespace: cfg.TestkubeNamespace,
			// The lease carries APIServerFullname, as the emitter lease does, so two agents
			// in one namespace each elect their own leader.
			LeaderElectionID:              leasebackend.SanitizeForK8sName("testkube-controllers-" + cfg.APIServerFullname),
			LeaderElectionReleaseOnCancel: true,
		})
		commons.ExitOnError("creating kubernetes controller manager", err)

		// Create Sync Controllers
		if proContext.CloudStorageSupportedInControlPlane && cfg.GitOpsSyncKubernetesToCloudEnabled {
			// Each resource syncs into the Environment that GITOPS_NAMESPACES maps its namespace to.
			syncTarget := syncagent.TargetFunc(func(ns string) syncagent.Target {
				return syncagent.Target{Namespace: ns, EnvironmentID: gitopsNamespaces.EnvironmentID(ns, proContext.TokenEnvID)}
			})
			// A read-only runner holds its sync writes back; the controllers retry them afterwards.
			gitopsStore := syncagent.NewMaintenanceStore(syncStore, maintenanceState)
			err = synccontroller.NewTestTriggerSyncController(mgr, gitopsStore, syncTarget)
			commons.ExitOnError("creating TestTrigger sync controller", err)
			err = synccontroller.NewWorkflowTriggerSyncController(mgr, gitopsStore, syncTarget)
			commons.ExitOnError("creating WorkflowTrigger sync controller", err)
			err = synccontroller.NewTestWorkflowSyncController(mgr, gitopsStore, syncTarget)
			commons.ExitOnError("creating TestWorkflow sync controller", err)
			err = synccontroller.NewTestWorkflowTemplateSyncController(mgr, gitopsStore, syncTarget)
			commons.ExitOnError("creating TestWorkflowTemplate sync controller", err)
			err = synccontroller.NewWebhookSyncController(mgr, gitopsStore, syncTarget)
			commons.ExitOnError("creating Webhook sync controller", err)
			err = synccontroller.NewWebhookTemplateSyncController(mgr, gitopsStore, syncTarget)
			commons.ExitOnError("creating WebhookTemplate sync controller", err)
			// Control Plane resources, such as Insights boards, are synced only when the runner is
			// told to, and then only to a Control Plane that takes their kind, and only the kinds
			// whose CRD is installed and readable here.
			switch {
			case !cfg.GitOpsSyncControlPlaneResourcesEnabled:
			case len(proContext.ControlPlaneResourceCapabilities) == 0:
				log.DefaultLogger.Infow("not syncing Control Plane resources: the Control Plane does not take them")
			default:
				// nil, when every namespace is watched, checks the access cluster-wide.
				var accessNamespaces []string
				if !gitopsNamespaces.WatchesAll() {
					accessNamespaces = gitopsNamespaces.Names()
				}
				err = synccontroller.NewControlPlaneResourceSyncControllers(ctx, mgr, gitopsStore, accessNamespaces, syncTarget, proContext.ControlPlaneResourceCapabilities, gitOpsSynced, log.DefaultLogger)
				commons.ExitOnError("creating Control Plane resource sync controllers", err)
			}
		}

		// Initialise controllers
		if cfg.EnableK8sControllers {
			err = controller.NewTestWorkflowExecutionExecutorController(mgr, testWorkflowExecutor, cfg.TestkubeNamespace)
			commons.ExitOnError("creating TestWorkflowExecution controller", err)
		}

		// Finally start the manager.
		g.Go(func() error {
			return mgr.Start(ctx)
		})
	}

	// Create HTTP server
	log.DefaultLogger.Infow("creating HTTP server...", "port", cfg.APIServerPort)
	httpServer := server.NewServer(server.Config{Port: cfg.APIServerPort, EnableTracing: cfg.TracingEnabled})
	httpServer.Routes.Use(cors.New())

	// Report a stalled execution poll loop through readiness. /health answers
	// unconditionally, so a runner that has stopped consuming work looks healthy
	// to Kubernetes for as long as the process stays up - which is exactly how a
	// burst-induced stall went unnoticed for hours.
	if !cfg.DisableRunner {
		httpServer.AddReadinessCheck("runner-execution-updates", func() error {
			return runnerClient.Healthy(time.Now(), cfg.RunnerPollStaleAfter)
		})
	}

	isStandalone := mode == common.ModeStandalone
	var executionController scheduling.Controller
	if isStandalone && controlPlane != nil {
		executionController = controlPlane.ExecutionController
	}

	api := apiv1.NewTestkubeAPI(
		isStandalone,
		executionController,
		clusterId,
		cfg.TestkubeNamespace,
		testWorkflowResultsRepository,
		testWorkflowOutputRepository,
		artifactStorage,
		webhooksClient,
		webhookTemplatesClient,
		testTriggersClient,
		workflowTriggersClient,
		testWorkflowsClient,
		testworkflowsclientv1.NewClient(kubeClient, cfg.TestkubeNamespace),
		testWorkflowTemplatesClient,
		testworkflowsclientv1.NewTestWorkflowTemplatesClient(kubeClient, cfg.TestkubeNamespace),
		configMapConfig,
		secretManager,
		secretConfig,
		executionWorker,
		eventsEmitter,
		websocketLoader,
		metrics,
		&proContext,
		cfg.TestkubeHelmchartVersion,
		serviceAccountNames,
		cfg.TestkubeDockerImageVersion,
		testWorkflowExecutor,
		cfg.ExportArchiveMaxSize,
	)
	api.Maintenance = maintenanceState
	api.ClusterDiscoverer = clusterdiscovery.New(clientset, cfg.TestkubeNamespace).WithSchemas(apiextClient)
	api.Init(httpServer)

	// Push a cluster-resources snapshot to the CP on startup, on CRD informer
	// events, and as an hourly safety net. The CP caches it to render the
	// TestTrigger resourceRef picker (see AgentInventoryService).
	if intconfig.ShouldPushClusterInventory(proContext, cfg.DisableTestTriggers) {
		crdNotifier := inventorycontroller.StartCRDChangeNotifier(ctx, apiextClient, log.DefaultLogger)
		clusterResourcesController := &inventorycontroller.ClusterResourcesController{
			Discoverer:  api.ClusterDiscoverer,
			Pusher:      inventoryClient,
			Notifier:    crdNotifier,
			Log:         log.DefaultLogger,
			Maintenance: maintenanceState,
		}
		g.Go(func() error { return clusterResourcesController.Run(ctx) })
	}

	log.DefaultLogger.Info("starting agent service")

	shouldRunAgent := shouldRunDefaultAgent(cfg, proContext)
	shouldRunEventReader := shouldRunAgent || shouldRunWebhookEventReader(cfg, proContext)
	shouldRunHealthcheck := shouldRunGitOpsHealthcheck(cfg, shouldRunAgent)
	var agentHandle *agent.Agent
	if shouldRunAgent || shouldRunEventReader || shouldRunHealthcheck {
		var err error
		agentHandle, err = agent.NewAgent(
			log.DefaultLogger,
			httpServer.Mux.Handler(),
			grpcClient,
			clusterId,
			cfg.TestkubeClusterName,
			&proContext,
			cfg.TestkubeDockerImageVersion,
			eventsEmitter,
		)
		commons.ExitOnError("starting agent", err)
	}
	if shouldRunAgent {
		leaderTasks = append(leaderTasks, leader.Task{
			Name: "agent",
			Start: func(taskCtx context.Context) error {
				err := agentHandle.Run(taskCtx)
				if err != nil && !errors.Is(err, context.Canceled) {
					commons.ExitOnError("running agent", err)
				}
				return err
			},
		})
		eventsEmitter.Register(agentHandle)
	}
	if shouldRunHealthcheck {
		leaderTasks = append(leaderTasks, leader.Task{
			Name: "agent-healthcheck",
			Start: func(taskCtx context.Context) error {
				err := agentHandle.RunHealthcheck(taskCtx)
				if err != nil && !errors.Is(err, context.Canceled) {
					commons.ExitOnError("running agent healthcheck", err)
				}
				return err
			},
		})
	}
	if shouldRunEventReader {
		leaderTasks = append(leaderTasks, leader.Task{
			Name: "agent-event-reader",
			Start: func(taskCtx context.Context) error {
				err := agentHandle.RunEventReader(taskCtx)
				if err != nil && !errors.Is(err, context.Canceled) {
					commons.ExitOnError("running agent event reader", err)
				}
				return err
			},
		})
	}

	var triggerService *triggers.Service
	if !cfg.DisableTestTriggers {
		k8sCfg, err := k8sclient.GetK8sClientConfig()
		commons.ExitOnError("getting k8s client config", err)
		testkubeClientset, err := testkubeclientset.NewForConfig(k8sCfg)
		commons.ExitOnError("creating TestKube Clientset", err)
		// TODO: Check why this simpler options is not working
		// testkubeClientset := testkubeclientset.New(clientset.RESTClient())

		var triggersLeaseBackend leasebackend.Repository
		if controlPlane != nil {
			triggersLeaseBackend = controlPlane.GetRepositoryManager().LeaseBackend()
		} else {
			// Fallback: Kubernetes Lease-based coordination (no external DB required)
			triggersLeaseBackend = leasebackendk8s.NewK8sLeaseBackend(
				clientset,
				"testkube-triggers-lease",
				cfg.TestkubeNamespace,
				leasebackendk8s.WithLeaseName(cfg.TestkubeLeaseName),
			)
		}

		triggerClusterID := triggers.DefaultClusterID
		if proContext.Agent.ID != "" {
			triggerClusterID = fmt.Sprintf("%s-%s", triggerClusterID, proContext.Agent.ID)
		}
		triggerClusterID = leasebackend.SanitizeForK8sName(triggerClusterID)

		triggerService = triggers.NewService(
			cfg.RunnerName,
			clientset,
			testkubeClientset,
			testWorkflowsClient,
			testTriggersClient,
			triggersLeaseBackend,
			log.DefaultLogger,
			eventBus,
			metrics,
			executionWorker,
			testWorkflowExecutor,
			testWorkflowResultsRepository,
			&proContext,
			triggers.WithHostnameIdentifier(),
			triggers.WithClusterID(triggerClusterID),
			triggers.WithTestkubeNamespace(cfg.TestkubeNamespace),
			triggers.WithWatcherNamespaces(cfg.TestkubeWatcherNamespaces),
			triggers.WithTestTriggerControlPlane(useTestTriggerControlPlane),
			triggers.WithWorkflowTriggersClient(workflowTriggersClient),
			triggers.WithEventLabels(cfg.EventLabels),
			triggers.WithDynamicClient(dynamicClient),
			triggers.WithLeaseCheckInterval(leaseCheckInterval),
			triggers.WithLeaderElectionDisabled(cfg.LeaderElectionDisabled),
			triggers.WithMaintenance(maintenanceState),
		)

		// Start git content informer when enabled for trigger source-of-truth (cloud or OSS).
		if services.ShouldRunGitInformer(useTestTriggerControlPlane, useCloudTestTriggers, proContext) {
			informerWatcherNamespaces := cfg.TestkubeWatcherNamespaces
			if !useTestTriggerControlPlane && strings.TrimSpace(informerWatcherNamespaces) == "" {
				informerWatcherNamespaces = cfg.TestkubeNamespace
			}

			triggerService.RegisterLeaderTask(leader.Task{
				Name: "git-informer",
				Start: func(taskCtx context.Context) error {
					gitinformer.NewInformer(testTriggersClient, triggerService, cfg.TestkubeNamespace, proContext.EnvID, gitinformer.Options{
						ReconcileInterval:   cfg.TestTriggerGitInformerReconcileInterval,
						RepoDepth:           cfg.TestTriggerGitInformerRepoDepth,
						ListTimeoutSeconds:  cfg.TestTriggerGitInformerListTimeout,
						MaxCommitsScan:      cfg.TestTriggerGitInformerMaxCommitsScan,
						PullRetries:         cfg.TestTriggerGitInformerPullRetries,
						PullRetryDelay:      cfg.TestTriggerGitInformerPullRetryDelay,
						WatcherNamespaces:   informerWatcherNamespaces,
						KubeClient:          clientset,
						GitHubTokenProvider: client,
					}).Reconcile(taskCtx)
					return nil
				},
			})
		} else if useTestTriggerControlPlane && useCloudTestTriggers && proContext.EnvID == "" {
			log.DefaultLogger.Warnw("git informer: skipping start",
				"reason", "cloud test trigger client requires non-empty environment ID",
				"useTestTriggerControlPlane", useTestTriggerControlPlane,
				"useCloudTestTriggers", useCloudTestTriggers,
			)
		}

		log.DefaultLogger.Info("starting trigger service")
		g.Go(func() error {
			triggerService.Run(ctx)
			return nil
		})
	} else {
		log.DefaultLogger.Info("test triggers are disabled")
	}

	// telemetry based functions
	capabilities := services.AgentCapabilities(cfg)
	leaderTasks = append(leaderTasks, leader.Task{
		Name: "telemetry-heartbeat",
		Start: func(taskCtx context.Context) error {
			services.HandleTelemetryHeartbeat(taskCtx, clusterId, configMapConfig, capabilities, gitOpsSynced.Counts)
			return nil
		},
	})

	log.DefaultLogger.Infow(
		"testkube API Server started successfully",
		"telemetryEnabled", telemetryEnabled,
		"clusterId", clusterId,
		"namespace", cfg.TestkubeNamespace,
		"executionNamespace", cfg.DefaultExecutionNamespace,
		"version", version.Version,
		"startupTime", time.Since(startTime),
	)
	log.DefaultLogger.Infow("api endpoints ready",
		"httpPort", cfg.APIServerPort,
		"grpcPort", cfg.GRPCServerPort,
	)

	if cfg.EnableDebugServer {
		debugSrv := debug.NewDebugServer(cfg.DebugListenAddr)

		g.Go(func() error {
			log.DefaultLogger.Infof("starting debug pprof server")
			return debugSrv.ListenAndServe()
		})
	}

	// When Control Plane has Source of Truth capability and the agent has been migrated
	// (no longer a SuperAgent), cron scheduling is delegated to CP.
	// The agent should not run its own cron scheduler to avoid double executions.
	// SuperAgents must continue running local cron until migration completes.
	if proContext.HasSourceOfTruthCapability && !proContext.Agent.IsSuperAgent {
		log.DefaultLogger.Infow("Control Plane has Source of Truth capability - cron scheduling delegated to cloud")
	} else if commons.CronJobsEnabled(cfg) {
		schedulableResourceWatcher := cronjobtestworkflow.New(
			log.DefaultLogger,
			testWorkflowsClient,
			testWorkflowTemplatesClient,
			proContext.EnvID,
		)
		scheduleManager := robfig.New(
			log.DefaultLogger,
			testWorkflowExecutor,
			proContext.APIKey != "",
			robfig.WithMaintenance(maintenanceState),
		)
		cronService := cronjob.NewService(
			log.DefaultLogger,
			scheduleManager,
			schedulableResourceWatcher.WatchTestWorkflows,
			schedulableResourceWatcher.WatchTestWorkflowTemplates,
		)
		leaderTasks = append(leaderTasks, leader.Task{
			Name: "cron-scheduler",
			Start: func(taskCtx context.Context) error {
				scheduleManager.Start()
				go func() {
					<-taskCtx.Done()
					scheduleManager.Stop()
				}()
				cronService.Run(taskCtx)
				return nil
			},
		})
	} else {
		log.DefaultLogger.Infow("Not configured to handle cronjobs")
	}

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
	if commons.StepCacheVolumeEnabled(cfg) {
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
		retention += stepCachePublicationGrace

		// What this agent knows about its own running executions, so that its sweep
		// does not depend on reading that back out of a lease file the step's own
		// container may have made unwritable.
		live := &liveInboxes{}

		sweeper := &volume.Sweeper{
			Root:      cfg.TestkubeStepCacheVolumeMountPath,
			Retention: retention,
			Interval:  cfg.TestkubeStepCacheVolumeSweepInterval,
			LeaseTTL:  stepCacheLeaseTTL,
			Protected: live.contains,
			OnError: func(err error) {
				log.DefaultLogger.Errorw("failed to sweep the step cache volume", "error", err)
			},
		}
		leaderTasks = append(leaderTasks, leader.Task{
			Name: "step-cache-volume-sweeper",
			Start: func(taskCtx context.Context) error {
				// Renewed before the first sweep, not alongside it, and the sweep does
				// not start until it succeeds: Sweeper.Run sweeps as soon as it starts,
				// and an agent that has just taken over holds no leases yet - every live
				// inbox would look abandoned, and be unlinked from under the pod still
				// writing to it.
				if !awaitStepCacheLeases(taskCtx, executionWorker, cfg.TestkubeStepCacheVolumeMountPath, live) {
					return nil
				}
				go runStepCacheLeaseRenewal(taskCtx, executionWorker, cfg.TestkubeStepCacheVolumeMountPath, live)
				return sweeper.Run(taskCtx)
			},
		})
	}

	// Release the port before the real server binds it.
	stopStartupHealth()

	g.Go(func() error {
		log.DefaultLogger.Infow("http server starting...", "port", cfg.APIServerPort)
		return httpServer.Run(ctx)
	})

	if len(leaderTasks) > 0 {
		leaderIdentifier := resolveLeaderIdentifier()

		leaderClusterID := clusterId
		if leaderClusterID == "" {
			leaderClusterID = "testkube-core"
		} else {
			leaderClusterID = fmt.Sprintf("%s-core", leaderClusterID)
		}
		// Incorporate AgentID so that agents for different environments
		// coexisting in the same namespace get independent leases.
		if proContext.Agent.ID != "" {
			leaderClusterID = fmt.Sprintf("%s-%s", leaderClusterID, proContext.Agent.ID)
		}
		leaderClusterID = leasebackend.SanitizeForK8sName(leaderClusterID)

		coordinatorLogger := log.DefaultLogger.With("component", "leader-coordinator")
		leaderCoordinator := leader.New(leaderLeaseBackend, leaderIdentifier, leaderClusterID, coordinatorLogger,
			leader.WithCheckInterval(leaseCheckInterval),
			leader.WithLeaderElectionDisabled(cfg.LeaderElectionDisabled))
		for _, task := range leaderTasks {
			leaderCoordinator.Register(task)
		}

		g.Go(func() error {
			return leaderCoordinator.Run(ctx)
		})
	}

	if err := g.Wait(); err != nil {
		log.DefaultLogger.Fatalf("Testkube is shutting down: %v", err)
	}
}

const defaultLeaseCheckInterval = 5 * time.Second
const remoteControlPlaneRetryDelay = 5 * time.Second

func connectToRemoteControlPlane(ctx context.Context, cfg *intconfig.Config) (*grpc.ClientConn, error) {
	for {
		conn, err := agentclient.NewGRPCConnectionWithTracing(
			ctx,
			cfg.TestkubeProTLSInsecure,
			cfg.TestkubeProSkipVerify,
			cfg.TestkubeProURL,
			cfg.TestkubeProCAFile, //nolint
			log.DefaultLogger,
			cfg.TracingEnabled,
		)
		if err == nil {
			return conn, nil
		}
		log.DefaultLogger.Errorw("connecting to remote Control Plane failed, retrying",
			"url", cfg.TestkubeProURL,
			"error", err,
			"retryIn", remoteControlPlaneRetryDelay,
		)
		timer := time.NewTimer(remoteControlPlaneRetryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// resolveLeaseCheckInterval validates the configured lease check interval. The lease
// expires after leasebackend.DefaultMaxLeaseDuration, so checking/renewing less often
// than that would let the lease lapse between checks and cause leadership churn. We
// keep a safety margin (half the lease duration) and clamp anything larger.
func resolveLeaseCheckInterval(interval time.Duration) time.Duration {
	if interval <= 0 {
		return defaultLeaseCheckInterval
	}
	if maxSafe := leasebackend.DefaultMaxLeaseDuration / 2; interval > maxSafe {
		log.DefaultLogger.Warnw("configured lease check interval is too high relative to the lease duration; clamping to avoid leadership churn",
			"configured", interval.String(),
			"clamped", maxSafe.String(),
			"leaseDuration", leasebackend.DefaultMaxLeaseDuration.String())
		return maxSafe
	}
	return interval
}

func resolveEventEmitterReconcileInterval(interval time.Duration) time.Duration {
	if interval <= 0 {
		return event.DefaultReconcileInterval
	}
	return interval
}

func resolveLeaderIdentifier() string {
	if podName := os.Getenv("POD_NAME"); podName != "" {
		return podName
	}

	if host, err := os.Hostname(); err == nil && host != "" {
		return host
	}

	return fmt.Sprintf("testkube-core-%d", time.Now().UnixNano())
}

func buildStartupCapabilities(cfg *intconfig.Config) []cloud.AgentCapability {
	caps := make([]cloud.AgentCapability, 0, 4)
	if !cfg.DisableRunner {
		caps = append(caps, cloud.AgentCapability_AGENT_CAPABILITY_RUNNER)
		caps = append(caps, cloud.AgentCapability_AGENT_CAPABILITY_EXECUTION)
	}
	if !cfg.DisableTestTriggers {
		caps = append(caps, cloud.AgentCapability_AGENT_CAPABILITY_LISTENER)
	}
	if !cfg.DisableWebhooks {
		if cfg.EnableCloudWebhooks {
			// The presence of an agent with this capability within an
			// environment toggles Webhooks for the environment from
			// being emitted by the agent to being emitted by the
			// control plane.
			caps = append(caps, cloud.AgentCapability_AGENT_CAPABILITY_CLOUD_WEBHOOKS)
		} else {
			caps = append(caps, cloud.AgentCapability_AGENT_CAPABILITY_WEBHOOKS)
		}
	}
	if cfg.GitOpsSyncKubernetesToCloudEnabled {
		caps = append(caps, cloud.AgentCapability_AGENT_CAPABILITY_GITOPS)
	}
	return caps
}

func stringifyCapabilities(capabilities []cloud.AgentCapability) []string {
	names := make([]string, len(capabilities))
	for i, c := range capabilities {
		names[i] = c.String()
	}
	return names
}

func getDeploymentLabels(ctx context.Context, clientset kubernetes.Interface, namespace, deploymentName string, labelPrefix string) (map[string]string, error) {
	labels := map[string]string{}
	if deploymentName == "" {
		return labels, nil
	}

	deploy, err := clientset.AppsV1().Deployments(namespace).Get(ctx, deploymentName, metav1.GetOptions{})
	if err != nil {
		log.DefaultLogger.Warnw("cannot read deployment labels", "deployment", deploymentName, "error", err.Error())
		return nil, err
	}
	log.DefaultLogger.Debugw("deployment found", "deployment_name", deploymentName, "deployment_labels", deploy.Labels)
	for k, v := range deploy.Labels {
		if strings.HasPrefix(k, labelPrefix) {
			shortKey := strings.TrimPrefix(k, labelPrefix)
			if shortKey != "" {
				labels[shortKey] = v
			}
		}
	}
	return labels, nil
}

// collectRunnerRegistrationLabels returns the runner-supplied label set used both at
// initial Register and on every reconnect via UpdateAgentCapabilitiesOnStartup. Keeping a
// single source of truth avoids drift between the two paths.
//
// The error return distinguishes a Kubernetes Deployment lookup failure (which would
// otherwise produce a near-empty label set) from a Deployment with no matching labels.
// Callers that send these labels as authoritative MUST skip the update on error.
//
// The hasUserLabels return is true only when the Deployment exposed at least one
// user-configured label matching cfg.RunnerLabelsPrefix (the synthetic "registration"
// marker does not count). Reconnect-time refresh callers MUST gate UpdateLabels on this
// so that a runner with no Helm-managed labels does not clobber labels previously set via
// `testkube update agent -l ...` against the Control Plane.
func collectRunnerRegistrationLabels(ctx context.Context, clientset kubernetes.Interface, cfg *intconfig.Config) (map[string]string, bool, error) {
	labels, err := getDeploymentLabels(ctx, clientset, cfg.TestkubeNamespace, cfg.APIServerFullname, cfg.RunnerLabelsPrefix)
	if err != nil {
		return nil, false, err
	}
	hasUserLabels := len(labels) > 0
	if labels == nil {
		labels = map[string]string{}
	}
	labels["registration"] = "self"
	return labels, hasUserLabels, nil
}

// shouldUseCloudTestTriggers returns true when the agent has migrated off super-agent mode,
// and the Control Plane advertises source-of-truth support.
func shouldUseCloudTestTriggers(
	proContext intconfig.ProContext,
) bool {
	return proContext.HasSourceOfTruthCapability && !proContext.Agent.IsSuperAgent && proContext.EnvID != ""
}

// shouldUseCloudWebhooks returns true when the agent has migrated off super-agent mode,
// and the Control Plane advertises source-of-truth support.
func shouldUseCloudWebhooks(
	proContext intconfig.ProContext,
) bool {
	return proContext.HasSourceOfTruthCapability && !proContext.Agent.IsSuperAgent && proContext.EnvID != ""
}

// Disable the legacy agent once the control plane becomes the source of truth.
func shouldRunDefaultAgent(cfg *intconfig.Config, proContext intconfig.ProContext) bool {
	if cfg.DisableDefaultAgent {
		return false
	}
	return !proContext.HasSourceOfTruthCapability || proContext.Agent.IsSuperAgent
}

// The Control Plane shows an agent offline once it stops receiving traffic from it. Execution and
// webhooks call it every few seconds, but GitOps sync calls it only when a resource changes, so a
// GitOps-only runner sends health checks of its own.
func shouldRunGitOpsHealthcheck(cfg *intconfig.Config, runsDefaultAgent bool) bool {
	return cfg.GitOpsSyncKubernetesToCloudEnabled && cfg.DisableRunner && cfg.DisableWebhooks && !runsDefaultAgent
}

func shouldRunWebhookEventReader(cfg *intconfig.Config, proContext intconfig.ProContext) bool {
	if cfg.DisableWebhooks {
		return false
	}
	return shouldUseCloudWebhooks(proContext)
}
