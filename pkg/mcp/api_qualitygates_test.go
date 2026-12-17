package mcp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/mcp/tools"
)

// Recompute and history use their own routes under the evaluation.
func TestAPIClient_QualityGateEvaluationRecomputeAndHistory(t *testing.T) {
	var gotMethod, gotPath, gotQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotQuery = r.Method, r.URL.Path, r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)

	client := NewAPIClient(&MCPServerConfig{ControlPlaneUrl: server.URL, AccessToken: "tok", OrgId: "org-1", EnvId: "env-1"}, server.Client())

	_, err := client.RecomputeQualityGateEvaluation(context.Background(), "gate-1", "eval-1")
	require.NoError(t, err)
	assert.Equal(t, http.MethodPost, gotMethod)
	assert.Equal(t, "/organizations/org-1/environments/env-1/quality-gates/gate-1/evaluations/eval-1/recompute", gotPath)

	_, err = client.ListQualityGateEvaluationSnapshots(context.Background(), "gate-1", "eval-1", tools.QualityGatePageParams{Page: 1, PageSize: 10})
	require.NoError(t, err)
	assert.Equal(t, http.MethodGet, gotMethod)
	assert.Equal(t, "/organizations/org-1/environments/env-1/quality-gates/gate-1/evaluations/eval-1/snapshots", gotPath)
	assert.Contains(t, gotQuery, "page=1")
	assert.Contains(t, gotQuery, "pageSize=10")
}

func TestAPIClient_ListQualityGatesSendsSearchAsTextSearch(t *testing.T) {
	var gotQuery url.Values
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(server.Close)

	client := NewAPIClient(&MCPServerConfig{ControlPlaneUrl: server.URL, AccessToken: "tok", OrgId: "org-1", EnvId: "env-1"}, server.Client())

	_, err := client.ListQualityGates(context.Background(), tools.QualityGateListParams{Search: "Release Gate"})
	require.NoError(t, err)
	assert.Equal(t, "Release Gate", gotQuery.Get("textSearch"))
}
