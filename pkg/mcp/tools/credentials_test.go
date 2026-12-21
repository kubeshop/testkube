package tools

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

type fakeCredentialsClient struct {
	lists       map[CredentialScope]string
	listErrs    map[CredentialScope]error
	workflow    string
	workflowErr error
	asked       []CredentialScope
}

func (f *fakeCredentialsClient) ListCredentials(_ context.Context, scope CredentialScope) (string, error) {
	f.asked = append(f.asked, scope)
	return f.lists[scope], f.listErrs[scope]
}

func (f *fakeCredentialsClient) GetWorkflow(context.Context, string) (string, error) {
	return f.workflow, f.workflowErr
}

const (
	environmentCredentials = `{"elements":[{"name":"npm-token","reference":"npm-token","type":"secret"}]}`
	groupCredentials       = `{"elements":[{"name":"stripe-key","reference":"stripe-key","type":"vault","resourceGroupId":"grp-1"}]}`
)

// Without a Test Workflow only the environment's list is asked for.
func TestListCredentials_WithoutWorkflowAsksOnlyForTheEnvironment(t *testing.T) {
	client := &fakeCredentialsClient{lists: map[CredentialScope]string{{}: environmentCredentials}}
	_, handler := ListCredentials(client)

	result := callTool(t, handler, map[string]any{})

	assert.False(t, result.IsError)
	assert.Equal(t, []CredentialScope{{}}, client.asked)
	assert.Contains(t, resultText(t, result), `"npm-token"`)
}

func TestListCredentials_WithWorkflowAddsItsResourceGroup(t *testing.T) {
	client := &fakeCredentialsClient{
		workflow: `{"workflow":{"name":"checkout","labels":{"testkube.io/group":"payments"}}}`,
		lists: map[CredentialScope]string{
			{}:                          environmentCredentials,
			{ResourceGroup: "payments"}: groupCredentials,
		},
	}
	_, handler := ListCredentials(client)

	result := callTool(t, handler, map[string]any{"workflowName": "checkout"})

	assert.False(t, result.IsError)
	assert.Contains(t, client.asked, CredentialScope{WorkflowName: "checkout"})
	text := resultText(t, result)
	assert.Contains(t, text, `"stripe-key"`)
	assert.Contains(t, text, `"npm-token"`)
	assert.NotContains(t, text, `"note"`)
}

// A caller with no role on the Resource Group gets the rest of the list, and is told what is missing.
func TestListCredentials_RefusedResourceGroupIsLeftOut(t *testing.T) {
	client := &fakeCredentialsClient{
		workflow: `{"workflow":{"name":"checkout","labels":{"testkube.io/group":"payments"}}}`,
		lists:    map[CredentialScope]string{{}: environmentCredentials},
		listErrs: map[CredentialScope]error{{ResourceGroup: "payments"}: errors.New("HTTP 403: forbidden")},
	}
	_, handler := ListCredentials(client)

	result := callTool(t, handler, map[string]any{"workflowName": "checkout"})

	assert.False(t, result.IsError)
	text := resultText(t, result)
	assert.Contains(t, text, `"npm-token"`)
	assert.NotContains(t, text, "stripe-key")
	assert.Contains(t, text, `Resource Group \"payments\" are not listed`)
}

// A Test Workflow the caller cannot read ends the call before any of its credentials are asked for.
func TestListCredentials_UnreadableWorkflowIsAToolError(t *testing.T) {
	client := &fakeCredentialsClient{
		lists:       map[CredentialScope]string{{}: environmentCredentials},
		workflowErr: errors.New("HTTP 404: no test workflow found"),
	}
	_, handler := ListCredentials(client)

	result := callTool(t, handler, map[string]any{"workflowName": "missing"})

	assert.True(t, result.IsError)
	assert.Equal(t, []CredentialScope{{}}, client.asked)
}

func TestListCredentials_ClientErrorIsAToolError(t *testing.T) {
	client := &fakeCredentialsClient{listErrs: map[CredentialScope]error{{}: errors.New("HTTP 403: credentials are disabled")}}
	_, handler := ListCredentials(client)

	result := callTool(t, handler, map[string]any{})

	assert.True(t, result.IsError)
	assert.Contains(t, resultText(t, result), "credentials are disabled")
}
