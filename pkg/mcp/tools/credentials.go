package tools

import (
	"context"
	"fmt"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/kubeshop/testkube/pkg/mcp/formatters"
)

// CredentialScope says which credentials a client lists. With both fields empty it is the
// environment's credentials merged with the organization's.
type CredentialScope struct {
	// WorkflowName lists only this Test Workflow's own credentials.
	WorkflowName string
	// ResourceGroup lists only this Resource Group's own credentials (ID or slug).
	ResourceGroup string
}

type CredentialLister interface {
	ListCredentials(ctx context.Context, scope CredentialScope) (string, error)
}

// CredentialsClient is what list_credentials needs: the lists, and the Test Workflow for its group.
type CredentialsClient interface {
	CredentialLister
	WorkflowGetter
}

func ListCredentials(client CredentialsClient) (tool mcp.Tool, handler server.ToolHandlerFunc) {
	tool = mcp.NewTool("list_credentials",
		readOnlyTool(),
		mcp.WithDescription(ListCredentialsDescription),
		mcp.WithString("workflowName", mcp.Description(ListCredentialsWorkflowNameDescription)),
	)

	handler = func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		workflowName, err := OptionalParam[string](request, "workflowName")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		lists, err := credentialLists(ctx, client, workflowName)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Failed to list credentials: %v", err)), nil
		}

		formatted, err := formatters.FormatListCredentials(lists)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Failed to list credentials: %v", err)), nil
		}

		return mcp.NewToolResultText(formatted), nil
	}

	return tool, handler
}

// credentialLists reads the list of each scope the Test Workflow resolves credentials from, or
// only the environment's when workflowName is empty.
func credentialLists(ctx context.Context, client CredentialsClient, workflowName string) (formatters.CredentialLists, error) {
	var lists formatters.CredentialLists
	var err error
	if lists.Environment, err = client.ListCredentials(ctx, CredentialScope{}); err != nil {
		return lists, err
	}
	if workflowName == "" {
		return lists, nil
	}

	// Reading the Test Workflow first also checks that the caller may see it.
	workflow, err := client.GetWorkflow(ctx, workflowName)
	if err != nil {
		return lists, fmt.Errorf("could not read Test Workflow %q: %w. Leave workflowName out to list the credentials every Test Workflow in the Environment can use", workflowName, err)
	}
	group, err := formatters.WorkflowResourceGroup(workflow)
	if err != nil {
		return lists, err
	}
	if lists.Workflow, err = client.ListCredentials(ctx, CredentialScope{WorkflowName: workflowName}); err != nil {
		return lists, err
	}
	if group == "" {
		return lists, nil
	}

	// Listing a Resource Group's credentials needs a role on it; without one they are left out.
	if lists.ResourceGroup, err = client.ListCredentials(ctx, CredentialScope{ResourceGroup: group}); err != nil {
		lists.ResourceGroup = ""
		lists.Note = fmt.Sprintf("The credentials of Resource Group %q are not listed: you have no access to them, or they could not be read.", group)
	}
	return lists, nil
}
