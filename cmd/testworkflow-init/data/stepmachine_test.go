package data

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/cmd/testworkflow-init/constants"
	"github.com/kubeshop/testkube/pkg/expressions"
)

func setupTestState(steps map[string]*StepData, currentRef string) {
	ClearState()
	state := GetState()
	state.CurrentRef = currentRef
	for ref, step := range steps {
		step.Ref = ref
		state.Steps[ref] = step
	}
}

func resolveStepExpr(t *testing.T, expr string) (string, bool) {
	t.Helper()
	compiled, err := expressions.CompileAndResolve(expr, StepMachine)
	require.NoError(t, err)
	if compiled.Static() == nil {
		return "", false
	}
	val, _ := compiled.Static().StringValue()
	return val, true
}

func TestStepMachine_Results(t *testing.T) {
	tests := map[string]struct {
		steps      map[string]*StepData
		currentRef string
		expr       string
		wantVal    string
		wantOk     bool
	}{
		"step.results resolves to current step dir": {
			steps:      map[string]*StepData{"ref1": {Id: "build"}},
			currentRef: "ref1",
			expr:       "step.results",
			wantVal:    "/data/.steps/build",
			wantOk:     true,
		},
		"step.results in a part of a step is the directory of the step": {
			steps:      map[string]*StepData{"group": {Id: "build"}, "upload": {Step: "build"}},
			currentRef: "upload",
			expr:       "step.results",
			wantVal:    "/data/.steps/build",
			wantOk:     true,
		},
		"step.results returns nothing without id": {
			steps:      map[string]*StepData{"ref1": {}},
			currentRef: "ref1",
			expr:       "step.results",
			wantOk:     false,
		},
		"step.<id>.results resolves to named step dir": {
			steps:      map[string]*StepData{"ref1": {Id: "build"}, "ref2": {Id: "test"}},
			currentRef: "ref2",
			expr:       "step.build.results",
			wantVal:    "/data/.steps/build",
			wantOk:     true,
		},
		"step.<id>.results returns nothing for unknown id": {
			steps:      map[string]*StepData{"ref1": {Id: "build"}},
			currentRef: "ref1",
			expr:       "step.unknown.results",
			wantOk:     false,
		},
		"unrelated expression not handled": {
			steps:      map[string]*StepData{"ref1": {Id: "build"}},
			currentRef: "ref1",
			expr:       "other.thing",
			wantOk:     false,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			setupTestState(tc.steps, tc.currentRef)
			val, ok := resolveStepExpr(t, tc.expr)
			assert.Equal(t, tc.wantOk, ok)
			if tc.wantOk {
				assert.Equal(t, tc.wantVal, val)
			}
		})
	}
}

func TestStepMachine_Outputs(t *testing.T) {
	tests := map[string]struct {
		outputs map[string]map[string]string // stepId -> key -> value
		expr    string
		wantVal string
		wantOk  bool
	}{
		"resolves stored output": {
			outputs: map[string]map[string]string{"auth": {"token": "abc123"}},
			expr:    "step.auth.outputs.token",
			wantVal: "abc123",
			wantOk:  true,
		},
		"returns nothing for missing output": {
			outputs: nil,
			expr:    "step.auth.outputs.token",
			wantOk:  false,
		},
		"isolated between steps": {
			outputs: map[string]map[string]string{"step_a": {"token": "aaa"}, "step_b": {"token": "bbb"}},
			expr:    "step.step_a.outputs.token",
			wantVal: "aaa",
			wantOk:  true,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			setupTestState(map[string]*StepData{
				"ref1": {Id: "auth"},
				"ref2": {Id: "step_a"},
				"ref3": {Id: "step_b"},
			}, "ref1")
			for stepId, outputs := range tc.outputs {
				for k, v := range outputs {
					GetState().SetStepOutput(stepId, k, v)
				}
			}
			val, ok := resolveStepExpr(t, tc.expr)
			assert.Equal(t, tc.wantOk, ok)
			if tc.wantOk {
				assert.Equal(t, tc.wantVal, val)
			}
		})
	}
}

