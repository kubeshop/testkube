package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/mcp/tools"
)

// A 409 from creating an evaluation means the subject already has one;
// evaluate_quality_gate relies on ErrQualityGateSubjectTaken to read it instead.
func TestAPIClient_CreateQualityGateEvaluation_ConflictIsSubjectTaken(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"title":  "Conflict",
			"status": 409,
			"detail": "This Quality Gate already has an evaluation for this subject. Get that evaluation instead.",
		})
	}))
	t.Cleanup(server.Close)

	client := NewAPIClient(&MCPServerConfig{ControlPlaneUrl: server.URL, AccessToken: "tok", OrgId: "org-1", EnvId: "env-1"}, server.Client())

	_, err := client.CreateQualityGateEvaluation(context.Background(), "gate-1", map[string]string{"release": "2.1"})

	require.ErrorIs(t, err, tools.ErrQualityGateSubjectTaken)
	assert.Equal(t, "/organizations/org-1/environments/env-1/quality-gates/gate-1/evaluations", gotPath)
}
