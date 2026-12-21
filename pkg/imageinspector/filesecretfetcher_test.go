package imageinspector

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestFileSecretFetcher(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "registry"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "registry", corev1.DockerConfigJsonKey), []byte(`{"auths":{}}`), 0o600))
	f := NewFileSecretFetcher(dir)

	s, err := f.Get(context.Background(), "registry")
	require.NoError(t, err)
	assert.Equal(t, corev1.SecretTypeDockerConfigJson, s.Type)
	assert.Equal(t, `{"auths":{}}`, string(s.Data[corev1.DockerConfigJsonKey]))

	_, err = f.Get(context.Background(), "missing")
	assert.ErrorContains(t, err, "not available to this step")
	_, err = f.Get(context.Background(), "../registry")
	assert.Error(t, err)
}
