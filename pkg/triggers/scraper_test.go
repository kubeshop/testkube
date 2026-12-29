package triggers

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/kubeshop/testkube/internal/app/api/metrics"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/log"
	"github.com/kubeshop/testkube/pkg/repository/testworkflow"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
)

func TestService_runExecutionScraper(t *testing.T) {

	t.Run("completed jobs", func(t *testing.T) {

		mockCtrl := gomock.NewController(t)
		defer mockCtrl.Finish()

		ctx, cancel := context.WithTimeout(context.Background(), 310*time.Millisecond)
		defer cancel()

		testWorkflowStatus := testkube.PASSED_TestWorkflowStatus
		mockTestWorkflowResultsRepository := testworkflow.NewMockRepository(mockCtrl)
		mockTestWorkflowExecution := testkube.TestWorkflowExecution{Id: "test-workflow-execution-1", Result: &testkube.TestWorkflowResult{Status: &testWorkflowStatus}}
		mockTestWorkflowResultsRepository.EXPECT().Get(gomock.Any(), "test-workflow-execution-1").Return(mockTestWorkflowExecution, nil)

		statusKey3 := newStatusKey(triggerSourceV1, "testkube", "test-trigger-3")
		triggerStatus3 := &triggerStatus{testWorkflowExecutionIDs: []string{"test-workflow-execution-1"}}
		triggerStatusMap := map[statusKey]*triggerStatus{
			statusKey3: triggerStatus3,
		}
		s := &Service{
			triggerStatus:                 triggerStatusMap,
			testWorkflowResultsRepository: mockTestWorkflowResultsRepository,
			scraperInterval:               100 * time.Millisecond,
			logger:                        log.DefaultLogger,
		}

		s.runExecutionScraper(ctx)

		for testTrigger, status := range s.triggerStatus {
			assert.Falsef(t, status.hasActiveTests(), "TestTrigger V1 %s should not have active tests", testTrigger)
		}
	})

	t.Run("active jobs", func(t *testing.T) {

		mockCtrl := gomock.NewController(t)
		defer mockCtrl.Finish()

		ctx, cancel := context.WithTimeout(context.Background(), 310*time.Millisecond)
		defer cancel()

		testWorkflowStatus := testkube.RUNNING_TestWorkflowStatus
		mockTestWorkflowExecution := testkube.TestWorkflowExecution{Id: "test-workflow-execution-1", Result: &testkube.TestWorkflowResult{Status: &testWorkflowStatus}}
		mockTestWorkflowResultsRepository := testworkflow.NewMockRepository(mockCtrl)
		mockTestWorkflowResultsRepository.EXPECT().Get(gomock.Any(), "test-workflow-execution-1").Return(mockTestWorkflowExecution, nil).Times(3)

		statusKey2 := newStatusKey(triggerSourceV1, "testkube", "test-trigger-2")
		triggerStatus2 := &triggerStatus{testWorkflowExecutionIDs: []string{"test-workflow-execution-1"}}
		triggerStatusMap := map[statusKey]*triggerStatus{
			statusKey2: triggerStatus2,
		}
		s := &Service{
			triggerStatus:                 triggerStatusMap,
			testWorkflowResultsRepository: mockTestWorkflowResultsRepository,
			scraperInterval:               100 * time.Millisecond,
			logger:                        log.DefaultLogger,
		}

		s.runExecutionScraper(ctx)

		for testTrigger, status := range s.triggerStatus {
			assert.Truef(t, status.hasActiveTests(), "TestTrigger V1 %s should not have finished tests", testTrigger)
		}
	})
}

