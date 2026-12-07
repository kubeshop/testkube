package sync

import (
	"context"
	"fmt"

	executorv1 "github.com/kubeshop/testkube/api/executor/v1"
	testtriggersv1 "github.com/kubeshop/testkube/api/testtriggers/v1"
	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	workflowtriggersv1 "github.com/kubeshop/testkube/api/workflowtriggers/v1"
	"github.com/kubeshop/testkube/pkg/controlplane/declarative"
	"github.com/kubeshop/testkube/pkg/maintenance"
)

// Store is everything the sync controllers write to the Control Plane.
type Store interface {
	UpdateOrCreateTestTrigger(context.Context, Target, testtriggersv1.TestTrigger) error
	DeleteTestTrigger(context.Context, Target, string) error
	UpdateOrCreateWorkflowTrigger(context.Context, Target, workflowtriggersv1.WorkflowTrigger) error
	DeleteWorkflowTrigger(context.Context, Target, string) error
	UpdateOrCreateTestWorkflow(context.Context, Target, testworkflowsv1.TestWorkflow) error
	DeleteTestWorkflow(context.Context, Target, string) error
	UpdateOrCreateTestWorkflowTemplate(context.Context, Target, testworkflowsv1.TestWorkflowTemplate) error
	DeleteTestWorkflowTemplate(context.Context, Target, string) error
	UpdateOrCreateWebhook(context.Context, Target, executorv1.Webhook) error
	DeleteWebhook(context.Context, Target, string) error
	UpdateOrCreateWebhookTemplate(context.Context, Target, executorv1.WebhookTemplate) error
	DeleteWebhookTemplate(context.Context, Target, string) error
	UpdateOrCreateControlPlaneResource(ctx context.Context, target Target, obj declarative.Object) error
	DeleteControlPlaneResource(ctx context.Context, target Target, kind declarative.Kind, name string) error
}

// MaintenanceStore holds back every write while the maintenance mode is read-only. It returns an
// error rather than dropping the write, so the controller requeues the object with backoff and
// syncs it once the mode allows writes again: nothing changed in the cluster meanwhile is lost.
type MaintenanceStore struct {
	inner Store
	state maintenance.State
}

// NewMaintenanceStore wraps inner with the read-only gate of state.
func NewMaintenanceStore(inner Store, state maintenance.State) *MaintenanceStore {
	return &MaintenanceStore{inner: inner, state: state}
}

func (s *MaintenanceStore) check() error {
	return CheckMaintenanceWrites(s.state)
}

// CheckMaintenanceWrites returns an error wrapping maintenance.ErrMaintenance while state allows
// no writes. It is not a rejection (IsRejection), so callers retry until writes are allowed.
func CheckMaintenanceWrites(state maintenance.State) error {
	if mode := maintenance.Current(state); !mode.AllowsWrites() {
		return fmt.Errorf("%w: the runner is %s, GitOps sync resumes when it is not", maintenance.ErrMaintenance, mode)
	}
	return nil
}

// UpsertStore is the part of Store that creates or updates, which the SuperAgent migration uses.
type UpsertStore interface {
	UpdateOrCreateTestTrigger(context.Context, Target, testtriggersv1.TestTrigger) error
	UpdateOrCreateTestWorkflow(context.Context, Target, testworkflowsv1.TestWorkflow) error
	UpdateOrCreateTestWorkflowTemplate(context.Context, Target, testworkflowsv1.TestWorkflowTemplate) error
	UpdateOrCreateWebhook(context.Context, Target, executorv1.Webhook) error
	UpdateOrCreateWebhookTemplate(context.Context, Target, executorv1.WebhookTemplate) error
}

// NewMaintenanceUpsertStore gates the writes of an UpsertStore as MaintenanceStore gates a Store.
func NewMaintenanceUpsertStore(inner UpsertStore, state maintenance.State) UpsertStore {
	return maintenanceUpsertStore{inner: inner, state: state}
}

type maintenanceUpsertStore struct {
	inner UpsertStore
	state maintenance.State
}

func (s maintenanceUpsertStore) UpdateOrCreateTestTrigger(ctx context.Context, t Target, obj testtriggersv1.TestTrigger) error {
	if err := CheckMaintenanceWrites(s.state); err != nil {
		return err
	}
	return s.inner.UpdateOrCreateTestTrigger(ctx, t, obj)
}

func (s maintenanceUpsertStore) UpdateOrCreateTestWorkflow(ctx context.Context, t Target, obj testworkflowsv1.TestWorkflow) error {
	if err := CheckMaintenanceWrites(s.state); err != nil {
		return err
	}
	return s.inner.UpdateOrCreateTestWorkflow(ctx, t, obj)
}

