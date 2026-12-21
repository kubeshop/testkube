package imageinspector

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/kubeshop/testkube/pkg/testworkflows/protectedpaths"
)

// PullSecretsMountPath is where the processor mounts the pull secrets of a workflow in the toolkit containers that
// start parallel workers and services (one directory per secret, TKC-8236).
const PullSecretsMountPath = protectedpaths.PullSecretsPath

type fileSecretFetcher struct {
	dir string
}

// NewFileSecretFetcher reads pull secrets from <dir>/<name>/<key> files, as a secret volume mounts them, instead of
// from the Kubernetes API.
func NewFileSecretFetcher(dir string) SecretFetcher {
	return &fileSecretFetcher{dir: dir}
}

func (f *fileSecretFetcher) Get(_ context.Context, name string) (*corev1.Secret, error) {
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return nil, fmt.Errorf("invalid pull secret name %q", name)
	}
	dir := filepath.Join(f.dir, name)
	data := map[string][]byte{}
	for _, key := range []string{corev1.DockerConfigJsonKey, corev1.DockerConfigKey} {
		content, err := os.ReadFile(filepath.Join(dir, key))
		if err == nil {
			data[key] = content
		}
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("the pull secret is not available to this step: name it in an imagePullSecrets of the workflow, " +
			"or check that the secret exists and is of a docker config type")
	}
	secretType := corev1.SecretTypeDockerConfigJson
	if _, ok := data[corev1.DockerConfigJsonKey]; !ok {
		secretType = corev1.SecretTypeDockercfg
	}
	return &corev1.Secret{Type: secretType, Data: data}, nil
}
