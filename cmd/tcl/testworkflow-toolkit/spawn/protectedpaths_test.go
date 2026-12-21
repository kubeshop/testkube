package spawn

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/transfer"
)

// TKC-8236: the toolkit may hold the service account token, so it never packs a protected path for a worker and
// never writes fetched files over one.
func TestProcessTransferRefusesProtectedPaths(t *testing.T) {
	srv := transfer.NewServer(t.TempDir(), "127.0.0.1", 0)
	for _, from := range []string{"/var/run/secrets/kubernetes.io/serviceaccount", "/.tktw-pull-secrets", "/proc/self/root", "/", "/var"} {
		_, err := ProcessTransfer(srv, []testworkflowsv1.StepParallelTransfer{{From: from}})
		require.Errorf(t, err, "from %s", from)
		var exprErr *ExpressionError
		assert.True(t, errors.As(err, &exprErr), from)
		assert.Contains(t, err.Error(), "protected path")
	}
	_, err := ProcessTransfer(srv, []testworkflowsv1.StepParallelTransfer{{From: t.TempDir()}})
	require.NoError(t, err)
}

func TestParallelProcessFetchRefusesProtectedDestinations(t *testing.T) {
	srv := transfer.NewServer(t.TempDir(), "127.0.0.1", 0)
	for _, to := range []string{"/toolkit", "/init", "/etc/ssl", "/.tktw-bin", "/usr/bin"} {
		_, err := ParallelProcessFetch(nil, srv, []testworkflowsv1.StepParallelFetch{{From: "/data/out", To: to}})
		require.Errorf(t, err, "to %s", to)
		assert.Contains(t, err.Error(), "protected path")
	}
}
