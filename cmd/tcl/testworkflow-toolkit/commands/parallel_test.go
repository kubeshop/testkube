// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
// 	https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package commands

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/cmd/tcl/testworkflow-toolkit/spawn"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/artifacts"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/env/config"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/transfer"
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/expressions"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
)

// MockRegistry is a simple in-memory implementation of a worker registry for testing
type MockRegistry struct {
	workers map[int64]*MockWorker
	count   int64
	mu      sync.Mutex
}

type MockWorker struct {
	status  *testkube.TestWorkflowStatus
	address string
}

func NewMockRegistry() *MockRegistry {
	return &MockRegistry{
		workers: make(map[int64]*MockWorker),
	}
}

func (r *MockRegistry) SetStatus(index int64, status *testkube.TestWorkflowStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.workers[index]; !exists {
		r.workers[index] = &MockWorker{}
		r.count++
	}
	r.workers[index].status = status
}

func (r *MockRegistry) SetAddress(index int64, address string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.workers[index]; !exists {
		r.workers[index] = &MockWorker{}
		r.count++
	}
	r.workers[index].address = address
}

func (r *MockRegistry) Count() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.count
}

func (r *MockRegistry) AllPaused() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.count == 0 {
		return false
	}
	for _, w := range r.workers {
		if w.status == nil || *w.status != testkube.PAUSED_TestWorkflowStatus {
			return false
		}
	}
	return true
}

func (r *MockRegistry) Destroy(index int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.workers[index]; exists {
		delete(r.workers, index)
		r.count--
	}
}

func (r *MockRegistry) Indexes() []int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	indexes := make([]int64, 0, len(r.workers))
	for idx := range r.workers {
		indexes = append(indexes, idx)
	}
	return indexes
}

func TestParallelSpecParsing(t *testing.T) {
	parser := &ParallelSpecParser{}

	t.Run("input-formats", func(t *testing.T) {
		validSpec := &testworkflowsv1.StepParallel{
			StepOperations: testworkflowsv1.StepOperations{
				Shell: `echo "test"`,
			},
		}
		jsonBytes, _ := json.Marshal(validSpec)
		base64Encoded := base64.StdEncoding.EncodeToString(jsonBytes)

		testCases := []struct {
			name        string
			args        []string
			shouldError bool
			validate    func(t *testing.T, result *testworkflowsv1.StepParallel)
		}{
			{
				name:        "parses raw JSON",
				args:        []string{string(jsonBytes)},
				shouldError: false,
				validate: func(t *testing.T, result *testworkflowsv1.StepParallel) {
					assert.Equal(t, validSpec.Shell, result.Shell)
				},
			},
			{
				name:        "parses base64 encoded JSON",
				args:        []string{"--base64", base64Encoded},
				shouldError: false,
				validate: func(t *testing.T, result *testworkflowsv1.StepParallel) {
					assert.Equal(t, validSpec.Shell, result.Shell)
				},
			},
			{
				name:        "handles escaped quotes in JSON",
				args:        []string{`{"shell":"echo \"test\""}`},
				shouldError: false,
				validate: func(t *testing.T, result *testworkflowsv1.StepParallel) {
					assert.Equal(t, `echo "test"`, result.Shell)
				},
			},
			{
				name:        "rejects invalid base64",
				args:        []string{"--base64", "not-valid-base64!@#"},
				shouldError: true,
			},
			{
				name:        "rejects invalid JSON",
				args:        []string{"{invalid json}"},
				shouldError: true,
			},
			{
				name:        "rejects empty args",
				args:        []string{},
				shouldError: true,
			},
		}

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				// Extract base64 flag from args if present
				base64Encoded := len(tc.args) >= 2 && tc.args[0] == "--base64"
				specContent := ""
				if base64Encoded && len(tc.args) > 1 {
					specContent = tc.args[1]
				} else if len(tc.args) > 0 {
					specContent = tc.args[0]
				}
				result, err := parser.ParseSpec(specContent, base64Encoded)

				if tc.shouldError {
					assert.Error(t, err)
				} else {
					require.NoError(t, err)
					if tc.validate != nil {
						tc.validate(t, result)
					}
				}
			})
		}
	})

	t.Run("spec-normalization", func(t *testing.T) {
		testCases := []struct {
			name     string
			input    func() *testworkflowsv1.StepParallel
			validate func(t *testing.T, spec *testworkflowsv1.StepParallel)
		}{
			{
				name: "injects short syntax as first step",
				input: func() *testworkflowsv1.StepParallel {
					return &testworkflowsv1.StepParallel{
						StepOperations: testworkflowsv1.StepOperations{
							Shell: `echo "inline"`,
						},
						Steps: []testworkflowsv1.Step{
							{StepOperations: testworkflowsv1.StepOperations{Shell: `echo "step"`}},
						},
					}
				},
				validate: func(t *testing.T, spec *testworkflowsv1.StepParallel) {
					require.Len(t, spec.Steps, 2)
					assert.Equal(t, `echo "inline"`, spec.Steps[0].Shell)
					assert.Equal(t, `echo "step"`, spec.Steps[1].Shell)
					assert.Empty(t, spec.Shell) // Should be cleared
				},
			},
			{
				name: "adds default service account",
				input: func() *testworkflowsv1.StepParallel {
					return &testworkflowsv1.StepParallel{}
				},
				validate: func(t *testing.T, spec *testworkflowsv1.StepParallel) {
					require.NotNil(t, spec.Pod)
					assert.Equal(t, "{{internal.serviceaccount.default}}", spec.Pod.ServiceAccountName)
				},
			},
			{
				name: "preserves StepExecuteStrategy",
				input: func() *testworkflowsv1.StepParallel {
					return &testworkflowsv1.StepParallel{
						StepExecuteStrategy: testworkflowsv1.StepExecuteStrategy{
							Count:    testworkflowsv1.NewConfigValue("5"),
							MaxCount: testworkflowsv1.NewConfigValue("10"),
							Matrix: map[string]testworkflowsv1.DynamicList{
								"version": {Static: []any{"1", "2"}},
							},
						},
					}
				},
				validate: func(t *testing.T, spec *testworkflowsv1.StepParallel) {
					require.NotNil(t, spec.Count)
					require.NotNil(t, spec.MaxCount)
					assert.Equal(t, "5", spec.Count.String())
					assert.Equal(t, "10", spec.MaxCount.String())
					assert.Contains(t, spec.Matrix, "version")
				},
			},
		}

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				spec := tc.input()
				parser.NormalizeParallelSpec(spec)
				tc.validate(t, spec)
			})
		}
	})
}

