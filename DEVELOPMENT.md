# Local Development Guide

This guide explains how to set up and use a local development environment for the Testkube Open Source Runner using [Tilt](https://tilt.dev).

The Tilt-driven development environment automatically builds and deploys:

- **testkube-api-server** — The main API server (with optional live reload on code changes) 
- **testworkflow-init** — Init container for Test Workflow execution
- **testworkflow-toolkit** — Runtime utilities for Test Workflow containers

Check out the [Architecture](ARCHITECTURE.md) document for details on these components.

> **Note**: This guide applies to developing the **standalone/open-source Testkube runner**. It does not cover development with the runner connected to the Testkube Control Plane.

## Table of Contents

- [Prerequisites](#prerequisites)
- [Quick Start](#quick-start)
- [Development Workflow](#development-workflow)
- [Architecture](#architecture)
- [Port Forwards](#port-forwards)
- [Configuration](#configuration)
- [Debugging](#debugging)
- [Troubleshooting](#troubleshooting)
- [Advanced Topics](#advanced-topics)
- [Related Documentation](#related-documentation)

## Prerequisites

Before you begin, ensure you have the following installed:

- **Docker** with BuildX support
- **[k3d](https://k3d.io/)**  — the setup script creates a k3d cluster with a local registry
- **[Tilt](https://docs.tilt.dev/install.html)** v0.30.0 or later
- **[Helm](https://helm.sh/docs/intro/install/)** v3.x
- **[kubectl](https://kubernetes.io/docs/tasks/tools/)** and **curl** — the Tiltfile calls both for setup and health checks
- **Go** 1.26+ (enables live reload and the local CLI build — optional but recommended)

## Quick Start

1. **Create a local Kubernetes cluster** (if you don't have one):
  ```bash
   ./scripts/tilt-cluster.sh
  ```
   This creates a k3d cluster with a local container registry (`localhost:5001`). The registry is required so that Tilt-built images (like `testkube-tw-init` and `testkube-tw-toolkit`) are accessible to the API server's image inspector during Test Workflow execution.
2. **Start the development environment**:
  ```bash
   tilt up
  ```
   This will:
  - Detect your Go toolchain and enable live reload automatically
  - Build 3 images: `testkube-api-server`, `testworkflow-init`, `testworkflow-toolkit`
  - Create the `testkube-dev` namespace
  - Deploy the Testkube Helm chart with all dependencies (PostgreSQL, MinIO, NATS)
  - Create MinIO buckets for artifacts and logs
  - Set up port forwards for local access
3. **Open the Tilt UI** at [http://localhost:10350](http://localhost:10350) to monitor the deployment.
4. **Verify the setup**: If you have Go installed, Tilt automatically compiles the Testkube CLI. To point it at the local API server, click the **Configure** button on the `run-cli-command` resource in the Tilt UI. Then use the **Run** button on the same resource (e.g. enter `get testworkflows`), or run commands directly:
  ```bash
   ./build/_local/kubectl-testkube get testworkflows
  ```

### Options

The Tiltfile supports several command-line options:

```bash
# Default: auto-detects Go for live reload, uses PostgreSQL
tilt up

# Enable Delve debugger (attach on :56268)
tilt up -- --debug

# Also deploy MongoDB, as a source for the convert Job (the API still runs on PostgreSQL)
tilt up -- --db=both

# Disable live reload (force full Docker rebuilds)
tilt up -- --no-live-reload

# CI mode: auto-runs smoke tests, exits on success/failure
tilt ci
```


| Option                               | Default        | Description                                                                                               |
| ------------------------------------ | -------------- | --------------------------------------------------------------------------------------------------------- |
| `--live-reload` / `--no-live-reload` | Auto-detect Go | Live reload compiles Go locally and syncs the binary into the container (~2s vs ~30s full Docker rebuild) |
| `--debug`                            | Off            | Builds with Delve debugger, disables Go optimizations, exposes debug port :56268                          |
| `--db=<backend>`                     | `postgres`     | `postgres`, or `both` to also deploy MongoDB as a source for the convert Job                              |

> **Note**: The API runs on PostgreSQL only: MongoDB is no longer supported, and `--db=mongo` fails. Use `--db=both` only to work on the MongoDB to PostgreSQL conversion: it deploys the bundled MongoDB next to PostgreSQL, and `convert.enabled: true` in `tilt-values.local.yaml` runs the convert Job from it.


## Development Workflow

### Making Code Changes

**API Server (live reload enabled):**

1. Edit Go files in `cmd/api-server/`, `pkg/`, or `internal/`
2. Tilt detects the change and triggers a local Go compile (~2s)
3. The compiled binary is synced into the running container
4. The process restarts with your changes — no full Docker rebuild needed

**API Server (live reload disabled):**

1. Edit Go files
2. Tilt triggers a full Docker build using `build/_local/agent-server.Dockerfile`
3. The deployment is updated with the new image

**kubectl-testkube CLI plugin:**

1. Edit Go files under `cmd/kubectl-testkube/` (for command wiring) and related shared packages under `pkg/` or `internal/`
2. Tilt detects the change and reruns the `compile:cli` resource to rebuild `build/_local/kubectl-testkube`
3. Use `run-cli-command` in the Tilt UI (or run `./build/_local/kubectl-testkube <command>` in your terminal) to validate behavior
4. If needed, click the **Configure** button on `run-cli-command` again to point the CLI context back to your local API server

**Test Workflow images:**

1. Edit files in `cmd/testworkflow-init/` or `cmd/testworkflow-toolkit/`
2. Tilt detects the change and triggers a Docker rebuild
3. New Test Workflow executions will use the updated images

### Verification

The Tilt UI includes verification resources under the **verify** label:

- **health-check** — Manually trigger a health check against the API (`curl http://localhost:8088/health`)
- **smoke-test** — Manually trigger a smoke test that verifies the API and workflows endpoint
- **Health Check button** — Click the heart icon on the `testkube-api-server` resource in the Tilt UI
- **Recreate DB button** — Click the refresh icon on the `testkube-api-server` resource to recreate the active database backend(s) and restart the API server

In CI mode (`tilt ci`), the smoke test runs automatically and Tilt exits on success or failure.

### Testkube CLI

When Go is installed, Tilt automatically compiles the Testkube CLI (`kubectl-testkube`) for your host OS and configures it to connect directly to the local API server. The following resources appear under the **cli** label in the Tilt UI:

- **compile:cli** — Compiles `cmd/kubectl-testkube` to `build/_local/kubectl-testkube`. Rebuilds automatically when CLI or shared code changes.
- **run-cli-command** — A dedicated resource for running arbitrary CLI commands. It exposes three buttons in the Tilt UI:
  - **Configure** — Runs `set context --kubeconfig`, pointing the CLI at the local API server (`http://localhost:8088`), the `testkube-dev` namespace, and direct client mode. Not auto-run to avoid overwriting your existing CLI configuration.
  - **Run** — Enter any testkube subcommand (e.g. `run testworkflow curl-workflow-smoke`) and the output appears in the resource logs.
  - **CLI Docs** — Opens the CLI reference documentation in your browser.

You can also use the compiled CLI directly from your terminal:

```bash
./build/_local/kubectl-testkube get testworkflows
./build/_local/kubectl-testkube run testworkflow curl-workflow-smoke
./build/_local/kubectl-testkube get testworkflowexecutions
```

> **Note**: The CLI context is stored in `~/.testkube/config.json`. If you also have a system-installed `testkube` CLI, the **Configure** button will update the shared config to point at your local dev environment. Run `testkube set context` again to reconfigure it when you're done with local development.

### Sample Test Workflows

The Tilt UI includes an **install-sample-workflows** resource (under the **setup** label) that installs a set of sample workflows you can use to validate your local environment. Trigger it manually from the Tilt UI to install:


| Workflow                    | Tool           | Description                                 |
| --------------------------- | -------------- | ------------------------------------------- |
| `curl-workflow-smoke`       | curl           | Simple HTTP request to a public URL         |
| `postman-workflow-smoke`    | Postman/Newman | Runs a Postman collection from the repo     |
| `playwright-workflow-smoke` | Playwright     | Runs Playwright browser tests from the repo |
| `k6-workflow-smoke`         | k6             | Runs a k6 load test script from the repo    |


After installing, run a workflow using the **run-cli-command** resource or from the terminal:

```bash
# Via the Run button on run-cli-command:
#   run testworkflow curl-workflow-smoke

# Or from the terminal:
./build/_local/kubectl-testkube run testworkflow curl-workflow-smoke
```

### Running Tests and Linting

From the Tilt UI, trigger these manual resources (`make test` and `make lint` are under the **dev** label, `recreate-database` under **setup**):

- **make test** — Runs the unit tests (integration tests are separate, see [CONTRIBUTING.md](CONTRIBUTING.md#running-tests))
- **make lint** — Runs golangci-lint
- **recreate-database** — Recreates the PostgreSQL `backend` database and restarts `testkube-api-server` (with `--db=both`, MongoDB is left as it is)

Or run directly:

```bash
make test
make lint

# Run specific package tests
make unit-tests PKG=./cmd/api-server/...
make unit-tests PKG=./pkg/... GOFLAGS=-race
```

### Code Generation

The Tilt UI exposes all code generation targets under the **generate** label:

- **make generate** — Run all generators
- **make generate-protobuf** — Regenerate protobuf code
- **make generate-openapi** — Regenerate OpenAPI models
- **make generate-mocks** — Regenerate mock files
- **make generate-sqlc** — Regenerate SQL client code
- **make generate-crds** — Regenerate Kubernetes CRDs

### Viewing Logs

**Via Tilt UI**: Click on any resource to see live logs.

**Via kubectl**:

```bash
kubectl logs -f -n testkube-dev deployment/testkube-api-server
```

## Architecture

### Components

```
┌────────────────────────────────────────────────────────────────────────┐
│                        testkube-dev namespace                           │
├────────────────────────────────────────────────────────────────────────┤
│                                                                        │
│  ┌─────────────────────┐    ┌─────────────────────┐                   │
│  │  testkube-api-server │◄──►│     PostgreSQL      │                   │
│  │    (your code)       │    │       :5432         │                   │
│  │    :8088 (HTTP)      │    └─────────────────────┘                   │
│  │    :8089 (gRPC)      │                                              │
│  └──────────┬───────────┘    ┌─────────────────────┐                   │
│             │                │       MinIO         │                   │
│             │                │   :9000 (API)       │                   │
│             │                │   :9090 (Console)   │                   │
│             │                └─────────────────────┘                   │
│             │                                                          │
│             │                ┌─────────────────────┐                   │
│             └───────────────►│        NATS         │                   │
│                              │   :4222             │                   │
│                              └─────────────────────┘                   │
│                                                                        │
│  Test Workflow Execution (spawned dynamically by API server):          │
│  ┌─────────────────────┐    ┌─────────────────────┐                   │
│  │  testworkflow-init  │───►│ testworkflow-toolkit │                   │
│  │  (init container)   │    │  (runtime utilities) │                   │
│  └─────────────────────┘    └─────────────────────┘                   │
│                                                                        │
└────────────────────────────────────────────────────────────────────────┘
```

### Images Built

All images use Dockerfiles in `build/_local/` and use production image names so Tilt can auto-match them against the Helm-rendered manifests:


| Image                          | Dockerfile                        | Build Mode                            | Description                                |
| ------------------------------ | --------------------------------- | ------------------------------------- | ------------------------------------------ |
| `kubeshop/testkube-api-server` | `agent-server.Dockerfile`         | Live reload (default) or Docker build | Main API server — rebuilds on code changes |
| `kubeshop/testkube-tw-init`    | `testworkflow-init.Dockerfile`    | Docker build                          | Init container for TW execution            |
| `kubeshop/testkube-tw-toolkit` | `testworkflow-toolkit.Dockerfile` | Docker build                          | Runtime utilities for TW containers        |


### Build Modes

**Live reload** (default when Go is installed): The Go binary is compiled locally using your host toolchain (fast incremental builds) and synced into the running container. Only the binary is transferred — the container does not restart from scratch.

**Docker build** (fallback or `--no-live-reload`): A full Docker build is triggered using the `build/_local/` Dockerfiles. Slower but does not require a local Go installation.

**Debug build** (`--debug`): Adds Delve debugger to images and disables Go compiler optimizations so breakpoints work correctly. In live reload mode, gcflags `all=-N -l` are passed during compilation.

### Dockerfile Targets

Each Dockerfile provides a `dist` and a `debug` target; only `agent-server.Dockerfile` also has `live`:


| Target  | Used When                                 | Description                                                                                          |
| ------- | ----------------------------------------- | ---------------------------------------------------------------------------------------------------- |
| `dist`  | Default (no --debug)                      | Minimal image, no debugger: distroless for the API server, BusyBox for init, Alpine for the toolkit |
| `live`  | API server with live reload (no --debug)  | BusyBox-based image with shell (required for binary sync)                                            |
| `debug` | `--debug` flag                            | Includes the Delve debugger                                                                          |


## Port Forwards


| Service             | Local Port | Pod Port | Description                    | Condition                 |
| ------------------- | ---------- | -------- | ------------------------------ | ------------------------- |
| testkube-api-server | 8088       | 8088     | HTTP REST API                  | Always                    |
| testkube-api-server | 8089       | 8089     | gRPC API                       | Always                    |
| testkube-api-server | 56268      | 56268    | Delve debugger                 | `--debug` only            |
| PostgreSQL          | 5432       | 5432     | Database                       | Always                    |
| MongoDB             | 27017      | 27017    | Convert Job source only        | `--db=both`               |
| MinIO               | 9000       | 9000     | S3-compatible artifact storage | Always                    |
| MinIO               | 9001       | 9090     | MinIO web console              | Always                    |
| NATS                | 4222       | 4222     | Message queue                  | Always                    |


## Configuration

### Helm Values

The Tiltfile loads `tilt-values.yaml` (committed) which contains sensible defaults for local development. No manual setup is required — `tilt up` works out of the box.

To add personal overrides, create `tilt-values.local.yaml` in the repo root (this file is gitignored). It is loaded after `tilt-values.yaml` so its values take precedence:

```yaml
# tilt-values.local.yaml — personal overrides (not committed)
testkube-api:
  resources:
    limits:
      cpu: 2000m
      memory: 2Gi
```

> **Warning**: `tilt-values.yaml` ships with hardcoded default passwords for MinIO (`minio` / `minio123`) and PostgreSQL (`testkube` / `postgres5432`). These are fine for a throwaway local cluster but should be changed in `tilt-values.local.yaml` if your cluster is accessible from a network.

If you override MinIO credentials (`minio.minioRootUser` / `minio.minioRootPassword`), you must also set the same values in the Tiltfile (`minio_user` and `minio_pass` near the top) so the create-minio-buckets job can authenticate.

### Tiltfile Constants

You can modify the constants at the top of the `Tiltfile`:

```python
NAMESPACE = "testkube-dev"       # Kubernetes namespace
HELM_RELEASE_NAME = "testkube"   # Helm release name
HELM_CHART_PATH = "./k8s/helm/testkube"  # Path to Helm chart
minio_user = "minio"             # MinIO root user (used by bucket setup job)
minio_pass = "minio123"          # MinIO root password
```

If you override MinIO credentials in `tilt-values.local.yaml`, keep `minio_user` and `minio_pass` in sync here so the create-minio-buckets job succeeds.

## Debugging

Debugging is opt-in via the `--debug` flag:

```bash
tilt up -- --debug
```

This builds all images with the `debug` Dockerfile target (which includes Delve) and exposes the debugger port.

**Debug Ports:**


| Image                | Delve Port | Notes                                     |
| -------------------- | ---------- | ----------------------------------------- |
| testkube-api-server  | 56268      | Port-forwarded automatically              |
| testworkflow-init    | 56268      | Spawned dynamically during test execution |
| testworkflow-toolkit | 56300      | Spawned dynamically during test execution |


### Connecting Your IDE

**VSCode** — Add to `.vscode/launch.json`:

```json
{
    "version": "0.2.0",
    "configurations": [
        {
            "name": "Attach to API Server",
            "type": "go",
            "request": "attach",
            "mode": "remote",
            "remotePath": "/app",
            "port": 56268,
            "host": "127.0.0.1"
        }
    ]
}
```

**GoLand/IntelliJ:**

1. Run → Edit Configurations → Add New → Go Remote
2. Host: `localhost`, Port: `56268`
3. Click Debug

### Accessing PostgreSQL

```bash
psql -h localhost -p 5432 -U testkube -d backend
# Password: postgres5432

# Connection string:
# postgresql://testkube:postgres5432@localhost:5432/backend
```

### Accessing MinIO

- **Web Console**: [http://localhost:9001](http://localhost:9001)
- **Credentials**: `minio` / `minio123`
- **API Endpoint**: [http://localhost:9000](http://localhost:9000)

The Tiltfile automatically creates the required buckets (`testkube-artifacts`, `testkube-logs`) via a Kubernetes Job after MinIO starts.

## Troubleshooting

### Helm Dependency Update Fails

```bash
# Manually update dependencies
helm dependency update ./k8s/helm/testkube

# Or rebuild the lock file
rm ./k8s/helm/testkube/Chart.lock
helm dependency build ./k8s/helm/testkube
```

### Image Pull or Inspection Errors

When a k3d local registry is detected, the Tiltfile calls `default_registry()` so
that ALL image references (including TW image env vars) include the registry prefix.
It also creates a K8s Service/Endpoints to make the registry resolvable from pods
(CoreDNS can't resolve Docker container names). If you encounter pull errors or
`MANIFEST_UNKNOWN` during Test Workflow execution:

- Ensure your cluster was created with `./scripts/tilt-cluster.sh` (sets up the k3d local registry)
- Ensure your active context is `k3d-testkube-dev`
- Check that the registry container is running: `docker ps | grep testkube-registry`
- The Tiltfile automatically sets `TESTKUBE_IMAGE_INSPECTOR_INSECURE_REGISTRIES` so crane (the image inspector) uses HTTP instead of HTTPS for the local registry

### Port Already in Use

```bash
# Find the process using the port
lsof -i :8088

# Kill it or change the port_forward(...) entry for that service in the Tiltfile
```

### Database Connection Issues

```bash
# Check database pods are running
kubectl get pods -n testkube-dev | grep postgresql

# Check database logs
kubectl logs -n testkube-dev statefulset/testkube-postgresql
```

If your local data gets out of sync or corrupted, recreate the database from Tilt:

- Trigger the **recreate-database** resource (under **setup**), or
- Click the **Recreate DB** button (refresh icon) on `testkube-api-server`

This resets the `backend` database for the active backend(s) and restarts the API server.

### Live Reload Not Working

If live reload is not activating:

1. Check that Go is installed and in your PATH: `which go`
2. Check the Tilt startup output for "Live reload: enabled"
3. Force it on explicitly: `tilt up -- --live-reload`
4. Ensure your Go version matches what the project requires (1.26+)

### Cleaning Up

```bash
# Stop Tilt and remove deployed resources
tilt down

# Delete the namespace
kubectl delete namespace testkube-dev

# Delete the cluster and local registry
./scripts/tilt-cluster.sh --delete
```

## Advanced Topics

### Allowed Kubernetes Contexts

The Tiltfile requires the `k3d-testkube-dev` context created by `./scripts/tilt-cluster.sh`.

### Building Images Manually

You can build images outside of Tilt using the `build/_local/` Dockerfiles:

```bash
# Build the API server (production target)
docker build -t testkube-api-server:dev --target dist \
  -f build/_local/agent-server.Dockerfile .

# Build with Delve debugger
docker build -t testkube-api-server:dev --target debug \
  -f build/_local/agent-server.Dockerfile .

# Build Test Workflow images
docker build -t testworkflow-init:dev --target dist \
  -f build/_local/testworkflow-init.Dockerfile .

docker build -t testworkflow-toolkit:dev --target dist \
  -f build/_local/testworkflow-toolkit.Dockerfile .
```

### CI Usage

Use `tilt ci` to run the environment in CI mode. This auto-triggers the smoke test and exits with a non-zero code on failure:

```bash
tilt ci
```

## Related Documentation

- [README](./README.md)
- [Architecture Guide](./ARCHITECTURE.md)
- [Testkube Documentation](https://docs.testkube.io)
- [Tilt Documentation](https://docs.tilt.dev)
- [Helm Chart README](./k8s/helm/testkube/README.md)
- [Contributing Guide](./CONTRIBUTING.md)

