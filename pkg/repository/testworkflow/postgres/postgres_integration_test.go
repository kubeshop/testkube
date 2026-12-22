package postgres

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/database/postgres/sqlc"
	"github.com/kubeshop/testkube/pkg/repository/testworkflow"
	testpostgres "github.com/kubeshop/testkube/pkg/test/postgres"
	"github.com/kubeshop/testkube/pkg/utils/test"
)

// TestPostgresRepositoryGetExecutionsIntegration tests the full repository GetExecutions method with real PostgreSQL
func TestPostgresRepositoryGetExecutions_Integration(t *testing.T) {
	test.IntegrationTest(t)
	testDB, cleanup := testpostgres.PreparePostgresTestDatabase(t, "repo_executions")
	defer cleanup()

	ctx := context.Background()

	// Create repository
	orgID := "test-org"
	envID := "test-env"
	repo := NewPostgresRepository(
		testDB.Pool,
		WithOrganizationID(orgID),
		WithEnvironmentID(envID),
	)

	// Insert test data
	var err error

	// Insert test executions with various tags, labels, and selectors
	execution1 := "exec-1"
	execution2 := "exec-2"
	execution3 := "exec-3"

	// Execution 1: with tags
	_, err = testDB.Pool.Exec(ctx, `
		INSERT INTO test_workflow_executions
		(id, organization_id, environment_id, name, namespace, number, scheduled_at, created_at, updated_at, tags)
		VALUES ($1, $2, $3, $4, $5, $6, NOW(), NOW(), NOW(), $7)
	`, execution1, orgID, envID, "exec-1", "default", int32(1),
		`{"env": "prod", "team": "backend"}`)
	require.NoError(t, err)

	// Execution 2: with different tags
	_, err = testDB.Pool.Exec(ctx, `
		INSERT INTO test_workflow_executions
		(id, organization_id, environment_id, name, namespace, number, scheduled_at, created_at, updated_at, tags)
		VALUES ($1, $2, $3, $4, $5, $6, NOW(), NOW(), NOW(), $7)
	`, execution2, orgID, envID, "exec-2", "default", int32(2),
		`{"env": "dev", "owner": "alice"}`)
	require.NoError(t, err)

	// Execution 3: with some overlapping tags
	_, err = testDB.Pool.Exec(ctx, `
		INSERT INTO test_workflow_executions
		(id, organization_id, environment_id, name, namespace, number, scheduled_at, created_at, updated_at, tags)
		VALUES ($1, $2, $3, $4, $5, $6, NOW(), NOW(), NOW(), $7)
	`, execution3, orgID, envID, "exec-3", "default", int32(3),
		`{"env": "prod", "owner": "bob"}`)
	require.NoError(t, err)

	// Insert results for executions
	for _, execID := range []string{execution1, execution2, execution3} {
		_, err = testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflow_results
			(execution_id, status, created_at, updated_at)
			VALUES ($1, $2, NOW(), NOW())
		`, execID, "passed")
		require.NoError(t, err)
	}

	// Insert test workflows for each execution with appropriate labels
	_, err = testDB.Pool.Exec(ctx, `
		INSERT INTO test_workflows (execution_id, workflow_type, name, namespace, labels, created, updated)
		VALUES ($1, $2, $3, $4, $5, NOW(), NOW())
	`, execution1, "workflow", "test-workflow-1", "default", `{"app": "myapp", "version": "1.0"}`)
	require.NoError(t, err)

	_, err = testDB.Pool.Exec(ctx, `
		INSERT INTO test_workflows (execution_id, workflow_type, name, namespace, labels, created, updated)
		VALUES ($1, $2, $3, $4, $5, NOW(), NOW())
	`, execution2, "workflow", "test-workflow-2", "default", `{"app": "myapp", "tier": "frontend"}`)
	require.NoError(t, err)

	_, err = testDB.Pool.Exec(ctx, `
		INSERT INTO test_workflows (execution_id, workflow_type, name, namespace, labels, created, updated)
		VALUES ($1, $2, $3, $4, $5, NOW(), NOW())
	`, execution3, "workflow", "test-workflow-3", "default", `{"app": "yourapp", "version": "2.0"}`)
	require.NoError(t, err)

	t.Run("Test tag filtering via repository", func(t *testing.T) {
		filter := testworkflow.NewExecutionsFilter().
			WithTagSelector("env=prod")

		result, err := repo.GetExecutions(ctx, *filter)
		require.NoError(t, err)
		assert.Equal(t, 2, len(result), "Should find 2 executions with env=prod tag")
	})

	t.Run("Test label filtering via repository", func(t *testing.T) {
		labelSelector := &testworkflow.LabelSelector{
			Or: []testworkflow.Label{
				{Key: "app", Value: StringPtr("myapp")},
			},
		}

		filter := testworkflow.NewExecutionsFilter().
			WithLabelSelector(labelSelector)

		result, err := repo.GetExecutions(ctx, *filter)
		require.NoError(t, err)
		assert.Equal(t, 2, len(result), "Should find 2 executions with app=myapp label")
	})

	t.Run("Test selector filtering via repository", func(t *testing.T) {
		filter := testworkflow.NewExecutionsFilter().
			WithSelector("app=myapp")

		result, err := repo.GetExecutions(ctx, *filter)
		require.NoError(t, err)
		assert.Equal(t, 2, len(result), "Should find 2 executions with app=myapp selector")
	})

	t.Run("Test combined filtering via repository", func(t *testing.T) {
		labelSelector := &testworkflow.LabelSelector{
			Or: []testworkflow.Label{
				{Key: "app", Value: StringPtr("myapp")},
			},
		}

		filter := testworkflow.NewExecutionsFilter().
			WithTagSelector("env=prod").
			WithLabelSelector(labelSelector)

		result, err := repo.GetExecutions(ctx, *filter)
		require.NoError(t, err)
		assert.Equal(t, 1, len(result), "Should find 1 execution with env=prod tag and app=myapp label")
	})

	t.Run("Test label existence filtering via repository", func(t *testing.T) {
		exists := true
		labelSelector := &testworkflow.LabelSelector{
			Or: []testworkflow.Label{
				{Key: "version", Exists: &exists},
			},
		}

		filter := testworkflow.NewExecutionsFilter().
			WithLabelSelector(labelSelector)

		result, err := repo.GetExecutions(ctx, *filter)
		require.NoError(t, err)
		assert.Equal(t, 2, len(result), "Should find 2 executions with 'version' label")
	})

	t.Run("Test label non-existence filtering via repository", func(t *testing.T) {
		exists := false
		labelSelector := &testworkflow.LabelSelector{
			Or: []testworkflow.Label{
				{Key: "deprecated", Exists: &exists},
			},
		}

		filter := testworkflow.NewExecutionsFilter().
			WithLabelSelector(labelSelector)

		result, err := repo.GetExecutions(ctx, *filter)
		require.NoError(t, err)
		assert.Equal(t, 3, len(result), "Should find all 3 executions without 'deprecated' label")
	})
}

// TestPostgresRepositoryGetExecutionsTotalsIntegration tests the full repository GetExecutionsTotals method with real PostgreSQL
func TestPostgresRepositoryGetExecutionsTotals_Integration(t *testing.T) {
	test.IntegrationTest(t)
	testDB, cleanup := testpostgres.PreparePostgresTestDatabase(t, "repo_executions_totals")
	defer cleanup()

	ctx := context.Background()

	// Create repository
	orgID := "test-org"
	envID := "test-env"
	repo := NewPostgresRepository(
		testDB.Pool,
		WithOrganizationID(orgID),
		WithEnvironmentID(envID),
	)

	// Insert test data
	var err error

	// Insert test executions with different statuses
	for i := 0; i < 5; i++ {
		execID := fmt.Sprintf("exec-%d", i)
		status := "passed"
		if i%2 == 0 {
			status = "failed"
		}

		_, err = testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflow_executions
			(id, organization_id, environment_id, name, namespace, number, scheduled_at, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, NOW(), NOW(), NOW())
		`, execID, orgID, envID, execID, "default", int32(i+1))
		require.NoError(t, err)

		_, err = testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflow_results
			(execution_id, status, created_at, updated_at)
			VALUES ($1, $2, NOW(), NOW())
		`, execID, status)
		require.NoError(t, err)
	}

	// Insert test workflow for the first execution
	_, err = testDB.Pool.Exec(ctx, `
		INSERT INTO test_workflows (execution_id, workflow_type, name, namespace, created, updated)
		VALUES ($1, $2, $3, $4, NOW(), NOW())
	`, "exec-0", "workflow", "test-workflow", "default")
	require.NoError(t, err)

	t.Run("Test totals without filters via repository", func(t *testing.T) {
		filter := testworkflow.NewExecutionsFilter()

		result, err := repo.GetExecutionsTotals(ctx, *filter)
		require.NoError(t, err)
		assert.Equal(t, int32(2), result.Passed, "Should have 2 passed executions")
		assert.Equal(t, int32(3), result.Failed, "Should have 3 failed executions")
		assert.Equal(t, int32(5), result.Results, "Should have 5 total executions")
	})

	t.Run("Test totals with status filter via repository", func(t *testing.T) {
		filter := testworkflow.NewExecutionsFilter().
			WithStatus("passed")

		result, err := repo.GetExecutionsTotals(ctx, *filter)
		require.NoError(t, err)
		assert.Equal(t, int32(2), result.Passed, "Should have 2 passed executions")
		assert.Equal(t, int32(0), result.Failed, "Should have 0 failed executions")
		assert.Equal(t, int32(2), result.Results, "Should have 2 total executions")
	})
}

// TestPostgresRepositoryCountExecutions_Integration tests the CountTestWorkflowExecutions method
// specifically verifying that label_keys and label_conditions work together with AND logic
func TestPostgresRepositoryCountExecutions_Integration(t *testing.T) {
	test.IntegrationTest(t)
	testDB, cleanup := testpostgres.PreparePostgresTestDatabase(t, "repo_count_executions")
	defer cleanup()

	ctx := context.Background()

	// Create repository
	orgID := "test-org"
	envID := "test-env"
	repo := NewPostgresRepository(
		testDB.Pool,
		WithOrganizationID(orgID),
		WithEnvironmentID(envID),
	)

	// Insert test executions with workflows having different labels
	// Execution 1: has label "app=myapp" and "version=1.0"
	_, err := testDB.Pool.Exec(ctx, `
		INSERT INTO test_workflow_executions
		(id, organization_id, environment_id, name, namespace, number, scheduled_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, NOW(), NOW(), NOW())
	`, "exec-1", orgID, envID, "exec-1", "default", int32(1))
	require.NoError(t, err)

	_, err = testDB.Pool.Exec(ctx, `
		INSERT INTO test_workflow_results (execution_id, status, created_at, updated_at)
		VALUES ($1, $2, NOW(), NOW())
	`, "exec-1", "passed")
	require.NoError(t, err)

	_, err = testDB.Pool.Exec(ctx, `
		INSERT INTO test_workflows (execution_id, workflow_type, name, namespace, labels, created, updated)
		VALUES ($1, $2, $3, $4, $5, NOW(), NOW())
	`, "exec-1", "workflow", "wf-1", "default", `{"app": "myapp", "version": "1.0"}`)
	require.NoError(t, err)

	// Execution 2: has label "app=myapp" but NO "version" label
	_, err = testDB.Pool.Exec(ctx, `
		INSERT INTO test_workflow_executions
		(id, organization_id, environment_id, name, namespace, number, scheduled_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, NOW(), NOW(), NOW())
	`, "exec-2", orgID, envID, "exec-2", "default", int32(2))
	require.NoError(t, err)

	_, err = testDB.Pool.Exec(ctx, `
		INSERT INTO test_workflow_results (execution_id, status, created_at, updated_at)
		VALUES ($1, $2, NOW(), NOW())
	`, "exec-2", "passed")
	require.NoError(t, err)

	_, err = testDB.Pool.Exec(ctx, `
		INSERT INTO test_workflows (execution_id, workflow_type, name, namespace, labels, created, updated)
		VALUES ($1, $2, $3, $4, $5, NOW(), NOW())
	`, "exec-2", "workflow", "wf-2", "default", `{"app": "myapp"}`)
	require.NoError(t, err)

	// Execution 3: has label "version=2.0" but "app=otherapp"
	_, err = testDB.Pool.Exec(ctx, `
		INSERT INTO test_workflow_executions
		(id, organization_id, environment_id, name, namespace, number, scheduled_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, NOW(), NOW(), NOW())
	`, "exec-3", orgID, envID, "exec-3", "default", int32(3))
	require.NoError(t, err)

	_, err = testDB.Pool.Exec(ctx, `
		INSERT INTO test_workflow_results (execution_id, status, created_at, updated_at)
		VALUES ($1, $2, NOW(), NOW())
	`, "exec-3", "passed")
	require.NoError(t, err)

	_, err = testDB.Pool.Exec(ctx, `
		INSERT INTO test_workflows (execution_id, workflow_type, name, namespace, labels, created, updated)
		VALUES ($1, $2, $3, $4, $5, NOW(), NOW())
	`, "exec-3", "workflow", "wf-3", "default", `{"app": "otherapp", "version": "2.0"}`)
	require.NoError(t, err)

	t.Run("Count with label existence AND value condition - should use AND logic", func(t *testing.T) {
		// This test verifies the bug fix: label_keys and label_conditions should use AND
		// We want: workflows that have "version" label AND "app=myapp"
		// Expected: Only exec-1 matches (has version label AND app=myapp)
		// If OR was used, exec-2 would also match (has app=myapp but no version)
		exists := true
		labelSelector := &testworkflow.LabelSelector{
			Or: []testworkflow.Label{
				{Key: "version", Exists: &exists},       // label_keys
				{Key: "app", Value: StringPtr("myapp")}, // label_conditions
			},
		}

		filter := testworkflow.NewExecutionsFilter().
			WithLabelSelector(labelSelector)

		count, err := repo.Count(ctx, *filter)
		require.NoError(t, err)
		assert.Equal(t, int64(1), count, "Should count only 1 execution with both 'version' label AND 'app=myapp'")
	})

	t.Run("Count with only label existence filter", func(t *testing.T) {
		exists := true
		labelSelector := &testworkflow.LabelSelector{
			Or: []testworkflow.Label{
				{Key: "version", Exists: &exists},
			},
		}

		filter := testworkflow.NewExecutionsFilter().
			WithLabelSelector(labelSelector)

		count, err := repo.Count(ctx, *filter)
		require.NoError(t, err)
		assert.Equal(t, int64(2), count, "Should count 2 executions with 'version' label")
	})

	t.Run("Count with only label value filter", func(t *testing.T) {
		labelSelector := &testworkflow.LabelSelector{
			Or: []testworkflow.Label{
				{Key: "app", Value: StringPtr("myapp")},
			},
		}

		filter := testworkflow.NewExecutionsFilter().
			WithLabelSelector(labelSelector)

		count, err := repo.Count(ctx, *filter)
		require.NoError(t, err)
		assert.Equal(t, int64(2), count, "Should count 2 executions with app=myapp")
	})
}

// StringPtr is a helper function to create string pointers
func StringPtr(s string) *string {
	return &s
}

func TestPostgresDenormalizedExecutionColumns_Integration(t *testing.T) {
	test.IntegrationTest(t)
	testDB, cleanup := testpostgres.PreparePostgresTestDatabase(t, "repo_denorm_status_name")
	t.Cleanup(cleanup)

	ctx := context.Background()

	orgID := "test-org"
	envID := "test-env"
	repo := NewPostgresRepository(
		testDB.Pool,
		WithOrganizationID(orgID),
		WithEnvironmentID(envID),
	)

	insertExecution := func(t *testing.T, id string, num int32) {
		t.Helper()
		_, err := testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflow_executions
			(id, organization_id, environment_id, name, namespace, number, scheduled_at, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, NOW(), NOW(), NOW())
		`, id, orgID, envID, id, "default", num)
		require.NoError(t, err)
	}

	readDenormalized := func(t *testing.T, id string) (workflowName, status *string) {
		t.Helper()
		err := testDB.Pool.QueryRow(ctx,
			`SELECT workflow_name, status FROM test_workflow_executions WHERE id = $1`,
			id,
		).Scan(&workflowName, &status)
		require.NoError(t, err)
		return
	}

	t.Run("status trigger populates on insert into test_workflow_results", func(t *testing.T) {
		insertExecution(t, "exec-status-insert", 1)

		// Before any result exists, status is NULL.
		_, status := readDenormalized(t, "exec-status-insert")
		assert.Nil(t, status, "status should be NULL before any test_workflow_results row exists")

		_, err := testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflow_results (execution_id, status, created_at, updated_at)
			VALUES ($1, $2, NOW(), NOW())
		`, "exec-status-insert", "queued")
		require.NoError(t, err)

		_, status = readDenormalized(t, "exec-status-insert")
		require.NotNil(t, status)
		assert.Equal(t, "queued", *status)
	})

	t.Run("status trigger updates on test_workflow_results.status change", func(t *testing.T) {
		insertExecution(t, "exec-status-update", 2)
		_, err := testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflow_results (execution_id, status, created_at, updated_at)
			VALUES ($1, $2, NOW(), NOW())
		`, "exec-status-update", "running")
		require.NoError(t, err)

		_, err = testDB.Pool.Exec(ctx,
			`UPDATE test_workflow_results SET status = $1 WHERE execution_id = $2`,
			"passed", "exec-status-update",
		)
		require.NoError(t, err)

		_, status := readDenormalized(t, "exec-status-update")
		require.NotNil(t, status)
		assert.Equal(t, "passed", *status)
	})

	t.Run("workflow_name trigger populates on insert with workflow_type='workflow'", func(t *testing.T) {
		insertExecution(t, "exec-name-insert", 3)

		name, _ := readDenormalized(t, "exec-name-insert")
		assert.Nil(t, name, "workflow_name should be NULL before any test_workflows row exists")

		_, err := testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflows (execution_id, workflow_type, name, namespace, created, updated)
			VALUES ($1, $2, $3, $4, NOW(), NOW())
		`, "exec-name-insert", "workflow", "my-workflow", "default")
		require.NoError(t, err)

		name, _ = readDenormalized(t, "exec-name-insert")
		require.NotNil(t, name)
		assert.Equal(t, "my-workflow", *name)
	})

	t.Run("workflow_name trigger ignores workflow_type='resolved_workflow'", func(t *testing.T) {
		insertExecution(t, "exec-name-resolved", 4)

		// Insert only the resolved_workflow row — should not populate workflow_name.
		_, err := testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflows (execution_id, workflow_type, name, namespace, created, updated)
			VALUES ($1, $2, $3, $4, NOW(), NOW())
		`, "exec-name-resolved", "resolved_workflow", "resolved-name", "default")
		require.NoError(t, err)

		name, _ := readDenormalized(t, "exec-name-resolved")
		assert.Nil(t, name, "workflow_name must not be populated by resolved_workflow rows")

		// Now insert the canonical 'workflow' row — workflow_name should appear.
		_, err = testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflows (execution_id, workflow_type, name, namespace, created, updated)
			VALUES ($1, $2, $3, $4, NOW(), NOW())
		`, "exec-name-resolved", "workflow", "canonical-name", "default")
		require.NoError(t, err)

		name, _ = readDenormalized(t, "exec-name-resolved")
		require.NotNil(t, name)
		assert.Equal(t, "canonical-name", *name)
	})

	t.Run("workflow_name trigger updates when canonical row's name changes", func(t *testing.T) {
		insertExecution(t, "exec-name-update", 5)
		_, err := testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflows (execution_id, workflow_type, name, namespace, created, updated)
			VALUES ($1, $2, $3, $4, NOW(), NOW())
		`, "exec-name-update", "workflow", "old-name", "default")
		require.NoError(t, err)

		_, err = testDB.Pool.Exec(ctx,
			`UPDATE test_workflows SET name = $1 WHERE execution_id = $2 AND workflow_type = 'workflow'`,
			"new-name", "exec-name-update",
		)
		require.NoError(t, err)

		name, _ := readDenormalized(t, "exec-name-update")
		require.NotNil(t, name)
		assert.Equal(t, "new-name", *name)
	})

	t.Run("GetExecutionsTotals reads denormalized columns and filters by workflow_name", func(t *testing.T) {
		// Set up two distinct workflows with mixed statuses.
		// wf-a: 2 passed, 1 failed
		// wf-b: 1 passed, 2 failed
		cases := []struct {
			id       string
			num      int32
			workflow string
			status   string
		}{
			{"tot-a-1", 100, "wf-a", "passed"},
			{"tot-a-2", 101, "wf-a", "passed"},
			{"tot-a-3", 102, "wf-a", "failed"},
			{"tot-b-1", 103, "wf-b", "passed"},
			{"tot-b-2", 104, "wf-b", "failed"},
			{"tot-b-3", 105, "wf-b", "failed"},
		}
		for _, c := range cases {
			insertExecution(t, c.id, c.num)
			_, err := testDB.Pool.Exec(ctx, `
				INSERT INTO test_workflow_results (execution_id, status, created_at, updated_at)
				VALUES ($1, $2, NOW(), NOW())
			`, c.id, c.status)
			require.NoError(t, err)
			_, err = testDB.Pool.Exec(ctx, `
				INSERT INTO test_workflows (execution_id, workflow_type, name, namespace, created, updated)
				VALUES ($1, $2, $3, $4, NOW(), NOW())
			`, c.id, "workflow", c.workflow, "default")
			require.NoError(t, err)
		}

		// Sanity: triggers populated all rows.
		var nullCount int
		require.NoError(t, testDB.Pool.QueryRow(ctx, `
			SELECT COUNT(*) FROM test_workflow_executions
			WHERE id LIKE 'tot-%' AND (status IS NULL OR workflow_name IS NULL)
		`).Scan(&nullCount))
		assert.Equal(t, 0, nullCount, "all denormalized columns should be populated by triggers")

		// Filter by workflow_name — must match what the trigger wrote into e.workflow_name.
		filterA := testworkflow.NewExecutionsFilter().WithName("wf-a")
		resultA, err := repo.GetExecutionsTotals(ctx, *filterA)
		require.NoError(t, err)
		assert.Equal(t, int32(2), resultA.Passed, "wf-a should have 2 passed")
		assert.Equal(t, int32(1), resultA.Failed, "wf-a should have 1 failed")
		assert.Equal(t, int32(3), resultA.Results, "wf-a should have 3 total")

		filterB := testworkflow.NewExecutionsFilter().WithName("wf-b")
		resultB, err := repo.GetExecutionsTotals(ctx, *filterB)
		require.NoError(t, err)
		assert.Equal(t, int32(1), resultB.Passed, "wf-b should have 1 passed")
		assert.Equal(t, int32(2), resultB.Failed, "wf-b should have 2 failed")
		assert.Equal(t, int32(3), resultB.Results, "wf-b should have 3 total")
	})
}

