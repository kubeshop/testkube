package testkube

import (
	"slices"
	"strings"

	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/kubeshop/testkube/internal/common"
)

const (
	TestStartSubject = "agentevents.test.start"
	TestStopSubject  = "agentevents.test.stop"
)

// check if Event implements model generic event type
var _ Trigger = Event{}

// Trigger for generic events
type Trigger interface {
	GetResourceId() string
}

func NewEvent(t *EventType, resource *EventResource, id string) Event {
	return Event{
		Id:         uuid.NewString(),
		ResourceId: id,
		Resource:   resource,
		Type_:      t,
	}
}

func NewEventQueueTestWorkflow(execution *TestWorkflowExecution, groupId string) Event {
	return Event{
		Id:                    uuid.NewString(),
		GroupId:               groupId,
		Type_:                 EventQueueTestWorkflow,
		TestWorkflowExecution: execution,
	}
}

func NewEventStartTestWorkflow(execution *TestWorkflowExecution, groupId string) Event {
	return Event{
		Id:                    uuid.NewString(),
		GroupId:               groupId,
		Type_:                 EventStartTestWorkflow,
		TestWorkflowExecution: execution,
	}
}

func NewEventEndTestWorkflowSuccess(execution *TestWorkflowExecution, groupId string) Event {
	return Event{
		Id:                    uuid.NewString(),
		GroupId:               groupId,
		Type_:                 EventEndTestWorkflowSuccess,
		TestWorkflowExecution: execution,
		Resource:              common.Ptr(TESTWORKFLOWEXECUTION_EventResource),
		ResourceId:            execution.Id,
	}
}

func NewEventEndTestWorkflowFailed(execution *TestWorkflowExecution, groupId string) Event {
	return Event{
		Id:                    uuid.NewString(),
		GroupId:               groupId,
		Type_:                 EventEndTestWorkflowFailed,
		TestWorkflowExecution: execution,
		Resource:              common.Ptr(TESTWORKFLOWEXECUTION_EventResource),
		ResourceId:            execution.Id,
	}
}

func NewEventEndTestWorkflowAborted(execution *TestWorkflowExecution, groupId string) Event {
	return Event{
		Id:                    uuid.NewString(),
		GroupId:               groupId,
		Type_:                 EventEndTestWorkflowAborted,
		TestWorkflowExecution: execution,
		Resource:              common.Ptr(TESTWORKFLOWEXECUTION_EventResource),
		ResourceId:            execution.Id,
	}
}

func NewEventEndTestWorkflowCanceled(execution *TestWorkflowExecution, groupId string) Event {
	return Event{
		Id:                    uuid.NewString(),
		GroupId:               groupId,
		Type_:                 EventEndTestWorkflowCanceled,
		TestWorkflowExecution: execution,
		Resource:              common.Ptr(TESTWORKFLOWEXECUTION_EventResource),
		ResourceId:            execution.Id,
	}
}

func NewEventEndTestWorkflowNotPassed(execution *TestWorkflowExecution, groupId string) Event {
	return Event{
		Id:                    uuid.NewString(),
		GroupId:               groupId,
		Type_:                 EventEndTestWorkflowNotPassed,
		TestWorkflowExecution: execution,
		Resource:              common.Ptr(TESTWORKFLOWEXECUTION_EventResource),
		ResourceId:            execution.Id,
	}
}

func (e Event) Type() EventType {
	if e.Type_ != nil {
		return *e.Type_
	}
	return EventType("")
}

func (e Event) IsSuccess() bool {
	return strings.Contains(e.Type().String(), "success")
}

func (e Event) Log() []any {
	var id, name, eventType, labelsStr string
	var labels map[string]string

	if e.TestWorkflowExecution != nil {
		id = e.TestWorkflowExecution.Id
		name = e.TestWorkflowExecution.Name
		if e.TestWorkflowExecution.Workflow != nil {
			labels = e.TestWorkflowExecution.Workflow.Labels
		}
	} else if e.TestSuiteExecution != nil {
		id = e.TestSuiteExecution.Id
		name = e.TestSuiteExecution.Name
		labels = e.TestSuiteExecution.Labels
	} else if e.TestExecution != nil {
		id = e.TestExecution.Id
		name = e.TestExecution.Name
		labels = e.TestExecution.Labels
	} else if e.QualityGateVerdictChange != nil {
		labels = e.QualityGateVerdictChange.Labels()
	}

	if e.Type_ != nil {
		eventType = e.Type_.String()
	}

	for k, v := range labels {
		labelsStr += k + "=" + v + " "
	}

	resource := ""
	if e.Resource != nil {
		resource = string(*e.Resource)
	}

	fields := []any{
		"id", e.Id,
		"type", eventType,
		"resource", resource,
		"resourceId", e.ResourceId,
		"executionName", name,
		"executionId", id,
		"labels", labelsStr,
	}
	if change := e.QualityGateVerdictChange; change != nil {
		fields = append(fields,
			"qualityGateId", change.GateId,
			"qualityGateName", change.GateName,
			"evaluationId", change.EvaluationId,
		)
	}
	return fields
}

func (e Event) Valid(groupId, selector string, types []EventType) (matchedTypes []EventType, valid bool) {
	if groupId != "" && e.GroupId != groupId {
		return nil, false
	}

	matchedTypes = e.matchingTypes(types)
	if len(matchedTypes) == 0 {
		return nil, false
	}

	if selector == "" {
		return matchedTypes, true
	}
	parsed, err := labels.Parse(selector)
	if err != nil {
		return nil, false
	}
	return matchedTypes, parsed.Matches(labels.Set(e.selectorLabels()))
}

// selectorLabels returns the labels a webhook selector matches: those of the test workflow, test
// suite or test execution, or for a Quality Gate verdict change those of the gate and its evaluation.
func (e Event) selectorLabels() map[string]string {
	switch {
	case e.TestWorkflowExecution != nil:
		if e.TestWorkflowExecution.Workflow != nil {
			return e.TestWorkflowExecution.Workflow.Labels
		}
		return nil
	case e.TestSuiteExecution != nil:
		return e.TestSuiteExecution.Labels
	case e.TestExecution != nil:
		return e.TestExecution.Labels
	case e.QualityGateVerdictChange != nil:
		return e.QualityGateVerdictChange.Labels()
	}
	return nil
}

// matchingTypes returns the subscribed types the event matches, in the order given.
func (e Event) matchingTypes(types []EventType) []EventType {
	var matched []EventType
	for _, t := range types {
		if e.matchesType(t) {
			matched = append(matched, t)
		}
	}
	return matched
}

// matchesType reports whether the event matches one subscribed type: a failure-cause type by the
// execution's status details, a become type by any of its regular types, any other type exactly.
func (e Event) matchesType(t EventType) bool {
	if detailsType, ok := t.causeStatusDetailsType(); ok {
		return e.hasFailureCause(detailsType)
	}
	if !t.IsBecome() {
		return t == e.Type()
	}
	return slices.Contains(t.MapBecomeToRegular(), e.Type())
}

// hasFailureCause reports whether the event is the not-passed end event of an execution whose
// status details carry the type.
func (e Event) hasFailureCause(detailsType StatusDetailsType) bool {
	if e.Type() != END_TESTWORKFLOW_NOT_PASSED_EventType || e.TestWorkflowExecution == nil {
		return false
	}
	result := e.TestWorkflowExecution.Result
	return result != nil && result.StatusDetails != nil && StatusDetailsType(result.StatusDetails.Type_) == detailsType
}

// GetResourceId implmenents generic event trigger
func (e Event) GetResourceId() string {
	return e.ResourceId
}
