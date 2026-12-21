package v1

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/log"
	"github.com/kubeshop/testkube/pkg/maintenance"
)

func TestMaintenanceMiddleware(t *testing.T) {
	cases := []struct {
		name   string
		mode   maintenance.Mode
		method string
		path   string
		want   int
	}{
		{name: "none allows a change", mode: maintenance.None, method: http.MethodPost, path: "/v1/test-workflows", want: http.StatusOK},
		{name: "cordon allows a change", mode: maintenance.Cordon, method: http.MethodDelete, path: "/v1/test-workflows/wf", want: http.StatusOK},
		{name: "read-only allows reads", mode: maintenance.ReadOnly, method: http.MethodGet, path: "/v1/test-workflows", want: http.StatusOK},
		{name: "read-only allows validation", mode: maintenance.ReadOnly, method: http.MethodPut, path: "/v1/test-workflows/", want: http.StatusOK},
		{name: "read-only allows abort", mode: maintenance.ReadOnly, method: http.MethodPost, path: "/v1/test-workflow-executions/e1/abort", want: http.StatusOK},
		{name: "read-only refuses a create", mode: maintenance.ReadOnly, method: http.MethodPost, path: "/v1/test-workflows", want: http.StatusServiceUnavailable},
		{name: "read-only refuses an update", mode: maintenance.ReadOnly, method: http.MethodPut, path: "/v1/test-workflows/wf", want: http.StatusServiceUnavailable},
		{name: "read-only refuses a delete", mode: maintenance.ReadOnly, method: http.MethodDelete, path: "/v1/triggers/t", want: http.StatusServiceUnavailable},
		{name: "read-only refuses a run", mode: maintenance.ReadOnly, method: http.MethodPost, path: "/v1/test-workflows/wf/executions", want: http.StatusServiceUnavailable},
		{name: "read-only allows validating a template", mode: maintenance.ReadOnly, method: http.MethodPut, path: "/v1/test-workflow-templates", want: http.StatusOK},
		{name: "read-only allows a preview", mode: maintenance.ReadOnly, method: http.MethodPost, path: "/v1/preview-test-workflow", want: http.StatusOK},
		{name: "read-only allows repository validation", mode: maintenance.ReadOnly, method: http.MethodPost, path: "/v1/repositories", want: http.StatusOK},
		{name: "read-only refuses a path under repositories", mode: maintenance.ReadOnly, method: http.MethodPost, path: "/v1/repositories/x", want: http.StatusServiceUnavailable},
		{name: "read-only allows aborting all executions of a workflow", mode: maintenance.ReadOnly, method: http.MethodPost, path: "/v1/test-workflows/wf/abort", want: http.StatusOK},
		{name: "read-only allows pausing an execution", mode: maintenance.ReadOnly, method: http.MethodPost, path: "/v1/test-workflows/wf/executions/e1/pause", want: http.StatusOK},
		{name: "read-only allows resuming an execution", mode: maintenance.ReadOnly, method: http.MethodPost, path: "/v1/test-workflow-executions/e1/resume", want: http.StatusOK},
		// A resource name equal to an allowed route's last segment must not pass for that route.
		{name: "read-only refuses updating a workflow named test-workflows", mode: maintenance.ReadOnly, method: http.MethodPut, path: "/v1/test-workflows/test-workflows", want: http.StatusServiceUnavailable},
		{name: "read-only refuses updating a template named test-workflow-templates", mode: maintenance.ReadOnly, method: http.MethodPut, path: "/v1/test-workflow-templates/test-workflow-templates", want: http.StatusServiceUnavailable},
		{name: "read-only refuses updating a template named test-workflows", mode: maintenance.ReadOnly, method: http.MethodPut, path: "/v1/test-workflow-templates/test-workflows", want: http.StatusServiceUnavailable},
		{name: "read-only refuses a status update of a workflow named abort", mode: maintenance.ReadOnly, method: http.MethodPut, path: "/v1/test-workflows/abort/status", want: http.StatusServiceUnavailable},
		{name: "read-only refuses running a workflow named abort", mode: maintenance.ReadOnly, method: http.MethodPost, path: "/v1/test-workflows/abort/executions", want: http.StatusServiceUnavailable},
		{name: "read-only refuses a rerun", mode: maintenance.ReadOnly, method: http.MethodPost, path: "/v1/test-workflow-executions/e1/rerun", want: http.StatusServiceUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &TestkubeAPI{Log: log.DefaultLogger, Maintenance: maintenance.Static(c.mode)}
			app := fiber.New()
			app.Use(s.MaintenanceMiddleware())
			app.All("/*", func(c *fiber.Ctx) error { return c.SendStatus(http.StatusOK) })

			resp, err := app.Test(httptest.NewRequestWithContext(context.Background(), c.method, c.path, nil))
			require.NoError(t, err)
			assert.Equal(t, c.want, resp.StatusCode)
		})
	}
}
