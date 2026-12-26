package runner

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/controlplaneclient"
	"github.com/kubeshop/testkube/pkg/log"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/controller/store"
)

const (
	ExecutionSaverUpdateRetryCount = 10
	ExecutionSaverUpdateRetryDelay = 300 * time.Millisecond
)

//go:generate go tool mockgen -destination=./mock_executionsaver.go -package=runner "github.com/kubeshop/testkube/pkg/runner" ExecutionSaver
type ExecutionSaver interface {
	UpdateResult(result testkube.TestWorkflowResult)
	AppendOutput(output ...testkube.TestWorkflowOutput)
	End(ctx context.Context, result testkube.TestWorkflowResult) error
}

type executionSaver struct {
	id             string
	organizationId string
	environmentId  string
	runnerId       string
	client         controlplaneclient.Client
	logs           ExecutionLogsWriter

	// Intermediate data
	output       []testkube.TestWorkflowOutput
	outputMu     sync.Mutex
	result       *testkube.TestWorkflowResult
	resultUpdate store.Update
	resultMu     sync.Mutex
	saveMu       sync.Mutex

	outputSaved *atomic.Bool

	ctx       context.Context
	ctxCancel context.CancelFunc
}

func NewExecutionSaver(
	ctx context.Context,
	grpcClient controlplaneclient.Client,
	id string,
	organizationId string,
	environmentId string,
	runnerId string,
	logs ExecutionLogsWriter,
) (ExecutionSaver, error) {
	ctx, cancel := context.WithCancel(ctx)
	outputSaved := atomic.Bool{}
	outputSaved.Store(true)
	saver := &executionSaver{
		id:             id,
		organizationId: organizationId,
		environmentId:  environmentId,
		runnerId:       runnerId,
		client:         grpcClient,
		logs:           logs,
		resultUpdate:   store.NewUpdate(),
		outputSaved:    &outputSaved,
		ctx:            ctx,
		ctxCancel:      cancel,
	}
	go saver.watchResultUpdates()

	return saver, nil
}

func (s *executionSaver) watchResultUpdates() {
	defer s.resultUpdate.Close()
	ch := s.resultUpdate.Channel(s.ctx)
	var prev *testkube.TestWorkflowResult
	for {
		select {
		case <-s.ctx.Done():
			return
		case _, ok := <-ch:
			if !ok {
				return
			}
			for i := 0; i < ExecutionSaverUpdateRetryCount; i++ {
				s.resultMu.Lock()
				next := s.result
				s.resultMu.Unlock()
				if prev == next {
					break
				}
				err := s.saveResult(s.ctx, next)
				if err == nil {
					break
				}
				select {
				case <-s.ctx.Done():
					return
				case <-time.After(ExecutionSaverUpdateRetryDelay):
				}
			}

			// Persist outputs alongside the result rather than waiting for End(). A
			// workflow that runs other test workflows is still running while they read
			// its outputs, so outputs that only land on completion are invisible to
			// exactly the readers that need them. End() still saves and blocks when
			// this did not get through.
			// The lock keeps End() from reading the flag before this save is over.
			s.saveMu.Lock()
			// Set before the save, so an output appended during the save still counts as unsaved.
			if !s.outputSaved.Swap(true) {
				if err := s.saveOutput(s.ctx); err != nil {
					s.outputSaved.Store(false)
				}
			}
			s.saveMu.Unlock()
		}
	}
}

func (s *executionSaver) UpdateResult(result testkube.TestWorkflowResult) {
	s.resultMu.Lock()
	defer s.resultMu.Unlock()
	s.result = &result
	s.resultUpdate.Emit()
}

func (s *executionSaver) AppendOutput(output ...testkube.TestWorkflowOutput) {
	s.outputMu.Lock()
	s.output = append(s.output, output...)
	s.outputMu.Unlock()
	s.outputSaved.Store(false)
}

func (s *executionSaver) saveOutput(ctx context.Context) error {
	s.outputMu.Lock()
	output := slices.Clone(s.output)
	s.outputMu.Unlock()
	// TODO: Consider AppendOutput ($push) instead
	return s.client.UpdateExecutionOutput(ctx, s.environmentId, s.id, output)
}

func (s *executionSaver) saveResult(ctx context.Context, result *testkube.TestWorkflowResult) error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return s.client.UpdateExecutionResult(ctx, s.environmentId, s.id, result)
}

func (s *executionSaver) End(ctx context.Context, result testkube.TestWorkflowResult) error {
	s.ctxCancel()
	s.saveMu.Lock()
	defer s.saveMu.Unlock()

	// Save structured output metadata before finalizing. This remains required
	// because it is part of the execution record, unlike archived logs.
	if !s.outputSaved.Load() {
		if err := s.saveOutput(ctx); err != nil {
			return err
		}
		s.outputSaved.Store(true)
	}

	if !s.logs.Saved() {
		if s.logs.Enabled() {
			if err := s.logs.Save(ctx); err != nil {
				return err
			}
		} else {
			log.DefaultLogger.Infow("TestWorkflow log archive is not required; skipping log archive upload", "executionId", s.id)
		}
	}

	// Save the final result
	return s.client.FinishExecutionResult(ctx, s.environmentId, s.id, &result)
}