func TestStepMachine_Agent(t *testing.T) {
	tests := map[string]struct {
		answer  bool // whether the step has a file with the answer
		expr    string
		wantVal string
		wantOk  bool
	}{
		"resolves the path of the file with the answer": {
			answer:  true,
			expr:    "step.gate.agent.responseFile",
			wantVal: "<results>/gate/response.md",
			wantOk:  true,
		},
		"returns no path for a turn that gave no answer": {
			expr:   "step.gate.agent.responseFile",
			wantOk: false,
		},
		"returns nothing for another agent key, such as the session that the step does not keep": {
			answer: true,
			expr:   "step.gate.agent.session",
			wantOk: false,
		},
		"returns nothing for a step that does not exist": {
			answer: true,
			expr:   "step.other.agent.responseFile",
			wantOk: false,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			setupTestState(map[string]*StepData{"ref1": {Id: "gate"}}, "ref1")
			base := GetStepResultsBase()
			SetStepResultsBase(t.TempDir())
			t.Cleanup(func() { SetStepResultsBase(base) })
			if tc.answer {
				for _, id := range []string{"gate", "other"} {
					require.NoError(t, os.MkdirAll(StepResultsDir(id), 0o755))
					require.NoError(t, os.WriteFile(filepath.Join(StepResultsDir(id), constants.StepAgentResponseName), []byte("go"), 0o644))
				}
			}
			val, ok := resolveStepExpr(t, tc.expr)
			assert.Equal(t, tc.wantOk, ok)
			if tc.wantOk {
				assert.Equal(t, strings.ReplaceAll(tc.wantVal, "<results>", GetStepResultsBase()), val)
			}
		})
	}
}

func TestStepMachine_StatusAndExitCode(t *testing.T) {
	passed := constants.StepStatusPassed
	failed := constants.StepStatusFailed
	skipped := constants.StepStatusSkipped
	startedAt := time.Now()
	later, latest := startedAt.Add(time.Second), startedAt.Add(time.Minute)

	tests := map[string]struct {
		steps   map[string]*StepData
		expr    string
		wantVal string
		wantOk  bool
	}{
		"resolves the status of a step that ran": {
			steps:   map[string]*StepData{"ref1": {Id: "build", Status: &failed, ExitCode: 3, StartedAt: &startedAt}},
			expr:    "step.build.status",
			wantVal: "failed",
			wantOk:  true,
		},
		"resolves the exit code of a step that ran": {
			steps:   map[string]*StepData{"ref1": {Id: "build", Status: &failed, ExitCode: 3, StartedAt: &startedAt}},
			expr:    "step.build.exitCode",
			wantVal: "3",
			wantOk:  true,
		},
		"resolves the exit code of a step that passed": {
			steps:   map[string]*StepData{"ref1": {Id: "build", Status: &passed, StartedAt: &startedAt}},
			expr:    "step.build.exitCode",
			wantVal: "0",
			wantOk:  true,
		},
		"returns nothing for a step that did not run": {
			steps:  map[string]*StepData{"ref1": {Id: "build"}},
			expr:   "step.build.exitCode",
			wantOk: false,
		},
		"returns nothing for an unknown step": {
			steps:  map[string]*StepData{"ref1": {Id: "build", Status: &failed, StartedAt: &startedAt}},
			expr:   "step.other.status",
			wantOk: false,
		},
		"resolves the status of a step that a condition skipped": {
			steps:   map[string]*StepData{"ref1": {Id: "build", Status: &skipped}},
			expr:    "step.build.status",
			wantVal: "skipped",
			wantOk:  true,
		},
		"returns nothing for the exit code of a step that a condition skipped": {
			steps:  map[string]*StepData{"ref1": {Id: "build", Status: &skipped}},
			expr:   "step.build.exitCode",
			wantOk: false,
		},
		"resolves the status of the step, and not of one of its parts": {
			steps: map[string]*StepData{
				"group": {Id: "build", Status: &passed, StartedAt: &startedAt},
				"shell": {Step: "build", Status: &failed, ExitCode: 3, StartedAt: &startedAt},
			},
			expr:    "step.build.status",
			wantVal: "passed",
			wantOk:  true,
		},
		"resolves the exit code of a step to the exit code of its first part that failed": {
			steps: map[string]*StepData{
				"group":  {Id: "build", Status: &failed, StartedAt: &startedAt},
				"delay":  {Step: "build", Status: &passed, StartedAt: &startedAt},
				"shell":  {Step: "build", Status: &failed, ExitCode: 3, StartedAt: &later},
				"upload": {Step: "build", Status: &failed, ExitCode: 1, StartedAt: &latest},
				"nested": {Id: "inner", Status: &failed, ExitCode: 4, StartedAt: &startedAt},
			},
			expr:    "step.build.exitCode",
			wantVal: "3",
			wantOk:  true,
		},
		"resolves the exit code of a step with parts that passed to 0": {
			steps: map[string]*StepData{
				"group": {Id: "build", Status: &passed, StartedAt: &startedAt},
				"shell": {Step: "build", Status: &passed, StartedAt: &later},
			},
			expr:    "step.build.exitCode",
			wantVal: "0",
			wantOk:  true,
		},
		"returns nothing for the old id of a part": {
			steps: map[string]*StepData{
				"group": {Id: "build", Status: &failed, StartedAt: &startedAt},
				"shell": {Step: "build", Status: &failed, ExitCode: 3, StartedAt: &later},
			},
			expr:   "step.build_run_shell_command.status",
			wantOk: false,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			setupTestState(tc.steps, "ref1")

			val, ok := resolveStepExpr(t, tc.expr)
			assert.Equal(t, tc.wantOk, ok)
			if tc.wantOk {
				assert.Equal(t, tc.wantVal, val)
			}
		})
	}
}

