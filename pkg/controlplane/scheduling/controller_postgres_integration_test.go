package scheduling

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/controlplane/scheduling/sqlc"
	"github.com/kubeshop/testkube/pkg/repository/testworkflow/postgres"
	"github.com/kubeshop/testkube/pkg/test/fixtures"
	testpostgres "github.com/kubeshop/testkube/pkg/test/postgres"
	"github.com/kubeshop/testkube/pkg/utils/test"
)

func TestPostgresStopExecution_Integration(t *testing.T) {
	test.IntegrationTest(t)
	db, _ := testpostgres.PreparePostgresTestDatabase(t, "stop_execution")
	db.Queries = sqlc.New(db.Pool)
	controller := NewPostgresExecutionController(db)
	repo := postgres.NewPostgresRepository(db.Pool)
	ctx := context.Background()

	for _, action := range []struct {
		name    string
		stop    func(context.Context, string) error
		outcome testkube.TestWorkflowStatus
	}{
		{"abort", controller.AbortExecution, testkube.ABORTED_TestWorkflowStatus},
		{"cancel", controller.CancelExecution, testkube.CANCELED_TestWorkflowStatus},
	} {
		for _, status := range []testkube.TestWorkflowStatus{
			testkube.QUEUED_TestWorkflowStatus, testkube.ASSIGNED_TestWorkflowStatus, testkube.RUNNING_TestWorkflowStatus,
		} {
			t.Run(action.name+"/"+string(status), func(t *testing.T) {
				exec := fixtures.NewExecution("stop-test", fixtures.WithStatus(status))
				require.NoError(t, repo.Insert(ctx, exec))
				require.NoError(t, action.stop(ctx, exec.Id))

				got, err := repo.Get(ctx, exec.Id)
				require.NoError(t, err)
				require.NotNil(t, got.Result)
				assert.Equal(t, &action.outcome, got.Result.PredictedStatus)
				if status == testkube.RUNNING_TestWorkflowStatus {
					assert.Equal(t, fixtures.Ptr(testkube.STOPPING_TestWorkflowStatus), got.Result.Status)
					assert.True(t, got.Result.FinishedAt.IsZero())
				} else {
					assert.Equal(t, &action.outcome, got.Result.Status)
					assert.False(t, got.Result.FinishedAt.IsZero())
				}
			})
		}
	}
}
