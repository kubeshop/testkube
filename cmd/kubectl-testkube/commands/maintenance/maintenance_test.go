package maintenance

import (
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"

	cloudclient "github.com/kubeshop/testkube/pkg/cloud/client"
)

func TestRunnersInMaintenance(t *testing.T) {
	got := runnersInMaintenance([]cloudclient.Agent{
		{ID: "r1", Name: "old-cp-runner", MaintenanceMode: "cordon"},
		{ID: "r2", Name: "idle", MaintenanceMode: "none"},
		{ID: "r3", Name: "older-cp", MaintenanceMode: ""},
		{ID: "r4", Name: "validating", MaintenanceMode: "read-only"},
	})

	assert.Equal(t, []RunnerMode{
		{ID: "r1", Name: "old-cp-runner", Mode: "cordon"},
		{ID: "r4", Name: "validating", Mode: "read-only"},
	}, got)
}

func TestExplainUnsupportedControlPlane(t *testing.T) {
	notFound := &cloudclient.StatusError{URL: "https://api/maintenance", StatusCode: http.StatusNotFound}
	assert.ErrorContains(t, explain(notFound), unsupportedMessage)
	assert.ErrorIs(t, explain(notFound), notFound)

	forbidden := &cloudclient.StatusError{URL: "https://api/maintenance", StatusCode: http.StatusForbidden}
	assert.Equal(t, forbidden, explain(forbidden))

	other := errors.New("boom")
	assert.Equal(t, other, explain(other))
}
