package client

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/tools/clientcmd"
)

func TestGetClient(t *testing.T) {

	t.Run("get proxy client", func(t *testing.T) {
		kubeAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/namespaces/testkube/services/testkube-api-server:8088/proxy/v1/info" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"version":"1.2.3"}`))
		}))
		t.Cleanup(kubeAPI.Close)

		kubeconfig := filepath.Join(t.TempDir(), "config")
		require.NoError(t, os.WriteFile(kubeconfig, fmt.Appendf(nil, `apiVersion: v1
kind: Config
current-context: test
contexts:
- name: test
  context:
    cluster: test
clusters:
- name: test
  cluster:
    server: %s
`, kubeAPI.URL), 0o600))
		t.Setenv(clientcmd.RecommendedConfigPathEnvVar, kubeconfig)

		client, err := GetClient(ClientProxy, Options{
			Namespace:     "testkube",
			APIServerName: "testkube-api-server",
			APIServerPort: 8088,
		})
		require.NoError(t, err)

		info, err := client.GetServerInfo()
		require.NoError(t, err)
		assert.Equal(t, "1.2.3", info.Version)
	})
}
