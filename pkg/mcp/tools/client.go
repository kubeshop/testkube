package tools

type Client interface {
	ArtifactLister
	ArtifactReader
	ArtifactURLGetter

	ExecutionLogger
	ExecutionLister
	ExecutionInfoGetter
	ExecutionLookup
	ExecutionWaiter
	WorkflowExecutionAborter
	ExecutionTagUpdater
	WorkflowExecutionMetricsGetter
	WorkflowResourceHistoryGetter

	LabelsLister
	ResourceGroupsLister
	CredentialLister
	AgentsLister

	WorkflowLister
	WorkflowCreator
	WorkflowUpdater
	WorkflowDefinitionGetter
	WorkflowGetter
	WorkflowRunner
	WorkflowMetricsGetter

	// WorkflowTemplate interfaces
	WorkflowTemplateLister
	WorkflowTemplateDefinitionGetter
	WorkflowTemplateCreator
	WorkflowTemplateUpdater

	// Bulk getters for yq query tools
	WorkflowDefinitionBulkGetter
	ExecutionBulkGetter

	// Insight (ingested metrics) interfaces
	InsightSeriesLister
	InsightMetricKeysLister
	InsightMetricSeriesGetter
	InsightExecutionsLister

	// Insights board interfaces
	BoardLister
	BoardGetter
	BoardSlugChecker
	BoardCreator
	BoardUpdater
	BoardDeleter
	BoardInsightQuerier

	// Quality Gate interfaces
	QualityGateLister
	QualityGateGetter
	QualityGateCreator
	QualityGateUpdater
	QualityGateDeleter
	QualityGateEvaluationLister
	QualityGateEvaluationCreator
	QualityGateEvaluationGetter
	QualityGateEvaluationDeleter
	QualityGateEvaluationRecomputer
	QualityGateEvaluationHistoryLister
	QualityGateAttestationLister
	QualityGateAttestationCreator

	VerificationStarter
	VerificationGetter
}
