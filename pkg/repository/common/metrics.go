package common

import (
	"math"
	"slices"
	"time"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/utils"
)

// CalculateMetrics aggregates the executions into counts, a pass rate and duration percentiles.
// statusDetailsTypes holds the status details type by execution ID. An execution without
// an entry has no status details.
func CalculateMetrics(executionsMetrics []testkube.ExecutionsMetricsExecutions, statusDetailsTypes map[string]string) (metrics testkube.ExecutionsMetrics) {
	metrics.Executions = executionsMetrics
	var durations []float64

	for j, execution := range metrics.Executions {
		if isFailure(execution.Status, statusDetailsTypes[execution.ExecutionId]) {
			metrics.FailedExecutions++
		}
		metrics.TotalExecutions++

		// ignore empty and invalid durations
		duration, err := time.ParseDuration(execution.Duration)
		if err != nil {
			continue
		}
		durations = append(durations, float64(duration))

		metrics.Executions[j].Duration = utils.RoundDuration(duration).String()
		metrics.Executions[j].DurationMs = int32(duration / time.Millisecond)
	}

	if metrics.TotalExecutions > 0 {
		metrics.PassFailRatio = 100 * float64(metrics.TotalExecutions-metrics.FailedExecutions) / float64(metrics.TotalExecutions)
	}

	durationP50 := time.Duration(calculate(durations, 50))
	durationP90 := time.Duration(calculate(durations, 90))
	durationP95 := time.Duration(calculate(durations, 95))
	durationP99 := time.Duration(calculate(durations, 99))

	metrics.ExecutionDurationP50 = utils.RoundDuration(durationP50).String()
	metrics.ExecutionDurationP90 = utils.RoundDuration(durationP90).String()
	metrics.ExecutionDurationP95 = utils.RoundDuration(durationP95).String()
	metrics.ExecutionDurationP99 = utils.RoundDuration(durationP99).String()

	metrics.ExecutionDurationP50ms = int32(durationP50 / time.Millisecond)
	metrics.ExecutionDurationP90ms = int32(durationP90 / time.Millisecond)
	metrics.ExecutionDurationP95ms = int32(durationP95 / time.Millisecond)
	metrics.ExecutionDurationP99ms = int32(durationP99 / time.Millisecond)

	return
}

// isFailure reports whether an execution counts as a failure. A stop that a person decided
// is not a failure. A canceled execution without status details counts as such a stop.
// testkube-cloud-api repeats this rule in flakiness.IsFailure, so change them together.
func isFailure(status, statusDetailsType string) bool {
	if statusDetailsType == string(testkube.StatusDetailsTypeUserCancel) {
		return false
	}
	switch testkube.ExecutionStatus(status) {
	case testkube.FAILED_ExecutionStatus, testkube.ABORTED_ExecutionStatus, testkube.TIMEOUT_ExecutionStatus:
		return true
	case testkube.CANCELED_ExecutionStatus, "cancelled":
		return statusDetailsType != ""
	default:
		return false
	}
}

// calculate returns the given percentile of the durations using the
// nearest-rank method: the smallest value below which the requested
// percentage of observations falls. The input slice is not modified.
func calculate(durations []float64, quantile float64) float64 {
	if len(durations) == 0 {
		return 0
	}
	sorted := slices.Clone(durations)
	slices.Sort(sorted)
	rank := int(math.Ceil(float64(len(sorted)) * quantile / 100))
	if rank == 0 {
		return sorted[0]
	}
	return sorted[rank-1]
}
