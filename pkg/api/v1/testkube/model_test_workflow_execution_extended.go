package testkube

import (
	"encoding/json"
	"fmt"

	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/utils"
)

type TestWorkflowExecutions []TestWorkflowExecution

func (executions TestWorkflowExecutions) Table() (header []string, output [][]string) {
	header = []string{"Id", "Name", "Test Workflow Name", "Status", "Reason", "Labels", "Tags"}

	for _, e := range executions {
		status := "unknown"
		reason := ""
		if e.Result != nil && e.Result.Status != nil {
			status = string(*e.Result.Status)
			reason = e.Result.StatusDetails.Label()
		}

		output = append(output, []string{
			e.Id,
			e.Name,
			e.Workflow.Name,
			status,
			reason,
			MapToString(e.Workflow.Labels),
			MapToString(e.Tags),
		})
	}

	return
}

func (e *TestWorkflowExecution) ConvertDots(fn func(string) string) *TestWorkflowExecution {
	e.Workflow.ConvertDots(fn)
	e.ResolvedWorkflow.ConvertDots(fn)
	if e.Tags != nil {
		e.Tags = convertDotsInMap(e.Tags, fn)
	}
	return e
}

func (e *TestWorkflowExecution) EscapeDots() *TestWorkflowExecution {
	return e.ConvertDots(utils.EscapeDots)
}

func (e *TestWorkflowExecution) UnscapeDots() *TestWorkflowExecution {
	return e.ConvertDots(utils.UnescapeDots)
}

func (e *TestWorkflowExecution) GetNamespace(defaultNamespace string) string {
	if e.Namespace == "" {
		return defaultNamespace
	}
	return e.Namespace
}

func (e *TestWorkflowExecution) ContainsExecuteAction() bool {
	if e == nil {
		return false
	}

	if e.ResolvedWorkflow == nil || e.ResolvedWorkflow.Spec == nil {
		return false
	}

	steps := append(e.ResolvedWorkflow.Spec.Setup, append(e.ResolvedWorkflow.Spec.Steps, e.ResolvedWorkflow.Spec.After...)...)
	for _, step := range steps {
		if step.ContainsExecuteAction() {
			return true
		}
	}

	return false
}

// AgentSteps returns the agent operation of each step in the resolved workflow of the
// execution, nested steps and parallel steps included. A caller that checks which AI
// Agents the execution can run reads them here, because the workflow pod cannot change
// the stored workflow.
func (e *TestWorkflowExecution) AgentSteps() []TestWorkflowStepAgent {
	return e.agentSteps(false)
}

// RequiredAgentSteps returns the agent operations whose failure fails the execution. It leaves
// out an optional or negative step, a step that runs only on a condition such as "failed", the
// steps under such a step, and a parallel step that starts no worker. A check before the
// execution starts can then fail the execution only for a step that would fail it.
func (e *TestWorkflowExecution) RequiredAgentSteps() []TestWorkflowStepAgent {
	return e.agentSteps(true)
}

func (e *TestWorkflowExecution) agentSteps(requiredOnly bool) []TestWorkflowStepAgent {
	if e == nil || e.ResolvedWorkflow == nil || e.ResolvedWorkflow.Spec == nil {
		return nil
	}

	spec := e.ResolvedWorkflow.Spec
	var agents []TestWorkflowStepAgent
	for _, steps := range [][]TestWorkflowStep{spec.Setup, spec.Steps, spec.After} {
		for i := range steps {
			agents = append(agents, steps[i].agentSteps(requiredOnly)...)
		}
	}
	return agents
}

func (e *TestWorkflowExecution) GetTemplateRefs() []TestWorkflowTemplateRef {
	if e == nil {
		return nil
	}

	if e.ResolvedWorkflow == nil || e.ResolvedWorkflow.Spec == nil {
		return nil
	}

	var templateRefs []TestWorkflowTemplateRef
	steps := append(e.ResolvedWorkflow.Spec.Setup, append(e.ResolvedWorkflow.Spec.Steps, e.ResolvedWorkflow.Spec.After...)...)
	for _, step := range steps {
		templateRefs = append(templateRefs, step.GetTemplateRefs()...)
	}

	return templateRefs
}

