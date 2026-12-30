// Package tools holds the MCP tool definitions and the client interfaces they call.
//
// # Artifact tools
//
// read_artifact returns text only. Both clients read the first 512 bytes of a download with
// ReadArtifactContent, and a binary artifact stops it there with a *BinaryArtifactError, which
// the tool turns into a note naming get_artifact_url.
//
// get_artifact_url returns the signed URL itself. Anyone holding it can download that one file
// without signing in until it expires (15 minutes on MinIO, 30 on GCS), so the Control Plane
// checks access before signing, as it does for read_artifact.
//
// # Execution definition tools
//
// Every execution record keeps the Test Workflow definition it ran with (workflow) and the one
// after template expansion and variable substitution (resolvedWorkflow). get_execution_info drops
// both to stay small. get_execution_workflow returns one of them as YAML, and
// compare_execution_workflows returns a unified diff of the same YAML for two executions. Both
// read the record through ExecutionInfoGetter, so they need no client method of their own. The
// YAML leaves out the status and timestamps of the snapshot, which change on every run.
//
// # Waiting for executions
//
// wait_for_executions waits 1 to 60 minutes, 30 by default, and refuses any other timeoutMinutes
// instead of replacing it. PollExecutions is its polling loop, exported so that the Control Plane
// can use it too: a client supplies only the read of one execution.
//
// # Credential tool
//
// list_credentials returns the references a Test Workflow can put in credential("..."), and never
// a value: the formatter has no field to carry one, so the plain values the Control Plane lists
// for variable and vault_ref credentials are dropped too. It asks for each scope through the
// Control Plane route of that scope, so each list passes that route's own role check, and lists
// every reference once, narrowest scope first. An expression names the reference, which selects
// that one credential whatever its name, so a name used at two scopes is listed at both. A
// Resource Group the caller has no role on is left out with a note. Credentials tied to one
// execution and those Test Authoring keeps for itself are not listed.
//
// # Insights board tools
//
// The board tools (boards.go) take their rules from the boards package and add how a board
// is read and written.
//
// Boards are organization-scoped and the Control Plane refuses API tokens on every board
// endpoint, so the board tools need a user session. APIClient refuses a tkcapi_ token before
// sending anything and returns ErrBoardsRequireUser.
//
// Every board write reads the board first and resends its description. Current Control Planes
// keep a description an update omits, but older ones clear it, so resending is what keeps it
// on those.
//
// Board updates are optimistic-concurrency writes. Resending a value read earlier (the
// description, a recomputed layout) would overwrite a concurrent edit, so every update -
// update_board and the three report tools - goes through writeBoard:
//
//   - It sends expectedVersion, the board version it read. Every write to a board increments it.
//   - The Control Plane refuses a stale write with 409, and both clients turn that into
//     ErrBoardChanged.
//   - The write is then rebuilt from a fresh read, up to boardWriteAttempts times.
//
// A write's builder must derive everything from the board it is handed, never from an earlier
// read. The token is a counter, not updatedAt: two writes can share a timestamp, and a reused
// token would let a stale write through. A Control Plane that predates versions returns none,
// and the write is then unconditional.
//
// delete_board is deliberately not conditional. It resends nothing it read (the read only
// resolves a slug to the ID it deletes by), and the Control Plane checks visibility and delete
// rights against the board as it is at delete time, so deleting removes the board whatever
// changed since the read, as deleting in the dashboard does.
//
// # Quality Gate tools
//
// The Quality Gate tools (qualitygates.go) are thin: each calls one Control Plane route under
// /organizations/{id}/environments/{envId}/quality-gates and passes the response on, compacted.
// The Control Plane owns the model and validates every spec, subject and attestation, so the
// tools send specs through as JSON and leave the rules to it. The routes, the schemas and their
// behaviour are in testkube-cloud-api: api/v1/components/schemas/quality-gates.yaml,
// internal/server/qualitygates.go and internal/qualitygates. A change to the shape of a gate, an
// evaluation or an attestation there is a change to the formatters and tool descriptions here.
//
// The tools register unconditionally. While the feature is off the Control Plane answers every
// Quality Gate route with 404, and the tools pass that message on instead of probing first.
//
// An evaluation's outcome is stored, not computed on every read: an Execution finishing in its
// subject or an attestation updates it, and getting it returns the stored outcome. When the gate
// or its attestations changed since, the evaluation says stale: true, and
// recompute_quality_gate_evaluation decides it again. Each new outcome is kept as a snapshot,
// which list_quality_gate_evaluation_history reads.
//
// Each subject has at most one evaluation, and creating a second is a 409. The Control Plane
// cannot look an evaluation up by subject, so create_quality_gate_evaluation passes the conflict
// on and tells the model to find the evaluation with list_quality_gate_evaluations. It does not
// page through the evaluations itself: a bounded search misses subjects past its last page, and
// an unbounded one costs a request per page on a gate with many subjects.
//
// update_quality_gate replaces the whole gate. When the caller leaves the name out the tool reads
// it and sends it back, without a version check; the Control Plane has no conditional update for
// gates.
//
// Attestations are made in the caller's name. The Control Plane accepts them only from a user, so
// with an API token create_quality_gate_attestation gets a 403 that says so.
//
// The hosted MCP (testkube-cloud-api's internal/server/mcp_handler.go) offers these tools only
// once its HandlerClient implements the Quality Gate interfaces and the handler registers them.
// HandlerClient is not checked against Client, so adding a method to Client does not break that
// build; it only leaves the hosted MCP without the tool.
//
// # Verification tools
//
// verify_commit and get_commit_verification (verification.go) talk to the Control Plane's
// quality-loop A2A target. verify_commit returns a task ID while the runs continue;
// get_commit_verification reads the task, and with waitSeconds polls with short requests until
// the state changes or the wait ends.
// NewMCPServer always registers them, so that a Control Plane without verification answers with a
// reason instead of the tools being absent: a 404 is worded as a refusal that names its likely
// causes. The target accepts a person's sign-in only, so an API token gets a refusal that the
// tools pass on as it is. A result part that fails to decode is skipped by the client, so a
// completed task without a verdict is reported as unreadable, not as running.
// A task that ends without a verdict (failed, canceled, rejected, or completed with nothing
// readable) shows the Control Plane's status message, which says why; with no status message, a
// completed task shows its answer text instead.
package tools