func TestWorkerOrchestration(t *testing.T) {
	t.Run("orchestrator-lifecycle", func(t *testing.T) {
		registry := NewMockRegistry()
		updates := make(chan Update, 10)
		cfg := &config.ConfigV2{}
		orchestrator := NewResumeOrchestrator(registry, updates, []string{"ns1"}, []string{"worker-1"}, cfg)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})

		go func() {
			orchestrator.Start(ctx)
			close(done)
		}()

		// Send status update
		status := testkube.RUNNING_TestWorkflowStatus
		updates <- Update{
			index:  0,
			result: &testkube.TestWorkflowResult{Status: &status},
		}

		// Wait for processing
		require.Eventually(t, func() bool {
			return registry.Count() == 1
		}, 100*time.Millisecond, 5*time.Millisecond)

		// Test cleanup on done
		updates <- Update{index: 0, done: true}
		require.Eventually(t, func() bool {
			return registry.Count() == 0
		}, 100*time.Millisecond, 5*time.Millisecond)

		// Test graceful shutdown
		cancel()
		select {
		case <-done:
			// Success
		case <-time.After(100 * time.Millisecond):
			t.Fatal("orchestrator did not shut down gracefully")
		}
	})
}

func TestTransferServer(t *testing.T) {
	t.Run("server-lifecycle", func(t *testing.T) {
		// Test empty server doesn't start
		server := transfer.NewServer("/tmp", "127.0.0.1", 0)
		err := StartTransferServer(server)
		assert.NoError(t, err, "Empty server should not start")

		// Test server with files
		tmpDir := t.TempDir()
		testFile := fmt.Sprintf("%s/test.txt", tmpDir)
		err = os.WriteFile(testFile, []byte("test content"), 0644)
		require.NoError(t, err)

		server = transfer.NewServer(tmpDir, "127.0.0.1", 0)
		_, err = server.Include("/test/dir", []string{"test.txt"})
		require.NoError(t, err)

		err = StartTransferServer(server)
		assert.NoError(t, err)
		assert.Greater(t, server.Count(), 0)
	})

	t.Run("file-operations", func(t *testing.T) {
		tmpDir := t.TempDir()

		// Create test file
		testFile := fmt.Sprintf("%s/test.txt", tmpDir)
		err := os.WriteFile(testFile, []byte("test content"), 0644)
		require.NoError(t, err)

		server := transfer.NewServer(tmpDir, "127.0.0.1", 58901)

		// Test download
		entry, err := server.Include("/test/dir", []string{"test.txt"})
		require.NoError(t, err)

		err = StartTransferServer(server)
		require.NoError(t, err)

		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, entry.Url, nil)
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()

		assert.Equal(t, http.StatusOK, resp.StatusCode)
		body, _ := io.ReadAll(resp.Body)
		assert.NotEmpty(t, body)
	})

	t.Run("error-handling", func(t *testing.T) {
		// Test invalid port
		server := transfer.NewServer("/tmp", "127.0.0.1", -1)
		server.Include("/test", []string{"dummy.txt"})

		err := StartTransferServer(server)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "failed to start transfer server")
	})
}

