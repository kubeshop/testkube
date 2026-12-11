package testworkflowexecutor

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kubeshop/testkube/pkg/cloud"
	"github.com/kubeshop/testkube/pkg/maintenance"
)

// The executor must refuse before it reaches the Control Plane; a nil gRPC client proves it does.
func TestExecute_RefusedInMaintenance(t *testing.T) {
	for _, mode := range []maintenance.Mode{maintenance.Cordon, maintenance.ReadOnly} {
		t.Run(mode.String(), func(t *testing.T) {
			e := New(nil, "", nil, nil, "org", "env", "agent", WithMaintenance(maintenance.Static(mode)))

			results, err := e.Execute(context.Background(), &cloud.ScheduleRequest{})

			assert.Empty(t, results)
			assert.ErrorIs(t, err, maintenance.ErrMaintenance)
			assert.True(t, maintenance.IsError(err))
		})
	}
}