// InitializationError ends an execution that never started. The reason is the code for the error.
// A reader gets the cause from the code and does not read the words of the message.
func (e *TestWorkflowExecution) InitializationError(header, reason string, err error) {
	e.Result.Status = common.Ptr(ABORTED_TestWorkflowStatus)
	e.Result.PredictedStatus = e.Result.Status
	e.Result.FinishedAt = e.ScheduledAt
	e.Result.Initialization.Status = common.Ptr(ABORTED_TestWorkflowStepStatus)
	e.Result.Initialization.FinishedAt = e.ScheduledAt
	e.Result.Initialization.ErrorMessage = err.Error()
	e.Result.Initialization.ErrorReason = reason
	if header != "" {
		// The stored message must stay plain text on one line. The API, the CLI and telemetry read it without a renderer.
		e.Result.Initialization.ErrorMessage = fmt.Sprintf("%s: %s", header, e.Result.Initialization.ErrorMessage)
	}
	for ref, step := range e.Result.Steps {
		step.Status = common.Ptr(SKIPPED_TestWorkflowStepStatus)
		step.FinishedAt = e.ScheduledAt
		e.Result.Steps[ref] = step
	}
	e.Result.HealDuration(e.ScheduledAt)
	// The execution never reached a runner, so the control plane is the actor of the stop.
	e.Result.StatusDetails = e.Result.ClassifyStatus(nil, Stop{
		Code:   string(ABORTED_TestWorkflowStatus),
		Actor:  StopActorControlPlane,
		Reason: StopReason(reason),
	})
}

func (e *TestWorkflowExecution) FailedToInitialize() bool {
	return e.Result.Status != nil && *e.Result.Status == ABORTED_TestWorkflowStatus && e.Result.QueuedAt.IsZero()
}

func (e *TestWorkflowExecution) GetParallelStepReference(nameOrReference string) string {
	if e == nil {
		return ""
	}

	for _, signature := range e.Signature {
		ref := signature.GetParallelStepReference(nameOrReference)
		if ref != "" {
			return ref
		}
	}

	return ""
}

func (e *TestWorkflowExecution) Assigned() bool {
	return e.Result.IsFinished() || len(e.Signature) > 0
}

// LogFields returns human-readable structured logging key/value pairs describing the
// execution, so logs carry context (workflow name, trigger/source) beyond the execution ID.
// It is null-safe for the optional Workflow and RunningContext fields.
func (e *TestWorkflowExecution) LogFields() []any {
	if e == nil {
		return nil
	}

	fields := []any{"executionId", e.Id}
	if e.Workflow != nil {
		fields = append(fields, "workflowName", e.Workflow.Name)
	}
	if e.RunningContext != nil && e.RunningContext.Actor != nil {
		if e.RunningContext.Actor.Type_ != nil {
			fields = append(fields, "runContextType", string(*e.RunningContext.Actor.Type_))
		}
		if e.RunningContext.Actor.Name != "" {
			fields = append(fields, "runContextName", e.RunningContext.Actor.Name)
		}
	}
	return fields
}

func (e *TestWorkflowExecution) Clone() *TestWorkflowExecution {
	if e == nil {
		return nil
	}
	v, _ := json.Marshal(e)
	result := TestWorkflowExecution{}
	_ = json.Unmarshal(v, &result)
	return &result
}

// EffectiveLineage is the execution's lineage, synthesized when the record
// carries none.
//
// Lineage is written for every execution from the moment it exists, but rows
// written before it did have none, and backfilling them would rewrite the whole
// table. Those rows mean exactly what an original run means - no base, itself as
// the chain root, attempt one - so the default is computed here rather than
// stored. Deriving it in one place keeps the two repositories from disagreeing.
func (e *TestWorkflowExecution) EffectiveLineage() TestWorkflowExecutionLineage {
	if e == nil {
		return TestWorkflowExecutionLineage{}
	}
	if e.Lineage != nil {
		lineage := *e.Lineage
		// An old row read through a path that filled in a partial record still
		// has to come back coherent, so the same defaults apply field by field.
		if lineage.RootId == "" {
			lineage.RootId = e.Id
		}
		if lineage.Attempt == 0 {
			lineage.Attempt = 1
		}
		return lineage
	}
	return TestWorkflowExecutionLineage{RootId: e.Id, Attempt: 1}
}

// ApplyEffectiveLineage fills in the lineage a reader should see, so that an
// execution recorded before the columns existed does not come back without one.
//
// Storage keeps those rows sparse - NULL means "written before lineage" and is
// never backfilled - but the contract every consumer is given is that lineage
// is present on every execution, an original run being its own root at attempt
// 1. Without this the API omits it for legacy rows while the pod synthesizes
// it, so the same execution answers differently depending on who asks, and a
// client cannot group a legacy original with the reruns that descend from it.
func (e *TestWorkflowExecution) ApplyEffectiveLineage() {
	if e == nil {
		return
	}
	lineage := e.EffectiveLineage()
	e.Lineage = &lineage
}
