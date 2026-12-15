package formatters

import (
	"errors"
	"fmt"

	"github.com/pmezard/go-difflib/difflib"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/internal/crdcommon"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	testworkflowmappers "github.com/kubeshop/testkube/pkg/mapper/testworkflows"
)

// workflowDiffContext is how many unchanged lines a diff shows around each change.
const workflowDiffContext = 3

// executedWorkflow is a Test Workflow definition as update_workflow takes it. It leaves out the
// status and timestamps of the stored snapshot, which change on every run.
type executedWorkflow struct {
	APIVersion  string                           `json:"apiVersion"`
	Kind        string                           `json:"kind"`
	Metadata    executedWorkflowMetadata         `json:"metadata"`
	Description string                           `json:"description,omitempty"`
	Spec        testworkflowsv1.TestWorkflowSpec `json:"spec"`
}

type executedWorkflowMetadata struct {
	Name        string            `json:"name"`
	Namespace   string            `json:"namespace,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	Annotations map[string]string `json:"annotations,omitempty"`
}

// FormatExecutionWorkflow returns, as YAML, the Test Workflow definition an execution ran with:
// as it was written, or with resolved after template expansion and variable substitution.
func FormatExecutionWorkflow(raw string, resolved bool) (string, error) {
	exec, err := parseExecution(raw)
	if err != nil {
		return "", err
	}
	definition, err := executionWorkflowYAML(exec, resolved)
	if err != nil {
		return "", err
	}
	header := fmt.Sprintf("# Test Workflow definition of Execution %q (%s), %s.\n", exec.Name, exec.Id, workflowForm(resolved))
	return header + definition, nil
}

// FormatExecutionWorkflowDiff returns a unified diff of the definitions two executions ran with,
// or a sentence when they are the same.
func FormatExecutionWorkflowDiff(rawBase, raw string, resolved bool) (string, error) {
	base, err := parseExecution(rawBase)
	if err != nil {
		return "", err
	}
	exec, err := parseExecution(raw)
	if err != nil {
		return "", err
	}
	baseDefinition, err := executionWorkflowYAML(base, resolved)
	if err != nil {
		return "", err
	}
	definition, err := executionWorkflowYAML(exec, resolved)
	if err != nil {
		return "", err
	}

	diff, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
		A:        difflib.SplitLines(baseDefinition),
		B:        difflib.SplitLines(definition),
		FromFile: fmt.Sprintf("%s (%s)", base.Name, base.Id),
		ToFile:   fmt.Sprintf("%s (%s)", exec.Name, exec.Id),
		Context:  workflowDiffContext,
	})
	if err != nil {
		return "", err
	}
	if diff == "" {
		return fmt.Sprintf("Executions %q and %q ran the same Test Workflow definition (%s).", base.Name, exec.Name, workflowForm(resolved)), nil
	}

	baseWorkflow, workflow := selectedWorkflow(base, resolved).Name, selectedWorkflow(exec, resolved).Name
	if baseWorkflow != workflow {
		diff = fmt.Sprintf("Note: these Executions ran different Test Workflows, %q and %q.\n", baseWorkflow, workflow) + diff
	}
	return diff, nil
}

func parseExecution(raw string) (*testkube.TestWorkflowExecution, error) {
	exec, isEmpty, err := ParseJSON[testkube.TestWorkflowExecution](raw)
	if err != nil {
		return nil, err
	}
	if isEmpty {
		return nil, errors.New("the execution record is empty")
	}
	return &exec, nil
}

func selectedWorkflow(exec *testkube.TestWorkflowExecution, resolved bool) *testkube.TestWorkflow {
	if resolved {
		return exec.ResolvedWorkflow
	}
	return exec.Workflow
}

func workflowForm(resolved bool) string {
	if resolved {
		return "after template expansion and variable substitution"
	}
	return "as it was written"
}

func executionWorkflowYAML(exec *testkube.TestWorkflowExecution, resolved bool) (string, error) {
	workflow := selectedWorkflow(exec, resolved)
	if workflow == nil && resolved {
		return "", fmt.Errorf("execution %q has no resolved definition stored; call the tool again without resolved to get the definition as it was written", exec.Name)
	}
	if workflow == nil {
		return "", fmt.Errorf("execution %q has no Test Workflow definition stored", exec.Name)
	}

	spec := testworkflowsv1.TestWorkflowSpec{}
	if workflow.Spec != nil {
		spec = testworkflowmappers.MapSpecAPIToKube(*workflow.Spec)
	}
	out, err := crdcommon.SerializeCRD(executedWorkflow{
		APIVersion: testworkflowsv1.GroupVersion.String(),
		Kind:       "TestWorkflow",
		Metadata: executedWorkflowMetadata{
			Name:        workflow.Name,
			Namespace:   workflow.Namespace,
			Labels:      workflow.Labels,
			Annotations: workflow.Annotations,
		},
		Description: workflow.Description,
		Spec:        spec,
	}, crdcommon.SerializeOptions{})
	if err != nil {
		return "", err
	}
	return string(out), nil
}
