package mcp

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"github.com/kubeshop/testkube/pkg/mcp/tools"
)

// Quality Gate methods
//
// Quality Gates are environment-scoped: they live under
// /organizations/{id}/environments/{envId}/quality-gates.

func qualityGatePageQuery(params tools.QualityGatePageParams) map[string]string {
	return map[string]string{
		"page":     strconv.Itoa(params.Page),
		"pageSize": strconv.Itoa(params.PageSize),
	}
}

func (c *APIClient) ListQualityGates(ctx context.Context, params tools.QualityGateListParams) (string, error) {
	query := qualityGatePageQuery(params.QualityGatePageParams)
	if params.TextSearch != "" {
		query["textSearch"] = params.TextSearch
	}
	return c.makeRequest(ctx, APIRequest{
		Method:      http.MethodGet,
		Path:        "/quality-gates",
		Scope:       ApiScopeOrgEnv,
		QueryParams: query,
	})
}

func (c *APIClient) GetQualityGate(ctx context.Context, gateID string) (string, error) {
	return c.makeRequest(ctx, APIRequest{
		Method:     http.MethodGet,
		Path:       "/quality-gates/{gateId}",
		Scope:      ApiScopeOrgEnv,
		PathParams: map[string]string{"gateId": url.PathEscape(gateID)},
	})
}

func (c *APIClient) CreateQualityGate(ctx context.Context, input tools.QualityGateInput) (string, error) {
	return c.makeRequest(ctx, APIRequest{
		Method: http.MethodPost,
		Path:   "/quality-gates",
		Scope:  ApiScopeOrgEnv,
		Body:   input,
	})
}

func (c *APIClient) UpdateQualityGate(ctx context.Context, gateID string, input tools.QualityGateInput) (string, error) {
	return c.makeRequest(ctx, APIRequest{
		Method:     http.MethodPut,
		Path:       "/quality-gates/{gateId}",
		Scope:      ApiScopeOrgEnv,
		PathParams: map[string]string{"gateId": url.PathEscape(gateID)},
		Body:       input,
	})
}

func (c *APIClient) DeleteQualityGate(ctx context.Context, gateID string) error {
	_, err := c.makeRequest(ctx, APIRequest{
		Method:     http.MethodDelete,
		Path:       "/quality-gates/{gateId}",
		Scope:      ApiScopeOrgEnv,
		PathParams: map[string]string{"gateId": url.PathEscape(gateID)},
	})
	return err
}

func (c *APIClient) ListQualityGateEvaluations(ctx context.Context, gateID string, params tools.QualityGatePageParams) (string, error) {
	return c.makeRequest(ctx, APIRequest{
		Method:      http.MethodGet,
		Path:        "/quality-gates/{gateId}/evaluations",
		Scope:       ApiScopeOrgEnv,
		PathParams:  map[string]string{"gateId": url.PathEscape(gateID)},
		QueryParams: qualityGatePageQuery(params),
	})
}

func (c *APIClient) CreateQualityGateEvaluation(ctx context.Context, gateID string, subject map[string]string) (string, error) {
	return c.makeRequest(ctx, APIRequest{
		Method:     http.MethodPost,
		Path:       "/quality-gates/{gateId}/evaluations",
		Scope:      ApiScopeOrgEnv,
		PathParams: map[string]string{"gateId": url.PathEscape(gateID)},
		Body:       map[string]any{"subject": subject},
	})
}

func (c *APIClient) GetQualityGateEvaluation(ctx context.Context, gateID, evaluationID string) (string, error) {
	return c.makeRequest(ctx, APIRequest{
		Method: http.MethodGet,
		Path:   "/quality-gates/{gateId}/evaluations/{evaluationId}",
		Scope:  ApiScopeOrgEnv,
		PathParams: map[string]string{
			"gateId":       url.PathEscape(gateID),
			"evaluationId": url.PathEscape(evaluationID),
		},
	})
}

func (c *APIClient) RecomputeQualityGateEvaluation(ctx context.Context, gateID, evaluationID string) (string, error) {
	return c.makeRequest(ctx, APIRequest{
		Method: http.MethodPost,
		Path:   "/quality-gates/{gateId}/evaluations/{evaluationId}/recompute",
		Scope:  ApiScopeOrgEnv,
		PathParams: map[string]string{
			"gateId":       url.PathEscape(gateID),
			"evaluationId": url.PathEscape(evaluationID),
		},
	})
}

func (c *APIClient) ListQualityGateEvaluationSnapshots(ctx context.Context, gateID, evaluationID string, params tools.QualityGatePageParams) (string, error) {
	return c.makeRequest(ctx, APIRequest{
		Method: http.MethodGet,
		Path:   "/quality-gates/{gateId}/evaluations/{evaluationId}/snapshots",
		Scope:  ApiScopeOrgEnv,
		PathParams: map[string]string{
			"gateId":       url.PathEscape(gateID),
			"evaluationId": url.PathEscape(evaluationID),
		},
		QueryParams: qualityGatePageQuery(params),
	})
}

func (c *APIClient) DeleteQualityGateEvaluation(ctx context.Context, gateID, evaluationID string) error {
	_, err := c.makeRequest(ctx, APIRequest{
		Method: http.MethodDelete,
		Path:   "/quality-gates/{gateId}/evaluations/{evaluationId}",
		Scope:  ApiScopeOrgEnv,
		PathParams: map[string]string{
			"gateId":       url.PathEscape(gateID),
			"evaluationId": url.PathEscape(evaluationID),
		},
	})
	return err
}

func (c *APIClient) ListQualityGateAttestations(ctx context.Context, gateID, evaluationID string, params tools.QualityGatePageParams) (string, error) {
	return c.makeRequest(ctx, APIRequest{
		Method: http.MethodGet,
		Path:   "/quality-gates/{gateId}/evaluations/{evaluationId}/attestations",
		Scope:  ApiScopeOrgEnv,
		PathParams: map[string]string{
			"gateId":       url.PathEscape(gateID),
			"evaluationId": url.PathEscape(evaluationID),
		},
		QueryParams: qualityGatePageQuery(params),
	})
}

func (c *APIClient) CreateQualityGateAttestation(ctx context.Context, gateID, evaluationID string, input tools.QualityGateAttestationInput) (string, error) {
	return c.makeRequest(ctx, APIRequest{
		Method: http.MethodPost,
		Path:   "/quality-gates/{gateId}/evaluations/{evaluationId}/attestations",
		Scope:  ApiScopeOrgEnv,
		PathParams: map[string]string{
			"gateId":       url.PathEscape(gateID),
			"evaluationId": url.PathEscape(evaluationID),
		},
		Body: input,
	})
}