func TestParallelExecution(t *testing.T) {
	cfg := config.NewConfigV2ForTest(testworkflowconfig.InternalConfig{
		Resource:     testworkflowconfig.ResourceConfig{Id: "test", RootId: "/tmp", FsPrefix: "test"},
		Workflow:     testworkflowconfig.WorkflowConfig{Name: "test"},
		Execution:    testworkflowconfig.ExecutionConfig{Id: "test", OrganizationId: "test", EnvironmentId: "test"},
		ControlPlane: testworkflowconfig.ControlPlaneConfig{DashboardUrl: "http://localhost:8088"},
		Worker:       testworkflowconfig.WorkerConfig{Namespace: "test", Connection: testworkflowconfig.WorkerConnectionConfig{Url: "http://localhost:8088"}},
	})

	// Create NoOp storage for tests
	storage, err := artifacts.InternalStorageWithProvider(&artifacts.NoOpStorageProvider{}, cfg)
	require.NoError(t, err)

	t.Run("execution-flow", func(t *testing.T) {
		testCases := []struct {
			name          string
			args          []string
			shouldError   bool
			errorContains string
		}{
			{
				name:          "invalid spec",
				args:          []string{"{invalid json}"},
				shouldError:   true,
				errorContains: "parsing parallel spec",
			},
			{
				name: "zero workers",
				args: func() []string {
					spec := &testworkflowsv1.StepParallel{
						StepExecuteStrategy: testworkflowsv1.StepExecuteStrategy{
							Count: testworkflowsv1.NewConfigValue("0"),
						},
					}
					jsonBytes, _ := json.Marshal(spec)
					return []string{string(jsonBytes)}
				}(),
				shouldError: false, // Current behavior - succeeds with no work
			},
		}

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				ctx := context.Background()

				specContent := ""
				if len(tc.args) > 0 {
					specContent = tc.args[0]
				}
				opts := &ParallelOptions{Storage: storage}
				err := RunParallelWithOptions(ctx, specContent, cfg, false, opts)

				if tc.shouldError {
					assert.Error(t, err)
					if tc.errorContains != "" {
						assert.Contains(t, err.Error(), tc.errorContains)
					}
				} else {
					assert.NoError(t, err)
				}
			})
		}
	})

	t.Run("backwards-compatibility", func(t *testing.T) {
		// Test both raw JSON and base64 work
		spec := &testworkflowsv1.StepParallel{
			StepExecuteStrategy: testworkflowsv1.StepExecuteStrategy{
				Count: testworkflowsv1.NewConfigValue("0"),
			},
		}
		jsonBytes, _ := json.Marshal(spec)

		opts := &ParallelOptions{Storage: storage}

		// Raw JSON
		err = RunParallelWithOptions(context.Background(), string(jsonBytes), cfg, false, opts)
		assert.NoError(t, err)

		// Base64
		encoded := base64.StdEncoding.EncodeToString(jsonBytes)
		err = RunParallelWithOptions(context.Background(), encoded, cfg, true, opts)
		assert.NoError(t, err)
	})
}

