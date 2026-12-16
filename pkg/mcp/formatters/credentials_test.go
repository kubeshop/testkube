package formatters

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func listedCredentials(t *testing.T, lists CredentialLists) formattedCredentials {
	t.Helper()
	out, err := FormatListCredentials(lists)
	require.NoError(t, err)
	var result formattedCredentials
	require.NoError(t, json.Unmarshal([]byte(out), &result))
	return result
}

// A value must never leave through the tool, also for the types the Control Plane lists with one.
func TestFormatListCredentials_NeverReturnsAValue(t *testing.T) {
	out, err := FormatListCredentials(CredentialLists{Environment: `{"elements":[
		{"name":"base-url","reference":"base-url","type":"variable","value":"aHR0cHM6Ly9zZWNyZXQtaG9zdA==","environmentId":"env-1"},
		{"name":"db","reference":"db","type":"vault_ref","value":"secret/data/prod/db","meta":{"path":"secret/data/prod/db"}}
	]}`})
	require.NoError(t, err)

	assert.NotContains(t, out, "aHR0cHM6Ly9zZWNyZXQtaG9zdA==")
	assert.NotContains(t, out, "secret/data/prod/db")
	assert.NotContains(t, out, "value")
	assert.JSONEq(t, `{"credentials":[
		{"name":"base-url","type":"variable","scope":"environment","expression":"{{credential(\"base-url\")}}"},
		{"name":"db","type":"vault_ref","scope":"organization","expression":"{{credential(\"db\")}}"}
	]}`, out)
}

// The list must match what an execution resolves: the narrowest scope wins for a name.
func TestFormatListCredentials_NarrowestScopeWins(t *testing.T) {
	result := listedCredentials(t, CredentialLists{
		Workflow:      `{"elements":[{"name":"API_KEY","reference":"API_KEY","type":"secret","environmentId":"env-1","workflowName":"checkout"}]}`,
		ResourceGroup: `{"elements":[{"name":"API_KEY","reference":"API_KEY","type":"secret","resourceGroupId":"grp-1"},{"name":"stripe-key","reference":"stripe-key","type":"vault","resourceGroupId":"grp-1"}]}`,
		Environment:   `{"elements":[{"name":"stripe-key","reference":"stripe-key","type":"vault","environmentId":"env-1"},{"name":"npm-token","reference":"npm-token","type":"secret"}]}`,
	})

	scopes := map[string]string{}
	for _, cred := range result.Credentials {
		scopes[cred.Name] = cred.Scope
	}
	assert.Equal(t, map[string]string{"API_KEY": "workflow", "stripe-key": "resourceGroup", "npm-token": "organization"}, scopes)
	assert.Len(t, result.Credentials, 3)
}

func TestFormatListCredentials_LeavesOutWhatAWorkflowCannotName(t *testing.T) {
	tests := []struct {
		name       string
		credential string
		want       bool
	}{
		{name: "an ordinary credential", credential: `{"name":"token","reference":"token"}`, want: true},
		{name: "one without a reference", credential: `{"name":"exec-7f3a","reference":""}`, want: false},
		{name: "one tied to an execution", credential: `{"name":"inline","reference":"inline","executionId":"e1"}`, want: false},
		{name: "one Test Authoring keeps for itself", credential: `{"name":"runspace-1-content","reference":"runspace-1-content","labels":{"testkube.io/managed-by":"test-catalog","testkube.io/credential-origin":"system"}}`, want: false},
		{name: "a Test Catalog credential with no origin", credential: `{"name":"old","reference":"old","labels":{"testkube.io/managed-by":"test-catalog"}}`, want: false},
		{name: "one a user gave in a Test Bundle chat", credential: `{"name":"jira","reference":"jira","labels":{"testkube.io/managed-by":"test-catalog","testkube.io/credential-origin":"user","testkube.io/test-bundle":"checkout"}}`, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := listedCredentials(t, CredentialLists{Environment: `{"elements":[` + tt.credential + `]}`})
			assert.Equal(t, tt.want, len(result.Credentials) == 1, "got %v", result.Credentials)
		})
	}

	t.Run("a hidden narrower credential still hides the wider one", func(t *testing.T) {
		result := listedCredentials(t, CredentialLists{
			Workflow:    `{"elements":[{"name":"token","reference":"token","executionId":"e1","workflowName":"checkout"}]}`,
			Environment: `{"elements":[{"name":"token","reference":"token","environmentId":"env-1"}]}`,
		})
		assert.Empty(t, result.Credentials)
	})
}

func TestFormatListCredentials_UsesTheReferenceAndNamesTheTestBundle(t *testing.T) {
	result := listedCredentials(t, CredentialLists{Environment: `{"elements":[
		{"name":"Jira token","reference":"jira-token","type":"secret","labels":{"testkube.io/managed-by":"test-catalog","testkube.io/credential-origin":"user","testkube.io/test-bundle":"checkout"}}
	]}`, Note: "left out"})

	require.Len(t, result.Credentials, 1)
	assert.Equal(t, `{{credential("jira-token")}}`, result.Credentials[0].Expression)
	assert.Equal(t, "checkout", result.Credentials[0].TestBundle)
	assert.Equal(t, "left out", result.Note)
}

// An empty result keeps the shape of a populated one.
func TestFormatListCredentials_Empty(t *testing.T) {
	out, err := FormatListCredentials(CredentialLists{})
	require.NoError(t, err)
	assert.JSONEq(t, `{"credentials":[]}`, out)
}

func TestWorkflowResourceGroup(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "from the workflow wrapper", raw: `{"workflow":{"name":"checkout","labels":{"testkube.io/group":"payments"}}}`, want: "payments"},
		{name: "from a bare workflow", raw: `{"name":"checkout","labels":{"testkube.io/group":"payments"}}`, want: "payments"},
		{name: "no group label", raw: `{"workflow":{"name":"checkout"}}`, want: ""},
		{name: "empty", raw: ``, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := WorkflowResourceGroup(tt.raw)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
