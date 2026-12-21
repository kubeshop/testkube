package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/kubeshop/testkube/pkg/mcp/formatters"
)

// Quality Gate tools manage the Quality Gates of the session's environment and
// read their verdicts. A gate judges existing Test Workflow Executions and gives
// one verdict per subject (a set of execution tag values, such as release=2.1).
// doc.go describes how they depend on the Control Plane.

const (
	qualityGateDefaultPageSize = 25
	qualityGateMaxPageSize     = 100
)

// QualityGatePageParams selects one page of a Quality Gate list.
type QualityGatePageParams struct {
	Page     int
	PageSize int
}

// QualityGateListParams selects one page of the Quality Gates. A non-empty
// TextSearch keeps the gates whose name or description contains it.
type QualityGateListParams struct {
	QualityGatePageParams
	TextSearch string
}

// QualityGateInput is the body of a Quality Gate create or update. Spec is
// passed through as JSON: the Control Plane validates it.
type QualityGateInput struct {
	Name string          `json:"name"`
	Spec json.RawMessage `json:"spec"`
}

// QualityGateAttestationInput is the body of a new attestation.
type QualityGateAttestationInput struct {
	Kind   string            `json:"kind"`
	Check  string            `json:"check,omitempty"`
	Reason string            `json:"reason,omitempty"`
	Inputs map[string]string `json:"inputs,omitempty"`
}

// QualityGateLister lists the Quality Gates of the environment.
type QualityGateLister interface {
	ListQualityGates(ctx context.Context, params QualityGateListParams) (string, error)
}

// QualityGateGetter returns a Quality Gate by ID.
type QualityGateGetter interface {
	GetQualityGate(ctx context.Context, gateID string) (string, error)
}

// QualityGateCreator creates a Quality Gate.
type QualityGateCreator interface {
	CreateQualityGate(ctx context.Context, input QualityGateInput) (string, error)
}

// QualityGateUpdater replaces a Quality Gate's name and spec.
type QualityGateUpdater interface {
	UpdateQualityGate(ctx context.Context, gateID string, input QualityGateInput) (string, error)
}

// QualityGateDeleter deletes a Quality Gate.
type QualityGateDeleter interface {
	DeleteQualityGate(ctx context.Context, gateID string) error
}

// QualityGateEvaluationLister lists the evaluations of a Quality Gate.
type QualityGateEvaluationLister interface {
	ListQualityGateEvaluations(ctx context.Context, gateID string, params QualityGatePageParams) (string, error)
}

// QualityGateEvaluationCreator creates the evaluation of a subject. The Control
// Plane answers 409 when the subject already has one.
type QualityGateEvaluationCreator interface {
	CreateQualityGateEvaluation(ctx context.Context, gateID string, subject map[string]string) (string, error)
}

// QualityGateEvaluationGetter returns an evaluation with its latest stored
// outcome, which says whether it is stale.
type QualityGateEvaluationGetter interface {
	GetQualityGateEvaluation(ctx context.Context, gateID, evaluationID string) (string, error)
}

// QualityGateEvaluationRecomputer decides an evaluation's outcome again from the
// gate as it is now and the latest finished Executions in its subject.
type QualityGateEvaluationRecomputer interface {
	RecomputeQualityGateEvaluation(ctx context.Context, gateID, evaluationID string) (string, error)
}

// QualityGateEvaluationHistoryLister lists the past outcomes of an evaluation,
// newest first.
type QualityGateEvaluationHistoryLister interface {
	ListQualityGateEvaluationSnapshots(ctx context.Context, gateID, evaluationID string, params QualityGatePageParams) (string, error)
}

// QualityGateEvaluationDeleter deletes an evaluation.
type QualityGateEvaluationDeleter interface {
	DeleteQualityGateEvaluation(ctx context.Context, gateID, evaluationID string) error
}

// QualityGateAttestationLister lists the attestations of an evaluation.
type QualityGateAttestationLister interface {
	ListQualityGateAttestations(ctx context.Context, gateID, evaluationID string, params QualityGatePageParams) (string, error)
}

// QualityGateAttestationCreator records a person's decision on an evaluation.
type QualityGateAttestationCreator interface {
	CreateQualityGateAttestation(ctx context.Context, gateID, evaluationID string, input QualityGateAttestationInput) (string, error)
}

