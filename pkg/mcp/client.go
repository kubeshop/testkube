package mcp

import "github.com/kubeshop/testkube/pkg/mcp/tools"

type Client interface {
	tools.ArtifactLister
	tools.ArtifactReader
	tools.ArtifactURLGetter

	tools.ExecutionLogger
	tools.ExecutionLister
	tools.ExecutionInfoGetter
	tools.ExecutionLookup
	tools.ExecutionWaiter
	tools.WorkflowExecutionAborter
	tools.ExecutionTagUpdater
	tools.WorkflowExecutionMetricsGetter
	tools.WorkflowResourceHistoryGetter

	tools.LabelsLister
	tools.ResourceGroupsLister
	tools.CredentialLister
	tools.AgentsLister

	tools.WorkflowLister
	tools.WorkflowCreator
	tools.WorkflowUpdater
	tools.WorkflowDefinitionGetter
	tools.WorkflowGetter
	tools.WorkflowRunner
	tools.WorkflowMetricsGetter

	// WorkflowTemplate interfaces
	tools.WorkflowTemplateLister
	tools.WorkflowTemplateDefinitionGetter
	tools.WorkflowTemplateCreator
	tools.WorkflowTemplateUpdater

	// Bulk getters for yq query tools
	tools.WorkflowDefinitionBulkGetter
	tools.ExecutionBulkGetter

	// Insight (ingested metrics) interfaces
	tools.InsightSeriesLister
	tools.InsightMetricKeysLister
	tools.InsightMetricSeriesGetter
	tools.InsightExecutionsLister

	// Insights board interfaces
	tools.BoardLister
	tools.BoardGetter
	tools.BoardSlugChecker
	tools.BoardCreator
	tools.BoardUpdater
	tools.BoardDeleter
	tools.BoardInsightQuerier

	// Quality Gate interfaces
	tools.QualityGateLister
	tools.QualityGateGetter
	tools.QualityGateCreator
	tools.QualityGateUpdater
	tools.QualityGateDeleter
	tools.QualityGateEvaluationLister
	tools.QualityGateEvaluationCreator
	tools.QualityGateEvaluationGetter
	tools.QualityGateEvaluationDeleter
	tools.QualityGateEvaluationRecomputer
	tools.QualityGateEvaluationHistoryLister
	tools.QualityGateAttestationLister
	tools.QualityGateAttestationCreator
}
