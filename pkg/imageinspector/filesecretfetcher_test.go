package imageinspector

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

type nextFetcher struct{ asked []string }

func (f *nextFetcher) Get(_ context.Context, name string) (*corev1.Secret, error) {
	f.asked = append(f.asked, name)
	return nil, errors.New("forbidden")
}

func TestFileSecretFetcher(t *testing.T) {
	dir := t.TempDir()
	write := func(name, key, content string) {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, name), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, name, key), []byte(content), 0o600))
	}
	write("registry", corev1.DockerConfigJsonKey, `{"auths":{}}`)
	write("legacy", corev1.DockerConfigKey, `{}`)
	next := &nextFetcher{}
	f := NewFileSecretFetcher(filepath.Join(dir), next)

	s, err := f.Get(context.Background(), "registry")
	require.NoError(t, err)
	assert.Equal(t, corev1.SecretTypeDockerConfigJson, s.Type)
	assert.Equal(t, `{"auths":{}}`, string(s.Data[corev1.DockerConfigJsonKey]))
	s, err = f.Get(context.Background(), "legacy")
	require.NoError(t, err)
	assert.Equal(t, corev1.SecretTypeDockercfg, s.Type)
	assert.Empty(t, next.asked)

	// Without a mounted file, and for a name that is not a Secret name, the next fetcher answers.
	for _, name := range []string{"from-expression", "../registry", ""} {
		_, err = f.Get(context.Background(), name)
		assert.ErrorContains(t, err, "forbidden")
	}
	assert.Equal(t, []string{"from-expression", "../registry", ""}, next.asked)
}
