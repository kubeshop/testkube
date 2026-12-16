// Copyright 2026 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//	https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package commands

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	commontcl "github.com/kubeshop/testkube/cmd/tcl/testworkflow-toolkit/common"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/env/config"
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/expressions"
	"github.com/kubeshop/testkube/pkg/paralleldata"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
)

type onWorkerResult = func(passed bool, result *testkube.TestWorkflowResult, err error)

// fakeRunner runs a function in place of a worker, and records the workers it got.
type fakeRunner struct {
	run func(ctx context.Context, worker WorkerSpec, onResult onWorkerResult) (bool, error)

	mu      sync.Mutex
	workers []WorkerSpec
}

func (f *fakeRunner) ExecuteWorker(ctx context.Context, worker WorkerSpec, _ *commontcl.ParamsSpec, onResult ...func(bool, *testkube.TestWorkflowResult, error)) (bool, error) {
	f.mu.Lock()
	f.workers = append(f.workers, worker)
	f.mu.Unlock()
	return f.run(ctx, worker, onResult[0])
}

func newParallelRun(count, parallelism int64, failFast bool) *parallelRun {
	run := &parallelRun{
		params:            &commontcl.ParamsSpec{Count: count},
		parallelism:       parallelism,
		failFast:          failFast,
		cfg:               config.NewConfigV2ForTest(testworkflowconfig.InternalConfig{}),
		stateMachine:      expressions.NewMachine(),
		credentialMachine: expressions.NewMachine(),
	}
	for i := range count {
		run.workers = append(run.workers, WorkerSpec{
			Index:       i,
			Namespace:   "workers",
			Description: "worker",
			Spec:        testworkflowsv1.TestWorkflowSpec{Steps: []testworkflowsv1.Step{{StepOperations: testworkflowsv1.StepOperations{Shell: "true"}}}},
		})
	}
	return run
}

func TestParallelRun_RunWorkers(t *testing.T) {
	passed := &testkube.TestWorkflowResult{Status: common.Ptr(testkube.PASSED_TestWorkflowStatus)}
	failed := &testkube.TestWorkflowResult{Status: common.Ptr(testkube.FAILED_TestWorkflowStatus)}
	aborted := &testkube.TestWorkflowResult{Status: common.Ptr(testkube.ABORTED_TestWorkflowStatus)}
	pass := func(onResult onWorkerResult) (bool, error) {
		onResult(true, passed, nil)
		return true, nil
	}
	// waitForCancel is a worker that runs until another one stops it
	waitForCancel := func(ctx context.Context, onResult onWorkerResult) (bool, error) {
		<-ctx.Done()
		onResult(false, aborted, ctx.Err())
		return false, ctx.Err()
	}

	tests := []struct {
		name        string
		parallelism int64
		failFast    bool
		run         func(ctx context.Context, worker WorkerSpec, onResult onWorkerResult) (bool, error)
		wantStarted int
		want        ParallelExecutionResult
		wantCancel  bool
	}{
		{
			name:        "all workers pass",
			parallelism: 3,
			run: func(_ context.Context, _ WorkerSpec, onResult onWorkerResult) (bool, error) {
				return pass(onResult)
			},
			wantStarted: 3,
			want:        ParallelExecutionResult{TotalWorkers: 3},
		},
		{
			name:        "without fail-fast a failure does not stop the other workers",
			parallelism: 1,
			run: func(_ context.Context, worker WorkerSpec, onResult onWorkerResult) (bool, error) {
				if worker.Index == 0 {
					onResult(false, failed, nil)
					return false, nil
				}
				return pass(onResult)
			},
			wantStarted: 3,
			want:        ParallelExecutionResult{TotalWorkers: 3, FailedWorkers: 1, FirstFailure: &WorkerFailure{Index: 0}},
		},
		{
			name:        "fail-fast stops the workers that run",
			parallelism: 3,
			failFast:    true,
			run: func(ctx context.Context, worker WorkerSpec, onResult onWorkerResult) (bool, error) {
				if worker.Index == 2 {
					onResult(false, failed, nil)
					return false, nil
				}
				return waitForCancel(ctx, onResult)
			},
			wantStarted: 3,
			want:        ParallelExecutionResult{TotalWorkers: 3, FailedWorkers: 1, StoppedWorkers: 2, FirstFailure: &WorkerFailure{Index: 2}},
			wantCancel:  true,
		},
		{
			name:        "fail-fast starts no further worker after one that failed before it had a result",
			parallelism: 1,
			failFast:    true,
			run: func(context.Context, WorkerSpec, onWorkerResult) (bool, error) {
				return false, errors.New("could not create the job")
			},
			wantStarted: 1,
			want:        ParallelExecutionResult{TotalWorkers: 3, FailedWorkers: 1, StoppedWorkers: 2, FirstFailure: &WorkerFailure{Index: 0, Message: "could not create the job"}},
			wantCancel:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run := newParallelRun(3, tt.parallelism, tt.failFast)
			runner := &fakeRunner{run: tt.run}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			result := run.runWorkers(ctx, cancel, runner).result(run.params.Count, run.failFast)

			if tt.want.FirstFailure != nil {
				require.NotNil(t, result.FirstFailure)
				assert.Equal(t, tt.want.FirstFailure.Index, result.FirstFailure.Index)
				if tt.want.FirstFailure.Message != "" {
					assert.Contains(t, result.FirstFailure.Message, tt.want.FirstFailure.Message)
				}
			} else {
				assert.Nil(t, result.FirstFailure)
			}
			assert.Equal(t, tt.want.TotalWorkers, result.TotalWorkers)
			assert.Equal(t, tt.want.FailedWorkers, result.FailedWorkers)
			assert.Equal(t, tt.want.StoppedWorkers, result.StoppedWorkers)
			assert.Equal(t, tt.wantCancel, ctx.Err() != nil)
			require.Len(t, runner.workers, tt.wantStarted)
			for _, worker := range runner.workers {
				assert.Equal(t, run.workers[worker.Index], worker)
			}
		})
	}
}

func TestParallelRun_ExecuteWhenCanceled(t *testing.T) {
	run := newParallelRun(2, 2, true)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// No worker starts, and none failed on its own, so all of them count as failed.
	assert.Equal(t, &ParallelExecutionResult{
		TotalWorkers:  2,
		FailedWorkers: 2,
		Workers:       paralleldata.Group{Count: 2, Workers: []paralleldata.Worker{}},
	}, run.execute(ctx))
}
