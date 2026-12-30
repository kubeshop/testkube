package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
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
	// ChatURL opens the verification's chat in the dashboard, to follow the AI Agent's turn.
	ChatURL string
	// StatusMessage is why the task is in its state; Answer is its text when no result could be read.
	StatusMessage string
	Answer        string
}

// VerificationStarter starts a verification and returns while it is still running.
type VerificationStarter interface {
	StartVerification(ctx context.Context, req VerificationRequest) (Verification, error)
}

// VerificationGetter reads a verification task once.
type VerificationGetter interface {
	GetVerification(ctx context.Context, taskID string) (Verification, error)
}

const (
	defaultVerificationPollInterval = 3 * time.Second
	defaultVerificationWaitSeconds  = 60
	maxVerificationWaitSeconds      = 300
)

// A 404 has several causes the client can't tell apart, so the message names each of them.
const verificationUnavailableMessage = "Verification isn't available here: it's off for this Testkube deployment or Organization, " +
	"or the CLI points at the wrong Organization/Environment (check testkube get context)."

const (
	verificationCompleted = "TASK_STATE_COMPLETED"
	verificationFailed    = "TASK_STATE_FAILED"
	verificationCanceled  = "TASK_STATE_CANCELED"
	verificationRejected  = "TASK_STATE_REJECTED"
)

func verificationFinished(state string) bool {
	switch state {
	case verificationCompleted, verificationFailed, verificationCanceled, verificationRejected:
		return true
	}
	return false
}

func verificationError(action string, err error) *mcp.CallToolResult {
	if errors.Is(err, ErrVerificationUnavailable) {
		message := verificationUnavailableMessage
		if detail, ok := strings.CutPrefix(err.Error(), ErrVerificationUnavailable.Error()+": "); ok {
			message += "\n" + detail
		}
		return mcp.NewToolResultError(message)
	}
	if errors.Is(err, ErrVerificationRefused) {
		return mcp.NewToolResultError(strings.TrimPrefix(err.Error(), ErrVerificationRefused.Error()+": "))
	}
	return mcp.NewToolResultError(fmt.Sprintf("Failed to %s: %v", action, err))
}

func VerifyCommit(client VerificationStarter) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	tool = mcp.NewTool("verify_commit",
		toolHints(false, true, false, true),
		mcp.WithDescription(VerifyCommitToolDescription),
		mcp.WithString("repository", mcp.Required(), mcp.Description(VerifyRepositoryDescription)),
		mcp.WithString("branch", mcp.Required(), mcp.Description(VerifyBranchDescription)),
		mcp.WithString("commit", mcp.Required(), mcp.Description(VerifyCommitDescription)),
		mcp.WithString("prompt", mcp.Description(VerifyPromptDescription)),
	)

	handler = func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var req VerificationRequest
		var err error
		if req.Repository, err = RequiredParam[string](request, "repository"); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if req.Branch, err = RequiredParam[string](request, "branch"); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if req.Commit, err = RequiredParam[string](request, "commit"); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if req.Prompt, err = OptionalParam[string](request, "prompt"); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		v, err := client.StartVerification(ctx, req)
		if err != nil {
			return verificationError("start the verification", err), nil
		}
		return mcp.NewToolResultText(formatVerification(v)), nil
	}
	return tool, handler
}

func GetCommitVerification(client VerificationGetter) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	return getVerification(client, defaultVerificationPollInterval, time.Second)
}

