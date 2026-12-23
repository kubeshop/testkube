package tools

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func toolNames(opts ...Option) []string {
	var got []string
	for _, tool := range NewTools(nil, "https://dashboard", "org", "env", opts...) {
		got = append(got, tool.Tool.Name)
	}
	return got
}

// The CLI server's tool order is part of what clients see in tools/list; a reorder must be deliberate.
func TestNewToolsRegistrationOrder(t *testing.T) {
	want := []string{
		"build_dashboard_url",
		"list_workflows",
		"get_workflow",
		"get_workflow_definition",
		"get_workflow_metrics",
		"create_workflow",
		"update_workflow",
		"run_workflow",
		"list_workflowtemplates",
		"get_workflowtemplate_definition",
		"create_workflowtemplate",
		"update_workflowtemplate",
		"query_workflows",
		"query_executions",
		"get_workflow_schema",
		"get_execution_schema",
		"list_labels",
		"list_resource_groups",
		"list_credentials",
		"list_agents",
		"fetch_execution_logs",
		"list_executions",
		"lookup_execution_id",
		"get_execution_info",
		"get_execution_workflow",
		"compare_execution_workflows",
		"get_workflow_execution_metrics",
		"get_workflow_resource_history",
		"wait_for_executions",
		"abort_workflow_execution",
		"update_execution_tags",
		"list_artifacts",
		"read_artifact",
		"get_artifact_url",
		"list_insight_series",
		"list_insight_metric_keys",
		"get_insight_metric_series",
		"list_insight_executions",
		"list_boards",
		"get_board",
		"create_board",
		"update_board",
		"add_board_report",
		"update_board_report",
		"remove_board_report",
		"delete_board",
		"render_board",
		"list_quality_gates",
		"get_quality_gate",
		"create_quality_gate",
		"update_quality_gate",
		"delete_quality_gate",
		"list_quality_gate_evaluations",
		"create_quality_gate_evaluation",
		"get_quality_gate_evaluation",
		"recompute_quality_gate_evaluation",
		"list_quality_gate_evaluation_history",
		"delete_quality_gate_evaluation",
		"list_quality_gate_attestations",
		"create_quality_gate_attestation",
	}

	assert.Equal(t, want, toolNames())
}

// WithSkipTools must drop exactly the named tools, ignore unknown names, accumulate across calls and keep the rest in order.
func TestNewToolsSkip(t *testing.T) {
	all := toolNames()
	skipped := map[string]bool{"query_workflows": true, "list_agents": true, "build_dashboard_url": true}
	var want []string
	for _, name := range all {
		if !skipped[name] {
			want = append(want, name)
		}
	}

	got := toolNames(WithSkipTools("query_workflows", "no_such_tool"), WithSkipTools("list_agents", "build_dashboard_url"))

	assert.Len(t, all, len(want)+len(skipped))
	assert.Equal(t, want, got)
}
