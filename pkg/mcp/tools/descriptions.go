package tools

const (
	WorkflowNameDescription = `The name of the workflow. Workflow names are lowercase alphanumeric with dashes 
(e.g., 'my-workflow', 'api-tests'). This uniquely identifies a TestWorkflow within the organization.`

	ExecutionIdDescription = `The unique execution ID in MongoDB ObjectID format (24 hex chars, e.g., '67d2cdbc351aecb2720afdf2').
Use lookup_execution_id if you only have an execution name.`

	ExecutionNameDescription = `The name of the execution (e.g., 'my-workflow-123'). Execution names follow
the pattern of workflow name plus a numeric suffix. Use lookup_execution_id to get the ID from a name.`

	PageDescription = "Page number for pagination (default: 0)"

	PageSizeDescription = "Number of items to return per page (default: 10, max: 100)"

	TextSearchDescription = `Text search filter for names or descriptions. Can use space-separated words
to find items containing all terms`

	SelectorDescription = `Filter workflows by label using key=value format. For single label use 'key=value',
for multiple labels use comma-separated format 'key1=value1,key2=value2' (e.g., 'tool=cypress,env=prod').
Note: filters workflow-level labels, not execution tags — use tagSelector for execution tags.`

	TagSelectorDescription = `Filter executions by tag using key=value format. For single tag use 'key=value',
for multiple tags use comma-separated format 'key1=value1,key2=value2' (e.g., 'type=suite,env=prod').
Note: filters execution-level tags (set via update_execution_tags), not workflow labels — use selector for workflow labels.`

	StatusDescription = `Filter by execution status. Available statuses: 'queued', 'running', 'passed', 
'failed', 'skipped', 'aborted', 'canceled', 'timeout', 'paused'`

	ResourceGroupDescription = "Filter by resource group using the group slug (e.g., 'demo-resource-group', 'accounting-tests'). Use the list_resource_groups tool to discover available groups"

	SinceDescription = "Filter executions created after this time (ISO 8601 format)"

	StartDateDescription = `Filter items on or after this time. Accepts a date (YYYY-MM-DD, e.g., '2024-01-15')
or an RFC 3339 timestamp (e.g., '2024-01-15T13:00:00Z').`

	EndDateDescription = `Filter items on or before this time. Accepts a date (YYYY-MM-DD, e.g., '2024-01-31')
or an RFC 3339 timestamp (e.g., '2024-01-31T16:00:00Z'). Combine with startDate for date ranges.`

	FilenameDescription = "The name of the artifact file to retrieve"

	// Workflow tool descriptions
	ListWorkflowsDescription               = "List Testkube workflows with optional filtering by resource group, selector, status, and text search. Returns workflow names, descriptions, and execution status."
	CreateWorkflowDescription              = "Create a new TestWorkflow from a YAML definition. The workflow is immediately available for execution after creation."
	GetWorkflowDefinitionDescription       = "Get the YAML definition of a specific Testkube workflow. Returns the complete specification including steps, configuration schema, and metadata."
	GetWorkflowDescription                 = "Get detailed workflow information including execution history, health metrics, and current status."
	GetWorkflowMetricsDescription          = "Get execution metrics for a workflow: execution statistics, health scores, pass rates, and performance data. Use to analyze workflow reliability over time."
	GetWorkflowExecutionMetricsDescription = "Get raw resource metrics (CPU, memory, disk, network) for a single workflow execution as time-series data. Use for deep-dive debugging of a specific run. Requires workflowName and executionId."
	GetWorkflowResourceHistoryDescription  = "Analyze resource consumption patterns (CPU, memory, disk, network) across recent executions of a workflow. Computes cross-execution statistics (mean, min, max, stdDev), detects trends, and identifies outliers. Use to investigate growing resource usage or find abnormal runs. Requires workflowName."
	RunWorkflowDescription                 = "Run a TestWorkflow with optional configuration parameters and agent targeting. Use get_workflow_definition first to discover available config parameters. Use list_agents to discover available target agents. Set silent to true for debugging or validation runs that should not trigger webhooks or count in Insights and workflow health."
	UpdateWorkflowDescription              = "Update an existing TestWorkflow with a new YAML definition. The workflow is updated immediately and available for execution with the new configuration."

	// Execution tool descriptions
	FetchExecutionLogsDescription           = "Retrieve logs from a test workflow execution. Default returns last 100 lines. Use grep to search the full log in any case; over 100 matches, you get the last 100. Always paginate in 100-line chunks. For a failed execution, start with step set to the statusDetails.step that get_execution_info returns. Line numbers in results count from the top of the whole log, also when a step is set. For parallel workflows with workers, call get_execution_info first to get valid worker refs (do not use step refs)."
	ListExecutionsDescription               = "List test workflow executions with filtering by workflow, status, date range, labels, tags, or text search. Returns execution summaries including status, duration, and metadata. Use to discover recent runs or find specific executions."
	GetExecutionInfoDescription             = "Get detailed information about a specific workflow execution: status, timing, results, configuration, worker instances, and outputs (the values its steps published by writing to /testkube/outputs/<key>). An execution that did not pass also carries statusDetails, which names the layer that failed, a reason code for the cause, and the step that holds it. Requires executionId. workflowName is optional for disambiguation. The Test Workflow definition the execution ran with is left out; call get_execution_workflow for it."
	GetExecutionInfoWorkflowNameDescription = "Optional workflow name for scoping an execution name lookup. Safe to omit when you have an execution ID."
	GetExecutionWorkflowDescription         = "Get the Test Workflow definition an Execution ran with, as YAML. Every Execution keeps the definition from the moment it started, so this shows what an earlier run used even after the Test Workflow was changed. By default returns the definition as it was written, which update_workflow accepts to restore it. Set resolved to true for the definition after template expansion and variable substitution, which is what actually ran. Use compare_execution_workflows to see what changed between two Executions."
	CompareExecutionWorkflowsDescription    = "Compare the Test Workflow definitions two Executions ran with. Returns what changed as a unified diff of their YAML: lines starting with - are only in the base Execution, lines starting with + only in the other. Use it to see what changed between a passing and a failing run, or before and after update_workflow. Set resolved to true to compare the definitions after template expansion and variable substitution, which also shows changes that came from a template or a config value."
	BaseExecutionIdDescription              = "The execution ID of the earlier run to compare from, in the same format as executionId."
	ResolvedWorkflowDescription             = "Use the resolved definition, after template expansion and variable substitution (default: false). Older Executions may have none."
	LookupExecutionIdDescription            = "Resolve an execution name (e.g., 'my-workflow-123') to its execution ID. Use when you have an execution name but need the ID for other tools."
	WaitForExecutionsDescription            = "Wait for a list of workflow executions to complete. Returns the final status of all executions, with the outputs each one published (the values its steps wrote to /testkube/outputs/<key>). Use for synchronizing dependent workflows."
	AbortWorkflowExecutionDescription       = "Abort a running workflow execution. Stops the execution and marks it as aborted. Use for cancelling long-running or stuck executions."
	UpdateExecutionTagsDescription          = "Update tags on a workflow execution. Uses replace semantics: provided tags completely replace existing tags. Send empty map {} to clear all tags. Tags are key-value pairs for categorization and filtering."

	// Additional parameter descriptions
	ExecutionIdsDescription   = "Comma-separated list of execution IDs to wait for (e.g., 'exec1,exec2,exec3')."
	TimeoutMinutesDescription = "Maximum time to wait in minutes: a whole number from 1 to 60 (default: 30). If the executions are still running when the time is up, call the tool again to keep waiting."

	// Artifact tool descriptions
	ListArtifactsDescription  = "List all artifacts (files, reports, logs) generated by a workflow execution. Returns artifact names, sizes, and status. Use to discover available outputs before reading specific artifacts."
	ReadArtifactDescription   = "Read content from an artifact file produced by a workflow execution. Default returns first 100 lines (max 200 per request). Always paginate in 100-200 line chunks. For a binary file, such as an image, a video or an archive, it returns a short note instead; use get_artifact_url to download it."
	GetArtifactURLDescription = "Get a signed URL to download one artifact file of an Execution. Use it for binary files such as screenshots, videos, traces and zip archives, which read_artifact can't show, or to download a large file in one request. Anyone with the URL can download the file without signing in until it expires after 15 to 30 minutes, so download it right away, call this tool again for a new URL, and share it only with the user."

	// Credential tool descriptions
	ListCredentialsDescription             = "List the credentials a Test Workflow can use in the current Environment: name, type, scope (organization, environment, resourceGroup or workflow) and the expression to put in Test Workflow YAML, such as {{credential(\"github-token\")}}. Never returns a value. Call it before asking the user for a secret or a credential name, and reuse a listed credential when one fits. A name can be listed at more than one scope: each expression selects exactly the credential of its entry, so prefer the narrowest scope that fits."
	ListCredentialsWorkflowNameDescription = "Optional name of an existing Test Workflow. When set, the list also has that Test Workflow's own credentials and those of its Resource Group. Leave it out for a Test Workflow that does not exist yet."

	// Other tool descriptions
	BuildDashboardUrlDescription  = "Build dashboard URLs for Testkube workflows and executions. Supports deep linking to a specific step in the execution log view via stepRef."
	ListLabelsDescription         = "List all workflow labels and their values in the environment. Use to discover available filters for selector parameters in other tools."
	ListResourceGroupsDescription = "List available resource groups in the organization. Use to discover group slugs for filtering workflows and executions."
	ListAgentsDescription         = "List available agents in the organization for workflow execution targeting. Returns agent names, types, capabilities, labels, and status. Use before run_workflow to discover target agents."

	// Query tool descriptions
	QueryWorkflowsDescription = `Query workflow definitions in bulk using JSONPath.
Fetches workflow YAML and extracts fields matching the expression.
Use to find workflows by configuration patterns, image references, or step structure across all workflows.`

	QueryExecutionsDescription = `Query execution records across multiple workflows using JSONPath.
Fetches execution data and extracts fields matching the expression.
Use for cross-workflow analysis: find all failed executions, compare durations, or extract specific fields in bulk.
Queries execution summaries, which carry no signature, output or resolvedWorkflow. To read the values an execution published, call get_execution_info and read outputs. To read the Test Workflow definition an execution ran with, call get_execution_workflow.`

	// WorkflowTemplate tool descriptions
	TemplateNameDescription = `The name of the workflow template. Template names are lowercase alphanumeric with dashes 
(e.g., 'my-template', 'official--k6--v1'). This uniquely identifies a TestWorkflowTemplate within the environment.`

	ListWorkflowTemplatesDescription         = "List all TestWorkflowTemplates with optional label filtering. Returns template names, descriptions, and labels."
	GetWorkflowTemplateDefinitionDescription = "Get the YAML definition of a specific TestWorkflowTemplate. Returns the complete template specification including steps, config schema, and metadata."
	CreateWorkflowTemplateDescription        = "Create a new TestWorkflowTemplate from a YAML definition. The template is immediately available for use by workflows."
	UpdateWorkflowTemplateDescription        = "Update an existing TestWorkflowTemplate with a new YAML definition. Workflows using the template pick up the changes."

	// Schema tool descriptions
	GetWorkflowSchemaDescription  = "Get the YAML schema for TestWorkflow definitions. Returns all available fields, their types, and descriptions. Use to understand workflow structure when creating or querying workflows."
	GetExecutionSchemaDescription = "Get the YAML schema for TestWorkflowExecution data. Returns all available fields, their types, and descriptions. Use to understand execution data structure when analyzing results."

	// Insight (ingested metrics) tool descriptions
	ListInsightSeriesDescription = `Discover the granular insight metric series ingested from test/performance reports.
Each series is one metric for one workflow (and optional identity, e.g. a specific k6 request name or JUnit test case), identified by a seriesId.
Series are parsed from k6, jmeter, artillery, junit and influx reports. Use this to find which metrics exist and to get the seriesId and metricKey to feed into get_insight_metric_series.
Scoped to the current environment.`

	ListInsightMetricKeysDescription = `List the distinct granular insight metric keys available (e.g. 'http_req_duration_p95_ms', 'response_time_percentile_2_ms', 'test_duration_ms').
A lightweight vocabulary for discovery; use list_insight_series when you also need seriesId, source, workflow or identity. Scoped to the current environment.`

	GetInsightMetricSeriesDescription = `Query a granular insight metric as a time series (values and trends over time) for the current environment.
Provide either a metricKey via 'measure' (values are aggregated across all matching series) or one or more 'seriesId' values (comma-separated). If both are set, seriesId wins.
Discover metric keys with list_insight_metric_keys and series/seriesIds with list_insight_series.
Besides granular metric keys, 'measure' also accepts the canonical cross-tool measures 'latency_p95_ms', 'throughput_rps' and 'errors_rate' (these may not appear in the series catalog).
Use 'segment' to break the series down by workflow, status, or an identity field key. Data defaults to the last 7 days unless startDate/endDate are given.`

	ListInsightExecutionsDescription = `List the workflow executions that produced a given insight metric, most recent first.
Use after get_insight_metric_series to drill from a metric value/trend down to the concrete executions behind it, then pivot to get_execution_info or fetch_execution_logs.
Filter with the same 'measure'/identity/workflow/status/tag/date filters as get_insight_metric_series. Scoped to the current environment.`

	// Insight tool parameter descriptions
	InsightSourceDescription     = "Filter by the report source that produced the series: 'k6', 'jmeter', 'artillery', 'junit', 'influx', or 'canonical'."
	InsightMetricKeyDescription  = "Filter by an exact metric key (e.g. 'http_req_duration_p95_ms', 'test_duration_ms'). Discover valid keys with list_insight_metric_keys."
	InsightQueryDescription      = "Free-text search across series metadata (metric key, workflow, identity)."
	InsightMeasureDescription    = `The metric to query. A granular metric key (e.g. 'http_req_duration_p95_ms') or a canonical cross-tool measure ('latency_p95_ms', 'throughput_rps', 'errors_rate'). Discover granular keys with list_insight_metric_keys.`
	InsightSeriesIdDescription   = "Comma-separated granular insight series IDs to include (from list_insight_series). When set, takes precedence over 'measure'."
	InsightAggregateDescription  = "How to aggregate values within each time bucket: 'avg' (default), 'sum', 'min', 'max', or 'count'."
	InsightSegmentDescription    = "Break the series down by a property: 'workflow', 'status', or any stable identity field key (e.g. 'testcase', 'scenario', 'route')."
	InsightMaxSamplesDescription = "Maximum number of time-series points to return per segment (default: 50, max: 500). Increase for finer detail, decrease for a more compact response."
	InsightWorkflowDescription   = "Filter to a single workflow by name."

	InsightIdentityFiltersDescription = `JSON object of granular insight series identity filters. Keys are identity field names and values are arrays of strings. ` +
		`Plain strings match exactly (case-insensitive); strings prefixed with "~" match partially via regex. ` +
		`Multiple identity keys are combined with AND; multiple values for the same key are combined with OR. ` +
		`Example: {"testcase":["login"],"route":["~^/api/"]}.`
	InsightTagFilterDescription = `Filter executions by tag. Tag values may contain commas, so multiple predicates must be passed as a JSON array, e.g. ["release=2026.07,hotfix","bug"]. ` +
		`A plain (non-JSON) string is treated as a single predicate verbatim. Each predicate supports key=value (exact), key=~pattern (regex), or a bare key (existence).`
)

