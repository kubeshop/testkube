package triggers

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"go.mongodb.org/mongo-driver/v2/mongo"
	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
)

func (s *Service) runExecutionScraper(ctx context.Context) {
	ticker := time.NewTicker(s.scraperInterval)
	s.logger.Debugf("trigger service: starting execution scraper")

	for {
		select {
		case <-ctx.Done():
			s.logger.Infof("trigger service: stopping scraper component")
			return
		case <-ticker.C:
			s.logger.Debugf("trigger service: execution scraper component: starting new ticker iteration")
			for _, entry := range s.snapshotStatuses() {
				status := entry.status
				if status.hasActiveTests() {
					s.checkForRunningTestWorkflowExecutions(ctx, status)
					if !status.hasActiveTests() {
						s.logger.Debugf("marking status as finished for testtrigger %s", entry.key)
						status.done()
					}
				}
			}
		}
	}
}

func (s *Service) checkForRunningTestWorkflowExecutions(ctx context.Context, status *triggerStatus) {
	testWorkflowExecutionIDs := status.getTestWorkflowExecutionIDs()

	for _, id := range testWorkflowExecutionIDs {
		// Pro edition only (tcl protected code)
		execution, err := s.testWorkflowResultsRepository.Get(ctx, id)
		if errors.Is(err, mongo.ErrNoDocuments) || errors.Is(err, pgx.ErrNoRows) {
			s.logger.Warnf("trigger service: execution scraper component: no testworkflow execution found for id %s", id)
			status.removeTestWorkflowExecutionID(id)
			continue
		} else if err != nil {
			s.logger.Errorf("trigger service: execution scraper component: error fetching testworkflow execution result: %v", err)
			continue
		}
		if execution.Result != nil && execution.Result.Status != nil && execution.Result.Status.Finished() {
			s.logger.Debugf("trigger service: execution scraper component: testworkflow execution %s is finished", id)
			status.removeTestWorkflowExecutionID(id)
			continue
		}
		if status.isAborting(id) {
			s.abortTestWorkflowExecution(ctx, status, execution)
		}
	}
}

func (s *Service) abortExecutions(ctx context.Context, testTriggerName string, status *triggerStatus) {
	s.logger.Debugf("trigger service: abort executions")
	s.abortRunningTestWorkflowExecutions(ctx, status)
	if !status.hasActiveTests() {
		s.logger.Debugf("marking status as finished for testtrigger %s", testTriggerName)
		status.done()
	}
}

func (s *Service) abortRunningTestWorkflowExecutions(ctx context.Context, status *triggerStatus) {
	testWorkflowExecutionIDs := status.getTestWorkflowExecutionIDs()

	for _, id := range testWorkflowExecutionIDs {
		// Pro edition only (tcl protected code)
		execution, err := s.testWorkflowResultsRepository.Get(ctx, id)
		if errors.Is(err, mongo.ErrNoDocuments) || errors.Is(err, pgx.ErrNoRows) {
			s.logger.Warnf("trigger service: execution scraper component: no testworkflow execution found for id %s", id)
			status.removeTestWorkflowExecutionID(id)
			continue
		} else if err != nil {
			s.logger.Errorf("trigger service: execution scraper component: error fetching testworkflow execution result: %v", err)
			continue
		}
		status.markAborting(id)
		s.abortTestWorkflowExecution(ctx, status, execution)
	}
}

func (s *Service) abortTestWorkflowExecution(ctx context.Context, status *triggerStatus, execution testkube.TestWorkflowExecution) {
	if execution.Result != nil && (execution.Result.Status == nil || slices.Contains(testkube.TestWorkflowStoppableStatus, *execution.Result.Status)) {
		// Pro edition only (tcl protected code)
		// Obtain the controller
		err := s.executionWorkerClient.Abort(ctx, execution.Id, executionworkertypes.DestroyOptions{
			Namespace: s.testkubeNamespace,
			Actor:     testkube.StopActorTrigger,
		})
		if apierrors.IsNotFound(err) {
			s.logger.Warnf("trigger service: execution scraper component: testworkflow execution %s has no job in namespace %s yet, the abort will be repeated", execution.Id, s.testkubeNamespace)
			return
		}
		if err != nil {
			s.logger.Errorf("trigger service: execution scraper component: error aborting test workflow execution: %v", err)
			return
		}
		s.metrics.IncAbortTestWorkflow()

		s.logger.Debugf("trigger service: execution scraper component: testworkflow execution %s is aborted", execution.Id)
		status.removeTestWorkflowExecutionID(execution.Id)
	}
}