func TestStepMachine_TemplateExpression(t *testing.T) {
	setupTestState(map[string]*StepData{"ref1": {Id: "auth"}}, "ref1")
	GetState().SetStepOutput("auth", "token", "mytoken")

	compiled, err := expressions.CompileAndResolveTemplate(
		"curl -H \"Auth: {{ step.auth.outputs.token }}\" https://api",
		StepMachine,
	)
	assert.NoError(t, err)
	val, _ := compiled.Static().StringValue()
	assert.Equal(t, "curl -H \"Auth: mytoken\" https://api", val)
}

func TestScanStepOutputs(t *testing.T) {
	t.Run("scans files and trims whitespace", func(t *testing.T) {
		dir := t.TempDir()
		setupTestState(map[string]*StepData{"ref1": {Id: "auth"}}, "ref1")

		require.NoError(t, os.WriteFile(filepath.Join(dir, "token"), []byte("abc123\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "count"), []byte("42"), 0644))

		values, err := scanStepOutputsFrom(dir, "auth")
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"token": "abc123", "count": "42"}, values)

		val, ok := resolveStepExpr(t, "step.auth.outputs.token")
		assert.True(t, ok)
		assert.Equal(t, "abc123", val)

		val, ok = resolveStepExpr(t, "step.auth.outputs.count")
		assert.True(t, ok)
		assert.Equal(t, "42", val)
	})

	t.Run("skips hidden files", func(t *testing.T) {
		dir := t.TempDir()
		setupTestState(map[string]*StepData{"ref1": {Id: "auth"}}, "ref1")

		require.NoError(t, os.WriteFile(filepath.Join(dir, ".hidden"), []byte("secret"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "visible"), []byte("ok"), 0644))

		_, err := scanStepOutputsFrom(dir, "auth")
		require.NoError(t, err)

		val, ok := resolveStepExpr(t, "step.auth.outputs.visible")
		assert.True(t, ok)
		assert.Equal(t, "ok", val)
	})

	t.Run("skips oversized files", func(t *testing.T) {
		dir := t.TempDir()
		setupTestState(map[string]*StepData{"ref1": {Id: "auth"}}, "ref1")

		require.NoError(t, os.WriteFile(filepath.Join(dir, "big"), []byte(strings.Repeat("x", MaxOutputSize+1)), 0644))

		_, err := scanStepOutputsFrom(dir, "auth")
		require.NoError(t, err)

		_, ok := resolveStepExpr(t, "step.auth.outputs.big")
		assert.False(t, ok)
	})

	t.Run("noop for empty id or missing dir", func(t *testing.T) {
		values, err := scanStepOutputsFrom("/nonexistent", "")
		assert.NoError(t, err)
		assert.Nil(t, values)

		values, err = scanStepOutputsFrom("/nonexistent", "build")
		assert.NoError(t, err)
		assert.Nil(t, values)
	})
}

func TestPartitionSensitiveOutputs(t *testing.T) {
	t.Run("withholds values holding a sensitive word", func(t *testing.T) {
		values := map[string]string{
			"token":    "Bearer s3cr3t-value",
			"count":    "42",
			"endpoint": "https://api.example.com",
		}

		publishable, withheld := PartitionSensitiveOutputs(values, []string{"s3cr3t-value"})
		assert.Equal(t, map[string]string{"count": "42", "endpoint": "https://api.example.com"}, publishable)
		assert.Equal(t, []string{"token"}, withheld,
			"the whole value is withheld, because publishing it obfuscated would corrupt it")
	})

	t.Run("publishes everything when nothing is sensitive", func(t *testing.T) {
		values := map[string]string{"count": "42"}

		publishable, withheld := PartitionSensitiveOutputs(values, []string{"unrelated"})
		assert.Equal(t, values, publishable)
		assert.Empty(t, withheld)
	})

	t.Run("ignores empty sensitive words", func(t *testing.T) {
		// An empty word matches every string, which would withhold everything.
		publishable, withheld := PartitionSensitiveOutputs(map[string]string{"count": "42"}, []string{""})
		assert.Equal(t, map[string]string{"count": "42"}, publishable)
		assert.Empty(t, withheld)
	})

	t.Run("reports withheld names in a stable order", func(t *testing.T) {
		values := map[string]string{"b": "secret", "a": "secret", "c": "fine"}

		publishable, withheld := PartitionSensitiveOutputs(values, []string{"secret"})
		assert.Equal(t, map[string]string{"c": "fine"}, publishable)
		assert.Equal(t, []string{"a", "b"}, withheld)
	})
}

func TestStepResultsDir(t *testing.T) {
	assert.Equal(t, "/data/.steps/build", StepResultsDir("build"))
	assert.Equal(t, "/data/.steps/run_tests", StepResultsDir("run_tests"))
}
