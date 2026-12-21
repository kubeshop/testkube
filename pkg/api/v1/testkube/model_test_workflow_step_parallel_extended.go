package testkube

import "strings"

func (w *TestWorkflowStepParallel) ContainsExecuteAction() bool {
	if w.Execute != nil && (len(w.Execute.Tests) != 0 || len(w.Execute.Workflows) != 0) {
		return true
	}

	steps := append(w.Setup, append(w.Steps, w.After...)...)
	for _, step := range steps {
		if step.ContainsExecuteAction() {
			return true
		}
	}

	return false
}

// AgentSteps returns the agent operation of the parallel step, then the ones of its
// nested steps.
func (w *TestWorkflowStepParallel) AgentSteps() []TestWorkflowStepAgent {
	return w.agentSteps(false)
}

// agentSteps is TestWorkflowStep.agentSteps for a parallel step. The runner gives the optional
// and negative flags of the parallel step to its own agent operation, and a parallel step whose
// count or maximum count is the literal 0 starts no worker.
func (w *TestWorkflowStepParallel) agentSteps(requiredOnly bool) []TestWorkflowStepAgent {
	if requiredOnly && w.startsNoWorker() {
		return nil
	}
	var agents []TestWorkflowStepAgent
	if w.Agent != nil && (!requiredOnly || (!w.Optional && !w.Negative)) {
		agents = append(agents, *w.Agent)
	}
	for _, steps := range [][]TestWorkflowStep{w.Setup, w.Steps, w.After} {
		for i := range steps {
			agents = append(agents, steps[i].agentSteps(requiredOnly)...)
		}
	}
	return agents
}

// startsNoWorker reports whether the spec starts no worker for sure. The runner replaces count
// with maxCount when maxCount is set (GetParamsSpec in the toolkit), so only a literal maxCount of
// 0, or a literal count of 0 with no maxCount, gives no worker. Another value is checked.
func (w *TestWorkflowStepParallel) startsNoWorker() bool {
	isZero := func(value *BoxedString) bool { return value != nil && strings.TrimSpace(value.Value) == "0" }
	return isZero(w.MaxCount) || (w.MaxCount == nil && isZero(w.Count))
}

func (w *TestWorkflowStepParallel) GetTemplateRefs() []TestWorkflowTemplateRef {
	var templateRefs []TestWorkflowTemplateRef

	if w.Template != nil {
		templateRefs = append(templateRefs, *w.Template)
	}

	steps := append(w.Setup, append(w.Steps, w.After...)...)
	for _, step := range steps {
		templateRefs = append(templateRefs, step.GetTemplateRefs()...)
	}

	return templateRefs
}

func (w *TestWorkflowStepParallel) HasService(name string) bool {
	steps := append(w.Setup, append(w.Steps, w.After...)...)
	for _, step := range steps {
		if step.HasService(name) {
			return true
		}
	}

	if _, ok := w.Services[name]; ok {
		return true
	}

	return false
}
