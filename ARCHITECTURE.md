# Testkube Runner Architecture 

The Testkube Runner is 100% Open Source and can be run in two modes:

- In **Standalone Mode** (free), the Runner manages results/artifact storage, scheduling, triggering, etc. 
- In **Connected Mode** (commercial), core functionality is delegated to the Testkube Control Plane and the Runner primarily runs Workflows scheduled by the Control Plane and reports results back to it.

You can read more about the differences between the two deployment modes in the [Testkube Documentation](https://docs.testkube.io/articles/install/feature-comparison)

> **This document describes the high-level architecture of the Testkube Runner when run in Standalone Mode**

## Table of Contents

- [Core Components](#core-components)
  - [1. API Server](#1-api-server)
    - [Control Plane Connection](#control-plane-connection)
  - [2. Kubernetes Controllers](#2-kubernetes-controllers)
  - [3. TestWorkflow Execution Runtime](#3-testworkflow-execution-runtime)
  - [4. Execution Lineage and Reruns](#4-execution-lineage-and-reruns)
  - [5. Storage Layer](#5-storage-layer)
  - [6. Event System](#6-event-system)
  - [7. REST API](#7-rest-api)
  - [8. Prometheus Metrics Endpoint](#8-prometheus-metrics-endpoint)
  - [9. Health and Readiness Endpoints](#9-health-and-readiness-endpoints)
    - [Maintenance Mode](#maintenance-mode)
  - [10. Logging and Telemetry](#10-logging-and-telemetry)
  - [11. Kubernetes Custom Resource Definitions (CRDs)](#11-kubernetes-custom-resource-definitions-crds)
- [Kubernetes Deployment](#kubernetes-deployment)
- [CLI](#cli)
- [Related Documentation](#related-documentation)

## Core Components

### 1. API Server

**Entry Point**: [`cmd/api-server/main.go`](cmd/api-server/main.go)

The API server is the main service that:

- Exposes REST (HTTP) and gRPC APIs for managing tests, workflows, and executions
- Handles TestWorkflow execution requests
- Manages storage connections (PostgreSQL, MinIO, NATS)
- Runs Kubernetes controllers for watching CRDs
- Processes events and webhooks

**Key Packages**:

- [`internal/app/api/v1/`](internal/app/api/v1/) - HTTP/gRPC API handlers
- [`internal/config/`](internal/config/) - Configuration and environment variables
- [`pkg/server/`](pkg/server/) - HTTP/gRPC server setup

#### Control Plane Connection

**Location**: [`pkg/agent/client/`](pkg/agent/client/)

When running against a Control Plane, the agent opens a single long-lived gRPC connection and multiplexes every stream over it (notifications, service, parallel step, runner requests). Because HTTP/2 multiplexes onto one TCP connection, and kube-proxy or an Ingress only chooses a backend when a new connection is made, that connection determines which Control Plane replica the agent talks to for its whole lifetime.

The Control Plane recycles those connections with `GRPC_MAX_CONNECTION_AGE` (GOAWAY, default 30m, zero disables) so the load balancer can pick a different replica. The agent reconnects on any stream error; live notification streams resume from a `seqNo` replay buffer tied to the agent context, not the stream. An Ingress may reset the streams instead of forwarding the GOAWAY (Traefik does this), which costs the grace period but is otherwise handled.

[`client.go`](pkg/agent/client/client.go) owns credential selection (plaintext, verified TLS, loopback-local, `InsecureSkipVerify`), where only the verified-TLS mode is attempted unconditionally; the insecure modes require their respective env toggles.

Startup tolerates an unreachable Control Plane: the dial and the `ReadProContext` call retry instead of exiting, and `internal/startuphealth` answers the startup probe while they wait so Kubernetes does not restart the container mid-wait.

### 2. Kubernetes Controllers

**Location**: [`pkg/controller/`](pkg/controller/)

Controllers watch Kubernetes Custom Resource Definitions (CRDs) and trigger actions:

- **TestWorkflowExecution Controller** (`testworkflowexecutionexecutor.go`) - Watches `TestWorkflowExecution` CRDs and schedules TestWorkflow executions when CRDs are created/updated

Controllers are enabled via `ENABLE_K8S_CONTROLLERS=true` and use [controller-runtime](https://github.com/kubernetes-sigs/controller-runtime).

**GitOps sync controllers** (Connected Mode only): [`internal/sync/controller/`](internal/sync/controller/) holds a second set of reconcilers — one each for `TestWorkflow`, `TestWorkflowTemplate`, `TestTrigger`, `WorkflowTrigger`, `Webhook`, and `WebhookTemplate`, plus one generic reconciler for the Control Plane resource CRDs (`Board`, `MCPServer`, `LLMProvider`, `Skill`, `AIAgent` and `QualityGate`, [`controlplaneresource.go`](internal/sync/controller/controlplaneresource.go)) — that push Kubernetes resources into the Control Plane over the gRPC `SyncService` ([`internal/sync/grpc/`](internal/sync/grpc/)). They are registered separately in `cmd/api-server/main.go` behind `GITOPS_KUBERNETES_TO_CLOUD_ENABLED`, and the Control Plane resource reconciler also behind `GITOPS_CONTROLPLANE_RESOURCES_ENABLED` (default `false`). It syncs a kind only when the Control Plane advertises its family's capability: `controlplane-resources` for `Board`, `controlplane-resources-ai` for `MCPServer`, `LLMProvider` and `AIAgent`, `controlplane-resources-skills` for `Skill`, and `controlplane-resources-qualitygates` for `QualityGate` (see [`internal/sync/doc.go`](internal/sync/doc.go)). It reads the `SKILL.md` a `Skill` or an agent's own Skill selects with `skillFrom.configMapKeyRef` from its namespace, then checks each object with the shared `Normalize` before sending it through one generic `ControlPlaneResource` arm, and skips, with a warning, a kind whose CRD is not installed or that the runner may not read. The manager watches the namespaces of `GITOPS_NAMESPACES`, each mapped to an Environment. The runner sends the namespace of each resource and, once the Control Plane advertises `sync-multi-namespace`, the `environment-id` header on every call. The owner of a synced resource is the pair of runner and namespace. A name is unique within an Environment (a `Board` within the Organization), so a second resource of the same kind and name from another watched namespace is refused as a terminal error, and it takes the record over when the first one is deleted. Because the Control Plane grants exclusive ownership of a synced resource to a single GitOps runner, a sync it rejects as an ownership conflict is returned as a `reconcile.TerminalError` instead of being retried, so one runner cannot overwrite another's resources and cannot spin on a conflict it has no way to resolve. See [`internal/sync/doc.go`](internal/sync/doc.go) for the contract.

### 3. TestWorkflow Execution Runtime

Testkube uses [Test Workflows](https://docs.testkube.io/articles/test-workflows) as an abstraction layer for running any kind of test inside Kubernetes.

**TestWorkflow Init**: [`cmd/testworkflow-init/`](cmd/testworkflow-init/)

- Initializes TestWorkflow execution containers
- Orchestrates TestWorkflow step groups and parallel execution
- Handles container lifecycle and coordination

**TestWorkflow Toolkit**: [`cmd/testworkflow-toolkit/`](cmd/testworkflow-toolkit/)

- Runtime utilities for TestWorkflow containers
- Artifact collection and upload
- Log streaming and aggregation

**Execution Logic**: [`pkg/testworkflows/`](pkg/testworkflows/)

- Core TestWorkflow executor (`testworkflowexecutor/`)
- TestWorkflow processing and step execution
- Result aggregation and status management
- Execution worker (`executionworker/`): applies the workflow to Kubernetes, watches the job and pod, and stops executions. When a caller aborts or cancels an execution, it passes an actor code, a reason code, and an optional detail in `DestroyOptions`, and the worker writes them into the job annotations `testkube.io/termination-actor`, `testkube.io/termination-reason`, and `testkube.io/termination-detail`. The result reader renders the words for both codes, so the stored error message names the component that stopped the execution and, when there is one, the cause.
- Runner gRPC client (`pkg/runner/grpc/`): receives execution starts from the control plane. When the runner cannot start an execution, the client reads the reason code from the `StartError` in the error chain and declines the execution with the code and the error text, so the control plane stores the cause on the execution.

### 4. Execution Lineage and Reruns

A rerun descends from a specific earlier execution, and `TestWorkflowExecutionLineage` (`baseId`, `rootId`, `attempt`) is what records that. It is written for **every** execution, not only reruns: an original run is its own root at attempt 1, so "every execution of chain R" is one predicate and includes the original. In SQL that predicate is `COALESCE(lineage_root_id, id) = R`, not the bare column: a row written before lineage existed carries NULL there and is its own root, so a bare-column query would find a rerun of a legacy execution but not the original it descends from. The chain index is built on the same expression.

**Propagation**: only the base execution id travels on the wire, as `ScheduleRequest.base_execution_id` - a caller able to assert a root or an attempt could forge a chain. The scheduler derives the rest:

```
ScheduleRequest.base_execution_id
  -> Enqueuer.deriveLineage         (loads the base; root carried down, attempt + 1)
  -> execution record               (lineage_base_id / lineage_root_id / lineage_attempt)
  -> ExecutionStart.lineage         (every writer must read it back off the record)
  -> ExecutionConfig.Lineage        (the pod's internal config)
  -> RerunExecutionId()             (resolves the reserved execution("rerun") reference)
```

Loading the base is also where the Control Plane confirms it belongs to the caller's environment, as `proto/service.proto` requires: the results repository is scoped to the organization and environment, so a base outside them comes back not-found and the request is refused.

The same path exists in the connected-mode scheduler in `testkube-cloud-api`, which keeps its own copy of the `test_workflow_executions` schema and reads executions through its own queries. Both halves have to carry lineage; a writer that omits it sends the pod nothing, `execution("rerun")` stops resolving, and nothing reports it.

**Storage**: three scalar columns rather than JSONB, because they are queried - an ordered range scan behind the organization/environment prefix, which a GIN containment index could neither order nor compose with. Indexed with a non-partial expression index on `COALESCE(lineage_root_id, id)`, so both chained rows and legacy/original rows participate in the same ordered scan, and on `COALESCE(lineage_attempt, 1)` rather than the bare attempt, so a legacy row - NULL attempt, meaning 1 - orders as the chain root it is instead of sorting last. A chain query has to spell both expressions the same way to get the index.

**Legacy rows**: executions written before the columns existed carry NULL, and are never backfilled. They mean exactly what an original run means, and `TestWorkflowExecution.EffectiveLineage()` synthesizes that - no base, itself as the root, attempt 1. That accessor is the single source of the default: the expression machine behind `{{ execution.lineage.* }}` applies the same field-by-field fallbacks, so an old execution cannot report one lineage through the API and a different one to its own workflow.

**Resolved in the pod, not while scheduling**: `IntermediateExecution.Resolve` substitutes `execution.*` into the spec and the result is stored as `ResolvedWorkflow`, which a rerun replays verbatim unless it is asked for the latest definition. So anything resolved there is frozen at the values of the run that produced the snapshot. For an id or a number that is correct - the snapshot is a record of that run - but for lineage it is fatal: the original's "no base, attempt 1" would be baked in, every rerun of that snapshot would take the original branch, and `execution("rerun")` would never be reached. `CreateSchedulingExecutionMachine` therefore omits the accessor, which leaves `{{ execution.lineage.* }}` dynamic rather than empty (an accessor nothing matches resolves to itself), and the pod resolves it against the execution actually running - including in step conditions, which `ResolveCondition` evaluates through `data.Expression`. Do not add lineage back to that machine to make it usable in a pod-spec field; that is the trade-off, not an oversight. `TestResolveLeavesLineageForThePod` is the regression.

**Reserved references**: `execution("parent")` and `execution("rerun")` resolve before the registry of executions a workflow scheduled, so a child aliased - or a workflow named - `parent`/`rerun` cannot shadow them. A collision is refused rather than resolved either way, since preferring the reserved meaning would instead make that child unreachable by name.

**Parallel worker outputs**: `parallel("<step id>", <index>)` reads what a worker of an earlier `parallel` step published - `{index, status, outputs}` - so a sharded run can aggregate per-shard values. A worker writes to `/testkube/outputs` like any step, and its own init prints the outputs instruction. The parent toolkit asks `StatusNotifications` to forward those instructions (`StatusNotificationsOptions.Outputs`), merges them per worker with the later step winning (`executiondata.MergeOutputs`), and when the workers end prints one hint, `paralleldata.<step id>`. The processor passes the step id in the `TK_PARALLEL_ID` environment variable, which an older toolkit image ignores. The hint lives in the parent pod's init state, which `data.ParallelDataMachine()` reads, and it is deliberately not saved on the execution record. A worker resolves the parent's groups before it starts, or carries them in its internal configuration when an argument resolves only inside it. A workflow that wants to publish an aggregate writes it to its own outputs. The types and the function are in `pkg/paralleldata`.

### 5. Storage Layer

**PostgreSQL** (Primary Database)

- Stores TestWorkflow executions, results, and metadata. Use it for every new installation, and build new storage features against it first.
- Required: the API server stores its data only here (`API_POSTGRES_DSN`)
- Repository layer: [`pkg/repository/testworkflow/postgres/`](pkg/repository/testworkflow/postgres/), [`pkg/repository/leasebackend/postgres/`](pkg/repository/leasebackend/postgres/), [`pkg/repository/sequence/postgres/`](pkg/repository/sequence/postgres/)
- Factory: [`pkg/repository/postgres_factory.go`](pkg/repository/postgres_factory.go)
- Queries: generated with sqlc into [`pkg/database/postgres/sqlc/`](pkg/database/postgres/sqlc/) (`make generate-sqlc`)
- Migrations: SQL files in [`pkg/database/postgres/migrations/`](pkg/database/postgres/migrations/), applied with [goose](https://github.com/pressly/goose) at startup unless `DISABLE_POSTGRES_MIGRATIONS` is set

**MongoDB** (No longer supported)

- The original database. The API server no longer uses it: with only `API_MONGO_DSN` it refuses to start, and next to `API_POSTGRES_DSN` that DSN is ignored. The code below stays, unused by the server, until it is removed; move installations to PostgreSQL with the conversion tool below.
- Read by the conversion tool through `API_MONGO_DSN`
- Repository layer: [`pkg/repository/testworkflow/mongo/`](pkg/repository/testworkflow/mongo/)
- Lease backend: [`pkg/repository/leasebackend/mongo/`](pkg/repository/leasebackend/mongo/)
- Factory: [`pkg/repository/mongo_factory.go`](pkg/repository/mongo_factory.go)
- Migrations: [`pkg/dbmigrator/`](pkg/dbmigrator/)

**MongoDB to PostgreSQL conversion**

- **Entry Point**: [`cmd/convert/main.go`](cmd/convert/main.go). Migrator: [`pkg/convert/`](pkg/convert/)
- A one-shot tool for an installation moving off MongoDB. It copies `testworkflowresults` into the `test_workflow_*` tables and the Test Workflow counters into `execution_sequences`, so execution history and numbering survive the switch from `API_MONGO_DSN` to `API_POSTGRES_DSN`. Nothing else in MongoDB needs to move: artifacts and logs are in object storage, and definitions are CRDs.
- It applies the PostgreSQL migrations itself, then streams documents from a Mongo cursor and writes each batch with `COPY`. The batch commits in the same transaction as its progress row in `convert_checkpoints`, so an interrupted run resumes where it stopped and never double-writes. When it finishes, it compares source and target counts.
- Because it writes rows directly rather than through the repository, any schema change to those tables also needs a change in `pkg/convert/executions_row.go`. See [`AGENTS.md`](AGENTS.md).
- Shipped as the `kubeshop/testkube-convert` image, and run in-cluster through the chart's optional `convert` Job (see [Kubernetes Deployment](#kubernetes-deployment)).

**MinIO** (Object Storage)

- Stores TestWorkflow execution artifacts (logs, reports, files)
- Buckets: `testkube-artifacts`, `testkube-logs`
- Storage interface: [`pkg/storage/`](pkg/storage/)
- Also stores step dependency caches under the `.tkcache/v1` prefix, keyed and scoped by [`pkg/executioncache/`](pkg/executioncache/) so that a workflow-scoped entry cannot be addressed by another workflow. Retention is a prefix-filtered bucket lifecycle rule; see "Configuration references" in [`AGENTS.md`](AGENTS.md) for why `STORAGE_EXPIRATION` stays opt-in while `STORAGE_CACHE_EXPIRATION` defaults to 1 day.
- Pods never use the MinIO SDK. The toolkit asks the Control Plane for a presigned URL over gRPC and performs a plain HTTP PUT/GET, so object-store credentials stay out of workflow containers. Dependency caches use their own presign RPCs (`GetExecutionCachePresigned`, `SaveExecutionCachePresigned`), which resolve the cache scope from the execution rather than from the request.

**NATS** (Message Queue)

- Async job processing and event publishing
- Event bus: [`pkg/event/bus/`](pkg/event/bus/)

### 6. Event System

**Location**: [`pkg/event/`](pkg/event/)

The event system publishes and listens to TestWorkflow execution events:

- **Event Listeners**: [`pkg/event/kind/`](pkg/event/kind/) - Webhooks, K8s events, CD events, WebSockets
- **Event Emitter**: [`pkg/event/emitter.go`](pkg/event/emitter.go) - Publishes execution lifecycle events

### 7. REST API

Testkube exposes REST APIs for interacting with core resources and functionality - [Read More](https://docs.testkube.io/openapi/overview).

**OpenAPI Definition**: [`api/v1/testkube.yaml`](api/v1/testkube.yaml)

- Defines the complete REST API contract
- Used for client code generation and documentation
- Generated models: [`pkg/api/v1/testkube/`](pkg/api/v1/testkube/)
- The actor codes and the reason codes, with their words, live in the same package as hand-written files, so the worker, the runner, and the control plane share one definition

**Framework**: Uses [Fiber](https://gofiber.io/) web framework for HTTP routing and middleware

**Route Registration**: [`internal/app/api/v1/server.go`](internal/app/api/v1/server.go) - `TestkubeAPI.Init()`

**Handler Implementation**: [`internal/app/api/v1/`](internal/app/api/v1/)

- Handlers: `testworkflows.go`, `testworkflowexecutions.go`, `webhook.go`, etc.
- Each handler function (e.g., `ListTestWorkflowsHandler()`) returns a Fiber handler
- Handlers interact with repositories, executors, and event emitters

**Response Formats**: Supports JSON and YAML (via `Accept` header)

- Default: `application/json`
- Alternative: `text/yaml` or `application/yaml`

**Port**: HTTP API listens on port 8088 (configurable via environment variables)

### 8. Prometheus Metrics Endpoint

**Endpoint**: `GET /metrics`

The API server exposes Prometheus metrics at `/metrics` for monitoring and observability - [Read More](https://docs.testkube.io/articles/metrics).

**Metrics Implementation**: [`internal/app/api/metrics/metrics.go`](internal/app/api/metrics/metrics.go)

**Server Setup**: The metrics endpoint is registered in [`pkg/server/httpserver.go`](pkg/server/httpserver.go) using Prometheus's standard HTTP handler (`promhttp.Handler()`).

**Access**: Metrics are accessible at `http://localhost:8088/metrics` (or the configured API server port).


### 9. Health and Readiness Endpoints

**Endpoints**: `GET /health`, `GET /ready`

`/health` answers `OK 👋!` unconditionally and is what the startup and liveness probes use. It reports that the process is serving HTTP, nothing more.

`/ready` evaluates the readiness checks registered on the server and returns 503 with the failing check names when any fails. The api-server registers one check, `runner-execution-updates`, which reports the time since the runner's last successful `GetExecutionUpdates` poll, so a runner whose poll loop has stalled stops being Ready instead of looking healthy while it consumes no work.

**Implementation**: [`pkg/server/readiness.go`](pkg/server/readiness.go); both endpoints are registered in [`pkg/server/httpserver.go`](pkg/server/httpserver.go).

**Probes**: the `testkube-api` and `testkube-runner` charts point their readiness probes at `/ready`. Liveness stays on `/health` deliberately — a stalled poll loop usually means the control plane is unreachable, and restarting every runner in the fleet over that is worse than the stall.

### Maintenance Mode

**Location**: [`pkg/maintenance/`](pkg/maintenance/)

The Control Plane has a maintenance mode for the whole install, and one for each runner: `none`, `cordon` (no new executions, crons, triggers or webhooks; running executions finish and keep reporting) or `read-only` (cordon, and the agent writes nothing to the Control Plane on its own account). Both arrive in `GetProContext` (`ProContextResponse.maintenance_mode`, `ProContextAgent.maintenance_mode`). The agent obeys the stricter of the two and re-reads them every `MAINTENANCE_POLL_INTERVAL` (default 15s) through `maintenance.Watcher`. The Control Plane holds back new starts: it dispatches no execution to a runner whose effective mode is `cordon` or `read-only`, so the runner runs every start it receives. A start can arrive while the runner still has the previous mode, until its next poll; the runner then only logs it. The watcher is handed to every other place that starts new work or writes: the cron job, the trigger service, the webhook listener, the workflow executor behind the API and the TestWorkflowExecution controller (503 from the API), the GitOps sync store, the inventory push and the startup capability refresh (held back while read-only and sent once writes are allowed), and a middleware on the agent API that refuses changes when read-only. The Control Plane enforces the same modes on its side, because older agents ignore the fields. The CLI switches them: `testkube set maintenance-mode <mode>` (the whole Control Plane, `PUT /maintenance`, super admin) and `testkube update runner <name> --maintenance-mode <mode>`; `testkube get maintenance-mode` shows both.

### 10. Logging and Telemetry

#### Logging

**Framework**: Uses [zap](https://github.com/uber-go/zap) structured logging library

**Implementation**: [`pkg/log/log.go`](pkg/log/log.go)

**Configuration**:

- **Log Level**: Controlled via `DEBUG` environment variable
  - Default: `InfoLevel`
  - Set `LOG_LEVEL` to a zap level name (`debug`, `info`, `warn`, `error`) to change it
  - Set `DEBUG=true` for `DebugLevel`, whatever `LOG_LEVEL` says
- **Output Format**: Controlled via `LOGGER_JSON` environment variable
  - Default: Production format (JSON)
  - Set `LOGGER_JSON=true` for Development format (human-readable)

**Usage**:

- **Default Logger**: `log.DefaultLogger` - Singleton logger used throughout the codebase
- **Logger Methods**: 
  - `Info()`, `Infow()` - Information messages
  - `Debug()`, `Debugw()` - Debug messages
  - `Error()`, `Errorw()` - Error messages
  - `Warn()`, `Warnw()` - Warning messages
- **Structured Logging**: Use `Infow()`, `Errorw()`, etc. for structured logs with key-value pairs
  - Example: `log.DefaultLogger.Infow("connected to database", "host", dbHost, "port", dbPort)`

**Timestamps**: Logs include RFC3339 formatted timestamps

#### Telemetry

**Implementation**: [`pkg/telemetry/`](pkg/telemetry/)

Telemetry collects usage analytics to help improve the product. It can be disabled by users.

**Telemetry Backends**:

- **Segment.io** (`sender_sio.go`) - Primary analytics backend
- **Google Analytics** (`sender_ga4.go`) - Alternative analytics backend
- **Testkube Analytics** (`sender_tka.go`) - Internal analytics
- **PostHog** (`install_tracker.go`) - `testkube install local` step events and `testkube init demo`'s `init_demo_started`/`init_demo_finished` (with `dry_run`), see [Local Install](#local-install)

All sends are skipped when `DO_NOT_TRACK` is set.

**Heartbeat**: [`cmd/api-server/services/telemetry.go`](cmd/api-server/services/telemetry.go)

- Sends a `testkube_api_start` event on startup and a `testkube_api_heartbeat` event every hour
- Both events include the detected cluster type and runner capabilities
- Capability tags come from [`cmd/api-server/services/capabilities.go`](cmd/api-server/services/capabilities.go) and cover the runner's persona, connection mode, enabled features, and whether this is a Testkube-provisioned hosted runner (`hosted-runner`) rather than a user-deployed one

### 11. Kubernetes Custom Resource Definitions (CRDs)

**Definition Location**: [`api/`](api/)
**Generated CRDs**: [`k8s/crd/`](k8s/crd/)

Testkube extends Kubernetes with Custom Resource Definitions to enable declarative TestWorkflow management. CRDs are defined using [Kubebuilder](https://book.kubebuilder.io/) annotations and generated from Go types.

**CRD Generation**: Run `make generate-crds` to regenerate CRDs after modifying types in `api/`.

> **Legacy CRDs** are no longer supported by Testkube but still included to avoid deletion of corresponding resources on deployment.

#### TestWorkflow CRDs

- **`TestWorkflow`** (`testworkflows.testkube.io/v1`)
  - **Definition**: [`api/testworkflows/v1/testworkflow_types.go`](api/testworkflows/v1/testworkflow_types.go)
  - **Purpose**: Defines a TestWorkflow with setup, steps, and after phases
  - **Features**: Template inclusion, parallel execution, service dependencies, PVCs
  - **Status**: Tracks latest execution and health metrics

- **`TestWorkflowTemplate`** (`testworkflows.testkube.io/v1`)
  - **Definition**: [`api/testworkflows/v1/testworkflowtemplate_types.go`](api/testworkflows/v1/testworkflowtemplate_types.go)
  - **Purpose**: Reusable TestWorkflow templates with configurable parameters
  - **Usage**: Can be included in `TestWorkflow` specs via `use` field

- **`TestWorkflowExecution`** (`testworkflows.testkube.io/v1`)
  - **Definition**: [`api/testworkflows/v1/testworkflowexecution_types.go`](api/testworkflows/v1/testworkflowexecution_types.go)
  - **Purpose**: Represents an execution of a TestWorkflow
  - **Controller**: Watched by `TestWorkflowExecutionController` (see [Kubernetes Controllers](#2-kubernetes-controllers))
  - **Status**: Tracks execution state, results, logs, and artifacts

#### Webhook CRDs

- **`Webhook`** (`executor.testkube.io/v1`)
  - **Definition**: [`api/executor/v1/webhook_types.go`](api/executor/v1/webhook_types.go)
  - **Purpose**: Defines webhooks triggered by TestWorkflow execution events
  - **Targeting**: Supports a `target` field (`commonv1.Target`) to control which runners execute the webhook

- **`WebhookTemplate`** (`executor.testkube.io/v1`)
  - **Definition**: [`api/executor/v1/webhook_types.go`](api/executor/v1/webhook_types.go)
  - **Purpose**: Reusable webhook templates with configurable payloads
  - **Targeting**: Supports a `target` field (`commonv1.Target`) for runner-level targeting

#### Other CRDs

- **`TestTrigger`** (`tests.testkube.io/v1`)
  - **Definition**: [`api/testtriggers/v1/testtrigger_types.go`](api/testtriggers/v1/testtrigger_types.go)
  - **Purpose**: Automatically triggers tests/workflows based on Kubernetes events
  - **Features**: Watches Pods, Deployments, Services, etc. and triggers executions; supports git-content based triggers reconciled by the git informer
  - **Event forms**: `spec.event` (single) and `spec.events` (list) are mutually exclusive; validation in `api/testtriggers/v1/validation.go` enforces exactly one, and consumers normalize both forms through `EffectiveEvents()` (CRD spec and API model each expose it) — new event consumers must use the normalized list, never read `spec.event` directly
  - **Leader behavior**: Git informer reconciliation is registered as a leader-coordinated task in `cmd/api-server/main.go`, so only the elected leader performs git polling/pulls
  - **HTTP content triggers**: the `trigger-http-watcher` leader task (`pkg/triggers/http_trigger.go`) polls the endpoint of each TestTrigger with `contentSelector.http` and fires its `http-changed` event when the selected value (a JSON field, a response header, or the body digest) changes

- **`WorkflowTrigger`** (`testworkflows.testkube.io/v1`)
  - **Definition**: [`api/workflowtriggers/v1/workflowtrigger_types.go`](api/workflowtriggers/v1/workflowtrigger_types.go)
  - **Purpose**: Runs a TestWorkflow when a watched Kubernetes resource is created, modified or deleted
  - **Features**: Watches any resource kind (including custom resources) by group/version/kind, with name, namespace and label selectors; `match` conditions on fields of the object; `wait` gates that must pass before the run starts

#### Control Plane resource CRDs

- **`Board`** (`insights.testkube.io/v1alpha1`)
  - **Definition**: [`api/insights/v1alpha1/board_types.go`](api/insights/v1alpha1/board_types.go)
  - **Purpose**: An Insights board, an entity that lives only in the Control Plane, declared in YAML so it can be kept in Git. `metadata.name` is the board's slug, and boards are organization-scoped in the Control Plane.
  - **Status**: [`api/common/v1/controlplane.go`](api/common/v1/controlplane.go) (`ControlPlaneResourceStatus`) is the Control Plane's view: its id, the owning GitOps runner and the creation/modification sources. It is filled in on export and never taken from a request.
- **`AIAgent`, `MCPServer`, `LLMProvider`, `Skill`** (`ai.testkube.io/v1alpha1`)
  - **Definition**: [`api/ai/v1alpha1/`](api/ai/v1alpha1/)
  - **Purpose**: an AI Agent, the MCP servers it links to (by name, with the built-in Testkube server as `testkube`) and the LLM providers that serve its models, all environment-scoped. `metadata.name` is a DNS-1123 label the Control Plane keeps as the entity's slug. A key is read from an Environment Credential as `{{ credential("name") }}` (an LLM provider's `apiKey`, an agent's shared-key `headers`); a provider's extra headers and query parameters are taken as written, as in the dashboard, and exports redact their values. An agent's own Skills are declared with it and replaced as a whole on apply. A `Skill` is a Skill of the environment's library, following the Agent Skills `SKILL.md` frontmatter key for key, written inline or read from a ConfigMap by a GitOps runner (`skillFrom`); agents refer to it, or to an organization Skill, with `skillRefs`.
- **`QualityGate`** (`qualitygates.testkube.io/v1alpha1`)
  - **Definition**: [`api/qualitygates/v1alpha1/qualitygate_types.go`](api/qualitygates/v1alpha1/qualitygate_types.go)
  - **Purpose**: a Quality Gate, a policy that judges existing Test Workflow Executions and gives one verdict per subject (Execution tag keys such as `release`). Environment-scoped; `metadata.name` is the gate's name. Its checks are decided by Test Workflows (`workflowRef`, optionally with a `pass` expression) or by a person (`manual`), and `decisions` lists who may waive or hold a verdict. The subject cannot change once the gate exists. The Control Plane serves gates only on PostgreSQL with Quality Gates turned on.
- Each Control Plane entity family gets an API group of its own. The CLI applies these objects (see [Control Plane Resources](#control-plane-resources)), and a GitOps runner with `GITOPS_CONTROLPLANE_RESOURCES_ENABLED` syncs these custom resources from its cluster, each kind once the Control Plane advertises its family's capability (see the GitOps sync controllers above). A resource a runner owns is read-only everywhere else in the Control Plane: for an `AIAgent` that includes its roles, resource groups and own Skills.

#### Deprecated CRDs

- A number of now-deprecated CRDs are still in the codebase to avoid the removal of corresponding Kubernetes resources.
  - **`Test`** (`tests.testkube.io/v1`, v2, v3)
  - **`TestExecution`** (`tests.testkube.io/v1`)
  - **`TestSource`** (`tests.testkube.io/v1`)
  - **`TestSuite`** (`tests.testkube.io/v1`, v2, v3)
  - **`TestSuiteExecution`** (`tests.testkube.io/v1`)
  - **`Executor`** (`executor.testkube.io/v1`)
  - **`Template`** (`tests.testkube.io/v1`)
  - **`Script`** (`tests.testkube.io/v1`, v2)

#### CRD Lifecycle

1. **Definition**: CRDs are defined in Go using Kubebuilder annotations (`+kubebuilder:object:root=true`)
2. **Generation**: `controller-gen` generates CRD YAML files in `k8s/crd/`
3. **Post-processing**: CRD files are optimized to reduce size (for Kubernetes annotation limits)
4. **Deployment**: CRDs are installed via the Helm chart ([`k8s/helm/testkube/`](k8s/helm/testkube/))
5. **API Server**: Kubernetes API server validates and stores CRD instances
6. **Controllers**: Controllers watch CRDs and take actions (see [Kubernetes Controllers](#2-kubernetes-controllers))

## Kubernetes Deployment

**Helm Chart**: [`k8s/helm/testkube/`](k8s/helm/testkube/)

The Helm chart deploys:

- API server deployment
- PostgreSQL (via subchart), the only database the API server uses: `postgresql.enabled` and `testkube-api.postgresql.enabled`, both on by default. MongoDB is no longer supported; the bundled MongoDB (`mongodb.enabled`, off by default) is kept only as the source of the `convert` Job that moves an existing installation's data to PostgreSQL. The preflight guard (`database-preflight.yaml`) stops an upgrade of a release whose API still runs on MongoDB, unless it stops the API (`testkube-api.replicaCount=0`) for the migration, and one that would uninstall the bundled MongoDB before its data is moved; NOTES give the migration steps. The bundled MongoDB is found by its release and the mongodb chart labels, so a name override does not hide it. A testkube-api release installed on its own has the same API guard (`testkube-api/templates/database-preflight.yaml`), with steps that run the convert tool as a pod; it is skipped when testkube-api is the testkube chart's subchart.
- MinIO (via subchart)
- NATS (via subchart)
- Kubernetes RBAC and service accounts
- Optionally, the one-shot `convert` Job (`convert.enabled`, off by default) that migrates MongoDB data into PostgreSQL. It is not a Helm hook, because an operator triggers the cutover. It takes both DSNs from the `testkube-api` database settings and resumes from its checkpoint when retried.

**Configuration**: See [`k8s/helm/testkube/values.yaml`](k8s/helm/testkube/values.yaml) for deployment configuration.

## CLI

**Entry Point**: [`cmd/kubectl-testkube/main.go`](cmd/kubectl-testkube/main.go)

The Testkube CLI (`kubectl-testkube`, typically invoked as `testkube`) is a kubectl plugin that provides a command-line interface for managing tests, workflows, and executions.

### Architecture

**Completion Command**: [`cmd/kubectl-testkube/commands/completion.go`](cmd/kubectl-testkube/commands/completion.go) (custom implementation that generates zsh completion under the actual binary name `kubectl-testkube` instead of `testkube` to ensure proper shell integration)


**Command Structure**: [`cmd/kubectl-testkube/commands/`](cmd/kubectl-testkube/commands/)

- Root command and command groups (testworkflows, webhooks, artifacts, etc.)
- Common utilities: [`cmd/kubectl-testkube/commands/common/`](cmd/kubectl-testkube/commands/common/)
- Client abstraction: Works with both standalone API and control plane APIs

**Context Resolution**: Commands that act on a Control Plane environment resolve their target through [`organizations.go`](cmd/kubectl-testkube/commands/common/organizations.go) and [`environments.go`](cmd/kubectl-testkube/commands/common/environments.go) in `cmd/kubectl-testkube/commands/common/`. The precedence is an explicit `--org-id`/`--env-id`, then `--org-name`/`--env-name` resolved against the Control Plane's organization and environment listings, then an interactive selector when the terminal allows one. Name matching is exact, with a slug fallback for environments, and an ambiguous name is an error rather than an arbitrary pick. The resolved ids are persisted to `~/.testkube/config.json`, which is the context every later command reads.

**Prompts**: Interactive prompts live in [`pkg/ui`](pkg/ui/) and all pass through the terminal check in [`pkg/ui/interactive.go`](pkg/ui/interactive.go). When stdin is not a terminal the prompt is refused with an actionable message instead of being drawn, which keeps unattended runs (CI, coding agents, containers without a TTY) from blocking on input nobody can supply. `ui.StdinIsInteractive()` exposes the same check so a command can choose a non-interactive path; `GetClient` uses it to refuse an automatic login when a token refresh fails without a terminal.

**Diagnostics**: `testkube diagnostics` ([`cmd/kubectl-testkube/commands/diagnostics/`](cmd/kubectl-testkube/commands/diagnostics/)) runs groups of validators from [`pkg/diagnostics`](pkg/diagnostics/): `install` (kubectl, Helm and Kubernetes versions), `agent` (the runner pods in `--namespace` are ready, whether installed by the `testkube`, `testkube-api` or `testkube-runner` chart) and `license`. Each group is also a subcommand, and `--output json` swaps the CLI renderer for one JSON result per line on stdout and moves every other line of the command to stderr.

**Client Layer**:

- [`pkg/newclients/`](pkg/newclients/) - API clients for TestWorkflows, TestWorkflowTemplates, TestTriggers, WorkflowTriggers and Webhooks
- [`pkg/controlplaneclient/`](pkg/controlplaneclient/) - Control plane client
- [`cmd/kubectl-testkube/config/`](cmd/kubectl-testkube/config/) - Configuration management (API server URIs, contexts)

**Configuration**: The CLI stores configuration in `~/.testkube/` directory, including:

- API server endpoints (standalone or control plane)
- Authentication tokens
- Contexts (for multi-environment setups)

### Control Plane Resources

**Location**: [`cmd/kubectl-testkube/commands/apply.go`](cmd/kubectl-testkube/commands/apply.go), [`cmd/kubectl-testkube/commands/controlplaneresources/`](cmd/kubectl-testkube/commands/controlplaneresources/), [`pkg/controlplane/declarative/`](pkg/controlplane/declarative/)

`testkube apply -f <file|dir|->` creates or updates Control Plane resources from multi-document YAML or JSON, sending each kind after the kinds it refers to. `testkube get <kind> [name] -o yaml|json` exports them in the same form, so an entity built in the dashboard can be adopted into Git, and `testkube delete <kind> <name>` removes one. Apply validates every document locally first and sends nothing if any is invalid; `--dry-run` stops after validation, and with `-o yaml` prints the objects with their defaults filled in.

[`pkg/controlplane/declarative`](pkg/controlplane/declarative/) is the contract shared with the Control Plane (`testkube-cloud-api` `internal/declarative`) and the GitOps runner's sync: the kind registry (group/version, kind, plural resource, CLI names, scope), multi-document decoding, the idempotent `Normalize` (built on [`pkg/mcp/boards`](pkg/mcp/boards/)), and the mapping of a board to and from its stored form (the Control Plane maps the other kinds itself). Its `client` subpackage talks to the Control Plane's generic, name-keyed endpoints, `/organizations/{org}[/environments/{env}]/resources/{resource}[/{name}]`, with the environment segment only for environment-scoped kinds. It refuses an organization-scoped kind with a `tkcapi_` API token before sending anything, and maps 404/405 on the endpoints to "Control Plane does not support this kind", 409 to a conflict (such as a GitOps-owned resource), and 422 to an invalid object, listing every problem the response names.

### Local Install

**Location**: [`pkg/localinstall/`](pkg/localinstall/), command [`cmd/kubectl-testkube/commands/install_local.go`](cmd/kubectl-testkube/commands/install_local.go)

`testkube install local` runs preflight checks before a laptop install. On native Windows it stops at once and points to WSL or `testkube init demo`, as `status local` and `uninstall local` do. The license key comes first, so both paths are tied to its owner. A first run at a terminal with a kubectl context then asks whether to install here, in that context (named, with `remote` when it does not look local), or in a shared cluster for a team, which only prints the Helm team guide and exits; the context choice runs `testkube init demo` as its own process, never with `-y`, and every other run shows that alternative under the banner. Missing, unreachable or permission-denied Docker blocks, and so does Podman's `docker` stand-in (kind is always told to use Docker); for those two, and not for Docker missing under WSL, install's fix also offers `testkube init demo` for the user's own cluster, as does `--help`; missing `kubectl`, low Docker CPU, memory or disk, low Linux inotify limits (only when Docker shares this kernel), and unreachable download sites only warn. Resources come from `docker info`, so Docker Desktop's VM limits apply rather than the host's. `helm` and `kind` always use our own pinned copies, and missing tools are downloaded at pinned versions, checksum-verified, into `~/.testkube/bin`; that folder is appended to the CLI's own `PATH`, so the user's versions still win. It then creates (or reuses and starts) a kind cluster named `testkube` with its own kubeconfig at `~/.testkube/kubeconfig`, five browser ports bound to `127.0.0.1`, and storage mounted from `~/.testkube/data` in fixed per-volume folders that a rebuilt cluster finds again and an uninstall keeps. A rerun reuses it only when it carries the random mark saved in `~/.testkube/cluster-id` at creation, checked before a stopped cluster is started. A new cluster pulls Docker Hub images through `mirror.gcr.io` (no per-network pull limit) when the node reaches it within 5 seconds, falling back to Docker Hub. Finally it installs the pinned `testkube-enterprise` and `testkube-runner` charts (OCI, demo values embedded in the binary) with our own helm, isolated from the user's helm, kube and Docker settings under `~/.testkube/helm`. Passwords baked into the kept data (credentials master, MinIO, AI token) and the runner key are generated once into `~/.testkube/secrets.json` (0600); the passwords are pre-created as Secrets, so a rebuilt cluster can still open old data; the license and runner key reach helm only through temporary 0600 values files. Five `testkube-local-*` NodePort Services expose the browser ports, and every browser URL in the values follows the chosen host ports. A release left pending by a killed helm is uninstalled first (data is kept), and a migration Job that loses the race with postgres is retried once after postgres is ready. While helm waits, it reads pods, jobs and events from the node every 5 seconds and stops helm early when a missing image, Docker Hub's download limit, or too little CPU or memory lasts a minute (a cancelled release is cleaned up by the next run); meanwhile a terminal shows one row per service and a footer with bytes downloaded (the node's eth0 since helm started) against the rounded `ImagesSize`, the ready count and elapsed time, and output that is not a terminal gets a `Still installing` line every 30 seconds; when helm fails waiting on pods it names the stuck service by role (the root cause, not services waiting on it), the reason, and a fix matched to the Docker app. A failed Testkube step (not Ctrl+C) also saves `~/.testkube/logs/install-<time>.txt` (0600, newest 10 kept, 1 MB cap) for support: versions, Docker size and ports, then only picked pod fields, events and log tails (never pod specs, which carry the license), with the known secrets and secret-looking patterns masked. It ends with a box showing the dashboard URL and the login, then points the CLI at the install (a dex password login mints an API key) only when the CLI had no config file before this run or already points there (its key matches the hash in `~/.testkube/cli-key-mark`); otherwise it prints `testkube set context local`, which does the same on request. Install events carry `wsl` (`1` or `2`, from the kernel release) when run under WSL, which reports `os` as `linux`. Then it opens the dashboard in the browser (the Windows one on WSL; skipped on Linux without a screen). The cluster comes back on its own when Docker restarts (kind's on-failure restart policy). `testkube status local` (a subcommand of `status`) only reads: Docker, our cluster (or ours in another Docker context), whether the dashboard and API answer, and kept data; it prints the login when ready and the next command otherwise, with exit codes 0 ready, 2 not answering yet, 3 stopped or not installed, 4 Docker unusable. `testkube uninstall local` (a subcommand of `purge`, so it never purges the current kube context) removes the cluster only when it carries the owner mark (and, when the active Docker has none, refuses while another Docker context answering within 2 seconds has ours; with `docker` missing, which may only be hidden, it skips the cluster and keeps `cluster-id` and data), then the cluster's files (`kind.yaml`, `kubeconfig`, `helm/`, `install-*`, `cluster-id` last); data, tools, reports and CLI config stay, except that a CLI context pointing at this install is cleared. `--delete-data` (with a `[y/N]` prompt, or `--yes`; no TTY requires `--yes`) also deletes `~/.testkube/data` through a short-lived container from the node image, since containers own those files on Linux, then `secrets.json`; it falls back to printing a `sudo rm` line.

Each step is reported to PostHog (project "On Prem Trials", via the `t.testkube.io` proxy) by [`pkg/telemetry/install_tracker.go`](pkg/telemetry/install_tracker.go), so drop-off can be measured per step. Once the license key is valid, events are linked to the license owner's email (`GetEmail`), merging the earlier anonymous ones. A short notice is printed first; `DO_NOT_TRACK` or the CLI's `telemetryEnabled: false` disables the events and the notice. The attempt (with `path` and `rerun`), success and failure (with a `category`; Ctrl+C is `user_cancelled`) also go to Segment only, as `testkube_install_local_attempt`, `_success` and `_error`, with the owner's email as the user so Mixpanel joins them to the license request; each send is capped at 3 seconds. On the own-cluster path, `init demo` sends the success or failure itself, only when started with `TESTKUBE_INSTALL_LOCAL_OWNER` (the email), since its exit code can't tell a declined confirm from success.

### MCP Server

**Location**: [`pkg/mcp/`](pkg/mcp/) (see its [README](pkg/mcp/README.md))

`testkube mcp serve` and the `testkube/mcp-server` image expose Testkube to AI assistants over the Model Context Protocol. The tools in [`pkg/mcp/tools/`](pkg/mcp/tools/) depend on small client interfaces, implemented over HTTP by `APIClient` ([`pkg/mcp/api.go`](pkg/mcp/api.go)) and in-process by the Control Plane's `HandlerClient`, which registers the same tools on its per-environment `/mcp` endpoint.

Standalone Streamable HTTP authenticates every request before MCP dispatch using `TK_MCP_SHTTP_AUTH_TOKEN`, separate from the outbound Testkube credential. It defaults to loopback, including Docker, and supports built-in TLS or a private listener behind a TLS proxy. Shutdown drains streams; changing the inbound token requires a restart. Stdio and the Control Plane retain their existing authentication models.

The Insights board tools keep their shared rules in [`pkg/mcp/boards/`](pkg/mcp/boards/): the report param validation and defaults, the translation of a report into the org-scoped `/insights/*` query that renders it, and the board layout. It is a port of the dashboard's rules, because the Control Plane stores report params opaquely, and both clients use it so that what the MCP writes renders in the dashboard and `render_board` returns the numbers the dashboard shows. Boards are organization-scoped and served only to user sessions, never to API tokens. Board updates are conditional on the board version the tool read (a counter every write increments), so an update built from a stale read is refused and rebuilt rather than overwriting a concurrent edit. Deleting a board is not conditional: it removes the board whatever changed since it was read.

### External Integration: License Event Reporting

The CLI reports installation lifecycle events to the Testkube license service so the
install funnel can be tracked as telemetry.

**Endpoint**: `POST https://license.testkube.io/events` (the license worker's `/events`
handler). The URL is defined as `LicenseEventsURL` in
[`pkg/diagnostics/validators/license/client.go`](pkg/diagnostics/validators/license/client.go).

**Client**: `Client.ReportEvent(license, event)` in the same file marshals
`{ "license": <key>, "event": <name> }` and POSTs it with a short (5s) request timeout.

**Events** (constants in `client.go`):

- `cli_install_started` — emitted right before the Helm install begins.
- `cli_install_finished` — emitted right after the install succeeds.

**Flow**: During `testkube init demo`
([`cmd/kubectl-testkube/commands/init.go`](cmd/kubectl-testkube/commands/init.go)), the
`reportLicenseEvent` helper wraps `ReportEvent`. It is:

- **Telemetry-gated** — it is a no-op when the user has disabled telemetry
  (`config.Data.TelemetryEnabled == false`).
- **Non-blocking** — each call runs in a background goroutine so a slow or unreachable
  endpoint never stalls the install path.
- **Best-effort / non-fatal** — failures are logged at debug level only and never abort
  the installation.

**Authentication**: the license key sent in the request body is itself the credential —
the license worker validates the key (against Keygen) before recording anything, so no
separate shared secret ships in the public CLI. Recording is scoped to that license's own
plan on the worker side.

## Related Documentation

- [`README.md`](README.md) - project overview and contributor entry points
- [`DEVELOPMENT.md`](DEVELOPMENT.md) - local setup, Tilt workflow, and debugging
- [`CONTRIBUTING.md`](CONTRIBUTING.md) - Contribution guidelines
- [TestWorkflow Execution Architecture](https://docs.testkube.io/articles/test-workflows-high-level-architecture) - How TestWorkflows are executed.
