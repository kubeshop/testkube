package testkube

// StartReason is the code the runner sends to the control plane when it declines
// an execution. The values are stable, because filters and telemetry use them.
type StartReason string

const (
	StartReasonImagePullFailed   StartReason = "image-pull-failed"
	StartReasonDefinitionInvalid StartReason = "definition-invalid"
	StartReasonResourceFailed    StartReason = "resource-create-failed"
	StartReasonJobCreateFailed   StartReason = "job-create-failed"
	StartReasonUnknown           StartReason = "start-failed"
	// StartReasonMaintenance is sent when the runner is in drain or read-only maintenance mode.
	StartReasonMaintenance StartReason = "maintenance"
)

// Sentence returns the words for the reason in a message for people. It returns an empty
// string for a value it does not know, so a reader can keep the raw code.
func (r StartReason) Sentence() string {
	switch r {
	case StartReasonImagePullFailed:
		return "the image could not be pulled"
	case StartReasonDefinitionInvalid:
		return "the workflow definition is invalid"
	case StartReasonResourceFailed:
		return "a secret, config map, or volume claim could not be created"
	case StartReasonJobCreateFailed:
		return "the job could not be created"
	case StartReasonMaintenance:
		return "the runner is in maintenance mode and starts no new executions"
	case StartReasonUnknown:
		return "the runner could not start the execution"
	default:
		return ""
	}
}