func TestFailFastSpecParsing(t *testing.T) {
	parser := &ParallelSpecParser{}

	tests := map[string]struct {
		spec      *testworkflowsv1.StepParallel
		base64    bool
		normalize bool
		execute   bool // if true, run RunParallelWithOptions
		expected  bool // expected failFast value
	}{
		"failFast defaults to false": {
			spec: &testworkflowsv1.StepParallel{
				StepExecuteStrategy: testworkflowsv1.StepExecuteStrategy{
					Count: testworkflowsv1.NewConfigValue("3"),
				},
			},
			expected: false,
		},
		"failFast true is parsed correctly": {
			spec: &testworkflowsv1.StepParallel{
				FailFast: true,
				StepExecuteStrategy: testworkflowsv1.StepExecuteStrategy{
					Count: testworkflowsv1.NewConfigValue("3"),
				},
			},
			expected: true,
		},
		"failFast survives base64 encoding": {
			spec: &testworkflowsv1.StepParallel{
				FailFast: true,
				StepExecuteStrategy: testworkflowsv1.StepExecuteStrategy{
					Count: testworkflowsv1.NewConfigValue("3"),
				},
			},
			base64:   true,
			expected: true,
		},
		"failFast preserved through normalization": {
			spec: &testworkflowsv1.StepParallel{
				FailFast: true,
				StepOperations: testworkflowsv1.StepOperations{
					Shell: `echo "test"`,
				},
			},
			normalize: true,
			expected:  true,
		},
		"failFast with zero workers succeeds": {
			spec: &testworkflowsv1.StepParallel{
				FailFast: true,
				StepExecuteStrategy: testworkflowsv1.StepExecuteStrategy{
					Count: testworkflowsv1.NewConfigValue("0"),
				},
			},
			execute:  true,
			expected: true,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if tc.normalize {
				spec := tc.spec.DeepCopy()
				parser.NormalizeParallelSpec(spec)
				assert.Equal(t, tc.expected, spec.FailFast)
				return
			}

			if tc.execute {
				cfg := config.NewConfigV2ForTest(testworkflowconfig.InternalConfig{
					Resource:     testworkflowconfig.ResourceConfig{Id: "test", RootId: "/tmp", FsPrefix: "test"},
					Workflow:     testworkflowconfig.WorkflowConfig{Name: "test"},
					Execution:    testworkflowconfig.ExecutionConfig{Id: "test", OrganizationId: "test", EnvironmentId: "test"},
					ControlPlane: testworkflowconfig.ControlPlaneConfig{DashboardUrl: "http://localhost:8088"},
					Worker:       testworkflowconfig.WorkerConfig{Namespace: "test", Connection: testworkflowconfig.WorkerConnectionConfig{Url: "http://localhost:8088"}},
				})
				storage, err := artifacts.InternalStorageWithProvider(&artifacts.NoOpStorageProvider{}, cfg)
				require.NoError(t, err)

				jsonBytes, _ := json.Marshal(tc.spec)
				opts := &ParallelOptions{Storage: storage}
				err = RunParallelWithOptions(context.Background(), string(jsonBytes), cfg, false, opts)
				assert.NoError(t, err)
				return
			}

			jsonBytes, _ := json.Marshal(tc.spec)
			specContent := string(jsonBytes)
			if tc.base64 {
				specContent = base64.StdEncoding.EncodeToString(jsonBytes)
			}
			result, err := parser.ParseSpec(specContent, tc.base64)
			require.NoError(t, err)
			assert.Equal(t, tc.expected, result.FailFast)
		})
	}
}

func TestWorkersFailedError(t *testing.T) {
	tests := []struct {
		name       string
		err        *WorkersFailedError
		want       string
		wantReason testkube.StopReason
	}{
		{
			name: "a worker killed for its memory names its cause and gives its code",
			err: &WorkersFailedError{Failed: 1, Total: 4, First: &WorkerFailure{
				Index: 1, Reason: testkube.StopReasonOOMKilled, Message: "the container exceeded its memory limit",
			}},
			want:       "1 of 4 workers failed. Worker 2: the container exceeded its memory limit.",
			wantReason: testkube.StopReasonOOMKilled,
		},
		{
			name: "a code without a type gives no code",
			err: &WorkersFailedError{Failed: 2, Total: 2, First: &WorkerFailure{
				Index: 0, Reason: "not-a-code", Message: "the worker failed",
			}},
			want: "2 of 2 workers failed. Worker 1: the worker failed.",
		},
		{
			name: "no worker with a cause names only the count",
			err:  &WorkersFailedError{Failed: 3, Total: 5},
			want: "3 of 5 workers failed.",
		},
		{
			name: "fail-fast stopped all the other workers",
			err: &WorkersFailedError{Failed: 1, Stopped: 3, Total: 4, First: &WorkerFailure{
				Index: 1, Reason: testkube.StopReasonExitCode, Message: `The step "Run" exited with code 1`,
			}},
			want:       `1 of 4 workers failed, and failFast stopped the other 3. Worker 2: The step "Run" exited with code 1.`,
			wantReason: testkube.StopReasonExitCode,
		},
		{
			name: "fail-fast stopped the one other worker",
			err:  &WorkersFailedError{Failed: 1, Stopped: 1, Total: 2},
			want: "1 of 2 workers failed, and failFast stopped the other worker.",
		},
		{
			name: "fail-fast stopped some workers after others passed",
			err:  &WorkersFailedError{Failed: 1, Stopped: 2, Total: 5},
			want: "1 of 5 workers failed, and failFast stopped 2 other workers.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.err.Error())
			assert.Equal(t, tt.wantReason, tt.err.Reason())
		})
	}
}

