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
		UpdatedAt        string                        `json:"updatedAt"`
		GitOpsRunner     string                        `json:"gitOpsRunner"`
		LatestEvaluation *qualityGateEvaluationOutcome `json:"latestEvaluation"`
	} `json:"elements"`
	HasNextPage bool `json:"hasNextPage"`
}

// qualityGateEvaluationOutcome is the part of an evaluation that says how it
// stands, without the members of each check.
type qualityGateEvaluationOutcome struct {
	ID             string            `json:"id,omitempty"`
	Subject        map[string]string `json:"subject,omitempty"`
	Verdict        string            `json:"verdict"`
	ComputedResult string            `json:"computedResult,omitempty"`
	Waived         bool              `json:"waived,omitempty"`
	BlockingChecks []string          `json:"blockingChecks,omitempty"`
	Stale          bool              `json:"stale,omitempty"`
	EvaluatedAt    string            `json:"evaluatedAt,omitempty"`
}

type formattedQualityGateSummary struct {
	ID               string                        `json:"id"`
	Name             string                        `json:"name"`
	Description      string                        `json:"description,omitempty"`
	Subject          []string                      `json:"subject"`
	Checks           []string                      `json:"checks"`
	UpdatedAt        string                        `json:"updatedAt,omitempty"`
	GitOpsRunner     string                        `json:"gitOpsRunner,omitempty"`
	LatestEvaluation *qualityGateEvaluationOutcome `json:"latestEvaluation,omitempty"`
}

// FormatQualityGateList returns the gates of one page with their check names
// and the outcome of their newest evaluation, leaving the rest of each spec and
// the check results to get_quality_gate and get_quality_gate_evaluation.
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
			ID:           g.ID,
			Name:         g.Name,
			Description:  g.Spec.Description,
			Subject:      subject,
			Checks:       checks,
			UpdatedAt:    g.UpdatedAt,
			GitOpsRunner: g.GitOpsRunner,
			// Without members the outcome stays small; the evaluation holds them.
			LatestEvaluation: g.LatestEvaluation,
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

type qualityGateEvaluationHistoryInput struct {
	Elements []struct {
		qualityGateEvaluationOutcome
		Checks []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
			Error  string `json:"error"`
		} `json:"checks"`
	} `json:"elements"`
	HasNextPage bool `json:"hasNextPage"`
}

type formattedQualityGateCheckStatus struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

type formattedQualityGateHistoryEntry struct {
	Verdict        string                            `json:"verdict"`
	ComputedResult string                            `json:"computedResult,omitempty"`
	Waived         bool                              `json:"waived,omitempty"`
	BlockingChecks []string                          `json:"blockingChecks,omitempty"`
	EvaluatedAt    string                            `json:"evaluatedAt,omitempty"`
	Checks         []formattedQualityGateCheckStatus `json:"checks"`
}

// FormatQualityGateEvaluationHistory returns one page of an evaluation's past
// outcomes, newest first, with the status of each check but not its members:
// the ID and subject are the evaluation's and repeat in every entry.
func FormatQualityGateEvaluationHistory(raw string, page int) (string, error) {
	input, _, err := ParseJSON[qualityGateEvaluationHistoryInput](raw)
	if err != nil {
		return "", err
	}
	history := make([]formattedQualityGateHistoryEntry, 0, len(input.Elements))
	for _, e := range input.Elements {
		checks := make([]formattedQualityGateCheckStatus, 0, len(e.Checks))
		for _, c := range e.Checks {
			checks = append(checks, formattedQualityGateCheckStatus{Name: c.Name, Status: c.Status, Error: c.Error})
		}
		history = append(history, formattedQualityGateHistoryEntry{
			Verdict:        e.Verdict,
			ComputedResult: e.ComputedResult,
			Waived:         e.Waived,
			BlockingChecks: e.BlockingChecks,
			EvaluatedAt:    e.EvaluatedAt,
			Checks:         checks,
		})
	}
	return FormatJSON(struct {
		History []formattedQualityGateHistoryEntry `json:"history"`
		Page    int                                `json:"page"`
		HasMore bool                               `json:"hasMore"`
	}{History: history, Page: page, HasMore: input.HasNextPage})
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
