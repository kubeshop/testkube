package testsuite

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/repository/testworkflow"
	"github.com/kubeshop/testkube/pkg/test/fixtures"
)

func testGetTestWorkflowMetrics(t *testing.T, repo testworkflow.Repository) {
	ctx := context.Background()
	wfName := "metrics-test"

	for i := 0; i < 3; i++ {
		exec := fixtures.NewExecution(wfName,
			fixtures.WithNumber(int32(i+1)),
			fixtures.WithResult(fixtures.ResultWithDuration(1000+int32(i)*500)),
		)
		err := repo.Insert(ctx, exec)
		require.NoError(t, err)
	}

	metrics, err := repo.GetTestWorkflowMetrics(ctx, wfName, 10, 10)
	require.NoError(t, err)

	assert.Equal(t, int32(3), metrics.TotalExecutions)
}

func testGetTestWorkflowMetricsReadsStatusDetails(t *testing.T, repo testworkflow.Repository) {
	ctx := context.Background()

	tests := map[string]struct {
		status      testkube.TestWorkflowStatus
		detailsType testkube.StatusDetailsType
		failed      int32
	}{
		"metrics-stopped-by-user":   {status: testkube.ABORTED_TestWorkflowStatus, detailsType: testkube.StatusDetailsTypeUserCancel},
		"metrics-stopped-by-system": {status: testkube.CANCELED_TestWorkflowStatus, detailsType: testkube.StatusDetailsTypeExecutionFailure, failed: 1},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, repo.Insert(ctx, fixtures.NewExecution(name, fixtures.WithResult(&testkube.TestWorkflowResult{
				Status:        fixtures.Ptr(tt.status),
				StatusDetails: &testkube.TestWorkflowStatusDetails{Type_: string(tt.detailsType)},
			}))))

			metrics, err := repo.GetTestWorkflowMetrics(ctx, name, 10, 10)
			require.NoError(t, err)

			assert.Equal(t, int32(1), metrics.TotalExecutions)
			assert.Equal(t, tt.failed, metrics.FailedExecutions)
		})
	}
}