func TestPostgresGetExecutionTags_Integration(t *testing.T) {
	test.IntegrationTest(t)
	testDB, cleanup := testpostgres.PreparePostgresTestDatabase(t, "repo_get_execution_tags")
	defer cleanup()

	ctx := context.Background()

	orgID := "tags-org"
	envID := "tags-env"
	repo := NewPostgresRepository(
		testDB.Pool,
		WithOrganizationID(orgID),
		WithEnvironmentID(envID),
	)

	insertExec := func(t *testing.T, id, org, env, workflow, tags string) {
		t.Helper()
		_, err := testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflow_executions
			(id, organization_id, environment_id, name, namespace, number, scheduled_at, created_at, updated_at, tags)
			VALUES ($1, $2, $3, $4, 'default', 1, NOW(), NOW(), NOW(), $5::jsonb)
		`, id, org, env, id, tags)
		require.NoError(t, err)

		_, err = testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflows (execution_id, workflow_type, name, namespace, created, updated)
			VALUES ($1, 'workflow', $2, 'default', NOW(), NOW())
		`, id, workflow)
		require.NoError(t, err)
	}

	insertExec(t, "tag-1", orgID, envID, "wf-alpha", `{"env": "prod", "team": "backend"}`)
	insertExec(t, "tag-2", orgID, envID, "wf-alpha", `{"env": "staging", "team": "backend"}`)

	insertExec(t, "tag-3", orgID, envID, "wf-beta", `{"env": "dev", "owner": "alice"}`)

	insertExec(t, "tag-4", orgID, envID, "wf-alpha", `{}`)     // empty object
	insertExec(t, "tag-5", orgID, envID, "wf-alpha", `null`)   // jsonb NULL
	insertExec(t, "tag-6", orgID, envID, "wf-alpha", `"text"`) // not an object

	insertExec(t, "tag-other-org", "other-org", envID, "wf-alpha", `{"env": "leaked"}`)
	insertExec(t, "tag-other-env", orgID, "other-env", "wf-alpha", `{"env": "leaked"}`)

	var nullCount int
	require.NoError(t, testDB.Pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM test_workflow_executions
		WHERE organization_id = $1 AND environment_id = $2 AND workflow_name IS NULL
	`, orgID, envID).Scan(&nullCount))
	require.Equal(t, 0, nullCount, "trigger must populate workflow_name for all executions")

	t.Run("empty workflow_name returns union of all tags in org/env", func(t *testing.T) {
		tags, err := repo.GetExecutionTags(ctx, "")
		require.NoError(t, err)

		// Values are deduplicated and sorted by the query.
		assert.Equal(t, map[string][]string{
			"env":   {"dev", "prod", "staging"},
			"team":  {"backend"},
			"owner": {"alice"},
		}, tags)
	})

	t.Run("non-empty workflow_name returns only that workflow's tags", func(t *testing.T) {
		tags, err := repo.GetExecutionTags(ctx, "wf-alpha")
		require.NoError(t, err)

		assert.Equal(t, map[string][]string{
			"env":  {"prod", "staging"},
			"team": {"backend"},
		}, tags)
	})

	t.Run("workflow_name with no executions returns empty result", func(t *testing.T) {
		tags, err := repo.GetExecutionTags(ctx, "wf-does-not-exist")
		require.NoError(t, err)
		assert.Empty(t, tags)
	})
}

func TestPostgresGetLatestByTestWorkflow_Integration(t *testing.T) {
	test.IntegrationTest(t)
	testDB, cleanup := testpostgres.PreparePostgresTestDatabase(t, "repo_get_latest_by_workflow")
	defer cleanup()

	ctx := context.Background()

	orgID := "latest-org"
	envID := "latest-env"
	repo := NewPostgresRepository(
		testDB.Pool,
		WithOrganizationID(orgID),
		WithEnvironmentID(envID),
	)

	type spec struct {
		id          string
		org, env    string
		workflow    string
		number      int32
		scheduledAt string // ISO timestamp literal
		statusAt    string
		status      string
	}
	insertExec := func(t *testing.T, s spec) {
		t.Helper()
		_, err := testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflow_executions
			(id, organization_id, environment_id, name, namespace, number, scheduled_at, status_at, created_at, updated_at)
			VALUES ($1, $2, $3, $1, 'default', $4, $5::timestamptz, $6::timestamptz, NOW(), NOW())
		`, s.id, s.org, s.env, s.number, s.scheduledAt, s.statusAt)
		require.NoError(t, err)

		_, err = testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflow_results (execution_id, status, created_at, updated_at)
			VALUES ($1, $2, NOW(), NOW())
		`, s.id, s.status)
		require.NoError(t, err)

		_, err = testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflows (execution_id, workflow_type, name, namespace, created, updated)
			VALUES ($1, 'workflow', $2, 'default', NOW(), NOW())
		`, s.id, s.workflow)
		require.NoError(t, err)
	}

	insertExec(t, spec{id: "lat-sched-newest", org: orgID, env: envID, workflow: "wf-target", number: 1, scheduledAt: "2026-04-24T12:00:00Z", statusAt: "2026-04-22T00:00:00Z", status: "passed"})
	insertExec(t, spec{id: "lat-status-newest", org: orgID, env: envID, workflow: "wf-target", number: 2, scheduledAt: "2026-04-22T12:00:00Z", statusAt: "2026-04-24T00:00:00Z", status: "failed"})
	insertExec(t, spec{id: "lat-number-highest", org: orgID, env: envID, workflow: "wf-target", number: 99, scheduledAt: "2026-04-20T12:00:00Z", statusAt: "2026-04-20T00:00:00Z", status: "passed"})

	insertExec(t, spec{id: "noise-other-workflow", org: orgID, env: envID, workflow: "wf-other", number: 1000, scheduledAt: "2026-04-25T00:00:00Z", statusAt: "2026-04-25T00:00:00Z", status: "passed"})
	insertExec(t, spec{id: "noise-other-org", org: "other-org", env: envID, workflow: "wf-target", number: 1000, scheduledAt: "2026-04-25T00:00:00Z", statusAt: "2026-04-25T00:00:00Z", status: "passed"})
	insertExec(t, spec{id: "noise-other-env", org: orgID, env: "other-env", workflow: "wf-target", number: 1000, scheduledAt: "2026-04-25T00:00:00Z", statusAt: "2026-04-25T00:00:00Z", status: "passed"})

	t.Run("LatestSortByScheduledAt picks newest scheduled_at", func(t *testing.T) {
		got, err := repo.GetLatestByTestWorkflow(ctx, "wf-target", testworkflow.LatestSortByScheduledAt)
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "lat-sched-newest", got.Id)
	})

	t.Run("LatestSortByStatusAt picks newest status_at", func(t *testing.T) {
		got, err := repo.GetLatestByTestWorkflow(ctx, "wf-target", testworkflow.LatestSortByStatusAt)
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "lat-status-newest", got.Id)
	})

	t.Run("LatestSortByNumber picks highest number", func(t *testing.T) {
		got, err := repo.GetLatestByTestWorkflow(ctx, "wf-target", testworkflow.LatestSortByNumber)
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, "lat-number-highest", got.Id)
	})

	t.Run("unknown workflow returns no rows", func(t *testing.T) {
		got, err := repo.GetLatestByTestWorkflow(ctx, "wf-does-not-exist", testworkflow.LatestSortByScheduledAt)
		assert.Error(t, err)
		assert.Nil(t, got)
	})
}

