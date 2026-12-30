package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/kubeshop/testkube/pkg/mcp/tools"
)

var (
	_ tools.VerificationStarter = (*APIClient)(nil)
	_ tools.VerificationGetter  = (*APIClient)(nil)
)

const verificationAgentPath = "/a2a/agents/quality-loop"

type jsonRPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type jsonRPCResponse struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type a2aPart struct {
	Text string          `json:"text"`
	Data json.RawMessage `json:"data"`
}

type a2aTask struct {
	ID     string `json:"id"`
	Status struct {
		State   string `json:"state"`
		Message *struct {
			Parts []a2aPart `json:"parts"`
		} `json:"message"`
	} `json:"status"`
	Artifacts []struct {
		Parts []a2aPart `json:"parts"`
	} `json:"artifacts"`
	Metadata map[string]any `json:"metadata"`
}

type verificationResult struct {
	Kind            string                  `json:"kind"`
	Verdict         string                  `json:"verdict"`
	Reason          string                  `json:"reason"`
	Commit          string                  `json:"commit"`
	Runs            []tools.VerificationRun `json:"runs"`
	Findings        []json.RawMessage       `json:"findings"`
	ExecutionStatus string                  `json:"executionStatus"`
	ExecutionURL    string                  `json:"executionUrl"`
}

// StartVerification sends the commit to the quality-loop target and returns as soon as it has a
// task, without waiting for the runs.
func (c *APIClient) StartVerification(ctx context.Context, req tools.VerificationRequest) (tools.Verification, error) {
	parts := []map[string]any{{"data": map[string]string{
		"repository": req.Repository,
		"branch":     req.Branch,
		"commit":     req.Commit,
	}}}
	if req.Prompt != "" {
		parts = append(parts, map[string]any{"text": req.Prompt})
	}
	result, err := c.verificationCall(ctx, "SendMessage", map[string]any{
		"message": map[string]any{
			"messageId": uuid.NewString(),
			"role":      "ROLE_USER",
			"parts":     parts,
		},
		"configuration": map[string]any{"returnImmediately": true},
	})
	if err != nil {
		return tools.Verification{}, err
	}
	var sent struct {
		Task *a2aTask `json:"task"`
	}
	if err := json.Unmarshal(result, &sent); err != nil {
		return tools.Verification{}, fmt.Errorf("decode the verification: %w", err)
	}
	if sent.Task == nil {
		return tools.Verification{}, errors.New("the verification target answered without a task")
	}
	return verificationOf(sent.Task), nil
}

// GetVerification reads the task once.
func (c *APIClient) GetVerification(ctx context.Context, taskID string) (tools.Verification, error) {
	result, err := c.verificationCall(ctx, "GetTask", map[string]any{"id": taskID})
	if err != nil {
		return tools.Verification{}, err
	}
	var task a2aTask
	if err := json.Unmarshal(result, &task); err != nil {
		return tools.Verification{}, fmt.Errorf("decode the verification: %w", err)
	}
	return verificationOf(&task), nil
}

func (c *APIClient) verificationCall(ctx context.Context, method string, params any) (json.RawMessage, error) {
	body, err := c.makeRequest(ctx, APIRequest{
		Method:  http.MethodPost,
		Path:    verificationAgentPath,
		Scope:   ApiScopeOrgEnv,
		Body:    jsonRPCRequest{JSONRPC: "2.0", ID: 1, Method: method, Params: params},
		Headers: map[string]string{"A2A-Version": "1.0"},
	})
	if err != nil {
		var statusErr *apiStatusError
		if errors.As(err, &statusErr) && statusErr.status == http.StatusNotFound {
			return nil, fmt.Errorf("%w: %v", tools.ErrVerificationUnavailable, err)
		}
		return nil, err
	}
	var resp jsonRPCResponse
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		return nil, fmt.Errorf("decode the verification response: %w", err)
	}
	if resp.Error != nil {
		return nil, fmt.Errorf("%w: %s", tools.ErrVerificationRefused, resp.Error.Message)
	}
	return resp.Result, nil
}

// chatURLKey is the task metadata key under which the Control Plane links the verification's chat.
const chatURLKey = "testkube.io/chatUrl"

func verificationOf(task *a2aTask) tools.Verification {
	v := tools.Verification{TaskID: task.ID, State: task.Status.State}
	v.ChatURL, _ = task.Metadata[chatURLKey].(string)
	if task.Status.Message != nil {
		v.StatusMessage = textOf(task.Status.Message.Parts)
	}
	for _, artifact := range task.Artifacts {
		for _, part := range artifact.Parts {
			var result verificationResult
			if len(part.Data) == 0 || json.Unmarshal(part.Data, &result) != nil || result.Kind != "verification" {
				continue
			}
			v.Verdict = result.Verdict
			v.Reason = result.Reason
			v.Commit = result.Commit
			v.Runs = result.Runs
			v.Findings = result.Findings
			v.ExecutionStatus = result.ExecutionStatus
			v.ExecutionURL = result.ExecutionURL
			return v
		}
		v.Answer = textOf(artifact.Parts)
	}
	return v
}

func textOf(parts []a2aPart) string {
	var texts []string
	for _, part := range parts {
		if part.Text != "" {
			texts = append(texts, part.Text)
		}
	}
	return strings.Join(texts, "\n")
}
