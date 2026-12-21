package formatters

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// executionWithWorkflows is an execution record whose stored step runs storedShell and whose
// resolved step runs resolvedShell. An empty resolvedShell leaves the resolved definition out.
func executionWithWorkflows(name, workflowName, storedShell, resolvedShell string) string {
	resolved := ""
	if resolvedShell != "" {
		resolved = fmt.Sprintf(`,"resolvedWorkflow":{"name":%q,"spec":{"steps":[{"name":"run","shell":%q}]}}`, workflowName, resolvedShell)
	}
	return fmt.Sprintf(`{"id":"id-%s","name":%q,"workflow":{"name":%q,"created":"2026-01-02T03:04:05Z","updated":"2026-01-02T03:04:05Z",
		"status":{"health":{"passRate":0.5}},"spec":{"steps":[{"name":"run","shell":%q}]}}%s}`,
		name, name, workflowName, storedShell, resolved)
}

// The stored definition is the default, and comes without the per-run status and timestamps.
func TestFormatExecutionWorkflow_StoredByDefault(t *testing.T) {
	got, err := FormatExecutionWorkflow(executionWithWorkflows("api-tests-12", "api-tests", "echo stored", "echo resolved"), false)
	require.NoError(t, err)

	assert.Contains(t, got, `Execution "api-tests-12" (id-api-tests-12)`)
	assert.Contains(t, got, "kind: TestWorkflow")
	assert.Contains(t, got, "name: api-tests")
	assert.Contains(t, got, "echo stored")
	assert.NotContains(t, got, "echo resolved")
	assert.NotContains(t, got, "status")
	assert.NotContains(t, got, "2026-01-02")
}

func TestFormatExecutionWorkflow_Resolved(t *testing.T) {
	got, err := FormatExecutionWorkflow(executionWithWorkflows("api-tests-12", "api-tests", "echo stored", "echo resolved"), true)
	require.NoError(t, err)

	assert.Contains(t, got, "echo resolved")
	assert.NotContains(t, got, "echo stored")
}

// An older execution has no resolved definition; the error says how to get the stored one.
func TestFormatExecutionWorkflow_MissingResolved(t *testing.T) {
	_, err := FormatExecutionWorkflow(executionWithWorkflows("api-tests-12", "api-tests", "echo stored", ""), true)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "without resolved")
}

func TestFormatExecutionWorkflowDiff(t *testing.T) {
	passed := executionWithWorkflows("api-tests-12", "api-tests", "echo one", "echo one")
	failed := executionWithWorkflows("api-tests-13", "api-tests", "echo two", "echo one")

	t.Run("shows what changed between two executions", func(t *testing.T) {
		got, err := FormatExecutionWorkflowDiff(passed, failed, false)
		require.NoError(t, err)

		assert.Contains(t, got, "--- api-tests-12 (id-api-tests-12)")
		assert.Contains(t, got, "+++ api-tests-13 (id-api-tests-13)")
		assert.Regexp(t, `(?m)^-.*echo one$`, got)
		assert.Regexp(t, `(?m)^\+.*echo two$`, got)
		assert.NotContains(t, got, "different Test Workflows")
	})

	t.Run("says so when nothing changed", func(t *testing.T) {
		got, err := FormatExecutionWorkflowDiff(passed, failed, true)
		require.NoError(t, err)

		assert.Contains(t, got, "ran the same Test Workflow definition")
	})

	t.Run("names both Test Workflows when they differ", func(t *testing.T) {
		other := executionWithWorkflows("smoke-3", "smoke", "echo one", "echo one")

		got, err := FormatExecutionWorkflowDiff(passed, other, false)
		require.NoError(t, err)

		assert.Contains(t, got, `different Test Workflows, "api-tests" and "smoke"`)
	})

	t.Run("fails when one execution has no resolved definition", func(t *testing.T) {
		_, err := FormatExecutionWorkflowDiff(passed, executionWithWorkflows("api-tests-9", "api-tests", "echo one", ""), true)

		require.Error(t, err)
		assert.Contains(t, err.Error(), `"api-tests-9"`)
	})
}
