# Working with Testkube Core (testkube)

Testkube Core: the runner services that run in a cluster, the `kubectl-testkube` CLI, and the shared Go packages and API contract the Control Plane builds on.

Owner: `.github/CODEOWNERS` names the owning team of each path; ask the owner of the path you change.

Rules live in two places, and each owns one kind. This file owns how we work: commands, tests and pull requests. Each package's `doc.go` owns that package's behaviour. `CONTRIBUTING.md` is the starting guide for outside contributors; the rules here apply to them too. When two disagree, follow the owner and mention the conflict in the PR.

## 1. Verifying a change

Verification has two loops: the local commands below before every commit, and the pull request workflows in section 6 before asking for review. Use the make targets rather than `go build` or `go test`: `oss-unit-tests` runs `make unit-tests`, and the test targets carry the pinned `gotestsum` and the environment the integration tests expect. `make unit-tests` and `make integration-tests` take `PKG=` (packages) and `RUN=` (a `go test -run` pattern) to narrow a run, and `GOFLAGS=-count=1` skips cached results.

**Everywhere** (a developer host or a sandbox; the Makefile needs Linux or macOS, so use WSL on Windows):

| Command | Run it | Passes when |
| --- | --- | --- |
| `make lint` | every change (`make lint-fix` fixes what it can) | golangci-lint prints `0 issues.` |
| `make compile` | every change | nothing follows `Compiling all packages...` and it exits 0 |
| `make unit-tests` | every change | the last line is `DONE <n> tests[, <k> skipped] in <t>s`, with no `failure` or `error` count |
| `make verify-protobuf-generated` | after editing `proto/` | `git diff --exit-code` prints nothing |
| `make verify-crds-generated` | after editing `api/` types | `git diff --exit-code` prints nothing |

**Developer host only** (needs Docker or a local cluster):

- `make integration-tests` runs the tests ending in `_Integration` against Postgres on `:5432` (`API_POSTGRES_URL=postgres://postgres:postgres@127.0.0.1:5432/postgres?sslmode=disable`), NATS on `:4222`, MinIO on `:9000` (`minio99`/`minio123`) and MongoDB on `:27017`; `make run-mongo run-nats` starts MongoDB and NATS in Docker. It passes with the same `DONE` line as `make unit-tests`.
- It also runs the toolkit tests (`test/integration/components/toolkit`), which `oss-integration-tests` skips, so no pull request check covers them. They need a disposable cluster in the current kube context, such as the Tilt `k3d-testkube-dev` ("Running locally", section 7), never a shared one: each test creates and deletes a `testkube-test-<n>` namespace with `busybox`, `python` and `golang` pods. Run only them with `make integration-tests PKG=./test/integration/components/toolkit/ GOFLAGS=-count=1`.
- `make security-scan` runs the `security-pr-scan` checks (Semgrep, Gitleaks, Trivy) on your changes in Docker; with `ENFORCE=1` it exits non-zero on findings.

**Sandbox only** (`tk-sbx`, where Testkube already runs): after `make build`, the `testkube-hot-reload` skill deploys the build to the running Testkube and says how to check it.

`make lint` and `oss-lint-go` run the same golangci-lint version: `GOLANGCI_LINT_VERSION` in the `Makefile`, and the image in `test/testkube/oss-tests/gh-quality-loop.yaml`. Bump both together, along with the version in that workflow's cache key; the workflow is the one that gates the pull request.

## 2. Never do these

- **Do not hand-edit generated code.** Change the source and run the generator (see "Regenerating artifacts"); the `oss-verify-*` workflows fail on any difference.
  - `pkg/api/v1/testkube/model_*.go`, from `api/v1/testkube.yaml` (`make generate-openapi`). The `model_*_extended.go` and `model_*_aliases.go` files, and the files without the `model_` prefix, are hand-written.
  - `pkg/proto/`, from `proto/` (`make generate-protobuf`).
  - `k8s/crd/` and `zz_generated.deepcopy.go` under `api/`, from the `api/` types (`make generate-crds`).
  - The `sqlc/` packages (`pkg/database/postgres/sqlc/`, `pkg/controlplane/scheduling/sqlc/`), from the queries (`make generate-sqlc`).
  - `mock_*.go`, from the `//go:generate mockgen` lines (`make generate-mocks`).
