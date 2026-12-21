package constants

const (
	EnvGroupActions   = "01"
	EnvGroupDebug     = "00"
	EnvGroupSecrets   = "02"
	EnvGroupInternal  = "03"
	EnvGroupResources = "04"
	EnvGroupRuntime   = "05"

	EnvNodeName           = "TKI_N"
	EnvPodName            = "TKI_P"
	EnvNamespaceName      = "TKI_S"
	EnvServiceAccountName = "TKI_A"
	EnvActions            = "TKI_I"
	// EnvTrustedActions gives a container with the service account token its own copy of the actions, from the pod
	// annotation, so it never runs actions from the state file that an earlier user step can write.
	EnvTrustedActions         = "TKI_K"
	EnvInternalConfig         = "TKI_C"
	EnvSignature              = "TKI_G"
	EnvContainerName          = "TKI_O"
	EnvResourceRequestsCPU    = "TKI_R_R_C"
	EnvResourceLimitsCPU      = "TKI_R_L_C"
	EnvResourceRequestsMemory = "TKI_R_R_M"
	EnvResourceLimitsMemory   = "TKI_R_L_M"

	// EnvWorkflowEnv holds, as JSON, the workflow env of a toolkit step with the service account token. The env.*
	// resolver reads it; the toolkit process itself never gets the workflow env (GODEBUG, proxies, ...).
	EnvWorkflowEnv = "TK_WORKFLOW_ENV"

	// EnvStepErrorFile gives a toolkit step the path of the file for the cause of its failure.
	EnvStepErrorFile = "TK_ERR_FILE"
	// EnvStepReasonFile gives a toolkit step the path of the file for the code of its failure.
	EnvStepReasonFile = "TK_REASON_FILE"
)