// QualityGateRenamer reads a gate to keep its name and then replaces it.
type QualityGateRenamer interface {
	QualityGateGetter
	QualityGateUpdater
}

// ListQualityGates creates a tool for listing the Quality Gates of the environment.
func ListQualityGates(client QualityGateLister) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	tool = mcp.NewTool("list_quality_gates",
		readOnlyTool(),
		mcp.WithDescription(ListQualityGatesDescription),
		mcp.WithString("textSearch", mcp.Description(QualityGateSearchDescription)),
		mcp.WithNumber("page", mcp.Description(PageDescription)),
		mcp.WithNumber("pageSize", mcp.Description(QualityGatePageSizeDescription)),
	)

	handler = func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		page, err := qualityGatePageParams(request)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		textSearch, err := OptionalParam[string](request, "textSearch")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		params := QualityGateListParams{QualityGatePageParams: page, TextSearch: textSearch}
		result, err := client.ListQualityGates(ctx, params)
		if err != nil {
			return qualityGateError("list Quality Gates", err), nil
		}
		return qualityGateResult(formatters.FormatQualityGateList(result, params.Page))
	}

	return tool, handler
}

// GetQualityGate creates a tool for reading a Quality Gate's spec.
func GetQualityGate(client QualityGateGetter) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	tool = mcp.NewTool("get_quality_gate",
		readOnlyTool(),
		mcp.WithDescription(GetQualityGateDescription),
		mcp.WithString("gateId", mcp.Required(), mcp.Description(QualityGateIdDescription)),
	)

	handler = func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		gateID, err := RequiredParam[string](request, "gateId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		result, err := client.GetQualityGate(ctx, gateID)
		if err != nil {
			return qualityGateError("get Quality Gate", err), nil
		}
		return qualityGateResult(formatters.FormatQualityGateObject(result))
	}

	return tool, handler
}

// CreateQualityGate creates a tool for creating a Quality Gate.
func CreateQualityGate(client QualityGateCreator) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	tool = mcp.NewTool("create_quality_gate",
		additiveTool(),
		mcp.WithDescription(CreateQualityGateDescription),
		mcp.WithString("name", mcp.Required(), mcp.Description(QualityGateNameDescription)),
		mcp.WithObject("spec", mcp.Required(), mcp.Description(QualityGateSpecDescription)),
	)

	handler = func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		name, err := RequiredParam[string](request, "name")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		spec, err := qualityGateSpecParam(request)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		result, err := client.CreateQualityGate(ctx, QualityGateInput{Name: name, Spec: spec})
		if err != nil {
			return qualityGateError("create Quality Gate", err), nil
		}
		return qualityGateResult(formatters.FormatQualityGateObject(result))
	}

	return tool, handler
}

// UpdateQualityGate creates a tool for replacing a Quality Gate's spec, and
// optionally its name.
func UpdateQualityGate(client QualityGateRenamer) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	tool = mcp.NewTool("update_quality_gate",
		destructiveTool(),
		mcp.WithDescription(UpdateQualityGateDescription),
		mcp.WithString("gateId", mcp.Required(), mcp.Description(QualityGateIdDescription)),
		mcp.WithString("name", mcp.Description("New name. Omit to keep the current name.")),
		mcp.WithObject("spec", mcp.Required(), mcp.Description(QualityGateSpecDescription)),
	)

	handler = func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		gateID, err := RequiredParam[string](request, "gateId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		name, err := OptionalParam[string](request, "name")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		spec, err := qualityGateSpecParam(request)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		// The update replaces the whole gate, so a name the caller left out is
		// read from the gate rather than cleared.
		if name == "" {
			current, err := client.GetQualityGate(ctx, gateID)
			if err != nil {
				return qualityGateError("get Quality Gate", err), nil
			}
			var gate struct {
				Name string `json:"name"`
			}
			if err := json.Unmarshal([]byte(current), &gate); err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Failed to read the Quality Gate's name: %v", err)), nil
			}
			name = gate.Name
		}
		result, err := client.UpdateQualityGate(ctx, gateID, QualityGateInput{Name: name, Spec: spec})
		if err != nil {
			return qualityGateError("update Quality Gate", err), nil
		}
		return qualityGateResult(formatters.FormatQualityGateObject(result))
	}

	return tool, handler
}

