package imageinspector

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/validation"
)

// PullSecretsMountPath is where the processor mounts the pull secrets of a workflow, one directory per secret, in the
// containers that start parallel workers and services.
const PullSecretsMountPath = "/.tktw-pull-secrets"

type fileSecretFetcher struct {
	dir  string
	next SecretFetcher
}

// NewFileSecretFetcher reads a pull secret from the <dir>/<name>/<key> files of its mounted volume. It asks next for a
// secret without a file, such as one whose name comes from an expression.
func NewFileSecretFetcher(dir string, next SecretFetcher) SecretFetcher {
	return &fileSecretFetcher{dir: dir, next: next}
}

func (f *fileSecretFetcher) Get(ctx context.Context, name string) (*corev1.Secret, error) {
	// A valid name has no path separator and is not "..", so it stays inside the directory.
	if len(validation.NameIsDNSSubdomain(name, false)) == 0 {
		for _, t := range []corev1.SecretType{corev1.SecretTypeDockerConfigJson, corev1.SecretTypeDockercfg} {
			key := corev1.DockerConfigJsonKey
			if t == corev1.SecretTypeDockercfg {
				key = corev1.DockerConfigKey
			}
			if content, err := os.ReadFile(filepath.Join(f.dir, name, key)); err == nil {
				return &corev1.Secret{Type: t, Data: map[string][]byte{key: content}}, nil
			}
		}
	}
	secret, err := f.next.Get(ctx, name)
	if apierrors.IsForbidden(err) {
		return nil, fmt.Errorf("the pull secret %q is not mounted in this step: when its name comes from an expression, "+
			"list the possible names in spec.pod.imagePullSecrets of the workflow too: %w", name, err)
	}
	return secret, err
}
