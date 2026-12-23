package mcp

import (
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/kubeshop/testkube/pkg/mcp/tools"
)

// Tools returns every tool the CLI MCP server offers, in registration order.
func Tools(client Client, dashboardURL, orgID, envID string) []server.ServerTool {
	var list []server.ServerTool
	add := func(tool mcp.Tool, handler server.ToolHandlerFunc) {
		list = append(list, server.ServerTool{Tool: tool, Handler: handler})
	}

	add(tools.BuildDashboardUrl(dashboardURL, orgID, envID))

	add(tools.ListWorkflows(client))
	add(tools.GetWorkflow(client))
	add(tools.GetWorkflowDefinition(client))
	add(tools.GetWorkflowMetrics(client))
	add(tools.CreateWorkflow(client))
	add(tools.UpdateWorkflow(client))
	add(tools.RunWorkflow(client))

	add(tools.ListWorkflowTemplates(client))
	add(tools.GetWorkflowTemplateDefinition(client))
	add(tools.CreateWorkflowTemplate(client))
	add(tools.UpdateWorkflowTemplate(client))

	add(tools.QueryWorkflows(client))
	add(tools.QueryExecutions(client))

	add(tools.GetWorkflowSchema())
	add(tools.GetExecutionSchema())

	add(tools.ListLabels(client))

	add(tools.ListResourceGroups(client))

	add(tools.ListCredentials(client))

	add(tools.ListAgents(client))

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
	add(tools.UpdateExecutionTags(client))

	add(tools.ListArtifacts(client))
	add(tools.ReadArtifact(client))
	add(tools.GetArtifactURL(client))

	add(tools.ListInsightSeries(client))
	add(tools.ListInsightMetricKeys(client))
	add(tools.GetInsightMetricSeries(client))
	add(tools.ListInsightExecutions(client))

	add(tools.ListBoards(client))
	add(tools.GetBoard(client))
	add(tools.CreateBoard(client))
	add(tools.UpdateBoard(client))
	add(tools.AddBoardReport(client))
	add(tools.UpdateBoardReport(client))
	add(tools.RemoveBoardReport(client))
	add(tools.DeleteBoard(client))
	add(tools.RenderBoard(client))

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