func TestPostgresGetLatestTestWorkflowExecutionByTestWorkflow_AmbiguousFlags_Integration(t *testing.T) {
	test.IntegrationTest(t)
	testDB, cleanup := testpostgres.PreparePostgresTestDatabase(t, "repo_get_latest_ambiguous")
	defer cleanup()

	ctx := context.Background()
	orgID := "ambig-org"
	envID := "ambig-env"

	// Three executions where each sort key picks a different row.
	insert := func(id, scheduledAt, statusAt string, number int32) {
		t.Helper()
		_, err := testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflow_executions
			(id, organization_id, environment_id, name, namespace, number, scheduled_at, status_at, created_at, updated_at)
			VALUES ($1, $2, $3, $1, 'default', $4, $5::timestamptz, $6::timestamptz, NOW(), NOW())
		`, id, orgID, envID, number, scheduledAt, statusAt)
		require.NoError(t, err)
		_, err = testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflow_results (execution_id, status, created_at, updated_at)
			VALUES ($1, 'passed', NOW(), NOW())
		`, id)
		require.NoError(t, err)
		_, err = testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflows (execution_id, workflow_type, name, namespace, created, updated)
			VALUES ($1, 'workflow', 'wf-target', 'default', NOW(), NOW())
		`, id)
		require.NoError(t, err)
	}
	insert("ambig-sched", "2026-04-24T12:00:00Z", "2026-04-22T00:00:00Z", 1)
	insert("ambig-status", "2026-04-22T12:00:00Z", "2026-04-24T00:00:00Z", 2)
	insert("ambig-number", "2026-04-20T12:00:00Z", "2026-04-20T00:00:00Z", 99)

	queries := sqlc.New(testDB.Pool)

	// (true, true) must fall back to scheduled_at, matching the original
	// CASE...ELSE behavior.
	row, err := queries.GetLatestTestWorkflowExecutionByTestWorkflow(ctx, sqlc.GetLatestTestWorkflowExecutionByTestWorkflowParams{
		OrganizationID: orgID,
		EnvironmentID:  envID,
		WorkflowName:   "wf-target",
		SortByNumber:   true,
		SortByStatus:   true,
	})
	require.NoError(t, err)
	assert.Equal(t, "ambig-sched", row.ID, "(sort_by_number=true, sort_by_status=true) must fall back to scheduled_at")

	// (false, false) is the documented default and must also pick scheduled_at.
	row, err = queries.GetLatestTestWorkflowExecutionByTestWorkflow(ctx, sqlc.GetLatestTestWorkflowExecutionByTestWorkflowParams{
		OrganizationID: orgID,
		EnvironmentID:  envID,
		WorkflowName:   "wf-target",
		SortByNumber:   false,
		SortByStatus:   false,
	})
	require.NoError(t, err)
	assert.Equal(t, "ambig-sched", row.ID, "(false, false) must use scheduled_at")
}

func TestPostgresRepositoryStatusDetails_Integration(t *testing.T) {
	test.IntegrationTest(t)
	testDB, cleanup := testpostgres.PreparePostgresTestDatabase(t, "repo_status_details")
	t.Cleanup(cleanup)

	ctx := context.Background()
	orgID := "test-org"
	envID := "test-env"
	repo := NewPostgresRepository(testDB.Pool, WithOrganizationID(orgID), WithEnvironmentID(envID))

	details := func(detailsType testkube.StatusDetailsType, reason testkube.StopReason) *testkube.TestWorkflowStatusDetails {
		return &testkube.TestWorkflowStatusDetails{
			Type_:   string(detailsType),
			Reason:  string(reason),
			Message: "no node can run the pod: 0/2 nodes are available",
			Step:    "rstep1",
			Actor:   string(testkube.StopActorRunner),
			User:    &testkube.TestWorkflowStatusDetailsUser{Name: "Ada", Email: "ada@example.com"},
		}
	}

	executions := []struct {
		id      string
		number  int32
		details *testkube.TestWorkflowStatusDetails
	}{
		{id: "init-1", number: 1, details: details(testkube.StatusDetailsTypeInitFailure, testkube.StopReasonUnschedulable)},
		{id: "exec-1", number: 2, details: details(testkube.StatusDetailsTypeExecutionFailure, testkube.StopReasonOOMKilled)},
		{id: "step-1", number: 3, details: details(testkube.StatusDetailsTypeStepFailure, testkube.StopReasonExitCode)},
		{id: "passed-1", number: 4, details: nil},
	}
	for _, e := range executions {
		require.NoError(t, repo.Insert(ctx, testkube.TestWorkflowExecution{
			Id:        e.id,
			Name:      e.id,
			Namespace: "default",
			Number:    e.number,
			Workflow:  &testkube.TestWorkflow{Name: e.id, Spec: &testkube.TestWorkflowSpec{}},
			Result: &testkube.TestWorkflowResult{
				Status:        common.Ptr(testkube.ABORTED_TestWorkflowStatus),
				StatusDetails: e.details,
			},
		}))
	}

	t.Run("the insert stores every field of the status details", func(t *testing.T) {
		got, err := repo.Get(ctx, "init-1")
		require.NoError(t, err)
		require.NotNil(t, got.Result.StatusDetails)
		assert.Equal(t, *details(testkube.StatusDetailsTypeInitFailure, testkube.StopReasonUnschedulable), *got.Result.StatusDetails)
	})

	t.Run("an execution without status details reads none", func(t *testing.T) {
		got, err := repo.Get(ctx, "passed-1")
		require.NoError(t, err)
		assert.Nil(t, got.Result.StatusDetails)
	})

	t.Run("an update replaces the status details", func(t *testing.T) {
		replaced := details(testkube.StatusDetailsTypeUserCancel, testkube.StopReasonForceCancel)
		require.NoError(t, repo.UpdateResult(ctx, "exec-1", &testkube.TestWorkflowResult{
			Status:        common.Ptr(testkube.CANCELED_TestWorkflowStatus),
			StatusDetails: replaced,
		}))

		got, err := repo.Get(ctx, "exec-1")
		require.NoError(t, err)
		require.NotNil(t, got.Result.StatusDetails)
		assert.Equal(t, *replaced, *got.Result.StatusDetails)
	})

	t.Run("the summary carries the status details", func(t *testing.T) {
		summaries, err := repo.GetExecutionsSummary(ctx, testworkflow.NewExecutionsFilter().WithName("init-1"))
		require.NoError(t, err)
		require.Len(t, summaries, 1)
		require.NotNil(t, summaries[0].Result.StatusDetails)
		assert.Equal(t, string(testkube.StatusDetailsTypeInitFailure), summaries[0].Result.StatusDetails.Type_)
	})

	t.Run("the strict finish of the runner stores the object", func(t *testing.T) {
		// FinishResultStrict is the path that the runner takes when it reports a finished execution,
		// so a gap here leaves every normal execution without the object.
		// The execution is its own, so the filter table below keeps the fixtures it expects.
		require.NoError(t, repo.Insert(ctx, testkube.TestWorkflowExecution{
			Id: "strict-1", Name: "strict-1", Namespace: "default", Number: 5,
			Workflow: &testkube.TestWorkflow{Name: "strict-1", Spec: &testkube.TestWorkflowSpec{}},
			Result:   &testkube.TestWorkflowResult{Status: common.Ptr(testkube.RUNNING_TestWorkflowStatus)},
		}))
		require.NoError(t, repo.Init(ctx, "strict-1", testworkflow.InitData{RunnerID: "runner-1"}))
		finished := details(testkube.StatusDetailsTypeExecutionFailure, testkube.StopReasonOOMKilled)
		updated, err := repo.FinishResultStrict(ctx, "strict-1", "runner-1", &testkube.TestWorkflowResult{
			Status:        common.Ptr(testkube.ABORTED_TestWorkflowStatus),
			FinishedAt:    time.Now(),
			StatusDetails: finished,
		})
		require.NoError(t, err)
		require.True(t, updated, "the strict finish must apply")

		got, err := repo.Get(ctx, "strict-1")
		require.NoError(t, err)
		require.NotNil(t, got.Result.StatusDetails, "the strict finish must store the object")
		assert.Equal(t, *finished, *got.Result.StatusDetails)
	})

	t.Run("the strict update of the runner stores the object", func(t *testing.T) {
		// UpdateResultStrict takes the same fix as FinishResultStrict, so it needs its own guard.
		// The two are separate queries, and a fix to one does not reach the other.
		require.NoError(t, repo.Insert(ctx, testkube.TestWorkflowExecution{
			Id: "strict-2", Name: "strict-2", Namespace: "default", Number: 6,
			Workflow: &testkube.TestWorkflow{Name: "strict-2", Spec: &testkube.TestWorkflowSpec{}},
			Result:   &testkube.TestWorkflowResult{Status: common.Ptr(testkube.RUNNING_TestWorkflowStatus)},
		}))
		require.NoError(t, repo.Init(ctx, "strict-2", testworkflow.InitData{RunnerID: "runner-2"}))
		running := details(testkube.StatusDetailsTypeExecutionFailure, testkube.StopReasonEvicted)
		updated, err := repo.UpdateResultStrict(ctx, "strict-2", "runner-2", &testkube.TestWorkflowResult{
			Status:        common.Ptr(testkube.RUNNING_TestWorkflowStatus),
			StatusDetails: running,
		})
		require.NoError(t, err)
		require.True(t, updated, "the strict update must apply")

		got, err := repo.Get(ctx, "strict-2")
		require.NoError(t, err)
		require.NotNil(t, got.Result.StatusDetails, "the strict update must store the object")
		assert.Equal(t, *running, *got.Result.StatusDetails)
	})

	t.Run("the metrics count a cancel by the system as a failure", func(t *testing.T) {
		require.NoError(t, repo.Insert(ctx, testkube.TestWorkflowExecution{
			Id: "metrics-1", Name: "metrics-1", Namespace: "default", Number: 7,
			Workflow: &testkube.TestWorkflow{Name: "metrics", Spec: &testkube.TestWorkflowSpec{}},
			Result: &testkube.TestWorkflowResult{
				Status:        common.Ptr(testkube.CANCELED_TestWorkflowStatus),
				StatusDetails: details(testkube.StatusDetailsTypeExecutionFailure, testkube.StopReasonSuperseded),
			},
		}))

		metrics, err := repo.GetTestWorkflowMetrics(ctx, "metrics", 10, 0)
		require.NoError(t, err)
		assert.Equal(t, int32(1), metrics.TotalExecutions)
		assert.Equal(t, int32(1), metrics.FailedExecutions)
	})

	t.Run("the count honours the type filter", func(t *testing.T) {
		// The list and the count must agree, or a filtered page shows a total of the whole list.
		// The count must agree with the list, so it reads both and compares them. That holds
		// whatever the subtests above leave in the database.
		filter := testworkflow.NewExecutionsFilter().WithStatusDetailsTypes("step-failure")
		listed, err := repo.GetExecutions(ctx, filter)
		require.NoError(t, err)
		count, err := repo.Count(ctx, filter)
		require.NoError(t, err)
		assert.Equal(t, int64(len(listed)), count)
		assert.NotZero(t, count, "the fixtures must hold at least one execution of this type")
	})

	filterTests := []struct {
		name    string
		types   string
		wantIDs []string
	}{
		{name: "one type", types: "init-failure", wantIDs: []string{"init-1"}},
		{name: "two types", types: "init-failure,step-failure", wantIDs: []string{"init-1", "step-1"}},
		{name: "the type of the updated execution", types: "user-cancel", wantIDs: []string{"exec-1"}},
		{name: "a type that no execution carries", types: "unknown", wantIDs: []string{}},
	}
	for _, tt := range filterTests {
		t.Run("filters by "+tt.name, func(t *testing.T) {
			got, err := repo.GetExecutions(ctx, testworkflow.NewExecutionsFilter().WithStatusDetailsTypes(tt.types))
			require.NoError(t, err)

			ids := make([]string, 0, len(got))
			for _, e := range got {
				ids = append(ids, e.Id)
			}
			sort.Strings(ids)
			assert.Equal(t, tt.wantIDs, ids)
		})
	}
}

func TestPostgresRepositorySignature_Integration(t *testing.T) {
	test.IntegrationTest(t)
	testDB, cleanup := testpostgres.PreparePostgresTestDatabase(t, "repo_signature")
	t.Cleanup(cleanup)

	ctx := context.Background()
	repo := NewPostgresRepository(testDB.Pool, WithOrganizationID("test-org"), WithEnvironmentID("test-env"))
	signature := []testkube.TestWorkflowSignature{
		{Ref: "rgroup", Id: "build", Name: "Build", Children: []testkube.TestWorkflowSignature{
			{Ref: "rshell", Id: "build", Category: "Run shell command"},
			{Ref: "rartifacts", Id: "build_upload_artifacts", Category: "Upload artifacts", Optional: true},
		}},
		{Ref: "rold", Name: "A step from a runner that sends no id"},
		{Ref: "rlong", Id: strings.Repeat("a", 300), Name: "A step with an explicit id that is longer than a name column"},
	}
	require.NoError(t, repo.Insert(ctx, testkube.TestWorkflowExecution{
		Id:        "exec-1",
		Name:      "exec-1",
		Namespace: "default",
		Number:    1,
		Workflow:  &testkube.TestWorkflow{Name: "exec-1", Spec: &testkube.TestWorkflowSpec{}},
		Signature: signature,
		Result:    &testkube.TestWorkflowResult{Status: common.Ptr(testkube.QUEUED_TestWorkflowStatus)},
	}))

	got, err := repo.Get(ctx, "exec-1")

	require.NoError(t, err)
	assert.Equal(t, signature, got.Signature)
}

func TestPostgresRepository_PrefersIDMatch_Integration(t *testing.T) {
	test.IntegrationTest(t)
	testDB, cleanup := testpostgres.PreparePostgresTestDatabase(t, "repo_get_prefers_id")
	t.Cleanup(cleanup)

	ctx := context.Background()
	orgID := "id-first-org"
	envID := "id-first-env"
	repo := NewPostgresRepository(testDB.Pool, WithOrganizationID(orgID), WithEnvironmentID(envID))

	const (
		workflow = "wf-id-first"
		runner   = "runner-id-first"
		targetID = "exec-target"
		otherID  = "exec-other"
	)
	insertExec := func(t *testing.T, id, name string) {
		t.Helper()
		_, err := testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflow_executions
			(id, organization_id, environment_id, name, namespace, number, runner_id, scheduled_at, created_at, updated_at)
			VALUES ($1, $2, $3, $4, 'default', 1, $5, NOW(), NOW(), NOW())
		`, id, orgID, envID, name, runner)
		require.NoError(t, err)

		_, err = testDB.Pool.Exec(ctx, `
			INSERT INTO test_workflows (execution_id, workflow_type, name, namespace, created, updated)
			VALUES ($1, 'workflow', $2, 'default', NOW(), NOW())
		`, id, workflow)
		require.NoError(t, err)
	}

	// The execution whose name is equal to the target ID goes in first, so a scan without an order returns it first.
	insertExec(t, otherID, targetID)
	insertExec(t, targetID, "target-name")

	read := func(get func() (testkube.TestWorkflowExecution, error)) func() ([]string, error) {
		return func() ([]string, error) {
			got, err := get()
			return []string{got.Id}, err
		}
	}
	// update sets tags that only this case uses and returns the IDs of the executions that got them.
	update := func(key, value string) func() ([]string, error) {
		return func() ([]string, error) {
			tags := map[string]string{"by": value}
			if err := repo.UpdateTags(ctx, key, tags); err != nil {
				return nil, err
			}
			rows, err := testDB.Pool.Query(ctx, `SELECT id FROM test_workflow_executions WHERE tags = $1`, tags)
			if err != nil {
				return nil, err
			}
			return pgx.CollectRows(rows, pgx.RowTo[string])
		}
	}
	tests := map[string]struct {
		call func() ([]string, error)
	}{
		"Get returns the execution with the ID when a different execution has that ID as its name": {
			call: read(func() (testkube.TestWorkflowExecution, error) { return repo.Get(ctx, targetID) }),
		},
		"GetByNameAndTestWorkflow returns the execution with the ID when a different execution has that ID as its name": {
			call: read(func() (testkube.TestWorkflowExecution, error) {
				return repo.GetByNameAndTestWorkflow(ctx, targetID, workflow)
			}),
		},
		"GetWithRunner returns the execution with the ID when a different execution has that ID as its name": {
			call: read(func() (testkube.TestWorkflowExecution, error) { return repo.GetWithRunner(ctx, targetID, runner) }),
		},
		"Get returns the execution by name when no execution has that ID": {
			call: read(func() (testkube.TestWorkflowExecution, error) { return repo.Get(ctx, "target-name") }),
		},
		"UpdateTags by ID changes only the execution with the ID when a different execution has that ID as its name": {
			call: update(targetID, "id"),
		},
		"UpdateTags by name changes the execution with that name when no execution has that ID": {
			call: update("target-name", "name"),
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := tt.call()
			require.NoError(t, err)
			assert.Equal(t, []string{targetID}, got)
		})
	}
}
