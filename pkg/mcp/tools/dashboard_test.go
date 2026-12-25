package tools

import (
	"encoding/json"
	"testing"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mcpcontext "github.com/kubeshop/testkube/pkg/mcp/context"
)

func TestBuildDashboardUrl(t *testing.T) {
	const (
		dashboardUrl = "https://app.testkube.io"
		orgId        = "org-123"
		envId        = "env-456"
	)

	basePath := "/organization/" + orgId + "/environment/" + envId + "/dashboard"

	t.Run("tool has correct name", func(t *testing.T) {
		tool, _ := BuildDashboardUrl(dashboardUrl, orgId, envId)
		assert.Equal(t, "build_dashboard_url", tool.Name)
	})

	tests := []struct {
		name                       string
		dashboardUrl, orgId, envId string
		contextOrgId, contextEnvId string
		args                       map[string]any
		wantUrl                    string
		wantError                  string
	}{
		{
			name:         "workflow URL without execution",
			dashboardUrl: dashboardUrl, orgId: orgId, envId: envId,
			args:    map[string]any{"resourceType": "workflow", "workflowName": "my-wf"},
			wantUrl: dashboardUrl + basePath + "/test-workflows/my-wf",
		},
		{
			name:         "workflow URL with executionId",
			dashboardUrl: dashboardUrl, orgId: orgId, envId: envId,
			args:    map[string]any{"resourceType": "workflow", "workflowName": "my-wf", "executionId": "exec-1"},
			wantUrl: dashboardUrl + basePath + "/test-workflows/my-wf/execution/exec-1",
		},
		{
			name:         "execution URL baseline",
			dashboardUrl: dashboardUrl, orgId: orgId, envId: envId,
			args:    map[string]any{"resourceType": "execution", "workflowName": "my-wf", "executionId": "exec-1"},
			wantUrl: dashboardUrl + basePath + "/test-workflows/my-wf/execution/exec-1",
		},
		{
			name:         "execution URL with stepRef defaults tab to log-output",
			dashboardUrl: dashboardUrl, orgId: orgId, envId: envId,
			args:    map[string]any{"resourceType": "execution", "workflowName": "my-wf", "executionId": "exec-1", "stepRef": "rwhc2zn"},
			wantUrl: dashboardUrl + basePath + "/test-workflows/my-wf/execution/exec-1/log-output?ref=rwhc2zn",
		},
		{
			name:         "execution URL with stepRef and explicit executionTab",
			dashboardUrl: dashboardUrl, orgId: orgId, envId: envId,
			args:    map[string]any{"resourceType": "execution", "workflowName": "my-wf", "executionId": "exec-1", "stepRef": "rwhc2zn", "executionTab": "artifacts"},
			wantUrl: dashboardUrl + basePath + "/test-workflows/my-wf/execution/exec-1/artifacts?ref=rwhc2zn",
		},
		{
			name:         "execution URL with executionTab only no query param",
			dashboardUrl: dashboardUrl, orgId: orgId, envId: envId,
			args:    map[string]any{"resourceType": "execution", "workflowName": "my-wf", "executionId": "exec-1", "executionTab": "log-output"},
			wantUrl: dashboardUrl + basePath + "/test-workflows/my-wf/execution/exec-1/log-output",
		},
		{
			name:         "stepRef without executionId returns error",
			dashboardUrl: dashboardUrl, orgId: orgId, envId: envId,
			args:      map[string]any{"resourceType": "workflow", "workflowName": "my-wf", "stepRef": "rwhc2zn"},
			wantError: "stepRef requires executionId to be set",
		},
		{
			name:         "workflow URL with executionId and stepRef",
			dashboardUrl: dashboardUrl, orgId: orgId, envId: envId,
			args:    map[string]any{"resourceType": "workflow", "workflowName": "my-wf", "executionId": "exec-1", "stepRef": "abc123"},
			wantUrl: dashboardUrl + basePath + "/test-workflows/my-wf/execution/exec-1/log-output?ref=abc123",
		},
		{
			name:         "missing dashboardUrl returns error",
			dashboardUrl: "", orgId: orgId, envId: envId,
			args:      map[string]any{"resourceType": "workflow", "workflowName": "my-wf"},
			wantError: "Dashboard URL is required",
		},
		{
			name:         "missing workflowName returns error",
			dashboardUrl: dashboardUrl, orgId: orgId, envId: envId,
			args:      map[string]any{"resourceType": "execution", "executionId": "exec-1"},
			wantError: "workflowName is required",
		},
		{
			name:         "unsupported resourceType returns error",
			dashboardUrl: dashboardUrl, orgId: orgId, envId: envId,
			args:      map[string]any{"resourceType": "unknown", "workflowName": "my-wf"},
			wantError: "unsupported resource type: unknown. Use 'workflow' or 'execution'",
		},
		{
			name:         "execution without executionId returns error",
			dashboardUrl: dashboardUrl, orgId: orgId, envId: envId,
			args:      map[string]any{"resourceType": "execution", "workflowName": "my-wf"},
			wantError: "executionId is required for execution URLs",
		},
		{
			name:         "context fallback when closure org/env are empty",
			dashboardUrl: dashboardUrl, orgId: "", envId: "",
			contextOrgId: "ctx-org", contextEnvId: "ctx-env",
			args:    map[string]any{"resourceType": "workflow", "workflowName": "my-wf"},
			wantUrl: dashboardUrl + "/organization/ctx-org/environment/ctx-env/dashboard/test-workflows/my-wf",
		},
		{
			name:         "closure values take precedence over context",
			dashboardUrl: dashboardUrl, orgId: orgId, envId: envId,
			contextOrgId: "ctx-org", contextEnvId: "ctx-env",
			args:    map[string]any{"resourceType": "workflow", "workflowName": "my-wf"},
			wantUrl: dashboardUrl + basePath + "/test-workflows/my-wf",
		},
		{
			name:         "error when both closure and context org/env are empty",
			dashboardUrl: dashboardUrl, orgId: "", envId: "",
			args:      map[string]any{"resourceType": "workflow", "workflowName": "my-wf"},
			wantError: "organization and environment IDs are required but not available",
		},
		{
			name:         "context fallback with execution URL and stepRef",
			dashboardUrl: dashboardUrl, orgId: "", envId: "",
			contextOrgId: "ctx-org", contextEnvId: "ctx-env",
			args:    map[string]any{"resourceType": "execution", "workflowName": "my-wf", "executionId": "exec-1", "stepRef": "rwhc2zn"},
			wantUrl: dashboardUrl + "/organization/ctx-org/environment/ctx-env/dashboard/test-workflows/my-wf/execution/exec-1/log-output?ref=rwhc2zn",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			if tt.contextOrgId != "" {
				ctx = mcpcontext.WithOrgEnv(ctx, tt.contextOrgId, tt.contextEnvId)
			}
			request := mcp.CallToolRequest{}
			request.Params.Arguments = tt.args

			_, handler := BuildDashboardUrl(tt.dashboardUrl, tt.orgId, tt.envId)
			result, err := handler(ctx, request)

			require.NoError(t, err)
			require.NotNil(t, result)
			require.Len(t, result.Content, 1)
			textContent, ok := result.Content[0].(mcp.TextContent)
			require.True(t, ok, "expected TextContent")

			if tt.wantError != "" {
				assert.True(t, result.IsError)
				assert.Equal(t, tt.wantError, textContent.Text)
				return
			}

			assert.False(t, result.IsError)
			var parsed map[string]string
			require.NoError(t, json.Unmarshal([]byte(textContent.Text), &parsed))
			assert.Equal(t, tt.wantUrl, parsed["url"])
		})
	}
}
