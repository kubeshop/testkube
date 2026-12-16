package formatters

import (
	"fmt"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
)

const (
	resourceGroupLabel       = "testkube.io/group"
	credentialManagedByLabel = "testkube.io/managed-by"
	credentialOriginLabel    = "testkube.io/credential-origin"
	credentialBundleLabel    = "testkube.io/test-bundle"
	managedByTestCatalog     = "test-catalog"
	credentialOriginUser     = "user"
)

// CredentialLists holds the raw credential lists of each scope a Test Workflow resolves from.
// Environment is the environment's credentials merged with the organization's.
type CredentialLists struct {
	Workflow      string
	ResourceGroup string
	Environment   string
	// Note tells the caller what the result leaves out.
	Note string
}

// rawCredential is a credential as the Control Plane lists it. It has no Value field on
// purpose: a value the Control Plane sends is dropped when the list is parsed.
type rawCredential struct {
	Name            string            `json:"name"`
	Reference       string            `json:"reference"`
	Type            string            `json:"type"`
	EnvironmentID   string            `json:"environmentId"`
	ResourceGroupID string            `json:"resourceGroupId"`
	WorkflowName    string            `json:"workflowName"`
	ExecutionID     string            `json:"executionId"`
	Labels          map[string]string `json:"labels"`
}

type rawCredentialList struct {
	Elements []rawCredential `json:"elements"`
}

type formattedCredential struct {
	Name       string `json:"name"`
	Type       string `json:"type,omitempty"`
	Scope      string `json:"scope"`
	Expression string `json:"expression"`
	TestBundle string `json:"testBundle,omitempty"`
}

type formattedCredentials struct {
	Credentials []formattedCredential `json:"credentials"`
	Note        string                `json:"note,omitempty"`
}

// FormatListCredentials merges the lists as an execution resolves them (workflow, then resource
// group, then environment and organization) and returns the usable references, never a value.
func FormatListCredentials(lists CredentialLists) (string, error) {
	result := formattedCredentials{Credentials: []formattedCredential{}, Note: lists.Note}
	seen := make(map[string]bool)

	for _, raw := range []string{lists.Workflow, lists.ResourceGroup, lists.Environment} {
		list, _, err := ParseJSON[rawCredentialList](raw)
		if err != nil {
			return "", err
		}
		for _, cred := range list.Elements {
			// A narrower credential hides a wider one of the same name, even when it is not listed itself.
			if seen[cred.Name] {
				continue
			}
			seen[cred.Name] = true
			if !usableCredential(cred) {
				continue
			}
			formatted := formattedCredential{
				Name:       cred.Name,
				Type:       cred.Type,
				Scope:      credentialScope(cred),
				Expression: fmt.Sprintf(`{{credential("%s")}}`, cred.Reference),
			}
			if cred.Labels[credentialManagedByLabel] == managedByTestCatalog {
				formatted.TestBundle = cred.Labels[credentialBundleLabel]
			}
			result.Credentials = append(result.Credentials, formatted)
		}
	}

	return FormatJSON(result)
}

// usableCredential reports whether a Test Workflow can name the credential: it has a reference,
// is not tied to one execution, and is not one Test Authoring keeps for itself.
func usableCredential(cred rawCredential) bool {
	if cred.Reference == "" || cred.ExecutionID != "" {
		return false
	}
	if cred.Labels[credentialManagedByLabel] == managedByTestCatalog {
		return cred.Labels[credentialOriginLabel] == credentialOriginUser
	}
	return true
}

func credentialScope(cred rawCredential) string {
	switch {
	case cred.WorkflowName != "":
		return "workflow"
	case cred.ResourceGroupID != "":
		return "resourceGroup"
	case cred.EnvironmentID != "":
		return "environment"
	default:
		return "organization"
	}
}

// WorkflowResourceGroup returns the Resource Group of a Test Workflow, from its group label, or
// "" when it has none. raw is what the get-workflow request returns.
func WorkflowResourceGroup(raw string) (string, error) {
	withExecution, isEmpty, err := ParseJSON[testkube.TestWorkflowWithExecutionSummary](raw)
	if err != nil {
		return "", err
	}
	if isEmpty {
		return "", nil
	}
	if withExecution.Workflow != nil {
		return withExecution.Workflow.Labels[resourceGroupLabel], nil
	}
	workflow, _, err := ParseJSON[testkube.TestWorkflow](raw)
	if err != nil {
		return "", err
	}
	return workflow.Labels[resourceGroupLabel], nil
}
