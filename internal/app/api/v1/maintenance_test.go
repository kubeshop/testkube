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
		{name: "drain allows a change", mode: maintenance.Drain, method: http.MethodDelete, path: "/v1/test-workflows/wf", want: http.StatusOK},
		{name: "read-only allows reads", mode: maintenance.ReadOnly, method: http.MethodGet, path: "/v1/test-workflows", want: http.StatusOK},
		{name: "read-only allows validation", mode: maintenance.ReadOnly, method: http.MethodPut, path: "/v1/test-workflows/", want: http.StatusOK},
		{name: "read-only allows abort", mode: maintenance.ReadOnly, method: http.MethodPost, path: "/v1/test-workflow-executions/e1/abort", want: http.StatusOK},
		{name: "read-only refuses a create", mode: maintenance.ReadOnly, method: http.MethodPost, path: "/v1/test-workflows", want: http.StatusServiceUnavailable},
		{name: "read-only refuses an update", mode: maintenance.ReadOnly, method: http.MethodPut, path: "/v1/test-workflows/wf", want: http.StatusServiceUnavailable},
		{name: "read-only refuses a delete", mode: maintenance.ReadOnly, method: http.MethodDelete, path: "/v1/triggers/t", want: http.StatusServiceUnavailable},
		{name: "read-only refuses a run", mode: maintenance.ReadOnly, method: http.MethodPost, path: "/v1/test-workflows/wf/executions", want: http.StatusServiceUnavailable},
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