- **Do not edit `.golangci.yml` to silence a finding.** Fix the code; the file belongs to devops.
- **Do not run** `make dev`/`make run-api` expecting a working runner (see "Running locally"), `testkube install local` to test this checkout (it installs published images), or anything that publishes a release (`goreleaser`, the version and release tooling in `cmd/tools`).
- **Do not run the `oss-*` workflows against a revision that is not pushed to `kubeshop/testkube`.** They check the revision out from GitHub, so a local-only commit fails to resolve.

### Deprecated components — DO NOT reference

- **testkube-operator** (`k8s/helm/testkube-operator/`, `testkube-operator` Helm values): The Kubernetes operator is deprecated and disabled by default. Do not suggest enabling it, reference it in documentation, or add new code that depends on it. The Helm chart still carries it as a dependency for backwards compatibility only.
- **MongoDB storage** (`pkg/repository/*/mongo/`, `pkg/dbmigrator`, the `mongodb` Helm values): MongoDB is no longer supported. The API server stores its data in PostgreSQL only and refuses to start with only `API_MONGO_DSN` (`checkDatabaseConfig` in `cmd/api-server/services/controlplane.go`); an installation still on MongoDB moves its data with the convert tool (`cmd/convert`, the chart's `convert` Job). Build storage features against PostgreSQL and never recommend MongoDB. The MongoDB code and its tests stay until it is removed, so keep them passing. The Helm charts stop an upgrade that would cut a MongoDB installation off its data and give the migration steps: the testkube chart in `k8s/helm/testkube/templates/database-preflight.yaml` and `NOTES.txt`, and a testkube-api release installed on its own in `k8s/helm/testkube-api/templates/database-preflight.yaml`.

## 3. Reproducing a bug

Reproduce the bug before you fix it: with a failing test at the lowest level that shows it, or with exact steps and their output. If you cannot reproduce it, say so instead of guessing a fix.

Unless the bug is cosmetic or static copy, keep a test that fails on the old code when the bug touches data, money, security, access or a core flow, when an earlier commit already fixed a bug in the same function, or when the file you fix had 5 or more commits in the last 6 months (`git log --since=6.months --oneline -- <file> | wc -l`). Otherwise ship the fix without a test and write `No regression test: <reason>` in the PR description, with how you checked the fix.

- **Unit tests** sit next to the code (`foo_test.go`) and use `testify` (`require` for preconditions, `assert` for checks), usually as a table of cases. Fakes go in through interfaces; reviewers ask for that instead of package-level function variables that tests swap. Generated `gomock` mocks (`mock_*.go`) exist for the larger interfaces. Run one test with `make unit-tests PKG=./pkg/<pkg>/ RUN='^TestName$' GOFLAGS=-count=1`.
- **Fixtures** live in a `testdata/` folder beside the test (for example `pkg/mcp/boards/testdata/`, `cmd/testworkflow-init/orchestration/testdata/`). Test Workflow specs for smoke tests are under `test/*/crd-workflow/`.
- **Tests against a real service** end in `_Integration` and start with `test.IntegrationTest(t)` (`pkg/utils/test/integration.go`), which skips unless `INTEGRATION` is set. For Postgres, `testpostgres.PreparePostgresTestDatabase(t, "<name>")` (`pkg/test/postgres/helpers.go`) creates a database per test from `API_POSTGRES_URL` and drops it on cleanup. The Mongo tests connect to `mongodb://localhost:27017`. Start the services as "Verifying a change" describes, then run `make integration-tests PKG=./pkg/<pkg>/ RUN='^TestName_Integration$' GOFLAGS=-count=1`.
- **`testworkflow-init` and `testworkflow-toolkit` behaviour** is tested in `test/integration/components/`; `make integration-tests PKG=./test/integration/components/...` builds both binaries before running them.
- **A bug that needs a cluster** (pod scheduling, a workflow that runs wrong): start the Tilt runner and point its CLI at it, as [`DEVELOPMENT.md`](DEVELOPMENT.md#testkube-cli) describes (`run-cli-command` → Configure). Starting Tilt does not switch the CLI's saved context, so skip that step and the run goes to whatever Control Plane the CLI was last on. With the kube context on `k3d-testkube-dev`, run `kubectl apply -n testkube-dev -f <workflow>.yaml` and `./build/_local/kubectl-testkube run testworkflow <name> --watch`; `testkube pro login` switches back. Turn the result into a unit test on the processor (`pkg/testworkflows/testworkflowprocessor`) or the runner where you can, so the fix stays covered without a cluster.
- **A bug that needs the Control Plane** reproduces only on the full stack in testkube-workspace.

## 4. Repository map

### Purpose

- Implements the Testkube runner services that run inside clusters.
- Provides the Testkube CLI (`kubectl-testkube`) for interacting with Testkube.
- Exposes shared primitives and client structs for downstream tooling.
- Defines the runner OpenAPI contract in `api/v1/testkube.yaml`.

### Entry points

- `cmd/api-server` is the main runner API server; its personas (superagent, runner, listener, GitOps, etc.) are enabled through Helm values and env configuration.
- `cmd/kubectl-testkube` is the Testkube CLI for managing tests, workflows, and interacting with Testkube installations.
- `cmd/testworkflow-init` initializes TestWorkflow execution containers and orchestrates workflow step groups.
- `cmd/kubectl-testkube/commands/completion.go` implements custom completion generation that ensures zsh completion works with the actual binary name (`kubectl-testkube`)
- `cmd/testworkflow-toolkit` provides runtime utilities and commands for TestWorkflow containers (artifacts, services, parallel execution, etc.).
- `cmd/tcl/devbox-mutating-webhook` is a Kubernetes mutating webhook for injecting devbox containers into pods.
- `cmd/tcl/devbox-binary-storage` serves as a binary storage server for devbox dependencies and cached files.
- `cmd/convert` is a one-shot tool that migrates control-plane data from MongoDB to PostgreSQL (see `pkg/convert/doc.go`).
- `cmd/debug-server` is a simple HTTP server that dumps incoming requests for debugging purposes.
- `cmd/proxy` proxies HTTP requests to the Testkube API server for local development and debugging.
- `cmd/choco-stub` displays a deprecation message for the old Chocolatey package location.
- `cmd/tools` contains internal tooling for release management and version bumping.

### Regenerating artifacts

- Update the runner OpenAPI files with `make generate-openapi` after schema edits.
- Regenerate Kubernetes CRDs after editing type definitions in `api/` via `make generate-crds`.
- Regenerate SQL code when query files change via `make generate-sqlc`.
- Refresh mocks for new or updated interfaces using `make generate-mocks`.
- Build the Mongo to Postgres convert tool with `make build-convert` (also part of `make build`). Its image, `kubeshop/testkube-convert`, is the `convert` target in `docker-bake.hcl`, built from `build/new/convert.Dockerfile` and published by `.github/workflows/new-build.yaml` with the other images.

### Configuration references

- Runner behavior is driven by env vars defined in `internal/config/config.go`, defaults included (scan for `envconfig:"..."` tags when researching a toggle).
- `GRPC_MAX_CONNECTION_AGE` / `GRPC_MAX_CONNECTION_AGE_GRACE` on the standalone Control Plane recycle long-lived agent streams (default 30m / 30s, zero disables) so kube-proxy or Ingress can pick a different replica. See `ARCHITECTURE.md` ("Control Plane Connection").
- An unreachable Control Plane at startup no longer exits: `connectToRemoteControlPlane` and `ReadProContext` retry, and `internal/startuphealth` answers `/health` so the startup probe does not restart the container while they wait.
- Helm chart values are the source of deployment defaults. For concrete local overrides, see `tilt-values.yaml` (repo root), which the Tilt setup uses; personal overrides go in the gitignored `tilt-values.local.yaml`. `build/_local/values.dev.tpl.yaml` is the template that Skaffold and `tk-dev` (in testkube-cloud-api, `js/scripts/tk-dev`) copy to the gitignored `build/_local/values.dev.yaml`.
- The convert tool reads its own env vars, not `internal/config`; `pkg/convert/doc.go` lists them.
- Standalone MCP HTTP requires `TK_MCP_SHTTP_AUTH_TOKEN`, distinct from the outbound API token. CLI transport/host/port use flags; loopback is the default even in Docker. Authentication wraps all HTTP requests before MCP dispatch. Stdio and the Control Plane integration are unchanged.
- GitOps sync of Kubernetes resources into the Control Plane is gated by `GITOPS_KUBERNETES_TO_CLOUD_ENABLED` (default `false`), and additionally requires the Control Plane to report cloud storage support. The Control Plane resources (Boards, the AI kinds and Quality Gates) also need `GITOPS_CONTROLPLANE_RESOURCES_ENABLED` (default `false`; the runner chart's `gitops.controlPlaneResources.enabled`, the testkube-api chart's `next.gitops.syncControlPlaneResources`).
- `GITOPS_NAMESPACES` (default empty, meaning `TESTKUBE_NAMESPACE`; chart values `gitops.namespaces` and `gitops.watchAllNamespaces` of `testkube-runner`) sets the namespaces the controller manager watches for the six syncable kinds and the Control Plane resources, and maps them to Environments. `GITOPS_EXECUTE_IN_SOURCE_NAMESPACE` pairs them with `execution.additionalNamespaces`. The agent needs list/watch on those kinds in each namespace, which `additionalNamespaces` of the testkube-api chart does not grant. `internal/sync/doc.go`, section Namespaces and Environments, explains the entry forms, the startup checks, the required RBAC and the leader election lease.
- `GITOPS_EXECUTE_IN_SOURCE_NAMESPACE` (default `false`) makes the runner start an execution in the `metadata.namespace` of its workflow when `spec.job.namespace` is unset and the namespace is in `TESTKUBE_EXECUTION_NAMESPACES` or is the default.
- TestTriggers accept `spec.event` or a `spec.events` list (mutually exclusive, validated service-side); always consume them via `EffectiveEvents()` so both forms are honored — classification gates that read the single `event` field directly will silently skip list-form triggers.
- `TEST_TRIGGER_GIT_INFORMER_*` tune the Git trigger informer, which only the leader runs (the `leader` coordinator tasks in `cmd/api-server/main.go`). Behaviour, including GitHub and GitLab pull-request polling, is in `pkg/git/informer/doc.go`. `TEST_TRIGGER_GIT_INFORMER_ALLOWED_HOSTS` (default `*`) is the host allowlist for credentials sent by git triggers. `*` allows any host so existing self-managed GitHub Enterprise Server and GitLab installs keep working, and the informer warns once at startup. Set it to your own hosts in production. An empty value selects the closed built-in default: `github.com`, `gitlab.com`, and their subdomains.
- HTTP content triggers (`contentSelector.http`, event `http-changed`): `pkg/triggers/doc.go`.
- Standalone execution dispatch (`EXECUTION_*`): `pkg/controlplane/doc.go`.
- Runner polling (`RUNNER_*`), and health versus readiness: `pkg/runner/grpc/doc.go`.
- Maintenance mode (cordon, read-only) of the Control Plane and of each runner, and `MAINTENANCE_POLL_INTERVAL` (how often the agent re-reads it, default 15s): `pkg/maintenance/doc.go`.
- `testkube-api` chart values `jobTolerations`/`jobAffinity`/`jobNodeSelector` schedule the pods of each execution; `k8s/helm/testkube-api/values.yaml` explains why they do not fall back to the `global.*` values.
- Telemetry opt-out: `DO_NOT_TRACK=1` (any value except empty, `0` or `false`) skips every telemetry send in the CLI and the runner (`pkg/telemetry`).
- `TESTKUBE_DISABLE_UPDATE_CHECK=1` turns off the CLI update check (`cmd/kubectl-testkube/commands/common/doc.go`).
- Object retention: `STORAGE_EXPIRATION` (whole bucket, opt-in) and `STORAGE_CACHE_EXPIRATION` (step dependency caches, on by default); `pkg/storage/minio/doc.go` explains the defaults and the permission the lifecycle read needs.

### Architecture reference

- See [`ARCHITECTURE.md`](ARCHITECTURE.md) for a detailed description of the runner's components, storage layer, event system, CRDs, CLI, and Kubernetes deployment.
- When making changes that affect the architecture (new entry points, storage backends, event listeners, CRDs, API routes, etc.), update `ARCHITECTURE.md` to keep it in sync.

### Package documentation

Each area below documents itself in the `doc.go` of its package; read that before changing it. A line that names another repository is a contract both ends change together.

- **Execution-scoped GitLab checkout:** `pkg/cloud/doc.go`, `pkg/controlplaneclient/doc.go` and `cmd/testworkflow-toolkit/commands/doc.go`. The matching authorization contract is in testkube-cloud-api's `internal/agentserver/doc.go`; both sides must support `GetGitAccess` before using `authType: gitlab`.
- **MCP integration:** `pkg/mcp/doc.go`, with the Insights board rules in `pkg/mcp/boards/doc.go` and how the board and Quality Gate tools work in `pkg/mcp/tools/doc.go`. A new tool is also registered in the Control Plane's `mcp_handler.go`, the Quality Gate tools follow the routes and schemas of testkube-cloud-api's `internal/server/qualitygates.go` and `api/v1/components/schemas/quality-gates.yaml`, the Control Plane's `HandlerClient` uses `pkg/mcp/boards` rather than reimplementing it, and a dashboard change to the ported report files needs a matching change in `pkg/mcp/boards`.
- **Control Plane resources** (`testkube apply`, and `get`/`delete` of the kinds that live only in the Control Plane): `pkg/controlplane/declarative/doc.go`. testkube-cloud-api's `internal/declarative` imports the package rather than reimplementing it, so a rule change there is a change in both repos.
- **GitOps resource sync**, the namespaces an agent watches, their Environments and the ownership per namespace: `internal/sync/doc.go`. The Control Plane enforces ownership in testkube-cloud-api's `internal/sync/ownership.go`, reads the namespace fields in its `internal/sync/grpc` and the `environment-id` header in its `internal/auth/grpc`; both ends change together. Control Plane resources (Boards, the AI kinds and Quality Gates) sync through one generic `SyncService` arm, which testkube-cloud-api's `internal/sync` hands to its `internal/declarative` service; the arm, the `controlplane-resources` capabilities (one per family) and the list of synced kinds change in both repos together.
- **Mongo to Postgres conversion** (`cmd/convert`): `pkg/convert/doc.go`. A schema migration touching `test_workflow_executions` or its child tables is a change there too.
- **Maintenance mode** (cordon, read-only): `pkg/maintenance/doc.go`. The modes travel in `GetProContext` (`proto/service.proto`) and the CLI sets them through the Control Plane's `PUT /maintenance` and the runner's `maintenanceMode`; testkube-cloud-api's `internal/maintenance` enforces them on its side, so the enum, the REST shape and the gates change in both repos together.
- **Execution lineage and reruns:** `pkg/api/v1/testkube/doc.go`. Every path that builds an `ExecutionStart`, here and in testkube-cloud-api, sets the lineage from the execution record.
- **Parallelism of a parallel step** (`parallel.parallelism` as a `BoxedString`): `pkg/api/v1/testkube/doc.go`. The dashboard type `TestWorkflowStepParallelBase` in testkube-cloud-api's `js/packages/shared-types/src/workflows.ts` reads the boxed form.
- **CLI requests through the Control Plane** (`--client=cloud`): `pkg/api/v1/client/doc.go`. The CLI states the runner API version in the path, and testkube-cloud-api's `stripAgentAPIVersion` in `internal/server/http.go` accepts it; the CLI needs a Control Plane on 2.14.0 or later.
- **Step dependency cache:** `pkg/executioncache/doc.go`. The Control Plane imports `pkg/executioncache` rather than reimplementing it.
- **Object retention** (`STORAGE_EXPIRATION`, `STORAGE_CACHE_EXPIRATION`): `pkg/storage/minio/doc.go`.
- **Transient-failure retries:** `pkg/runner/doc.go` (resource cleanup), `pkg/event/kind/webhook/doc.go` (webhook delivery), `cmd/tcl/testworkflow-toolkit/commands/doc.go` (services cleanup in the kill step) and `cmd/api-server/commons/doc.go` (self-registration secret write).
- **Telemetry and cluster detection:** `pkg/telemetry/doc.go`, with the CLI runtime context and AI-tool detection in `pkg/cliruntime/doc.go`. `hostedRunnerNamePrefix` stays in sync with `naming.HostedRunnerAgentName` in testkube-cloud-api.
- **CLI update check, file input and `upgrade --reuse-values`:** `cmd/kubectl-testkube/commands/common/doc.go`.
- **CLI prompts and non-interactive runs:** `pkg/ui/doc.go`.
- **CLI diagnostics:** `pkg/diagnostics/doc.go`.
- **On-prem demo install** (`testkube init demo`) and the install lifecycle events: `cmd/kubectl-testkube/commands/doc.go`. The demo runner's identity matches the runner under `bootstrapConfig` in `values.demo.v2.yaml` (testkube-cloud-charts), and a new lifecycle event is allowlisted in the license worker's `/events` handler (testkube-infrastructure).

## 5. Conventions reviewers enforce

- Package behaviour goes in the package's `doc.go` (see "Keeping documentation in sync").
- Dependencies are injected through small interfaces, with the real implementation in the code and a fake in the test, not through package-level variables.
- Parse structured output (`--format json`) rather than the lines a tool happens to print; the line format changes between versions.
- Name constants for durations and limits (`const shutdownTimeout = 10 * time.Second`) rather than inlining them.
- A change in behaviour that a user or operator sees says in the pull request whether it is breaking, what to migrate, and whether the Helm chart needs a matching change (a new Secret, value or permission).
- `make lint` enforces the rest: `govet`, `revive`, `staticcheck`, `unused`, `ineffassign`, `noctx` (an HTTP request carries a context) and `goimports` formatting. `unused` is what catches a helper that was written but never called.

### Keeping documentation in sync

A package documents its own behaviour in its `doc.go`. Reviewers ask for that instead of a new `AGENTS.md` or `ARCHITECTURE.md` section, so write or update the `doc.go` first. After a code change, update these two files only when one of the following is true:

- **New or removed entry points** (`cmd/` binaries, API routes, controllers) → update both files.
- **Changed detection or identification logic** (cluster type, CLI run context, Docker context, AI tool) → update the package's `doc.go` (`pkg/telemetry`, `pkg/cliruntime`, `cmd/kubectl-testkube/commands/common`) and anything `ARCHITECTURE.md` says about it.
- **A contract with another repository or component changes** (a proto, the OpenAPI schema, something the Control Plane imports) → update both packages' `doc.go` and the line that names both ends under "Package documentation".
- **New storage backends, event listeners, CRDs, or external integrations** → update `ARCHITECTURE.md`.
- **New configuration knobs or environment variables** → mention them in `AGENTS.md` under "Configuration references" if they affect runner behavior.
- **New code-generation or build steps** → add them under "Regenerating artifacts" in `AGENTS.md`.
- **A new package an agent would not find by its name** → one line in `AGENTS.md` pointing to its `doc.go`, as the `pkg/localinstall` line under "Running locally" does.

### PR title format

PR titles **must** follow [Conventional Commits](https://www.conventionalcommits.org/) format with a type prefix. The `oss-lint-pr` workflow rejects PRs without one. Examples:

- `feat: Add soft-delete for workflow executions`
- `fix: Retry log stream on 502 errors`
- `chore: Add contextcheck linter`

Valid types: `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `chore`, `revert`. A scope is allowed (`fix(cli): ...`), and `!` marks a breaking change.

## 6. Pull request checks and the MCP tools

Pull request checks are not GitHub Actions. They are Testkube TestWorkflows in `test/testkube/oss-tests/gh-quality-loop.yaml`, started by the Testkube GitHub integration on every pull request. Each takes a `revision` config input (default `main`) and checks out `https://github.com/kubeshop/testkube.git` at that revision, so team members push the branch to this repository first. Outside contributors open the pull request from a fork, as the [pull request process](CONTRIBUTING.md#pull-request-process) describes.

| Workflow | What it runs |
| --- | --- |
| `oss-lint-go` | `golangci-lint run ./...` |
| `oss-lint-proto` | `buf lint`, `buf format --diff`, and `buf breaking` against `main` |
| `oss-lint-shell` | `shellcheck --shell=dash` on `install-trial.sh` |
| `oss-unit-tests` | `make unit-tests` |
| `oss-integration-tests` | the `_Integration` tests with Postgres, NATS, MinIO and MongoDB |
| `oss-verify-crds` | `make verify-crds-generated` |
| `oss-verify-protobuf` | `make verify-protobuf-generated` |
| `oss-lint-pr` | the pull request title (see "PR title format"); also needs `PR_NUMBER`, so it only runs once the pull request exists |
| `security-pr-scan` | Semgrep, Gitleaks and Trivy on the changed files; `make security-scan` runs the same locally (needs Docker). Its definition is not in this repository, and it reports as the `testkube-dev` GitHub App rather than `testkubebot` |

The same file also holds `docs-prettier`, `docs-typos` and `docs-vale`, which check testkube-docs, not this repo.

To run them yourself, use the Testkube MCP server (see "Package documentation") connected to the environment that runs these checks: the "GitHub Advanced Integration" environment of the Testkube OSS organization on Prod US (`app.testkube.io`). Either run `testkube mcp serve` from a CLI logged in to that environment, or use its remote endpoint, `https://api.testkube.io/organizations/<organization ID>/environments/<environment ID>/mcp`, taking the IDs from the environment's dashboard URL (`/organization/<organization ID>/environment/<environment ID>/`). Both need a member of that organization. Argo CD syncs `test/testkube/oss-tests/gh-quality-loop.yaml` there from `main` (testkube-deployment `envs/prd-agents/apps/testkube-runner-github-advanced-integration.yaml`), so a merged change to it applies to every pull request at once; the checks report as `testkubebot`. The dev Control Plane's runner syncs a copy of the same file, and `security-pr-scan` runs from there, reporting as `testkube-dev`.

Then:

1. `run_workflow` with `workflowName` and `config: {"revision": "<branch or commit SHA>"}`. It returns the execution ID.
2. `wait_for_executions` with `executionIds` (comma-separated, to wait on several runs at once).
3. On failure, `fetch_execution_logs` with `executionId` (narrow with `step`, `grep` or `tail`), and `list_artifacts` and `read_artifact` (`fileName`) for the JUnit reports such as `unit-tests.xml`.

Without MCP, `testkube run testworkflow <name> --config revision=<branch> --watch` does the same from a CLI logged in to that environment.

## 7. Skills and starting a component

### Running locally

Two short paths to a running Testkube; the skills hold the steps:

- **On a developer host:** the `start-component` skill starts the runner from this checkout against a sandbox Control Plane, checks it connected, runs one workflow on it and tears it down.
- **In a `tk-sbx` sandbox:** Testkube already runs and there is no Docker. Build with `make build`, then deploy with the `testkube-hot-reload` skill.

Other setups, smallest first:

- **CLI:** `make build-kubectl-testkube-cli` builds `bin/app/kubectl-testkube`. `make build` builds every binary into `bin/app/`.
- **Runner alone (OSS, no Control Plane, developer host):** the Tilt setup in [`DEVELOPMENT.md`](DEVELOPMENT.md): `./scripts/tilt-cluster.sh`, then `tilt up`, or `tilt ci` to run it headless with the smoke test. The API is on `localhost:8088`, in namespace `testkube-dev`.
- **`testworkflow-init` and `testworkflow-toolkit`** only run inside a TestWorkflow pod. Exercise them through the Tilt setup by running a workflow; its `install-sample-workflows` resource applies the smoke workflows from `test/*/crd-workflow/smoke.yaml`.
- **Skills:** for writing or running the TestWorkflows under `test/`, the `testworkflow-author` and `testworkflow-runner` skills know the schema and the CLI.
- **Runner with a Control Plane (full stack, developer host):** this repo cannot start a Control Plane. testkube-workspace builds this checkout and a `testkube-cloud-api` checkout side by side; its `tilt-local-dev` and `local-e2e-verify` skills cover the bring-up and how to verify a change against it.
- **MCP server:** `kubectl-testkube mcp serve` needs a CLI context logged in to a Control Plane (organization, environment and a token), or `TK_MCP_ENV_MODE=true` with `TK_ACCESS_TOKEN`, `TK_ORG_ID`, `TK_ENV_ID`, `TK_CONTROL_PLANE_URL` and `TK_DASHBOARD_URL`. It cannot drive the OSS Tilt runner, whose context uses `--client direct`.
- **Not a dev loop:**
  - `make dev` and `make run-api` start the API server outside a cluster with no database DSN and no MinIO, so it does not come up usable.
  - `testkube install local` (`pkg/localinstall`, see its `doc.go`) installs pinned, published charts and images for trial users, so it never runs the code in this checkout. `testkube status local` and `testkube uninstall local` sit beside it, and pointing the CLI at that install (after install, `testkube set context local`, and on uninstall) lives in `cmd/kubectl-testkube/commands/common/localcontext.go`.
