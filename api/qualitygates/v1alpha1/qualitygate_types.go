package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	commonv1 "github.com/kubeshop/testkube/api/common/v1"
)

const (
	// QualityGateKind is the kind of a Quality Gate.
	QualityGateKind = "QualityGate"
	// QualityGateResource is the plural name of QualityGateKind.
	QualityGateResource = "qualitygates"

	// CollaboratorKindUser is a collaborator named by a user's email.
	CollaboratorKindUser = "user"

	// The types of a manual check's input.
	ManualInputTypeString  = "string"
	ManualInputTypeInteger = "integer"
	ManualInputTypeNumber  = "number"
	ManualInputTypeBoolean = "boolean"
)

//+kubebuilder:object:root=true
//+kubebuilder:subresource:status

// QualityGate is a policy that judges existing Test Workflow Executions and
// gives one verdict per subject. Quality Gates are environment-scoped in the
// Control Plane, and metadata.name is the gate's name.
// +kubebuilder:printcolumn:name="Subject",type=string,JSONPath=`.spec.subject`
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
type QualityGate struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   QualityGateSpec                     `json:"spec,omitempty"`
	Status commonv1.ControlPlaneResourceStatus `json:"status,omitempty"`
}

// QualityGateSpec is what a gate judges and how.
type QualityGateSpec struct {
	// Description of the gate.
	Description string `json:"description,omitempty"`
	// Subject lists the Execution tag keys that identify what is judged, such
	// as release, or repo and pr. Empty means one ongoing evaluation. It
	// cannot be changed once the gate exists.
	// +kubebuilder:validation:MaxItems=10
	Subject []string `json:"subject,omitempty"`
	// Where limits the Executions that count, for the whole gate.
	Where *QualityGateWhere `json:"where,omitempty"`
	// Checks are the gate's rules, in the order they are shown.
	// +kubebuilder:validation:MinItems=1
	Checks []QualityGateCheck `json:"checks"`
	// Decisions lists who may override the verdict of the gate's evaluations.
	Decisions *QualityGateDecisions `json:"decisions,omitempty"`
}

// QualityGateWhere limits the Executions a gate counts.
type QualityGateWhere struct {
	// Tags an Execution must have, matched exactly.
	Tags map[string]string `json:"tags,omitempty"`
}

// QualityGateCheck is one named rule: set exactly one of workflowRef, for a
// check decided by Test Workflow Executions, or manual, for a check a person
// approves. A workflowRef check that resolves to several Test Workflows passes
// when every one of them passes.
type QualityGateCheck struct {
	// Name is unique in the gate.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Required makes the check block the verdict. An advisory check (false)
	// is shown but does not block it. It defaults to true.
	Required *bool `json:"required,omitempty"`
	// WorkflowRef names the Test Workflows the check judges.
	WorkflowRef *QualityGateWorkflowRef `json:"workflowRef,omitempty"`
	// Manual makes the check one a person approves or rejects.
	Manual *QualityGateManualCheck `json:"manual,omitempty"`
	// Pass is an expression that decides a workflowRef check in place of its
	// Executions' statuses, written without {{ }}. It reads executions, one
	// entry per Test Workflow, and execution, set only when workflowRef names
	// one Test Workflow.
	// +kubebuilder:validation:MaxLength=1000
	Pass string `json:"pass,omitempty"`
}

// QualityGateWorkflowRef selects the Test Workflows of a check: set exactly
// one of name or selector.
type QualityGateWorkflowRef struct {
	// Name of one Test Workflow.
	Name string `json:"name,omitempty"`
	// Selector selects Test Workflows by label, so a Test Workflow labelled
	// later is included.
	Selector *QualityGateLabelSelector `json:"selector,omitempty"`
}

// QualityGateLabelSelector selects Test Workflows by label.
type QualityGateLabelSelector struct {
	// MatchLabels selects the Test Workflows that have all of these labels.
	MatchLabels map[string]string `json:"matchLabels"`
}

// QualityGateManualCheck is decided by the latest approve or reject for it.
type QualityGateManualCheck struct {
	// Prompt says what the approver is asked to confirm.
	Prompt string `json:"prompt,omitempty"`
	// Inputs are the values an approval must give, by name.
	Inputs map[string]QualityGateManualInput `json:"inputs,omitempty"`
	// Approvers may approve or reject the check. Empty means anyone with
	// write access to the environment.
	Approvers []QualityGateCollaborator `json:"approvers,omitempty"`
}

// QualityGateManualInput is one value an approval gives, using the field names
// of a Test Workflow config parameter.
type QualityGateManualInput struct {
	// Description of the value.
	Description string `json:"description,omitempty"`
	// Type of the value. It defaults to string.
	// +kubebuilder:validation:Enum=string;integer;number;boolean
	Type string `json:"type,omitempty"`
	// Enum lists the allowed values. Not for booleans.
	Enum []string `json:"enum,omitempty"`
	// Default makes the input optional; an approval without it stores this
	// value.
	Default *string `json:"default,omitempty"`
	// Pattern is a regular expression a string must match.
	Pattern string `json:"pattern,omitempty"`
	// MinLength is the shortest string allowed.
	MinLength *int64 `json:"minLength,omitempty"`
	// MaxLength is the longest string allowed.
	MaxLength *int64 `json:"maxLength,omitempty"`
	// Minimum is the lowest integer or number allowed.
	Minimum *int64 `json:"minimum,omitempty"`
	// Maximum is the highest integer or number allowed.
	Maximum *int64 `json:"maximum,omitempty"`
}

// QualityGateDecisions lists who may override the verdict of a gate's
// evaluations. An empty or missing list means nobody.
type QualityGateDecisions struct {
	// Waive lists who may make a failed or pending evaluation pass.
	Waive []QualityGateCollaborator `json:"waive,omitempty"`
	// Hold lists who may hold an evaluation, and release a hold.
	Hold []QualityGateCollaborator `json:"hold,omitempty"`
}

// QualityGateCollaborator is a user, by email.
type QualityGateCollaborator struct {
	// Kind of the collaborator.
	// +kubebuilder:validation:Enum=user
	Kind string `json:"kind"`
	// Email of the user.
	Email string `json:"email"`
}

//+kubebuilder:object:root=true

// QualityGateList contains a list of QualityGate.
type QualityGateList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []QualityGate `json:"items"`
}
