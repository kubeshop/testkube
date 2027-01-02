package scheduling

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/controlplane/scheduling/sqlc"
	database "github.com/kubeshop/testkube/pkg/database/postgres"
	"github.com/kubeshop/testkube/pkg/repository/testworkflow"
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

// The scheduler claims the execution while a stop is on its way: the stop has to wait for the claim and then stop the
// started execution.
func TestPostgresStopExecution_ClaimedMeanwhile_Integration(t *testing.T) {
	test.IntegrationTest(t)
	db, _ := testpostgres.PreparePostgresTestDatabase(t, "stop_claimed_execution")
	db.Queries = sqlc.New(db.Pool)
	controller := NewPostgresExecutionController(db)
	repo := postgres.NewPostgresRepository(db.Pool)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	for _, action := range []struct {
		name    string
		stop    func(context.Context, string) error
		outcome testkube.TestWorkflowStatus
	}{
		{"abort", controller.AbortExecution, testkube.ABORTED_TestWorkflowStatus},
		{"cancel", controller.CancelExecution, testkube.CANCELED_TestWorkflowStatus},
	} {
		t.Run(action.name, func(t *testing.T) {
			exec := fixtures.NewExecution("stop-test", fixtures.WithStatus(testkube.ASSIGNED_TestWorkflowStatus))
			require.NoError(t, repo.Insert(ctx, exec))

			claim, err := db.Pool.Begin(ctx)
			require.NoError(t, err)
			defer claim.Rollback(ctx)
			queries := db.WithTx(claim)
			claimed, err := queries.ClaimExecutionsToStart(ctx, []string{exec.Id})
			require.NoError(t, err)
			require.Equal(t, []string{exec.Id}, claimed)
			require.NoError(t, queries.StampExecutionsDispatched(ctx, sqlc.StampExecutionsDispatchedParams{
				ExecutionIds: claimed,
				StatusAt:     pgtype.Timestamptz{Time: time.Now(), Valid: true},
			}))

			stopped := make(chan error, 1)
			go func() { stopped <- action.stop(ctx, exec.Id) }()
			requireOneWaiting(t, ctx, db)
			require.NoError(t, claim.Commit(ctx))
			require.NoError(t, <-stopped)

			got, err := repo.Get(ctx, exec.Id)
			require.NoError(t, err)
			require.NotNil(t, got.Result)
			assert.Equal(t, fixtures.Ptr(testkube.STOPPING_TestWorkflowStatus), got.Result.Status)
			assert.Equal(t, &action.outcome, got.Result.PredictedStatus)
		})
	}
}

// The runner only learns of a stop by polling for it, so what it reports in the meantime must not replace the stop.
func TestPostgresStopExecution_KeptUntilFinished_Integration(t *testing.T) {
	test.IntegrationTest(t)
	db, _ := testpostgres.PreparePostgresTestDatabase(t, "keep_stop_request")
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
		for _, report := range []struct {
			name   string
			status testkube.TestWorkflowStatus
			send   func(context.Context, string) error
		}{
			{"accept", testkube.STARTING_TestWorkflowStatus, func(ctx context.Context, id string) error {
				return repo.Init(ctx, id, testworkflow.InitData{RunnerID: "runner"})
			}},
			{"progress", testkube.RUNNING_TestWorkflowStatus, func(ctx context.Context, id string) error {
				return repo.UpdateResult(ctx, id, &testkube.TestWorkflowResult{
					Status:          fixtures.Ptr(testkube.RUNNING_TestWorkflowStatus),
					PredictedStatus: fixtures.Ptr(testkube.PASSED_TestWorkflowStatus),
				})
			}},
		} {
			t.Run(action.name+"/"+report.name, func(t *testing.T) {
				exec := fixtures.NewExecution("stop-test", fixtures.WithStatus(report.status))
				require.NoError(t, repo.Insert(ctx, exec))
				require.NoError(t, action.stop(ctx, exec.Id))
				require.NoError(t, report.send(ctx, exec.Id))

				got, err := repo.Get(ctx, exec.Id)
				require.NoError(t, err)
				require.NotNil(t, got.Result)
				assert.Equal(t, fixtures.Ptr(testkube.STOPPING_TestWorkflowStatus), got.Result.Status)
				assert.Equal(t, &action.outcome, got.Result.PredictedStatus)

				require.NoError(t, repo.UpdateResult(ctx, exec.Id, &testkube.TestWorkflowResult{
					Status:          &action.outcome,
					PredictedStatus: &action.outcome,
					FinishedAt:      time.Now(),
				}))
				got, err = repo.Get(ctx, exec.Id)
				require.NoError(t, err)
				assert.Equal(t, &action.outcome, got.Result.Status)
			})
		}
	}
}

// Every writer has to lock the result before the execution, or two of them deadlock.
func TestPostgresExecutionLockOrder_Integration(t *testing.T) {
	test.IntegrationTest(t)
	db, _ := testpostgres.PreparePostgresTestDatabase(t, "execution_lock_order")
	db.Queries = sqlc.New(db.Pool)
	controller := NewPostgresExecutionController(db)
	repo := postgres.NewPostgresRepository(db.Pool)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	for name, write := range map[string]func(context.Context, string) error{
		"pause":        controller.PauseExecution,
		"resume":       controller.ResumeExecution,
		"abort":        controller.AbortExecution,
		"cancel":       controller.CancelExecution,
		"force cancel": controller.ForceCancelExecution,
		"accept": func(ctx context.Context, id string) error {
			return repo.Init(ctx, id, testworkflow.InitData{RunnerID: "runner"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			exec := fixtures.NewExecution("lock-test", fixtures.WithStatus(testkube.STARTING_TestWorkflowStatus))
			require.NoError(t, repo.Insert(ctx, exec))

			other, err := db.Pool.Begin(ctx)
			require.NoError(t, err)
			defer other.Rollback(ctx)
			require.NoError(t, db.WithTx(other).LockExecutionResult(ctx, exec.Id))

			written := make(chan error, 1)
			go func() { written <- write(ctx, exec.Id) }()
			requireOneWaiting(t, ctx, db)

			_, err = other.Exec(ctx, "SELECT id FROM test_workflow_executions WHERE id = $1 FOR UPDATE NOWAIT", exec.Id)
			require.NoError(t, err, "the waiting writer already holds the execution")
			require.NoError(t, other.Commit(ctx))
			require.NoError(t, <-written)
		})
	}
}

// requireOneWaiting waits until one query in the test database waits for a lock.
func requireOneWaiting(t *testing.T, ctx context.Context, db *database.DB) {
	t.Helper()
	require.Eventually(t, func() bool {
		var waiting int
		err := db.Pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting)
		return err == nil && waiting == 1
	}, 10*time.Second, 10*time.Millisecond)
}
