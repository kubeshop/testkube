package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
)

// ExecutionReader returns one execution as a TestWorkflowExecution JSON record.
type ExecutionReader func(ctx context.Context, executionID string) (string, error)

// PollExecutions reads the executions right away, and again an interval after each round of reads,
// until each one has finished or ctx ends. It returns a JSON array of their records, in the order
// of executionIDs.
func PollExecutions(ctx context.Context, executionIDs []string, interval time.Duration, read ExecutionReader) (string, error) {
	p := executionPoller{
		read:       read,
		records:    make(map[string]json.RawMessage, len(executionIDs)),
		readFailed: make(map[string]bool),
	}

	var remaining []string
	for _, id := range executionIDs {
		if !slices.Contains(remaining, id) {
			remaining = append(remaining, id)
		}
	}

	for {
		unfinished, err := p.readRound(ctx, remaining)
		if err != nil {
			return "", err
		}
		if len(unfinished) == 0 {
			break
		}
		remaining = unfinished

		select {
		case <-ctx.Done():
		case <-time.After(interval):
		}
	}

	results := make([]json.RawMessage, 0, len(executionIDs))
	for _, id := range executionIDs {
		results = append(results, p.records[id])
	}
	encoded, err := json.Marshal(results)
	if err != nil {
		return "", fmt.Errorf("failed to encode execution results: %w", err)
	}
	return string(encoded), nil
}

type executionPoller struct {
	read       ExecutionReader
	records    map[string]json.RawMessage
	readFailed map[string]bool
}

// readRound reads each execution once and returns the IDs of those that have not finished.
func (p *executionPoller) readRound(ctx context.Context, executionIDs []string) ([]string, error) {
	if ctx.Err() != nil {
		return nil, waitEnded(ctx)
	}

	var unfinished []string
	for _, id := range executionIDs {
		finished, err := p.readExecution(ctx, id)
		if err != nil {
			return nil, err
		}
		if !finished {
			unfinished = append(unfinished, id)
		}
	}
	return unfinished, nil
}

func (p *executionPoller) readExecution(ctx context.Context, id string) (finished bool, err error) {
	record, err := p.read(ctx, id)
	if err != nil {
		if ctx.Err() != nil {
			return false, waitEnded(ctx)
		}
		// A database replica may not have a new execution yet, so the first read may fail once.
		if p.records[id] != nil || p.readFailed[id] {
			return false, fmt.Errorf("failed to get execution %s: %w", id, err)
		}
		p.readFailed[id] = true
		return false, nil
	}

	status, err := executionStatus(id, record)
	if err != nil {
		return false, err
	}
	p.records[id] = json.RawMessage(record)
	return status.Finished(), nil
}

func waitEnded(ctx context.Context) error {
	return fmt.Errorf("timeout waiting for executions: %w", ctx.Err())
}

func executionStatus(executionID, record string) (testkube.TestWorkflowStatus, error) {
	var execution struct {
		Result *struct {
			Status testkube.TestWorkflowStatus `json:"status"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(record), &execution); err != nil {
		return "", fmt.Errorf("failed to parse execution response for %s: %w", executionID, err)
	}
	if execution.Result == nil || execution.Result.Status == "" {
		return "", fmt.Errorf("status not found in execution response for %s", executionID)
	}
	return execution.Result.Status, nil
}
