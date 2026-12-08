package v1

import (
	"fmt"
	"net/http"
	"regexp"

	"github.com/gofiber/fiber/v2"

	"github.com/kubeshop/testkube/pkg/maintenance"
)

// readOnlyAllowedRoutes are the routes, by method, that are not GET but still allowed when the
// runner is read-only: validation (of workflows, templates and repositories) and preview, which
// only read, and the actions on executions that are already running, which a cordoned runner must
// still be able to stop. Each pattern matches one route exactly: a resource name must never turn a
// named update into an allowed route.
var readOnlyAllowedRoutes = map[string][]*regexp.Regexp{
	http.MethodPut: {
		regexp.MustCompile(`^/v1/test-workflows/?$`),
		regexp.MustCompile(`^/v1/test-workflow-templates/?$`),
	},
	http.MethodPost: {
		regexp.MustCompile(`^/v1/preview-test-workflow/?$`),
		// Repository validation fetches Git into a temporary directory and removes it.
		regexp.MustCompile(`^/v1/repositories/?$`),
		regexp.MustCompile(`^/v1/test-workflows/[^/]+/abort/?$`),
		regexp.MustCompile(`^/v1/test-workflows/[^/]+/executions/[^/]+/(abort|pause|resume)/?$`),
		regexp.MustCompile(`^/v1/test-workflow-executions/[^/]+/(abort|pause|resume)/?$`),
	},
}

func readOnlyAllowed(method, path string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	for _, route := range readOnlyAllowedRoutes[method] {
		if route.MatchString(path) {
			return true
		}
	}
	return false
}

// MaintenanceMiddleware answers 503 to every change while the runner is read-only (pkg/maintenance).
// Cordon changes nothing here: the executor refuses new executions on its own.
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
