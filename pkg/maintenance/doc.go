// Package maintenance holds the maintenance mode of the agent: whether it may start new work and
// whether it may write to the Control Plane.
//
// # Modes
//
// There are three modes, ordered from least to most restrictive:
//
//   - none: normal operation.
//   - cordon: no new work. The Control Plane dispatches no new executions to the runner, and the
//     agent fires no crons, triggers or webhooks, and schedules no executions from its own API. Executions already
//     running keep sending their status, logs, artifacts and results, and cancel and abort still
//     reach them, so they finish cleanly.
//   - read-only: cordon, and the agent also stops its own writes to the Control Plane: the GitOps
//     sync from Kubernetes, the cluster inventory push, webhook delivery results, and mutating
//     calls to its local API. Reads are still served. Executions that were already running still
//     report until they finish, so cordon a runner before making it read-only.
//
// The Control Plane has a mode for the whole install and one for each runner. The agent obeys
// the stricter of the two (Max). Both arrive in GetProContext (ProContextResponse.maintenance_mode
// and ProContextAgent.maintenance_mode, proto/service.proto). The Control Plane enforces the same
// modes on its own side, because older agents ignore the fields: it hands no new executions to a
// runner that is not in none, and rejects writes when it is read-only itself.
//
// # Propagation
//
// The agent reads the modes once at startup, then Watcher asks GetProContext again every
// MAINTENANCE_POLL_INTERVAL (internal/config, default 15s). An interval that is not positive falls
// back to DefaultPollInterval rather than stopping the agent. A failed refresh keeps the last known
// mode. A standalone agent, with no Control Plane, is always in none (Static).
//
// # Gates
//
// Each place that starts new work or writes takes a State through its options and asks it right
// before acting: the cron job (internal/cronjob/robfig), the trigger executor (pkg/triggers), the
// webhook listener (pkg/event/kind/webhook), the workflow executor used by the API and the
// TestWorkflowExecution controller (pkg/testworkflows/testworkflowexecutor, which returns
// ErrMaintenance; the controller in pkg/controller asks again until the maintenance ends instead of
// marking the execution done), the GitOps sync, the SuperAgent migration and its rollback
// (internal/sync.NewMaintenanceUpsertStore and CheckMaintenanceWrites), the startup capability
// refresh (held back while read-only and sent once the runner may write again, by
// RefreshWhenWritable in cmd/api-server/commons; meanwhile the agent uses the capabilities its own
// flags give, so a listener still starts the inventory push) and the inventory push. A nil State
// means none, so code built without one behaves as before.
//
// A gate asks at every step that can outlive a mode change, not only once: the webhook listener
// before each delivery attempt and before saving its result.
//
// The start of an execution is not gated here. The Control Plane decides what to dispatch and
// learns a mode change before the runner, which sees it only at its next poll, so a start that
// arrives while the runner still has cordon or read-only is the Control Plane ending the
// maintenance. The runner runs it (pkg/runner/grpc); declining it would abort an execution the
// maintenance kept in the queue.
//
// The CLI switches the modes: testkube update runner <name> --maintenance-mode <mode> for a
// runner, and testkube set maintenance-mode <mode> for the Control Plane.
package maintenance