// Insights board tool descriptions
const (
	boardSessionNote = ` Boards belong to the organization, not to one environment. Requires a signed-in user session: API tokens cannot use boards.`

	ListBoardsDescription = `List the Insights boards visible to you: boards shared with the organization and your private boards.
A board is a saved dashboard of reports (charts) over execution data. Use get_board to see a board's reports and render_board to get their numbers.` + boardSessionNote

	GetBoardDescription = `Get an Insights board: its details, its reports (id, kind, name, params) in the order the dashboard shows them, and its layout as rows of report IDs.
Reports listed under 'unplaced' are on the board but not in its layout, so the dashboard does not show them.` + boardSessionNote

	CreateBoardDescription = `Create an empty Insights board. Shared with the organization by default; set private to keep it to yourself.
Add reports to it with add_board_report.` + boardSessionNote

	UpdateBoardDescription = `Change an Insights board's name, description, slug, visibility or layout. Fields you omit keep their current values.
To change the reports on a board, use add_board_report, update_board_report and remove_board_report instead.` + boardSessionNote

	AddBoardReportDescription = `Add a report (chart) to an Insights board. The report is placed on a new row at the bottom of the board, and its ID is returned.
Kinds: 'pass-fail' (pass/fail ratio or counts over time), 'executions' (execution count or average duration grouped by status, failure type or reason, workflow, label or tag),
'workflows' (per-workflow execution, failure and duration summary), 'time-series' (any measure over time, optionally segmented - including performance and resource metrics).
Params you omit get the same defaults the dashboard gives a new report.` + boardSessionNote

	UpdateBoardReportDescription = `Change a report on an Insights board: its name, description, kind or params. Params are merged into the current ones unless replaceParams is true.
The report keeps its place on the board.` + boardSessionNote

	RemoveBoardReportDescription = `Remove a report from an Insights board. This cannot be undone. Only call it when the user asked to remove this report.` + boardSessionNote

	DeleteBoardDescription = `Permanently delete an Insights board and all of its reports. This cannot be undone.
Only call it when the user explicitly asked to delete this board. Deleting a shared board requires an organization admin; a private board can be deleted by its owner.` + boardSessionNote

	RenderBoardDescription = `Render an Insights board: run the query of each report the dashboard shows and return its numbers, together with the query and date range used. Reports the board's layout leaves out are listed under 'unplaced' and not rendered, unless one is asked for with reportId.
A report that fails is returned with an error without failing the others. Relative durations end at the start of tomorrow in timeZone, as the dashboard ends them at the viewer's local midnight - pass the user's time zone to get the numbers they see.` + boardSessionNote

	// Board tool parameter descriptions
	BoardIdDescription = "The board's ID or slug (from list_boards)."

	BoardReportKindDescription = "Report kind: 'pass-fail', 'executions', 'workflows' or 'time-series'."

	BoardReportParamsDescription = `Report params (a JSON object). Common to every kind:
- duration: 'day', 'week', 'month' or 'quarter' (120 days) ending at the start of tomorrow; or set from/to (RFC3339) for a fixed range.
- filter: dashboard filter list; prefer the 'filters' argument instead.
Per kind:
- pass-fail: measure 'ratio' (default), 'failed-count' or 'total-count'. Default duration: month.
- executions: groupBy 'status' (default), 'statusDetailsType' (failure type), 'statusDetailsReason' (failure reason), 'workflow', a label key, or 'tag:<key>'; measure 'count' (default) or 'duration' (average, ms).
- workflows: no extra params. Default duration: month.
- time-series: measure (default 'execution-count') - 'execution-count', 'execution-duration', 'case-count',
  a resource measure '<cpu-millicores|memory-used|network-in|network-out|disk-read|disk-write>-<min|max|avg|total>',
  or a granular metric key from list_insight_metric_keys;
  aggregate - one the measure offers, defaulting to the first: 'sum' only for counts (execution-count, case-count, '-total', count metrics),
  'max'/'min' first for '-max'/'-min' measures, 'avg' only for '-avg', 'max' first for latency, duration and rate metrics, otherwise 'sum', 'avg', 'min' or 'max';
  aggregationPeriod ('day', 'week', 'month', 'quarter' or 'year'; calendar buckets in UTC, default derived from the date range);
  segment (break down by 'status', 'statusDetailsType', 'statusDetailsReason', 'workflow', a label key, 'tag:<key>' or an identity field; default 'status', '' for none);
  chartType 'bar' (default), 'bar-grouped', 'bar-normalized', 'line-stacked', 'line', 'area-normalized', 'heatmap' or 'horizon'; overlaySuccessRate (boolean).
Example: {"measure": "execution-duration", "aggregate": "avg", "segment": "workflow", "duration": "month", "chartType": "line"}`

	BoardReportFiltersDescription = `Filters narrowing the report, as {key: [values]}. Keys: 'environment' (environment IDs; omit for every environment),
'workflow' (workflow names), 'status' (e.g. 'passed', 'failed'), 'labels' (label selectors 'key=value'), 'tags' (tag predicates 'key=value'),
'statusDetailsType' (why an execution did not pass: 'init-failure', 'execution-failure', 'step-failure', 'user-cancel' or 'unknown'),
'statusDetailsReason' (failure reason codes, e.g. 'oom-killed', 'deadline-exceeded'). Pass-fail reports ignore 'status' and the failure filters.
For time-series reports any other key is a granular identity filter (e.g. 'testcase'). Values prefixed with '~' match as a regex.
Example: {"workflow": ["api-tests"], "status": ["failed"], "environment": ["tkcenv_..."]}`

	BoardLayoutDescription = `Advanced: the board layout, to reorder reports or put several on one row. Format: {"version": 1, "rows": [{"cells": [{"id": "<reportId>"}, ...]}, ...]}.
Every report on the board must appear exactly once. Get the current layout and report IDs with get_board.`

	BoardRenderTimeZoneDescription = `IANA time zone of the person viewing the board, e.g. 'Europe/Berlin' or 'America/New_York'. The dashboard ends a relative range (day, week, month, quarter) at the viewer's local midnight, so use the user's zone to match what they see. Default: UTC.`

	BoardRenderScopeDescription = `'board' (default) renders what the dashboard shows: each report's own environment filter, or every environment when it has none.
'environment' limits every report to the current environment instead.`
)

