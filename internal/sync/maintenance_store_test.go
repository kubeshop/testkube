package sync

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	executorv1 "github.com/kubeshop/testkube/api/executor/v1"
	testtriggersv1 "github.com/kubeshop/testkube/api/testtriggers/v1"
	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/pkg/controlplane/declarative"
	"github.com/kubeshop/testkube/pkg/maintenance"
)

type countingStore struct {
	NoOpStore
	calls int
}

func (s *countingStore) UpdateOrCreateTestWorkflow(context.Context, Target, testworkflowsv1.TestWorkflow) error {
	s.calls++
	return nil
}

func (s *countingStore) DeleteTestWorkflow(context.Context, Target, string) error {
	s.calls++
	return nil
}

func (s *countingStore) UpdateOrCreateControlPlaneResource(context.Context, Target, declarative.Object) error {
	return nil
}

func (s *countingStore) DeleteControlPlaneResource(context.Context, Target, declarative.Kind, string) error {
	return nil
}

func TestMaintenanceStore(t *testing.T) {
	cases := []struct {
		mode      maintenance.Mode
		wantErr   bool
		wantCalls int
	}{
		{mode: maintenance.None, wantCalls: 2},
		{mode: maintenance.Cordon, wantCalls: 2},
		{mode: maintenance.ReadOnly, wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.mode.String(), func(t *testing.T) {
			inner := &countingStore{}
			store := NewMaintenanceStore(inner, maintenance.Static(c.mode))

			errUpdate := store.UpdateOrCreateTestWorkflow(context.Background(), Target{}, testworkflowsv1.TestWorkflow{})
			errDelete := store.DeleteTestWorkflow(context.Background(), Target{}, "wf")

			if c.wantErr {
				// An error, not a silent drop: the controller requeues and syncs it later.
				assert.ErrorIs(t, errUpdate, maintenance.ErrMaintenance)
				assert.ErrorIs(t, errDelete, maintenance.ErrMaintenance)
			} else {
				assert.NoError(t, errUpdate)
				assert.NoError(t, errDelete)
			}
			assert.Equal(t, c.wantCalls, inner.calls)
		})
	}
}

type upsertCounter struct {
	NoOpStore
	calls int
}

func (s *upsertCounter) UpdateOrCreateTestTrigger(context.Context, Target, testtriggersv1.TestTrigger) error {
	s.calls++
	return nil
}
func (s *upsertCounter) UpdateOrCreateTestWorkflow(context.Context, Target, testworkflowsv1.TestWorkflow) error {
	s.calls++
	return nil
}
func (s *upsertCounter) UpdateOrCreateTestWorkflowTemplate(context.Context, Target, testworkflowsv1.TestWorkflowTemplate) error {
	s.calls++
	return nil
}
func (s *upsertCounter) UpdateOrCreateWebhook(context.Context, Target, executorv1.Webhook) error {
	s.calls++
	return nil
}
func (s *upsertCounter) UpdateOrCreateWebhookTemplate(context.Context, Target, executorv1.WebhookTemplate) error {
	s.calls++
	return nil
}

// Requirement: a legacy SuperAgent restarted read-only pushes nothing to the Control Plane during
// its migration, and retries (the error is not a rejection) until writes are allowed.
func TestMaintenanceUpsertStore(t *testing.T) {
	for _, c := range []struct {
		mode      maintenance.Mode
		wantCalls int
	}{
		{mode: maintenance.None, wantCalls: 5},
		{mode: maintenance.Cordon, wantCalls: 5},
		{mode: maintenance.ReadOnly},
	} {
		t.Run(c.mode.String(), func(t *testing.T) {
			inner := &upsertCounter{}
			store := NewMaintenanceUpsertStore(inner, maintenance.Static(c.mode))
			ctx := context.Background()
			errs := []error{
				store.UpdateOrCreateTestTrigger(ctx, Target{}, testtriggersv1.TestTrigger{}),
				store.UpdateOrCreateTestWorkflow(ctx, Target{}, testworkflowsv1.TestWorkflow{}),
				store.UpdateOrCreateTestWorkflowTemplate(ctx, Target{}, testworkflowsv1.TestWorkflowTemplate{}),
				store.UpdateOrCreateWebhook(ctx, Target{}, executorv1.Webhook{}),
				store.UpdateOrCreateWebhookTemplate(ctx, Target{}, executorv1.WebhookTemplate{}),
			}
			for _, err := range errs {
				if c.mode == maintenance.ReadOnly {
					assert.ErrorIs(t, err, maintenance.ErrMaintenance)
					assert.False(t, IsRejection(err), "the migration retries, it does not skip the resource")
				} else {
					assert.NoError(t, err)
				}
			}
			assert.Equal(t, c.wantCalls, inner.calls)
			assert.Equal(t, c.mode != maintenance.ReadOnly, CheckMaintenanceWrites(maintenance.Static(c.mode)) == nil)
		})
	}
}
