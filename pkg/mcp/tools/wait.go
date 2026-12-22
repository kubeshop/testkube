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
	records := make(map[string]json.RawMessage, len(executionIDs))
	readFailed := make(map[string]bool)

	var remaining []string
	for _, id := range executionIDs {
		if !slices.Contains(remaining, id) {
			remaining = append(remaining, id)
		}
	}

	for {
		if ctx.Err() != nil {
			return "", waitEnded(ctx)
		}

		var unfinished []string
		for _, id := range remaining {
			record, err := read(ctx, id)
			if err != nil {
				if ctx.Err() != nil {
					return "", waitEnded(ctx)
				}
				// A database replica may not have a new execution yet, so the first read may fail once.
				if records[id] != nil || readFailed[id] {
					return "", fmt.Errorf("failed to get execution %s: %w", id, err)
				}
				readFailed[id] = true
				unfinished = append(unfinished, id)
				continue
			}

			status, err := executionStatus(id, record)
			if err != nil {
				return "", err
			}
			records[id] = json.RawMessage(record)
			if !status.Finished() {
				unfinished = append(unfinished, id)
			}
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
		results = append(results, records[id])
	}
	encoded, err := json.Marshal(results)
	if err != nil {
		return "", fmt.Errorf("failed to encode execution results: %w", err)
	}
	return string(encoded), nil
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