// Quality Gate tool descriptions
const (
	qualityGateScopeNote = ` Quality Gates belong to the current environment.`

	ListQualityGatesDescription = `List the Quality Gates of the environment: their IDs, names, subject keys, check names and the outcome of each gate's newest evaluation (its subject, verdict and blocking checks), missing when the gate has none.
gitOpsRunner names the GitOps Runner that owns a gate; such a gate changes only in Git, so edits and deletes here fail.
A Quality Gate is a policy that judges existing workflow executions and gives one verdict per subject, such as a release. Use list_quality_gate_evaluations and get_quality_gate_evaluation for the verdict of another subject.` + qualityGateScopeNote

	GetQualityGateDescription = `Get a Quality Gate with its full spec (subject keys, execution filter, checks with their pass expressions, and who may waive or hold) and its newest evaluation as latestEvaluation, missing when it has none.` + qualityGateScopeNote

	CreateQualityGateDescription = `Create a Quality Gate. Its subject keys cannot be changed later.` + qualityGateScopeNote

	UpdateQualityGateDescription = `Replace a Quality Gate's spec, and optionally rename it. The spec you pass replaces the whole current spec: read it with get_quality_gate first and send it back changed. The subject keys cannot be changed. Existing evaluations keep their outcome and show stale: true until they are recomputed with recompute_quality_gate_evaluation or an execution in their subject finishes.` + qualityGateScopeNote

	DeleteQualityGateDescription = `Permanently delete a Quality Gate with all its evaluations and attestations. This cannot be undone. Only call it when the user asked to delete this gate.` + qualityGateScopeNote

	ListQualityGateEvaluationsDescription = `List the evaluations of a Quality Gate: one per subject, with its ID and subject values. Use get_quality_gate_evaluation for an evaluation's verdict.`

	CreateQualityGateEvaluationDescription = `Start evaluating a Quality Gate for a subject and return its first verdict: passed, blocked, pending or held, with the result of each check, the workflows and latest executions behind it, and the required checks that block it.
Each subject has at most one evaluation. If the subject already has one, this fails with a conflict: find it in list_quality_gate_evaluations and read it with get_quality_gate_evaluation.` + qualityGateOutcomeNote

	GetQualityGateEvaluationDescription = `Get an evaluation of a Quality Gate by ID with its latest outcome: the verdict, the result of each check, the workflows and latest executions behind it, and the required checks that block it.
Find the evaluation ID of a subject with list_quality_gate_evaluations.` + qualityGateOutcomeNote

	RecomputeQualityGateEvaluationDescription = `Decide a Quality Gate evaluation's outcome again from the gate as it is now and the latest finished executions in its subject, and return it. Use it when the evaluation is stale, or after the gate was changed or executions were retagged or deleted, which do not update evaluations on their own. Each change of outcome is kept in the evaluation's history.`

	ListQualityGateEvaluationHistoryDescription = `List the outcomes a Quality Gate evaluation has had, newest first, one per change: the verdict, the computed result, whether it was waived, the blocking checks, the status of each check and when it was reached. Use it to see when and why a verdict changed.`

	DeleteQualityGateEvaluationDescription = `Permanently delete an evaluation of a Quality Gate with its attestations (approvals, waivers and holds). This cannot be undone. Only call it when the user asked to delete this evaluation.`

	ListQualityGateAttestationsDescription = `List the attestations of a Quality Gate evaluation: the approvals, rejections, waivers, holds and releases people made, with who made them, when and why.`

	CreateQualityGateAttestationDescription = `Record a decision on a Quality Gate evaluation, in the signed-in user's name, and return the evaluation's new verdict. Attestations cannot be changed or deleted; a later one overrides an earlier one.
approve and reject decide a manual check. waive makes a failed or pending evaluation pass, hold blocks it, and release ends a hold. The gate's spec says who may do each.
This changes whether the subject passes the gate. Only call it when the user asked for this decision. Requires a signed-in user session: API tokens cannot make attestations.`

	// qualityGateOutcomeNote explains that an evaluation's outcome is stored,
	// not computed on every read.
	qualityGateOutcomeNote = `
The outcome is updated when an execution in the subject finishes and when an attestation is made. evaluatedAt says when it was reached. When stale is true, the gate or the attestations changed since: call recompute_quality_gate_evaluation for an up-to-date verdict.`

	// Quality Gate parameter descriptions
	QualityGateIdDescription = "The Quality Gate's ID (from list_quality_gates)."

	QualityGateEvaluationIdDescription = "The evaluation's ID (from list_quality_gate_evaluations or create_quality_gate_evaluation)."

	QualityGateNameDescription = "Name of the gate, unique in the environment. Lowercase letters, numbers and dashes (e.g., 'release')."

	QualityGatePageSizeDescription = "Number of items per page (default: 25, max: 100)"
	QualityGateSearchDescription   = "Keep only the gates whose name or description contains this text, ignoring case"

	QualityGateSubjectDescription = `A string value for every subject key of the gate, and no other keys, e.g. {"release": "2.1"}. Values are up to 128 characters, without commas or equals signs. Omit for a gate without subject keys. get_quality_gate shows the keys.`

	QualityGateAttestationKindDescription = "'approve' or 'reject' a manual check; 'waive', 'hold' or 'release' the whole evaluation."

	QualityGateSpecDescription = `The gate's policy, as a JSON object:
- checks (required, at least one): each {"name", "required", and exactly one of "workflowRef" or "manual"}. name is unique in the gate. required (default true); false makes the check advisory, shown but never blocking.
  workflowRef judges workflows' latest executions in the subject: {"name": "api-smoke"} or {"selector": {"matchLabels": {"gate-group": "e2e"}}}.
  pass (workflowRef checks only, up to 1000 characters) decides the check by an expression instead of the executions' statuses, written without {{ }}: true passes, false fails once every workflow has a finished execution. It reads executions (one entry per workflow) and, only when workflowRef has a name, execution. Each has id, name, workflow, status, outputs, errorMessage and statusReason. E.g. "execution.outputs.coverage >= 80".
  manual is decided by a person's approve or reject: {"prompt": "Release owner sign-off", "inputs": {"changelogUrl": {"type": "string", "description": "..."}}, "approvers": [{"kind": "user", "email": "penn@example.com"}]}. Inputs take type (string, integer, number, boolean), enum, default, pattern, minLength, maxLength, minimum, maximum. No approvers means anyone with write access to the environment.
- subject: execution tag keys that identify what is judged, e.g. ["release"] or ["repo", "pr"]. Omit for one ongoing evaluation. At most 10.
- where: {"tags": {"branch": "main"}} counts only executions with these tags.
- decisions: {"waive": [collaborators], "hold": [collaborators]}: who may waive or hold an evaluation, as {"kind": "user", "email": "..."}. Empty means nobody.
- description: free text.`

	RunQualityLoopVerificationDescription = `Verify a pushed commit by running the workflows its repository requires. Returns a taskId at once while the runs continue: call get_quality_loop_verification with it for the verdict.
Needs a person's sign-in; an API token is refused. The branch must be pushed and the commit must be its tip.`

	GetQualityLoopVerificationDescription = `Read a verification started by run_quality_loop_verification. Waits until its state changes or the wait ends, then shows the verdict, the commit it is for, each run with its link, and the findings. While the runs continue it says so: call again with the same taskId.`

	VerifyRepositoryDescription = "The repository, as owner/name (e.g., 'acme/shop')."
	VerifyBranchDescription     = "The branch the commit is on. It must be pushed."
	VerifyCommitDescription     = "The full SHA of the commit to verify. It must be the branch tip."
	VerifyPromptDescription     = "Optional note for the verification, for example which behavior to check."

	VerificationTaskIdDescription      = "The taskId run_quality_loop_verification returned."
	VerificationWaitSecondsDescription = "Seconds to wait for the state to change (default: 60, max: 300). 0 reads once."
)
