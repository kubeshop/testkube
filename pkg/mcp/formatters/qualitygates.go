package formatters

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Quality Gate results keep one shape whether a page is empty or not, so the
// model reads hasMore the same way every time.

type qualityGateListInput struct {
	Elements []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Spec struct {
			Description string   `json:"description"`
			Subject     []string `json:"subject"`
			Checks      []struct {
				Name string `json:"name"`
			} `json:"checks"`
		} `json:"spec"`
		UpdatedAt string `json:"updatedAt"`
	} `json:"elements"`
	HasNextPage bool `json:"hasNextPage"`
}

type formattedQualityGateSummary struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Subject     []string `json:"subject"`
	Checks      []string `json:"checks"`
	UpdatedAt   string   `json:"updatedAt,omitempty"`
}

// FormatQualityGateList returns the gates of one page with their check names,
// leaving the rest of each spec to get_quality_gate.
func FormatQualityGateList(raw string, page int) (string, error) {
	input, _, err := ParseJSON[qualityGateListInput](raw)
	if err != nil {
		return "", err
	}
	gates := make([]formattedQualityGateSummary, 0, len(input.Elements))
	for _, g := range input.Elements {
		checks := make([]string, 0, len(g.Spec.Checks))
		for _, c := range g.Spec.Checks {
			checks = append(checks, c.Name)
		}
		subject := g.Spec.Subject
		if subject == nil {
			subject = []string{}
		}
		gates = append(gates, formattedQualityGateSummary{
			ID:          g.ID,
			Name:        g.Name,
			Description: g.Spec.Description,
			Subject:     subject,
			Checks:      checks,
			UpdatedAt:   g.UpdatedAt,
		})
	}
	return FormatJSON(struct {
		QualityGates []formattedQualityGateSummary `json:"qualityGates"`
		Page         int                           `json:"page"`
		HasMore      bool                          `json:"hasMore"`
	}{QualityGates: gates, Page: page, HasMore: input.HasNextPage})
}

type qualityGateEvaluationListInput struct {
	Elements []struct {
		ID        string            `json:"id"`
		Subject   map[string]string `json:"subject"`
		CreatedAt string            `json:"createdAt"`
	} `json:"elements"`
	HasNextPage bool `json:"hasNextPage"`
}

type formattedQualityGateEvaluationSummary struct {
	ID        string            `json:"id"`
	Subject   map[string]string `json:"subject"`
	CreatedAt string            `json:"createdAt,omitempty"`
}

// FormatQualityGateEvaluationList returns the evaluations of one page.
func FormatQualityGateEvaluationList(raw string, page int) (string, error) {
	input, _, err := ParseJSON[qualityGateEvaluationListInput](raw)
	if err != nil {
		return "", err
	}
	evaluations := make([]formattedQualityGateEvaluationSummary, 0, len(input.Elements))
	for _, e := range input.Elements {
		subject := e.Subject
		if subject == nil {
			subject = map[string]string{}
		}
		evaluations = append(evaluations, formattedQualityGateEvaluationSummary{ID: e.ID, Subject: subject, CreatedAt: e.CreatedAt})
	}
	return FormatJSON(struct {
		Evaluations []formattedQualityGateEvaluationSummary `json:"evaluations"`
		Page        int                                     `json:"page"`
		HasMore     bool                                    `json:"hasMore"`
	}{Evaluations: evaluations, Page: page, HasMore: input.HasNextPage})
}

// FormatQualityGateAttestationList returns the attestations of one page as the
// Control Plane gives them: every field of an attestation is part of the record.
func FormatQualityGateAttestationList(raw string, page int) (string, error) {
	input, _, err := ParseJSON[struct {
		Elements    []json.RawMessage `json:"elements"`
		HasNextPage bool              `json:"hasNextPage"`
	}](raw)
	if err != nil {
		return "", err
	}
	attestations := input.Elements
	if attestations == nil {
		attestations = []json.RawMessage{}
	}
	return FormatJSON(struct {
		Attestations []json.RawMessage `json:"attestations"`
		Page         int               `json:"page"`
		HasMore      bool              `json:"hasMore"`
	}{Attestations: attestations, Page: page, HasMore: input.HasNextPage})
}

// FormatQualityGateObject compacts a gate, an evaluation or an attestation
// result. They hold no field the model does not need: the spec is what an
// update sends back, and every check member names the execution to load.
func FormatQualityGateObject(raw string) (string, error) {
	var out bytes.Buffer
	if err := json.Compact(&out, []byte(raw)); err != nil {
		return "", fmt.Errorf("invalid JSON response: %w", err)
	}
	return out.String(), nil
}
