package tools

import (
	"context"
	"encoding/json"
	"errors"
)

// ErrVerificationUnavailable is returned by a client when the Control Plane has no verification
// target to talk to (404), which also happens when A2A is off for the organization.
var ErrVerificationUnavailable = errors.New("verification is not available")

// ErrVerificationRefused is returned by a client when the verification target answers with a
// JSON-RPC error, which arrives in a 2xx body.
var ErrVerificationRefused = errors.New("verification was refused")

// VerificationRequest names the commit to verify. Prompt is optional.
type VerificationRequest struct {
	Repository string
	Branch     string
	Commit     string
	Prompt     string
}

// VerificationRun is one workflow run the verification used or started.
type VerificationRun struct {
	Workflow     string `json:"workflow"`
	ExecutionID  string `json:"executionId"`
	Status       string `json:"status"`
	ExecutionURL string `json:"executionUrl,omitempty"`
}

// Verification is a verification task as the Control Plane reports it. State is the A2A task
// state (TASK_STATE_*); the result fields stay empty until the turn has produced a result.
type Verification struct {
	TaskID          string
	State           string
	Verdict         string
	Reason          string
	Commit          string
	Runs            []VerificationRun
	Findings        []json.RawMessage
	ExecutionStatus string
	ExecutionURL    string
}

// VerificationStarter starts a verification and returns while it is still running.
type VerificationStarter interface {
	StartVerification(ctx context.Context, req VerificationRequest) (Verification, error)
}

// VerificationGetter reads a verification task once.
type VerificationGetter interface {
	GetVerification(ctx context.Context, taskID string) (Verification, error)
}