func TestWorkerFailure(t *testing.T) {
	tests := []struct {
		name   string
		result *testkube.TestWorkflowResult
		err    error
		want   WorkerFailure
	}{
		{
			name: "the message of the status details wins",
			result: &testkube.TestWorkflowResult{StatusDetails: &testkube.TestWorkflowStatusDetails{
				Reason: string(testkube.StopReasonProcessKilled), Message: "the test process was killed, possibly by an out-of-memory kill (signal: killed).",
			}},
			want: WorkerFailure{Index: 2, Reason: testkube.StopReasonProcessKilled, Message: "the test process was killed, possibly by an out-of-memory kill (signal: killed)."},
		},
		{
			name: "a code without a message gives the words of the code",
			result: &testkube.TestWorkflowResult{StatusDetails: &testkube.TestWorkflowStatusDetails{
				Reason: string(testkube.StopReasonOOMKilled),
			}},
			want: WorkerFailure{Index: 2, Reason: testkube.StopReasonOOMKilled, Message: "the container exceeded its memory limit"},
		},
		{
			name: "a worker without a result names its error",
			err:  errors.New("creating the job: forbidden"),
			want: WorkerFailure{Index: 2, Message: "creating the job: forbidden"},
		},
		{
			name:   "a worker without a cause gets the fallback words",
			result: &testkube.TestWorkflowResult{},
			want:   WorkerFailure{Index: 2, Message: "the worker failed"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, &tt.want, workerFailure(2, tt.result, tt.err))
		})
	}
}

func TestWorkerFailures(t *testing.T) {
	oom := &testkube.TestWorkflowResult{StatusDetails: &testkube.TestWorkflowStatusDetails{Reason: string(testkube.StopReasonOOMKilled), Message: "OOMKilled"}}
	failed := &testkube.TestWorkflowResult{StatusDetails: &testkube.TestWorkflowStatusDetails{Reason: string(testkube.StopReasonExitCode), Message: "The step \"Run\" exited with code 1."}}
	type report struct {
		index   int64
		passed  bool
		result  *testkube.TestWorkflowResult
		err     error
		stopped bool
	}
	tests := []struct {
		name     string
		total    int64
		failFast bool
		reports  []report
		want     *ParallelExecutionResult
	}{
		{
			name:  "the worker that reports first wins over a later worker",
			total: 2,
			reports: []report{
				{index: 0, result: oom},
				{index: 1, result: failed},
			},
			want: &ParallelExecutionResult{TotalWorkers: 2, FailedWorkers: 2, FirstFailure: &WorkerFailure{Index: 0, Reason: testkube.StopReasonOOMKilled, Message: "OOMKilled"}},
		},
		{
			name:     "fail-fast counts the stopped and the not started workers apart from the failed one",
			total:    4,
			failFast: true,
			reports: []report{
				{index: 1, result: failed, stopped: true},
				{index: 3, result: oom},
			},
			want: &ParallelExecutionResult{TotalWorkers: 4, FailedWorkers: 1, StoppedWorkers: 3, FirstFailure: &WorkerFailure{Index: 3, Reason: testkube.StopReasonOOMKilled, Message: "OOMKilled"}},
		},
		{
			name:     "a worker that passed is neither failed nor stopped",
			total:    3,
			failFast: true,
			reports: []report{
				{index: 0, passed: true},
				{index: 1, err: errors.New("stream closed")},
			},
			want: &ParallelExecutionResult{TotalWorkers: 3, FailedWorkers: 1, StoppedWorkers: 1, FirstFailure: &WorkerFailure{Index: 1, Message: "stream closed"}},
		},
		{
			name:     "workers that something outside the step stopped all count as failed",
			total:    2,
			failFast: true,
			reports: []report{
				{index: 0, result: failed, stopped: true},
			},
			want: &ParallelExecutionResult{TotalWorkers: 2, FailedWorkers: 2},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			failures := &workerFailures{}
			for _, r := range tt.reports {
				if r.passed {
					failures.pass()
				} else {
					failures.add(r.index, r.result, r.err, r.stopped)
				}
			}
			assert.Equal(t, tt.want, failures.result(tt.total, tt.failFast))
		})
	}
}

