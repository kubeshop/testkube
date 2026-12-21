package controller

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/kubernetes/fake"
)

// TKC-8236: the toolkit cleans up without touching Secrets, which the execution service account may not delete.
func TestCleanupSkipSecrets(t *testing.T) {
	count := func(opts ...CleanupOptions) (secrets int) {
		client := fake.NewClientset()
		require.NoError(t, Cleanup(context.Background(), client, "ns", "id", opts...))
		require.NoError(t, CleanupGroup(context.Background(), client, "ns", "group", opts...))
		for _, a := range client.Actions() {
			if a.GetResource().Resource == "secrets" {
				secrets++
			}
		}
		return secrets
	}
	assert.Equal(t, 3, count())
	assert.Equal(t, 0, count(CleanupOptions{SkipSecrets: true}))
}
