package common

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
)

func Test_ShouldCalculatePercentile_AndGiveNearestIndexResult(t *testing.T) {

	durations := []string{"5.34s", "5.74s", "5.93s", "6.16s", "6.56s", "11.56s"}
	var executions []testkube.ExecutionsMetricsExecutions

	for _, duration := range durations {
		executions = append(executions, testkube.ExecutionsMetricsExecutions{Duration: duration})
	}

	result := CalculateMetrics(executions, nil)
	if result.ExecutionDurationP50 != "5.93s" {
		t.Fatalf("Expected 5.93s but got %s", result.ExecutionDurationP50)
	}
	if result.ExecutionDurationP90 != "11.56s" {
		t.Fatalf("Expected 11.56s but got %s", result.ExecutionDurationP90)
	}
	if result.ExecutionDurationP95 != "11.56s" {
		t.Fatalf("Expected 11.56s but got %s", result.ExecutionDurationP95)
	}
	if result.ExecutionDurationP99 != "11.56s" {
		t.Fatalf("Expected 11.56s but got %s", result.ExecutionDurationP99)
	}
}

func Test_WhenNoDurations_ShouldReturn0FromCalculations(t *testing.T) {
	assert := func(t *testing.T, actual string) {
		if actual != "0s" {
			t.Fatalf("Expected 0s but got %s", actual)
		}
	}

	var executions []testkube.ExecutionsMetricsExecutions

	result := CalculateMetrics(executions, nil)
	assert(t, result.ExecutionDurationP50)
	assert(t, result.ExecutionDurationP90)
	assert(t, result.ExecutionDurationP95)
	assert(t, result.ExecutionDurationP99)
}

func TestCalculateMetrics_CountsFailures(t *testing.T) {
	tests := map[string]struct {
		status      string
		detailsType string
		failed      int32
	}{
		"failed":                             {status: "failed", failed: 1},
		"aborted":                            {status: "aborted", failed: 1},
		"timeout":                            {status: "timeout", failed: 1},
		"canceled by the system":             {status: "canceled", detailsType: "execution-failure", failed: 1},
		"canceled by a user":                 {status: "canceled", detailsType: "user-cancel"},
		"aborted by a user":                  {status: "aborted", detailsType: "user-cancel"},
		"canceled without details":           {status: "canceled"},
		"cancelled spelling without details": {status: "cancelled"},
		"passed":                             {status: "passed"},
		"running":                            {status: "running"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			executions := []testkube.ExecutionsMetricsExecutions{
				{ExecutionId: "subject", Status: tt.status},
				{ExecutionId: "other", Status: "passed"},
			}

			result := CalculateMetrics(executions, map[string]string{"subject": tt.detailsType})

			assert.Equal(t, tt.failed, result.FailedExecutions)
			assert.InDelta(t, 100-50*float64(tt.failed), result.PassFailRatio, 0.001)
		})
	}
}