// DeleteQualityGate creates a tool for deleting a Quality Gate.
func DeleteQualityGate(client QualityGateDeleter) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	tool = mcp.NewTool("delete_quality_gate",
		destructiveTool(),
		mcp.WithDescription(DeleteQualityGateDescription),
		mcp.WithString("gateId", mcp.Required(), mcp.Description(QualityGateIdDescription)),
	)

	handler = func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		gateID, err := RequiredParam[string](request, "gateId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if err := client.DeleteQualityGate(ctx, gateID); err != nil {
			return qualityGateError("delete Quality Gate", err), nil
		}
		return mcp.NewToolResultText(fmt.Sprintf("Deleted Quality Gate %s and its evaluations.", gateID)), nil
	}

	return tool, handler
}

// ListQualityGateEvaluations creates a tool for listing a gate's evaluations.
func ListQualityGateEvaluations(client QualityGateEvaluationLister) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	tool = mcp.NewTool("list_quality_gate_evaluations",
		readOnlyTool(),
		mcp.WithDescription(ListQualityGateEvaluationsDescription),
		mcp.WithString("gateId", mcp.Required(), mcp.Description(QualityGateIdDescription)),
		mcp.WithNumber("page", mcp.Description(PageDescription)),
		mcp.WithNumber("pageSize", mcp.Description(QualityGatePageSizeDescription)),
	)

	handler = func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		gateID, err := RequiredParam[string](request, "gateId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		params, err := qualityGatePageParams(request)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		result, err := client.ListQualityGateEvaluations(ctx, gateID, params)
		if err != nil {
			return qualityGateError("list evaluations", err), nil
		}
		return qualityGateResult(formatters.FormatQualityGateEvaluationList(result, params.Page))
	}

	return tool, handler
}

// CreateQualityGateEvaluation creates a tool that starts the evaluation of a
// subject and returns its first outcome. A subject that has one is a conflict:
// the Control Plane cannot look an evaluation up by subject, so the tool passes
// the conflict on rather than searching every page of evaluations for it.
func CreateQualityGateEvaluation(client QualityGateEvaluationCreator) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	tool = mcp.NewTool("create_quality_gate_evaluation",
		additiveTool(),
		mcp.WithDescription(CreateQualityGateEvaluationDescription),
		mcp.WithString("gateId", mcp.Required(), mcp.Description(QualityGateIdDescription)),
		mcp.WithObject("subject", mcp.Description(QualityGateSubjectDescription)),
	)

	handler = func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		gateID, err := RequiredParam[string](request, "gateId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		subject, err := stringMapParam(request, "subject")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		result, err := client.CreateQualityGateEvaluation(ctx, gateID, subject)
		if err != nil {
			return qualityGateError("create evaluation", err), nil
		}
		return qualityGateResult(formatters.FormatQualityGateObject(result))
	}

	return tool, handler
}

// GetQualityGateEvaluation creates a tool for reading an evaluation's verdict.
func GetQualityGateEvaluation(client QualityGateEvaluationGetter) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	tool = mcp.NewTool("get_quality_gate_evaluation",
		readOnlyTool(),
		mcp.WithDescription(GetQualityGateEvaluationDescription),
		mcp.WithString("gateId", mcp.Required(), mcp.Description(QualityGateIdDescription)),
		mcp.WithString("evaluationId", mcp.Required(), mcp.Description(QualityGateEvaluationIdDescription)),
	)

	handler = func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		gateID, err := RequiredParam[string](request, "gateId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		evaluationID, err := RequiredParam[string](request, "evaluationId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		result, err := client.GetQualityGateEvaluation(ctx, gateID, evaluationID)
		if err != nil {
			return qualityGateError("get evaluation", err), nil
		}
		return qualityGateResult(formatters.FormatQualityGateObject(result))
	}

	return tool, handler
}

