package commands

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/cmd/kubectl-testkube/config"
)

func TestMCPHTTPStartupErrors(t *testing.T) {
	t.Setenv("TK_MCP_ENV_MODE", "true")
	t.Setenv("TK_ACCESS_TOKEN", "outbound-token")
	t.Setenv("TK_ORG_ID", "org")
	t.Setenv("TK_ENV_ID", "env")
	t.Setenv("DOCKER_CONTAINER", "true")
	for _, token := range []string{"", "invalid token", "outbound-token"} {
		t.Setenv("TK_MCP_SHTTP_AUTH_TOKEN", token)
		cmd := NewMcpServeCmd()
		output := &bytes.Buffer{}
		cmd.SetOut(output)
		cmd.SetErr(output)
		cmd.SetArgs([]string{"--transport=shttp"})
		require.ErrorContains(t, cmd.Execute(), "TK_MCP_SHTTP_AUTH_TOKEN")
		host, err := cmd.Flags().GetString("shttp-host")
		require.NoError(t, err)
		assert.Equal(t, "localhost", host)
		if token != "" {
			assert.NotContains(t, output.String(), token)
		}
	}
	// Both credential modes use this shared startup function. A reused token proves
	// the environment value is wired before any API client or optional config load.
	for _, source := range []string{"cli-env", "cli-direct"} {
		t.Setenv("TK_MCP_SHTTP_AUTH_TOKEN", "outbound-token")
		err := startMCPServer(false, "outbound-token", "org", "env", "", "", false, "shttp", "", 0, false, "", "", source, nil)
		require.ErrorContains(t, err, "must differ")
	}
}

// TestMCPToolFilterStartup guards that --tools and TK_MCP_TOOLS reach the server in both modes, that the
// flag wins, and that an unknown name stops the startup. The missing SHTTP token is what stops the accepted cases.
func TestMCPToolFilterStartup(t *testing.T) {
	t.Setenv("TK_MCP_ENV_MODE", "true")
	t.Setenv("TK_ACCESS_TOKEN", "outbound-token")
	t.Setenv("TK_ORG_ID", "org")
	t.Setenv("TK_ENV_ID", "env")
	t.Setenv("TK_MCP_SHTTP_AUTH_TOKEN", "")
	// The default mode reads the config file from the home directory; an API key keeps it off the network.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	storage, err := config.GetStorage(home)
	require.NoError(t, err)
	require.NoError(t, storage.Save(config.Data{
		ContextType:  config.ContextTypeCloud,
		CloudContext: config.CloudContext{ApiKey: "api-key", OrganizationId: "org", EnvironmentId: "env"},
	}))

	tests := []struct {
		name        string
		defaultMode bool
		env         string
		args        []string
		want        string
	}{
		{name: "unknown in flag", args: []string{"--tools=verify_commit,nope"}, want: `TK_MCP_TOOLS: "nope"`},
		{name: "unknown in env", env: "nope", want: `TK_MCP_TOOLS: "nope"`},
		{name: "unknown in default mode", defaultMode: true, args: []string{"--tools=nope"}, want: `TK_MCP_TOOLS: "nope"`},
		{name: "spaces and empty entries", args: []string{"--tools= verify_commit, ,get_commit_verification,"}, want: "TK_MCP_SHTTP_AUTH_TOKEN"},
		{name: "flag wins over env", env: "nope", args: []string{"--tools=verify_commit"}, want: "TK_MCP_SHTTP_AUTH_TOKEN"},
		{name: "empty flag wins over env", env: "nope", args: []string{"--tools="}, want: "TK_MCP_SHTTP_AUTH_TOKEN"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("TK_MCP_TOOLS", tt.env)
			if tt.defaultMode {
				t.Setenv("TK_MCP_ENV_MODE", "")
			}
			cmd := NewMcpServeCmd()
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			cmd.SetArgs(append([]string{"--transport=shttp"}, tt.args...))

			assert.ErrorContains(t, cmd.Execute(), tt.want)
		})
	}
}
