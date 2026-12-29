package scheduling

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"

	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/cloud"
	"github.com/kubeshop/testkube/pkg/event"
	"github.com/kubeshop/testkube/pkg/newclients/testworkflowclient"
	"github.com/kubeshop/testkube/pkg/newclients/testworkflowtemplateclient"
	"github.com/kubeshop/testkube/pkg/repository/testworkflow"
	"github.com/kubeshop/testkube/pkg/test/eventbus"
)

func TestEnqueuerExecuteFetchesWorkflowOnceByName(t *testing.T) {
	ctrl := gomock.NewController(t)
	workflowRepo := testworkflowclient.NewMockTestWorkflowClient(ctrl)
	templateRepo := testworkflowtemplateclient.NewMockTestWorkflowTemplateClient(ctrl)
	executionRepo := testworkflow.NewMockRepository(ctrl)
	emitter := event.NewEmitter(eventbus.NewEventBusMock(), nil, "agentevents", "", event.DefaultEventTTL, event.DefaultEventCacheCapacity)

	wf := &testkube.TestWorkflow{
		Name: "wf-one",
		Spec: &testkube.TestWorkflowSpec{},
	}

	workflowRepo.EXPECT().
		Get(gomock.Any(), common.StandaloneEnvironment, "wf-one").
		Return(wf, nil).
		Times(1)
	executionRepo.EXPECT().GetNextExecutionNumber(gomock.Any(), "wf-one").Return(int32(1), nil)
	executionRepo.EXPECT().GetByNameAndTestWorkflow(gomock.Any(), "wf-one-1", "wf-one").Return(testkube.TestWorkflowExecution{}, pgx.ErrNoRows)
	executionRepo.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil)

	enqueuer := NewEnqueuer(zap.NewNop().Sugar(), workflowRepo, templateRepo, executionRepo, emitter, "env-1", "", false)
	executions, err := enqueuer.Execute(context.Background(), &cloud.ScheduleRequest{
		Executions: []*cloud.ScheduleExecution{
			{Selector: &cloud.ScheduleResourceSelector{Name: "wf-one"}},
		},
	})

	require.NoError(t, err)
	require.Len(t, executions, 1)
	require.NotNil(t, executions[0].Workflow)
	assert.Equal(t, "wf-one", executions[0].Workflow.Name)
}

func TestEnqueuerExecuteDoesNotRefetchWorkflowsAfterList(t *testing.T) {
	ctrl := gomock.NewController(t)
	workflowRepo := testworkflowclient.NewMockTestWorkflowClient(ctrl)
	templateRepo := testworkflowtemplateclient.NewMockTestWorkflowTemplateClient(ctrl)
	executionRepo := testworkflow.NewMockRepository(ctrl)
	emitter := event.NewEmitter(eventbus.NewEventBusMock(), nil, "agentevents", "", event.DefaultEventTTL, event.DefaultEventCacheCapacity)

	labels := map[string]string{"app": "probe"}
	workflows := []testkube.TestWorkflow{
		{Name: "wf-a", Spec: &testkube.TestWorkflowSpec{}},
		{Name: "wf-b", Spec: &testkube.TestWorkflowSpec{}},
	}

	workflowRepo.EXPECT().
		List(gomock.Any(), common.StandaloneEnvironment, testworkflowclient.ListOptions{Labels: labels}).
		Return(workflows, nil).
		Times(1)
	executionRepo.EXPECT().GetNextExecutionNumber(gomock.Any(), "wf-a").Return(int32(1), nil)
	executionRepo.EXPECT().GetByNameAndTestWorkflow(gomock.Any(), "wf-a-1-1", "wf-a").Return(testkube.TestWorkflowExecution{}, pgx.ErrNoRows)
	executionRepo.EXPECT().GetNextExecutionNumber(gomock.Any(), "wf-b").Return(int32(1), nil)
	executionRepo.EXPECT().GetByNameAndTestWorkflow(gomock.Any(), "wf-b-1-2", "wf-b").Return(testkube.TestWorkflowExecution{}, pgx.ErrNoRows)
	executionRepo.EXPECT().Insert(gomock.Any(), gomock.Any()).Return(nil).Times(2)

	enqueuer := NewEnqueuer(zap.NewNop().Sugar(), workflowRepo, templateRepo, executionRepo, emitter, "env-1", "", false)
	executions, err := enqueuer.Execute(context.Background(), &cloud.ScheduleRequest{
		Executions: []*cloud.ScheduleExecution{
			{Selector: &cloud.ScheduleResourceSelector{Labels: labels}},
		},
	})

	require.NoError(t, err)
	require.Len(t, executions, 2)
	assert.Equal(t, "wf-a", executions[0].Workflow.Name)
	assert.Equal(t, "wf-b", executions[1].Workflow.Name)
}