func getVerification(client VerificationGetter, interval, waitUnit time.Duration) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	tool = mcp.NewTool("get_commit_verification",
		readOnlyTool(),
		mcp.WithDescription(GetCommitVerificationDescription),
		mcp.WithString("taskId", mcp.Required(), mcp.Description(VerificationTaskIdDescription)),
		mcp.WithString("waitSeconds", mcp.Description(VerificationWaitSecondsDescription)),
	)

	handler = func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		taskID, err := RequiredParam[string](request, "taskId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		wait, valid := verificationWait(request.GetArguments()["waitSeconds"], waitUnit)
		if !valid {
			return mcp.NewToolResultError(fmt.Sprintf(
				`waitSeconds "%v" isn't valid. Use a whole number from 0 to %d, or leave it out to wait up to %d seconds.`,
				request.GetArguments()["waitSeconds"], maxVerificationWaitSeconds, defaultVerificationWaitSeconds)), nil
		}
		v, err := client.GetVerification(ctx, taskID)
		if err != nil {
			return verificationError("read the verification", err), nil
		}
		ctx, cancel := context.WithTimeout(ctx, wait)
		defer cancel()
		first := v.State
		for !verificationFinished(v.State) && v.State == first && wait > 0 {
			select {
			case <-ctx.Done():
				return mcp.NewToolResultText(formatVerification(v)), nil
			case <-time.After(interval):
			}
			next, err := client.GetVerification(ctx, taskID)
			if err != nil {
				if ctx.Err() != nil {
					break
				}
				return verificationError("read the verification", err), nil
			}
			v = next
		}
		return mcp.NewToolResultText(formatVerification(v)), nil
	}
	return tool, handler
}

func verificationWait(value any, unit time.Duration) (wait time.Duration, valid bool) {
	if value == nil || value == "" {
		return defaultVerificationWaitSeconds * unit, true
	}
	seconds, err := strconv.Atoi(fmt.Sprint(value))
	if err != nil || seconds < 0 || seconds > maxVerificationWaitSeconds {
		return 0, false
	}
	return time.Duration(seconds) * unit, true
}

func formatVerification(v Verification) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Verification %s\n", v.TaskID)
	switch {
	case v.Verdict != "":
		fmt.Fprintf(&b, "Verdict: %s\n", v.Verdict)
		if v.Reason != "" {
			fmt.Fprintf(&b, "Reason: %s\n", v.Reason)
		}
	case v.State == verificationCompleted && v.StatusMessage == "":
		b.WriteString("The verification finished, but its result could not be read.\n")
		if v.Answer != "" {
			fmt.Fprintf(&b, "%s\n", v.Answer)
		}
	case verificationFinished(v.State):
		fmt.Fprintf(&b, "The verification ended without a verdict (%s).\n", strings.ToLower(strings.TrimPrefix(v.State, "TASK_STATE_")))
		if v.StatusMessage != "" {
			fmt.Fprintf(&b, "%s\n", v.StatusMessage)
		}
	default:
		b.WriteString("Still running. Call get_commit_verification again with the same taskId.\n")
	}
	if v.ChatURL != "" {
		fmt.Fprintf(&b, "Chat: %s\n", v.ChatURL)
	}
	if v.Commit != "" {
		fmt.Fprintf(&b, "Commit: %s\n", v.Commit)
	}
	if len(v.Runs) > 0 {
		b.WriteString("Runs:\n")
		for _, run := range v.Runs {
			fmt.Fprintf(&b, "- %s: %s (execution %s)", run.Workflow, run.Status, run.ExecutionID)
			if run.ExecutionURL != "" {
				fmt.Fprintf(&b, " %s", run.ExecutionURL)
			}
			b.WriteString("\n")
		}
	} else if v.ExecutionURL != "" {
		fmt.Fprintf(&b, "Execution: %s %s\n", v.ExecutionStatus, v.ExecutionURL)
	}
	if len(v.Findings) > 0 {
		b.WriteString("Findings:\n")
		for _, raw := range v.Findings {
			fmt.Fprintf(&b, "- %s\n", formatFinding(raw))
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func formatFinding(raw json.RawMessage) string {
	var f struct {
		Kind     string `json:"kind"`
		Summary  string `json:"summary"`
		Evidence string `json:"evidence"`
	}
	if json.Unmarshal(raw, &f) != nil || (f.Kind == "" && f.Summary == "" && f.Evidence == "") {
		return string(raw)
	}
	parts := make([]string, 0, 3)
	for _, p := range []string{f.Kind, f.Summary, f.Evidence} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, ": ")
}