func (s maintenanceUpsertStore) UpdateOrCreateTestWorkflowTemplate(ctx context.Context, t Target, obj testworkflowsv1.TestWorkflowTemplate) error {
	if err := CheckMaintenanceWrites(s.state); err != nil {
		return err
	}
	return s.inner.UpdateOrCreateTestWorkflowTemplate(ctx, t, obj)
}

func (s maintenanceUpsertStore) UpdateOrCreateWebhook(ctx context.Context, t Target, obj executorv1.Webhook) error {
	if err := CheckMaintenanceWrites(s.state); err != nil {
		return err
	}
	return s.inner.UpdateOrCreateWebhook(ctx, t, obj)
}

func (s maintenanceUpsertStore) UpdateOrCreateWebhookTemplate(ctx context.Context, t Target, obj executorv1.WebhookTemplate) error {
	if err := CheckMaintenanceWrites(s.state); err != nil {
		return err
	}
	return s.inner.UpdateOrCreateWebhookTemplate(ctx, t, obj)
}

func (s *MaintenanceStore) UpdateOrCreateTestTrigger(ctx context.Context, t Target, obj testtriggersv1.TestTrigger) error {
	if err := s.check(); err != nil {
		return err
	}
	return s.inner.UpdateOrCreateTestTrigger(ctx, t, obj)
}

func (s *MaintenanceStore) DeleteTestTrigger(ctx context.Context, t Target, name string) error {
	if err := s.check(); err != nil {
		return err
	}
	return s.inner.DeleteTestTrigger(ctx, t, name)
}

func (s *MaintenanceStore) UpdateOrCreateWorkflowTrigger(ctx context.Context, t Target, obj workflowtriggersv1.WorkflowTrigger) error {
	if err := s.check(); err != nil {
		return err
	}
	return s.inner.UpdateOrCreateWorkflowTrigger(ctx, t, obj)
}

func (s *MaintenanceStore) DeleteWorkflowTrigger(ctx context.Context, t Target, name string) error {
	if err := s.check(); err != nil {
		return err
	}
	return s.inner.DeleteWorkflowTrigger(ctx, t, name)
}

func (s *MaintenanceStore) UpdateOrCreateTestWorkflow(ctx context.Context, t Target, obj testworkflowsv1.TestWorkflow) error {
	if err := s.check(); err != nil {
		return err
	}
	return s.inner.UpdateOrCreateTestWorkflow(ctx, t, obj)
}

func (s *MaintenanceStore) DeleteTestWorkflow(ctx context.Context, t Target, name string) error {
	if err := s.check(); err != nil {
		return err
	}
	return s.inner.DeleteTestWorkflow(ctx, t, name)
}

func (s *MaintenanceStore) UpdateOrCreateTestWorkflowTemplate(ctx context.Context, t Target, obj testworkflowsv1.TestWorkflowTemplate) error {
	if err := s.check(); err != nil {
		return err
	}
	return s.inner.UpdateOrCreateTestWorkflowTemplate(ctx, t, obj)
}

func (s *MaintenanceStore) DeleteTestWorkflowTemplate(ctx context.Context, t Target, name string) error {
	if err := s.check(); err != nil {
		return err
	}
	return s.inner.DeleteTestWorkflowTemplate(ctx, t, name)
}

func (s *MaintenanceStore) UpdateOrCreateWebhook(ctx context.Context, t Target, obj executorv1.Webhook) error {
	if err := s.check(); err != nil {
		return err
	}
	return s.inner.UpdateOrCreateWebhook(ctx, t, obj)
}

func (s *MaintenanceStore) DeleteWebhook(ctx context.Context, t Target, name string) error {
	if err := s.check(); err != nil {
		return err
	}
	return s.inner.DeleteWebhook(ctx, t, name)
}

func (s *MaintenanceStore) UpdateOrCreateWebhookTemplate(ctx context.Context, t Target, obj executorv1.WebhookTemplate) error {
	if err := s.check(); err != nil {
		return err
	}
	return s.inner.UpdateOrCreateWebhookTemplate(ctx, t, obj)
}

func (s *MaintenanceStore) DeleteWebhookTemplate(ctx context.Context, t Target, name string) error {
	if err := s.check(); err != nil {
		return err
	}
	return s.inner.DeleteWebhookTemplate(ctx, t, name)
}

func (s *MaintenanceStore) UpdateOrCreateControlPlaneResource(ctx context.Context, target Target, obj declarative.Object) error {
	if err := s.check(); err != nil {
		return err
	}
	return s.inner.UpdateOrCreateControlPlaneResource(ctx, target, obj)
}

func (s *MaintenanceStore) DeleteControlPlaneResource(ctx context.Context, target Target, kind declarative.Kind, name string) error {
	if err := s.check(); err != nil {
		return err
	}
	return s.inner.DeleteControlPlaneResource(ctx, target, kind, name)
}
