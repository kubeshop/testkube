package tools

import (
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

type options struct {
	skip map[string]bool
	only map[string]bool
}

func (o options) wants(name string) bool {
	return !o.skip[name] && (o.only == nil || o.only[name])
}

// Option customises NewTools.
type Option func(*options)

// WithSkipTools leaves the named tools out; unknown names are ignored and repeated calls add up.
func WithSkipTools(names ...string) Option {
	return func(o *options) {
		for _, name := range names {
			o.skip[name] = true
		}
	}
}

// WithOnlyTools leaves out every tool but the named ones; no names keeps all, and repeated calls add up.
func WithOnlyTools(names ...string) Option {
	return func(o *options) {
		for _, name := range names {
			if o.only == nil {
				o.only = map[string]bool{}
			}
			o.only[name] = true
		}
	}
}

// Wants reports whether NewTools with opts would offer the named tool.
func Wants(name string, opts ...Option) bool {
	return newOptions(opts).wants(name)
}

func newOptions(opts []Option) options {
	o := options{skip: map[string]bool{}}
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// NewTools returns every tool the CLI MCP server offers, in registration order.
func NewTools(client Client, dashboardURL, organizationID, environmentID string, opts ...Option) []server.ServerTool {
	o := newOptions(opts)

	var list []server.ServerTool
	add := func(tool mcp.Tool, handler server.ToolHandlerFunc) {
		if !o.wants(tool.Name) {
			return
		}
		list = append(list, server.ServerTool{Tool: tool, Handler: handler})
	}

	add(BuildDashboardUrl(dashboardURL, organizationID, environmentID))

	add(ListWorkflows(client))
	add(GetWorkflow(client))
	add(GetWorkflowDefinition(client))
	add(GetWorkflowMetrics(client))
	add(CreateWorkflow(client))
	add(UpdateWorkflow(client))
	add(RunWorkflow(client))

	add(ListWorkflowTemplates(client))
	add(GetWorkflowTemplateDefinition(client))
	add(CreateWorkflowTemplate(client))
	add(UpdateWorkflowTemplate(client))

	add(QueryWorkflows(client))
	add(QueryExecutions(client))

	add(GetWorkflowSchema())
	add(GetExecutionSchema())

	add(ListLabels(client))

	add(ListResourceGroups(client))

	add(ListCredentials(client))

	add(ListAgents(client))

	add(FetchExecutionLogs(client))
	add(ListExecutions(client))
	add(LookupExecutionId(client))
	add(GetExecutionInfo(client))
	add(GetExecutionWorkflow(client))
	add(CompareExecutionWorkflows(client))
	add(GetWorkflowExecutionMetrics(client))
	add(GetWorkflowResourceHistory(client))
	add(WaitForExecutions(client))
	add(AbortWorkflowExecution(client))
	add(UpdateExecutionTags(client))

	add(ListArtifacts(client))
	add(ReadArtifact(client))
	add(GetArtifactURL(client))

	add(ListInsightSeries(client))
	add(ListInsightMetricKeys(client))
	add(GetInsightMetricSeries(client))
	add(ListInsightExecutions(client))

	add(ListBoards(client))
	add(GetBoard(client))
	add(CreateBoard(client))
	add(UpdateBoard(client))
	add(AddBoardReport(client))
	add(UpdateBoardReport(client))
	add(RemoveBoardReport(client))
	add(DeleteBoard(client))
	add(RenderBoard(client))

	add(ListQualityGates(client))
	add(GetQualityGate(client))
	add(CreateQualityGate(client))
	add(UpdateQualityGate(client))
	add(DeleteQualityGate(client))
	add(ListQualityGateEvaluations(client))
	add(CreateQualityGateEvaluation(client))
	add(GetQualityGateEvaluation(client))
	add(RecomputeQualityGateEvaluation(client))
	add(ListQualityGateEvaluationHistory(client))
	add(DeleteQualityGateEvaluation(client))
	add(ListQualityGateAttestations(client))
	add(CreateQualityGateAttestation(client))

	add(VerifyCommit(client))
	add(GetCommitVerification(client))

	return list
}