func TestService_checkForRunningTestWorkflowExecutions(t *testing.T) {
	tracked := map[testkube.TestWorkflowStatus]bool{testkube.STOPPING_TestWorkflowStatus: true}
	for _, status := range testkube.TestWorkflowExecutingStatus {
		tracked[status] = true
	}
	for _, status := range testkube.TestWorkflowTerminalStatus {
		tracked[status] = false
	}

	for status, want := range tracked {
		t.Run(string(status), func(t *testing.T) {
			repository := testworkflow.NewMockRepository(gomock.NewController(t))
			repository.EXPECT().Get(gomock.Any(), "exec-1").
				Return(testkube.TestWorkflowExecution{Id: "exec-1", Result: &testkube.TestWorkflowResult{Status: &status}}, nil)
			s := &Service{testWorkflowResultsRepository: repository, logger: log.DefaultLogger}
			trigger := &triggerStatus{testWorkflowExecutionIDs: []string{"exec-1"}}

			s.checkForRunningTestWorkflowExecutions(t.Context(), trigger)

			assert.Equal(t, want, trigger.hasActiveTests())
		})
	}
}

func TestService_abortRunningTestWorkflowExecutions(t *testing.T) {
	for _, status := range testkube.TestWorkflowStoppableStatus {
		t.Run(string(status), func(t *testing.T) {
			mockCtrl := gomock.NewController(t)
			repository := testworkflow.NewMockRepository(mockCtrl)
			repository.EXPECT().Get(gomock.Any(), "exec-1").
				Return(testkube.TestWorkflowExecution{Id: "exec-1", Result: &testkube.TestWorkflowResult{Status: &status}}, nil)
			worker := executionworkertypes.NewMockWorker(mockCtrl)
			worker.EXPECT().Abort(gomock.Any(), "exec-1", gomock.Any()).Return(nil)
			s := &Service{
				testWorkflowResultsRepository: repository,
				executionWorkerClient:         worker,
				metrics:                       metrics.NewMetrics(),
				logger:                        log.DefaultLogger,
			}
			trigger := &triggerStatus{testWorkflowExecutionIDs: []string{"exec-1"}}

			s.abortRunningTestWorkflowExecutions(t.Context(), trigger)

			assert.False(t, trigger.hasActiveTests())
		})
	}
}

func TestService_abortIsRepeatedUntilTheJobExists(t *testing.T) {
	for _, status := range []testkube.TestWorkflowStatus{
		testkube.QUEUED_TestWorkflowStatus,
		testkube.ASSIGNED_TestWorkflowStatus,
		testkube.STARTING_TestWorkflowStatus,
	} {
		t.Run(string(status), func(t *testing.T) {
			mockCtrl := gomock.NewController(t)
			repository := testworkflow.NewMockRepository(mockCtrl)
			repository.EXPECT().Get(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, id string) (testkube.TestWorkflowExecution, error) {
					return testkube.TestWorkflowExecution{Id: id, Result: &testkube.TestWorkflowResult{Status: &status}}, nil
				}).AnyTimes()
			worker := executionworkertypes.NewMockWorker(mockCtrl)
			noJob := apierrors.NewNotFound(schema.GroupResource{Group: "batch", Resource: "jobs"}, "exec-1")
			gomock.InOrder(
				worker.EXPECT().Abort(gomock.Any(), "exec-1", gomock.Any()).Return(noJob).Times(2),
				worker.EXPECT().Abort(gomock.Any(), "exec-1", gomock.Any()).Return(nil),
			)
			s := &Service{
				testWorkflowResultsRepository: repository,
				executionWorkerClient:         worker,
				metrics:                       metrics.NewMetrics(),
				logger:                        log.DefaultLogger,
			}
			trigger := &triggerStatus{testWorkflowExecutionIDs: []string{"exec-1"}}

			s.abortRunningTestWorkflowExecutions(t.Context(), trigger)
			trigger.addTestWorkflowExecutionID("replacement")
			s.checkForRunningTestWorkflowExecutions(t.Context(), trigger)
			assert.Equal(t, []string{"exec-1", "replacement"}, trigger.getTestWorkflowExecutionIDs())

			s.checkForRunningTestWorkflowExecutions(t.Context(), trigger)
			assert.Equal(t, []string{"replacement"}, trigger.getTestWorkflowExecutionIDs())
		})
	}
}
