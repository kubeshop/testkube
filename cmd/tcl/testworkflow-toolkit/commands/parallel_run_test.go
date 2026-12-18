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

type runWorkerFunc = func(ctx context.Context, worker WorkerSpec, onResult onWorkerResult) (bool, error)

// fakeRunner runs a function in place of a worker, and records the workers it got.
type fakeRunner struct {
	run runWorkerFunc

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

func workerResult(status testkube.TestWorkflowStatus) *testkube.TestWorkflowResult {
	return &testkube.TestWorkflowResult{Status: common.Ptr(status)}
}

func passWorker(_ context.Context, _ WorkerSpec, onResult onWorkerResult) (bool, error) {
	onResult(true, workerResult(testkube.PASSED_TestWorkflowStatus), nil)
	return true, nil
}

func failWorker(_ context.Context, _ WorkerSpec, onResult onWorkerResult) (bool, error) {
	onResult(false, workerResult(testkube.FAILED_TestWorkflowStatus), nil)
	return false, nil
}

// failBeforeResult is a worker that ends before it has a result, so it calls no callback.
func failBeforeResult(context.Context, WorkerSpec, onWorkerResult) (bool, error) {
	return false, errors.New("could not create the job")
}

// waitForCancel is a worker that runs until another one stops it.
func waitForCancel(ctx context.Context, _ WorkerSpec, onResult onWorkerResult) (bool, error) {
	<-ctx.Done()
	onResult(false, workerResult(testkube.ABORTED_TestWorkflowStatus), ctx.Err())
	return false, ctx.Err()
}

// failOnly fails the worker with the index, and runs the others with the given function.
func failOnly(index int64, others runWorkerFunc) runWorkerFunc {
	return func(ctx context.Context, worker WorkerSpec, onResult onWorkerResult) (bool, error) {
		if worker.Index == index {
			return failWorker(ctx, worker, onResult)
		}
		return others(ctx, worker, onResult)
	}
}

func TestParallelRun_RunWorkers(t *testing.T) {
	tests := []struct {
		name        string
		parallelism int64
		failFast    bool
		run         runWorkerFunc
		wantStarted []int64
		want        *ParallelExecutionResult
		wantCancel  bool
	}{
		{
			name:        "all workers pass",
			parallelism: 3,
			run:         passWorker,
			wantStarted: []int64{0, 1, 2},
			want:        &ParallelExecutionResult{TotalWorkers: 3},
		},
		{
			name:        "without fail-fast a failure does not stop the other workers",
			parallelism: 1,
			run:         failOnly(0, passWorker),
			wantStarted: []int64{0, 1, 2},
			want:        &ParallelExecutionResult{TotalWorkers: 3, FailedWorkers: 1, FirstFailure: workerFailure(0, workerResult(testkube.FAILED_TestWorkflowStatus), nil)},
		},
		{
			name:        "fail-fast stops the workers that run",
			parallelism: 3,
			failFast:    true,
			run:         failOnly(2, waitForCancel),
			wantStarted: []int64{0, 1, 2},
			want:        &ParallelExecutionResult{TotalWorkers: 3, FailedWorkers: 1, StoppedWorkers: 2, FirstFailure: workerFailure(2, workerResult(testkube.FAILED_TestWorkflowStatus), nil)},
			wantCancel:  true,
		},
		{
			name:        "fail-fast starts no further worker after one that failed before it had a result",
			parallelism: 1,
			failFast:    true,
			run:         failBeforeResult,
			wantStarted: []int64{0},
			want:        &ParallelExecutionResult{TotalWorkers: 3, FailedWorkers: 1, StoppedWorkers: 2, FirstFailure: &WorkerFailure{Index: 0, Message: "could not create the job"}},
			wantCancel:  true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			run := newParallelRun(3, tt.parallelism, tt.failFast)
			runner := &fakeRunner{run: tt.run}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			failures := run.runWorkers(ctx, cancel, runner)

			assert.Equal(t, tt.want, failures.result(run.params.Count, run.failFast))
			assert.Equal(t, tt.wantCancel, ctx.Err() != nil)
			wantWorkers := common.MapSlice(tt.wantStarted, func(index int64) WorkerSpec { return run.workers[index] })
			assert.ElementsMatch(t, wantWorkers, runner.workers)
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
