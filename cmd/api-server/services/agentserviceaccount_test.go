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
	return writeTokenClaims(t, `{"sub":"`+sub+`","aud":["https://kubernetes.default.svc"]}`)
}

func writeTokenClaims(t *testing.T, claims string) string {
	t.Helper()
	payload := base64.RawURLEncoding.EncodeToString([]byte(claims))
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

func TestResolveAPIServerAudiences(t *testing.T) {
	tests := map[string]struct {
		claims string
		want   []string
	}{
		"list":        {claims: `{"aud":["https://kubernetes.default.svc","k3s"]}`, want: []string{"https://kubernetes.default.svc", "k3s"}},
		"string":      {claims: `{"aud":"https://kubernetes.default.svc"}`, want: []string{"https://kubernetes.default.svc"}},
		"no audience": {claims: `{"sub":"system:serviceaccount:tk:agent"}`},
		"wrong type":  {claims: `{"aud":1}`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := ResolveAPIServerAudiences(writeTokenClaims(t, tt.claims))
			assert.Equal(t, tt.want == nil, err != nil)
			assert.Equal(t, tt.want, got)
		})
	}

	_, err := ResolveAPIServerAudiences("/missing")
	assert.Error(t, err)
}

func TestWithoutWildcard(t *testing.T) {
	assert.Equal(t, map[string][]string{"a": {"x"}}, withoutWildcard(map[string][]string{"a": {"*", "x"}, "b": {"*"}}))
}
