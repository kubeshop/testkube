// Package grpc is the runner's client for the executions the control plane hands it.
//
// # Polling
//
// The client polls GetExecutionUpdates, tuned by the RUNNER_* settings in internal/config:
//
//   - RUNNER_POLL_INTERVAL is a latency floor rather than a throughput cap, because one poll
//     returns a whole batch.
//   - RUNNER_CALL_TIMEOUT bounds each call.
//   - RUNNER_POLL_MAX_BACKOFF caps the retry delay after a failed poll.
//   - RUNNER_START_CONCURRENCY is how many executions from one batch start at once.
//   - RUNNER_POLL_STALE_AFTER is how long without a successful poll before /ready reports the
//     runner unready (Healthy).
//
// Keep RUNNER_POLL_STALE_AFTER above RUNNER_CALL_TIMEOUT + RUNNER_POLL_MAX_BACKOFF, so one slow
// poll cannot flap readiness.
//
// # Maintenance mode
//
// With WithMaintenance, the client starts nothing while the runner is in drain or read-only
// (pkg/maintenance). It checks before fetching the workflow of a start and again right before
// runner.Execute, so a mode change during the fetch is honoured. The Control Plane hands no starts
// to such a runner, so this only catches one dispatched across the mode change. A start may be the
// Control Plane sending again an execution that already runs here (runner.Execute creates the Job
// before AcceptExecution, and a transient AcceptExecution failure leaves it running): such an
// execution is left to finish. Only a start the runner does not know (runner.Exists) is declined,
// with reason "maintenance", which classifies as an initialization failure. When the runner
// cannot tell, it declines nothing and the start returns once the maintenance ends. Pause,
// resume, cancel and abort of running executions still apply.
//
// # Health and readiness
//
// /health answers unconditionally and is what the startup and liveness probes use. /ready
// evaluates the registered checks, this client's included, and returns 503 with the names of the
// failing ones. The api and runner charts point their readiness probes at /ready. Liveness
// deliberately stays on /health: a stalled poll loop usually means the control plane is
// unreachable, and restarting every runner over that is worse than the stall.
//
// # Step ids in the signature
//
// The client sends the id of each step in the signature of an execution (Signature.id), next to
// the ref. The ref is random for each compile of the workflow, and the id is the same for the same
// workflow, so the control plane can match the steps of two executions by the id. pkg/controlplane
// is the other end of this contract and documents what it does with the id.
package grpc
