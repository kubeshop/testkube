package mcp

import (
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/kubeshop/testkube/pkg/mcp/tools"
)

// Tools returns every tool the Testkube MCP server offers, in registration order. It is the one
// list shared by the CLI server and the Control Plane's hosted server, so a new tool is added here.
func Tools(client Client, dashboardURL, orgID, envID string) []server.ServerTool {
	var list []server.ServerTool
	add := func(tool mcp.Tool, handler server.ToolHandlerFunc) {
		list = append(list, server.ServerTool{Tool: tool, Handler: handler})
	}

	// Dashboard tools
	add(tools.BuildDashboardUrl(dashboardURL, orgID, envID))

	// Workflow tools
	add(tools.ListWorkflows(client))
	add(tools.GetWorkflow(client))
	add(tools.GetWorkflowDefinition(client))
	add(tools.GetWorkflowMetrics(client))
	add(tools.CreateWorkflow(client))
	add(tools.UpdateWorkflow(client))
	add(tools.RunWorkflow(client))

	// Workflow template tools
	add(tools.ListWorkflowTemplates(client))
	add(tools.GetWorkflowTemplateDefinition(client))
	add(tools.CreateWorkflowTemplate(client))
	add(tools.UpdateWorkflowTemplate(client))

	// Query tools (JSONPath-based bulk queries). NewMCPServer drops them when the
	// Control Plane predates their endpoints.
	add(tools.QueryWorkflows(client))
	add(tools.QueryExecutions(client))

	// Schema tools (static content, no client needed)
	add(tools.GetWorkflowSchema())
	add(tools.GetExecutionSchema())

	// Labels tools
	add(tools.ListLabels(client))

	// Resource groups tools
	add(tools.ListResourceGroups(client))

	// Credential tools
	add(tools.ListCredentials(client))

	// Agent tools
	add(tools.ListAgents(client))

	// Execution tools
	add(tools.FetchExecutionLogs(client))
	add(tools.ListExecutions(client))
	add(tools.LookupExecutionId(client))
	add(tools.GetExecutionInfo(client))
	add(tools.GetExecutionWorkflow(client))
	add(tools.CompareExecutionWorkflows(client))
	add(tools.GetWorkflowExecutionMetrics(client))
	add(tools.GetWorkflowResourceHistory(client))
	add(tools.WaitForExecutions(client))
	add(tools.AbortWorkflowExecution(client))
	// Registered unconditionally — endpoint is parameterized and cannot be probed with SupportsEndpoint.
	add(tools.UpdateExecutionTags(client))

	// Artifact tools
	add(tools.ListArtifacts(client))
	add(tools.ReadArtifact(client))
	add(tools.GetArtifactURL(client))

	// Insight (ingested metrics) tools
	add(tools.ListInsightSeries(client))
	add(tools.ListInsightMetricKeys(client))
	add(tools.GetInsightMetricSeries(client))
	add(tools.ListInsightExecutions(client))

	// Insights board tools. Registered unconditionally, like the insight tools:
	// the board routes do not answer HEAD, so SupportsEndpoint cannot probe them.
	add(tools.ListBoards(client))
	add(tools.GetBoard(client))
	add(tools.CreateBoard(client))
	add(tools.UpdateBoard(client))
	add(tools.AddBoardReport(client))
	add(tools.UpdateBoardReport(client))
	add(tools.RemoveBoardReport(client))
	add(tools.DeleteBoard(client))
	add(tools.RenderBoard(client))

	// Quality Gate tools. Registered unconditionally: the Control Plane answers
	// every Quality Gate route with 404 while the feature is off, so the tools
	// pass that message on instead of being probed (see tools/doc.go).
	add(tools.ListQualityGates(client))
	add(tools.GetQualityGate(client))
	add(tools.CreateQualityGate(client))
	add(tools.UpdateQualityGate(client))
	add(tools.DeleteQualityGate(client))
	add(tools.ListQualityGateEvaluations(client))
	add(tools.CreateQualityGateEvaluation(client))
	add(tools.GetQualityGateEvaluation(client))
	add(tools.RecomputeQualityGateEvaluation(client))
	add(tools.ListQualityGateEvaluationHistory(client))
	add(tools.DeleteQualityGateEvaluation(client))
	add(tools.ListQualityGateAttestations(client))
	add(tools.CreateQualityGateAttestation(client))

	return list
}
