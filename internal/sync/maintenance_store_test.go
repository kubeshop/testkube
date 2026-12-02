package sync

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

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

func (s *countingStore) UpdateOrCreateControlPlaneResource(context.Context, declarative.Object) error {
	return nil
}

func (s *countingStore) DeleteControlPlaneResource(context.Context, declarative.Kind, string) error {
	return nil
}

func TestMaintenanceStore(t *testing.T) {
	cases := []struct {
		mode      maintenance.Mode
		wantErr   bool
		wantCalls int
	}{
		{mode: maintenance.None, wantCalls: 2},
		{mode: maintenance.Drain, wantCalls: 2},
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