// RecomputeQualityGateEvaluation creates a tool that decides an evaluation's
// outcome again, for the changes that do not update it on their own.
func RecomputeQualityGateEvaluation(client QualityGateEvaluationRecomputer) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	tool = mcp.NewTool("recompute_quality_gate_evaluation",
		additiveTool(),
		mcp.WithDescription(RecomputeQualityGateEvaluationDescription),
		mcp.WithString("gateId", mcp.Required(), mcp.Description(QualityGateIdDescription)),
		mcp.WithString("evaluationId", mcp.Required(), mcp.Description(QualityGateEvaluationIdDescription)),
	)

	handler = func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		gateID, err := RequiredParam[string](request, "gateId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		evaluationID, err := RequiredParam[string](request, "evaluationId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		result, err := client.RecomputeQualityGateEvaluation(ctx, gateID, evaluationID)
		if err != nil {
			return qualityGateError("recompute evaluation", err), nil
		}
		return qualityGateResult(formatters.FormatQualityGateObject(result))
	}

	return tool, handler
}

// ListQualityGateEvaluationHistory creates a tool for listing the outcomes an
// evaluation has had.
func ListQualityGateEvaluationHistory(client QualityGateEvaluationHistoryLister) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	tool = mcp.NewTool("list_quality_gate_evaluation_history",
		readOnlyTool(),
		mcp.WithDescription(ListQualityGateEvaluationHistoryDescription),
		mcp.WithString("gateId", mcp.Required(), mcp.Description(QualityGateIdDescription)),
		mcp.WithString("evaluationId", mcp.Required(), mcp.Description(QualityGateEvaluationIdDescription)),
		mcp.WithNumber("page", mcp.Description(PageDescription)),
		mcp.WithNumber("pageSize", mcp.Description(QualityGatePageSizeDescription)),
	)

	handler = func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		gateID, err := RequiredParam[string](request, "gateId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		evaluationID, err := RequiredParam[string](request, "evaluationId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		params, err := qualityGatePageParams(request)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		result, err := client.ListQualityGateEvaluationSnapshots(ctx, gateID, evaluationID, params)
		if err != nil {
			return qualityGateError("list evaluation history", err), nil
		}
		return qualityGateResult(formatters.FormatQualityGateEvaluationHistory(result, params.Page))
	}

	return tool, handler
}

// DeleteQualityGateEvaluation creates a tool for deleting an evaluation.
func DeleteQualityGateEvaluation(client QualityGateEvaluationDeleter) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	tool = mcp.NewTool("delete_quality_gate_evaluation",
		destructiveTool(),
		mcp.WithDescription(DeleteQualityGateEvaluationDescription),
		mcp.WithString("gateId", mcp.Required(), mcp.Description(QualityGateIdDescription)),
		mcp.WithString("evaluationId", mcp.Required(), mcp.Description(QualityGateEvaluationIdDescription)),
	)

	handler = func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		gateID, err := RequiredParam[string](request, "gateId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		evaluationID, err := RequiredParam[string](request, "evaluationId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if err := client.DeleteQualityGateEvaluation(ctx, gateID, evaluationID); err != nil {
			return qualityGateError("delete evaluation", err), nil
		}
		return mcp.NewToolResultText(fmt.Sprintf("Deleted evaluation %s of Quality Gate %s and its attestations.", evaluationID, gateID)), nil
	}

	return tool, handler
}

// ListQualityGateAttestations creates a tool for listing an evaluation's attestations.
func ListQualityGateAttestations(client QualityGateAttestationLister) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	tool = mcp.NewTool("list_quality_gate_attestations",
		readOnlyTool(),
		mcp.WithDescription(ListQualityGateAttestationsDescription),
		mcp.WithString("gateId", mcp.Required(), mcp.Description(QualityGateIdDescription)),
		mcp.WithString("evaluationId", mcp.Required(), mcp.Description(QualityGateEvaluationIdDescription)),
		mcp.WithNumber("page", mcp.Description(PageDescription)),
		mcp.WithNumber("pageSize", mcp.Description(QualityGatePageSizeDescription)),
	)

	handler = func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		gateID, err := RequiredParam[string](request, "gateId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		evaluationID, err := RequiredParam[string](request, "evaluationId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		params, err := qualityGatePageParams(request)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		result, err := client.ListQualityGateAttestations(ctx, gateID, evaluationID, params)
		if err != nil {
			return qualityGateError("list attestations", err), nil
		}
		return qualityGateResult(formatters.FormatQualityGateAttestationList(result, params.Page))
	}

	return tool, handler
}

