package v1

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v2"

	"github.com/kubeshop/testkube/pkg/maintenance"
)

// readOnlyAllowedSuffixes are the routes, by method, that are not GET but still allowed when the
// runner is read-only: validation and preview, which only read, and the actions on executions that
// are already running, which a drained runner must still be able to stop.
var readOnlyAllowedSuffixes = map[string][]string{
	http.MethodPut:  {"/test-workflows", "/test-workflow-templates"},
	http.MethodPost: {"/preview-test-workflow", "/abort", "/pause", "/resume"},
}

func readOnlyAllowed(method, path string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	path = strings.TrimSuffix(path, "/")
	for _, suffix := range readOnlyAllowedSuffixes[method] {
		if strings.HasSuffix(path, suffix) {
			return true
		}
	}
	return false
}

// MaintenanceMiddleware answers 503 to every change while the runner is read-only (pkg/maintenance).
// Drain changes nothing here: the executor refuses new executions on its own.
func (s *TestkubeAPI) MaintenanceMiddleware() fiber.Handler {
	return func(c *fiber.Ctx) error {
		mode := maintenance.Current(s.Maintenance)
		if mode.AllowsWrites() || readOnlyAllowed(c.Method(), c.Path()) {
			return c.Next()
		}
		return s.Error(c, http.StatusServiceUnavailable,
			fmt.Errorf("%w: the runner is %s and accepts no changes", maintenance.ErrMaintenance, mode))
	}
}
