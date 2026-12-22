package services

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeToken(t *testing.T, sub string) string {
	t.Helper()
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"` + sub + `"}`))
	p := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(p, []byte("e30."+payload+".sig"), 0o600))
	return p
}

func TestResolveAgentServiceAccount(t *testing.T) {
	name, err := ResolveAgentServiceAccount("configured", "tk", "/missing")
	require.NoError(t, err)
	assert.Equal(t, "configured", name)

	name, err = ResolveAgentServiceAccount("", "tk", writeToken(t, "system:serviceaccount:tk:agent-sa-runner"))
	require.NoError(t, err)
	assert.Equal(t, "agent-sa-runner", name)

	_, err = ResolveAgentServiceAccount("", "tk", writeToken(t, "system:serviceaccount:other:agent"))
	assert.Error(t, err, "another namespace")
	_, err = ResolveAgentServiceAccount("", "tk", writeToken(t, "user:someone"))
	assert.Error(t, err)
	_, err = ResolveAgentServiceAccount("", "tk", "/missing")
	assert.Error(t, err)
}

func TestWithoutWildcard(t *testing.T) {
	assert.Equal(t, map[string][]string{"a": {"x"}}, withoutWildcard(map[string][]string{"a": {"*", "x"}, "b": {"*"}}))
}