// CreateQualityGateAttestation creates a tool for approving, rejecting,
// waiving, holding or releasing an evaluation.
func CreateQualityGateAttestation(client QualityGateAttestationCreator) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	tool = mcp.NewTool("create_quality_gate_attestation",
		additiveTool(),
		mcp.WithDescription(CreateQualityGateAttestationDescription),
		mcp.WithString("gateId", mcp.Required(), mcp.Description(QualityGateIdDescription)),
		mcp.WithString("evaluationId", mcp.Required(), mcp.Description(QualityGateEvaluationIdDescription)),
		mcp.WithString("kind", mcp.Required(), mcp.Description(QualityGateAttestationKindDescription), mcp.Enum("approve", "reject", "waive", "hold", "release")),
		mcp.WithString("check", mcp.Description("The manual check to approve or reject. Only for approve and reject.")),
		mcp.WithString("reason", mcp.Description("Why. Required for waive and hold. Up to 2000 characters.")),
		mcp.WithObject("inputs", mcp.Description(`Only for approve: a string value for each input of the manual check that has no default, e.g. {"changelogUrl": "https://example.com/releases/2.1"}.`)),
	)

	handler = func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		gateID, err := RequiredParam[string](request, "gateId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		evaluationID, err := RequiredParam[string](request, "evaluationId")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		kind, err := RequiredParam[string](request, "kind")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		check, err := OptionalParam[string](request, "check")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		reason, err := OptionalParam[string](request, "reason")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		inputs, err := stringMapParam(request, "inputs")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if len(inputs) == 0 {
			inputs = nil
		}
		result, err := client.CreateQualityGateAttestation(ctx, gateID, evaluationID, QualityGateAttestationInput{
			Kind: kind, Check: check, Reason: reason, Inputs: inputs,
		})
		if err != nil {
			return qualityGateError("create attestation", err), nil
		}
		return qualityGateResult(formatters.FormatQualityGateObject(result))
	}

	return tool, handler
}

// qualityGatePageParams reads page and pageSize, clamping pageSize to what the
// Control Plane accepts.
func qualityGatePageParams(request mcp.CallToolRequest) (QualityGatePageParams, error) {
	page, err := OptionalIntParam(request, "page")
	if err != nil {
		return QualityGatePageParams{}, err
	}
	pageSize, err := OptionalIntParamWithDefault(request, "pageSize", qualityGateDefaultPageSize)
	if err != nil {
		return QualityGatePageParams{}, err
	}
	return QualityGatePageParams{Page: max(page, 0), PageSize: min(max(pageSize, 1), qualityGateMaxPageSize)}, nil
}

// qualityGateSpecParam reads the spec object as JSON. A model may send the
// object as a JSON string, so a string is taken as its JSON.
func qualityGateSpecParam(request mcp.CallToolRequest) (json.RawMessage, error) {
	raw, ok := request.GetArguments()["spec"]
	if !ok || raw == nil {
		return nil, errors.New("missing required parameter: spec")
	}
	if s, ok := raw.(string); ok {
		if !json.Valid([]byte(s)) {
			return nil, errors.New("spec must be a JSON object")
		}
		return json.RawMessage(s), nil
	}
	if _, ok := raw.(map[string]any); !ok {
		return nil, fmt.Errorf("spec must be a JSON object, got %T", raw)
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("spec is malformed: %w", err)
	}
	return data, nil
}

// stringMapParam reads an optional object whose values are all strings.
func stringMapParam(request mcp.CallToolRequest, name string) (map[string]string, error) {
	raw, ok, err := OptionalParamOK[map[string]any](request, name)
	if err != nil {
		return nil, err
	}
	result := make(map[string]string, len(raw))
	if !ok {
		return result, nil
	}
	for k, v := range raw {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("%s value for key %q must be a string, got %T", name, k, v)
		}
		result[k] = s
	}
	return result, nil
}

func qualityGateResult(formatted string, err error) (*mcp.CallToolResult, error) {
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("Failed to format the result: %v", err)), nil
	}
	return mcp.NewToolResultText(formatted), nil
}

// qualityGateError turns a client error into a tool error. The Control Plane's
// problem details already say what to do next, so they are passed on as they are.
func qualityGateError(action string, err error) *mcp.CallToolResult {
	return mcp.NewToolResultError(fmt.Sprintf("Failed to %s: %v", action, err))
}