func TestStoppedByFailFast(t *testing.T) {
	status := func(s testkube.TestWorkflowStatus, actor testkube.StopActor) *testkube.TestWorkflowResult {
		return &testkube.TestWorkflowResult{Status: &s, StatusDetails: &testkube.TestWorkflowStatusDetails{Actor: string(actor)}}
	}
	tests := []struct {
		name     string
		canceled bool
		result   *testkube.TestWorkflowResult
		want     bool
	}{
		{name: "a worker that failed while the context lives is a cause", result: status(testkube.FAILED_TestWorkflowStatus, ""), want: false},
		{name: "a worker that failed on its own after another worker canceled the context is a cause", canceled: true, result: status(testkube.FAILED_TestWorkflowStatus, ""), want: false},
		{name: "a worker that the cancel aborted was stopped", canceled: true, result: status(testkube.ABORTED_TestWorkflowStatus, ""), want: true},
		{name: "a worker that fail-fast aborted was stopped", canceled: true, result: status(testkube.ABORTED_TestWorkflowStatus, testkube.StopActorFailFast), want: true},
		{name: "a worker that another component stopped is a cause", canceled: true, result: status(testkube.ABORTED_TestWorkflowStatus, testkube.StopActorRunner), want: false},
		{name: "a worker without a result after the cancel was stopped", canceled: true, want: true},
		{
			name:     "a worker that ran out of memory after another worker canceled the context is a cause",
			canceled: true,
			result: &testkube.TestWorkflowResult{
				Status:        common.Ptr(testkube.ABORTED_TestWorkflowStatus),
				StatusDetails: &testkube.TestWorkflowStatusDetails{Reason: string(testkube.StopReasonOOMKilled)},
			},
			want: false,
		},
		{
			name:     "a worker that fail-fast aborted with its code was stopped",
			canceled: true,
			result: &testkube.TestWorkflowResult{
				Status:        common.Ptr(testkube.ABORTED_TestWorkflowStatus),
				StatusDetails: &testkube.TestWorkflowStatusDetails{Reason: string(testkube.StopReasonFailFast), Actor: string(testkube.StopActorFailFast)},
			},
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, stoppedByFailFast(tt.canceled, tt.result))
		})
	}
}

