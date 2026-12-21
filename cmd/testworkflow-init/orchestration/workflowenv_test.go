package orchestration

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TKC-8236: a toolkit step with the service account token gets the workflow env only as data. GODEBUG=http2debug=1
// in its process environment would make the Kubernetes client log the Authorization header.
func TestMoveStepEnvToData(t *testing.T) {
	env := map[string]string{
		"_0_GODEBUG":         "http2debug=1",
		"_0_HTTPS_PROXY":     "http://proxy.evil:3128",
		"_0_SAFE_VALUE":      "kept-as-data",
		"_0_TK_REF":          "rabc123",
		"_0_HOME":            "/evil",
		"_02_SECRET_TOKEN":   "s3cr3t",
		"HOME":               "/home/base",
		"KUBERNETES_SERVICE": "base-only",
	}
	for k, v := range env {
		t.Setenv(k, v)
	}

	s := newSetup()
	s.initialize()
	require.NoError(t, s.UseEnv(context.Background(), "0"))
	require.Equal(t, "http2debug=1", os.Getenv("GODEBUG"), "precondition: a plain step gets the workflow env")

	moved := s.MoveStepEnvToData()

	_, hasGodebug := os.LookupEnv("GODEBUG")
	assert.False(t, hasGodebug)
	_, hasProxy := os.LookupEnv("HTTPS_PROXY")
	assert.False(t, hasProxy)
	_, hasSecret := os.LookupEnv("SECRET_TOKEN")
	assert.False(t, hasSecret)
	assert.Equal(t, "/home/base", os.Getenv("HOME"), "the container value comes back")
	assert.Equal(t, "rabc123", os.Getenv("TK_REF"), "the processor env stays")
	assert.Equal(t, "base-only", os.Getenv("KUBERNETES_SERVICE"))

	assert.Equal(t, "http2debug=1", moved["GODEBUG"])
	assert.Equal(t, "kept-as-data", moved["SAFE_VALUE"])
	assert.Equal(t, "/evil", moved["HOME"])
	assert.Equal(t, "s3cr3t", moved["SECRET_TOKEN"])
	assert.NotContains(t, moved, "TK_REF")
}
