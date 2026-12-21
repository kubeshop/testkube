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
// The client starts every start the Control Plane dispatches, whatever the runner's maintenance
// mode (pkg/maintenance). The Control Plane holds back dispatch to a runner in cordon or read-only,
// for its own mode and the runner's, and it learns a mode change at once, while the runner learns
// it only at its next GetProContext poll. A start that arrives while the runner still has cordon or
// read-only is therefore the Control Plane ending the maintenance, or dispatching just before it
// began. Declining it would abort the execution the maintenance kept in the queue, so the client
// runs it and, with WithMaintenance, logs that it did. Pause, resume, cancel and abort of running
// executions apply in every mode.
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