func TestReadParallelism(t *testing.T) {
	machine := expressions.NewMachine().Register("config.PARALLELISM", 3)
	tests := []struct {
		name    string
		value   *testworkflowsv1.ConfigValue
		want    int64
		wantErr bool
	}{
		{name: "an unset value means unlimited", value: nil, want: spawn.DefaultParallelism},
		{name: "zero means unlimited", value: testworkflowsv1.NewConfigValue("0"), want: spawn.DefaultParallelism},
		{name: "a static number resolves", value: testworkflowsv1.NewConfigValue("2"), want: 2},
		{name: "a config expression resolves", value: testworkflowsv1.NewConfigValue("config.PARALLELISM"), want: 3},
		{name: "an unresolvable expression is an error", value: testworkflowsv1.NewConfigValue("config.UNKNOWN"), wantErr: true},
		{name: "a negative value is an error", value: testworkflowsv1.NewConfigValue("-1"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := readParallelism(tt.value, machine)
			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "parallelism: ")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestAbortWorkerResult(t *testing.T) {
	scheduledAt := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	startedAt := scheduledAt.Add(time.Second)
	passedAt := scheduledAt.Add(5 * time.Second)
	ts := scheduledAt.Add(time.Minute)
	signature := []testkube.TestWorkflowSignature{{Ref: "a", Name: "a"}, {Ref: "b", Name: "b"}}
	step := func(status testkube.TestWorkflowStepStatus, finishedAt time.Time) testkube.TestWorkflowStepResult {
		return testkube.TestWorkflowStepResult{Status: &status, QueuedAt: startedAt, StartedAt: startedAt, FinishedAt: finishedAt}
	}
	running := func(steps map[string]testkube.TestWorkflowStepResult) *testkube.TestWorkflowResult {
		return &testkube.TestWorkflowResult{
			Status:    common.Ptr(testkube.RUNNING_TestWorkflowStatus),
			QueuedAt:  scheduledAt,
			StartedAt: startedAt,
			Initialization: &testkube.TestWorkflowStepResult{
				Status:     common.Ptr(testkube.PASSED_TestWorkflowStepStatus),
				QueuedAt:   scheduledAt,
				StartedAt:  scheduledAt,
				FinishedAt: startedAt,
			},
			Steps: steps,
		}
	}
	tests := []struct {
		name       string
		result     *testkube.TestWorkflowResult
		wantSteps  map[string]testkube.TestWorkflowStepStatus
		wantFinish map[string]time.Time
	}{
		{
			name: "a running step ends as aborted with the completion time",
			result: running(map[string]testkube.TestWorkflowStepResult{
				"a": step(testkube.RUNNING_TestWorkflowStepStatus, time.Time{}),
				"b": {Status: common.Ptr(testkube.QUEUED_TestWorkflowStepStatus)},
			}),
			wantSteps:  map[string]testkube.TestWorkflowStepStatus{"a": testkube.ABORTED_TestWorkflowStepStatus, "b": testkube.SKIPPED_TestWorkflowStepStatus},
			wantFinish: map[string]time.Time{"a": ts},
		},
		{
			name: "a paused step ends as aborted",
			result: running(map[string]testkube.TestWorkflowStepResult{
				"a": step(testkube.PAUSED_TestWorkflowStepStatus, time.Time{}),
				"b": {Status: common.Ptr(testkube.QUEUED_TestWorkflowStepStatus)},
			}),
			wantSteps:  map[string]testkube.TestWorkflowStepStatus{"a": testkube.ABORTED_TestWorkflowStepStatus, "b": testkube.SKIPPED_TestWorkflowStepStatus},
			wantFinish: map[string]time.Time{"a": ts},
		},
		{
			name: "a step that finished keeps its status and its end time",
			result: running(map[string]testkube.TestWorkflowStepResult{
				"a": step(testkube.PASSED_TestWorkflowStepStatus, passedAt),
				"b": {Status: common.Ptr(testkube.RUNNING_TestWorkflowStepStatus), QueuedAt: passedAt, StartedAt: passedAt},
			}),
			wantSteps:  map[string]testkube.TestWorkflowStepStatus{"a": testkube.PASSED_TestWorkflowStepStatus, "b": testkube.ABORTED_TestWorkflowStepStatus},
			wantFinish: map[string]time.Time{"a": passedAt, "b": ts},
		},
		{
			name:   "a result that the worker never reported gets only the status and the end time",
			result: &testkube.TestWorkflowResult{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			abortWorkerResult(tt.result, signature, scheduledAt, ts)

			require.NotNil(t, tt.result.Status)
			assert.Equal(t, testkube.ABORTED_TestWorkflowStatus, *tt.result.Status)
			assert.False(t, tt.result.FinishedAt.IsZero())
			if tt.wantSteps == nil {
				assert.Equal(t, ts, tt.result.FinishedAt)
				assert.Empty(t, tt.result.Steps)
				return
			}
			for ref, want := range tt.wantSteps {
				require.NotNil(t, tt.result.Steps[ref].Status, ref)
				assert.Equal(t, want, *tt.result.Steps[ref].Status, ref)
			}
			for ref, want := range tt.wantFinish {
				assert.Equal(t, want, tt.result.Steps[ref].FinishedAt, ref)
			}
		})
	}

	t.Run("a stopped worker still counts as stopped by the cancel", func(t *testing.T) {
		result := running(map[string]testkube.TestWorkflowStepResult{
			"a": step(testkube.RUNNING_TestWorkflowStepStatus, time.Time{}),
			"b": {Status: common.Ptr(testkube.QUEUED_TestWorkflowStepStatus)},
		})
		abortWorkerResult(result, signature, scheduledAt, ts)
		assert.True(t, stoppedByFailFast(true, result))
	})
}
