package v1

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
)

func TestSortByLatestActivity(t *testing.T) {
	now := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	ago := func(minutes int) time.Time { return now.Add(-time.Duration(minutes) * time.Minute) }

	workflow := func(name string, created time.Time, latest *testkube.TestWorkflowExecutionSummary) testkube.TestWorkflowWithExecutionSummary {
		return testkube.TestWorkflowWithExecutionSummary{
			Workflow:        &testkube.TestWorkflow{Name: name, Created: created},
			LatestExecution: latest,
		}
	}
	execution := func(scheduled, started, status time.Time) *testkube.TestWorkflowExecutionSummary {
		return &testkube.TestWorkflowExecutionSummary{
			ScheduledAt: scheduled,
			StatusAt:    status,
			Result:      &testkube.TestWorkflowResultSummary{StartedAt: started},
		}
	}

	tests := []struct {
		name    string
		results []testkube.TestWorkflowWithExecutionSummary
		want    []string
	}{
		{
			name: "no workflows",
		},
		{
			name: "executions are ordered by the scheduled time",
			results: []testkube.TestWorkflowWithExecutionSummary{
				workflow("old", ago(30), execution(ago(10), ago(10), ago(10))),
				workflow("recent", ago(40), execution(ago(5), ago(5), ago(5))),
			},
			want: []string{"recent", "old"},
		},
		{
			name: "the start time and the status time do not change the order",
			results: []testkube.TestWorkflowWithExecutionSummary{
				workflow("scheduled-first", ago(30), execution(ago(10), ago(1), ago(1))),
				workflow("scheduled-last", ago(30), execution(ago(5), ago(4), ago(3))),
			},
			want: []string{"scheduled-last", "scheduled-first"},
		},
		{
			name: "the start time and the status time do not change a correct order",
			results: []testkube.TestWorkflowWithExecutionSummary{
				workflow("scheduled-last", ago(30), execution(ago(5), ago(4), ago(3))),
				workflow("scheduled-first", ago(30), execution(ago(10), ago(1), ago(1))),
			},
			want: []string{"scheduled-last", "scheduled-first"},
		},
		{
			name: "an execution that did not start uses the scheduled time",
			results: []testkube.TestWorkflowWithExecutionSummary{
				workflow("started", ago(30), execution(ago(5), ago(4), ago(3))),
				workflow("queued", ago(30), execution(ago(2), time.Time{}, ago(2))),
			},
			want: []string{"queued", "started"},
		},
		{
			name: "workflows without an execution are ordered by the creation time",
			results: []testkube.TestWorkflowWithExecutionSummary{
				workflow("old", ago(10), nil),
				workflow("new", ago(2), nil),
			},
			want: []string{"new", "old"},
		},
		{
			name: "a creation time is compared with a scheduled time",
			results: []testkube.TestWorkflowWithExecutionSummary{
				workflow("ran-long-ago", ago(1), execution(ago(8), ago(8), ago(8))),
				workflow("never-ran", ago(3), nil),
				workflow("ran-recently", ago(30), execution(ago(2), ago(2), ago(2))),
			},
			want: []string{"ran-recently", "never-ran", "ran-long-ago"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sortByLatestActivity(tt.results)

			var got []string
			for _, result := range tt.results {
				got = append(got, result.Workflow.Name)
			}
			assert.Equal(t, tt.want, got)
		})
	}
}
