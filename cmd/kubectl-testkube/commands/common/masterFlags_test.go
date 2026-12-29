package common

import (
	"io"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/cmd/kubectl-testkube/config"
)

func TestMasterCmds(t *testing.T) {
	type options struct {
		insecure, dryRun, noConfirm                  bool
		agentToken                                   string
		uiPrefix, apiPrefix, agentPrefix, rootDomain string
		uiURI, apiURI, agentURI                      string
	}

	tests := []struct {
		name string
		args []string
		want options
	}{
		{
			name: "all flags with --master-insecure",
			args: []string{
				"--master-insecure", "true",
				"--runner-prefix", "dummy-agent-prefix",
				"--api-prefix", "dummy-api-prefix",
				"--ui-prefix", "dummy-ui-prefix",
				"--root-domain", "dummy-root-domain",
				"--dry-run", "true",
				"--no-confirm", "true",
				"--runner-token", "dummy-token",
				"--runner-uri", "dummy-uri",
				"--ui-prefix", "dummy-ui-prefix",
			},
			want: options{
				insecure: true, dryRun: true, noConfirm: true, agentToken: "dummy-token",
				uiPrefix: "dummy-ui-prefix", apiPrefix: "dummy-api-prefix", agentPrefix: "dummy-agent-prefix", rootDomain: "dummy-root-domain",
				uiURI: "http://dummy-ui-prefix.dummy-root-domain", apiURI: "http://dummy-api-prefix.dummy-root-domain", agentURI: "dummy-uri",
			},
		},
		{
			name: "all flags without --master-insecure",
			args: []string{
				"--runner-prefix", "dummy-agent-prefix",
				"--api-prefix", "dummy-api-prefix",
				"--ui-prefix", "dummy-ui-prefix",
				"--root-domain", "dummy-root-domain",
				"--dry-run", "true",
				"--no-confirm", "true",
				"--runner-token", "dummy-token",
				"--runner-uri", "dummy-uri",
				"--ui-prefix", "dummy-ui-prefix",
			},
			want: options{
				dryRun: true, noConfirm: true, agentToken: "dummy-token",
				uiPrefix: "dummy-ui-prefix", apiPrefix: "dummy-api-prefix", agentPrefix: "dummy-agent-prefix", rootDomain: "dummy-root-domain",
				uiURI: "https://dummy-ui-prefix.dummy-root-domain", apiURI: "https://dummy-api-prefix.dummy-root-domain", agentURI: "dummy-uri",
			},
		},
		{
			name: "all deprecated cloud flags with --cloud-insecure",
			args: []string{
				"--cloud-insecure", "true",
				"--cloud-agent-prefix", "dummy-agent-prefix",
				"--cloud-api-prefix", "dummy-api-prefix",
				"--cloud-ui-prefix", "dummy-ui-prefix",
				"--cloud-root-domain", "dummy-root-domain",
				"--dry-run", "true",
				"--no-confirm", "true",
				"--agent-token", "dummy-token",
				"--agent-uri", "dummy-uri",
				"--ui-prefix", "dummy-ui-prefix",
			},
			want: options{
				insecure: true, dryRun: true, noConfirm: true, agentToken: "dummy-token",
				uiPrefix: "dummy-ui-prefix", apiPrefix: "dummy-api-prefix", agentPrefix: "dummy-agent-prefix", rootDomain: "dummy-root-domain",
				uiURI: "http://dummy-ui-prefix.dummy-root-domain", apiURI: "http://dummy-api-prefix.dummy-root-domain", agentURI: "dummy-uri",
			},
		},
		{
			name: "all deprecated cloud flags without --cloud-insecure",
			args: []string{
				"--cloud-agent-prefix", "dummy-agent-prefix",
				"--cloud-api-prefix", "dummy-api-prefix",
				"--cloud-ui-prefix", "dummy-ui-prefix",
				"--cloud-root-domain", "dummy-root-domain",
				"--dry-run", "true",
				"--no-confirm", "true",
				"--agent-token", "dummy-token",
				"--agent-uri", "dummy-uri",
				"--ui-prefix", "dummy-ui-prefix",
			},
			want: options{
				dryRun: true, noConfirm: true, agentToken: "dummy-token",
				uiPrefix: "dummy-ui-prefix", apiPrefix: "dummy-api-prefix", agentPrefix: "dummy-agent-prefix", rootDomain: "dummy-root-domain",
				uiURI: "https://dummy-ui-prefix.dummy-root-domain", apiURI: "https://dummy-api-prefix.dummy-root-domain", agentURI: "dummy-uri",
			},
		},
		{
			name: "defaults without flags",
			args: []string{},
			want: options{
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "testkube.io",
				uiURI: "https://app.testkube.io", apiURI: "https://api.testkube.io", agentURI: "agent.testkube.io:443",
			},
		},
		{
			name: "defaults with --master-insecure",
			args: []string{"--master-insecure", "true"},
			want: options{
				insecure: true,
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "testkube.io",
				uiURI: "http://app.testkube.io", apiURI: "http://api.testkube.io", agentURI: "agent.testkube.io:443",
			},
		},
		{
			name: "defaults with --cloud-insecure",
			args: []string{"--cloud-insecure", "true"},
			want: options{
				insecure: true,
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "testkube.io",
				uiURI: "http://app.testkube.io", apiURI: "http://api.testkube.io", agentURI: "agent.testkube.io:443",
			},
		},
		{
			name: "defaults with --skip-tls",
			args: []string{"--skip-tls", "true"},
			want: options{
				insecure: true,
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "testkube.io",
				uiURI: "http://app.testkube.io", apiURI: "http://api.testkube.io", agentURI: "agent.testkube.io:443",
			},
		},
		{
			name: "defaults with --insecure",
			args: []string{"--insecure", "true"},
			want: options{
				insecure: true,
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "testkube.io",
				uiURI: "http://app.testkube.io", apiURI: "http://api.testkube.io", agentURI: "agent.testkube.io:443",
			},
		},
		{
			name: "--root-domain composes secure URIs",
			args: []string{"--root-domain", "dummy-root-domain"},
			want: options{
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "dummy-root-domain",
				uiURI: "https://app.dummy-root-domain", apiURI: "https://api.dummy-root-domain", agentURI: "agent.dummy-root-domain:443",
			},
		},
		{
			name: "--master-insecure and --root-domain compose insecure URIs",
			args: []string{"--master-insecure", "true", "--root-domain", "dummy-root-domain"},
			want: options{
				insecure: true,
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "dummy-root-domain",
				uiURI: "http://app.dummy-root-domain", apiURI: "http://api.dummy-root-domain", agentURI: "agent.dummy-root-domain:443",
			},
		},
		{
			name: "deprecated --cloud-root-domain composes secure URIs",
			args: []string{"--cloud-root-domain", "dummy-root-domain"},
			want: options{
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "dummy-root-domain",
				uiURI: "https://app.dummy-root-domain", apiURI: "https://api.dummy-root-domain", agentURI: "agent.dummy-root-domain:443",
			},
		},
		{
			name: "deprecated --cloud-insecure and --cloud-root-domain compose insecure URIs",
			args: []string{"--cloud-insecure", "true", "--cloud-root-domain", "dummy-root-domain"},
			want: options{
				insecure: true,
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "dummy-root-domain",
				uiURI: "http://app.dummy-root-domain", apiURI: "http://api.dummy-root-domain", agentURI: "agent.dummy-root-domain:443",
			},
		},
		{
			name: "--runner-uri replaces only the runner URI",
			args: []string{"--runner-uri", "dummy-agent-uri"},
			want: options{
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "testkube.io",
				uiURI: "https://app.testkube.io", apiURI: "https://api.testkube.io", agentURI: "dummy-agent-uri",
			},
		},
		{
			name: "--master-insecure with --runner-uri keeps the runner URI",
			args: []string{"--master-insecure", "true", "--runner-uri", "dummy-agent-uri"},
			want: options{
				insecure: true,
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "testkube.io",
				uiURI: "http://app.testkube.io", apiURI: "http://api.testkube.io", agentURI: "dummy-agent-uri",
			},
		},
		{
			name: "--root-domain applies",
			args: []string{"--root-domain", "test-domain"},
			want: options{
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "test-domain",
				uiURI: "https://app.test-domain", apiURI: "https://api.test-domain", agentURI: "agent.test-domain:443",
			},
		},
		{
			name: "deprecated --cloud-root-domain applies",
			args: []string{"--cloud-root-domain", "test-domain"},
			want: options{
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "test-domain",
				uiURI: "https://app.test-domain", apiURI: "https://api.test-domain", agentURI: "agent.test-domain:443",
			},
		},
		{
			name: "deprecated --pro-root-domain applies",
			args: []string{"--pro-root-domain", "test-domain"},
			want: options{
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "test-domain",
				uiURI: "https://app.test-domain", apiURI: "https://api.test-domain", agentURI: "agent.test-domain:443",
			},
		},
		{
			name: "deprecated --pro-root-domain wins over --cloud-root-domain",
			args: []string{"--pro-root-domain", "pro-test-domain", "--cloud-root-domain", "cloud-test-domain"},
			want: options{
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "pro-test-domain",
				uiURI: "https://app.pro-test-domain", apiURI: "https://api.pro-test-domain", agentURI: "agent.pro-test-domain:443",
			},
		},
		{
			name: "deprecated --agent-prefix --agent-token --agent-uri still apply",
			args: []string{"--agent-prefix", "legacy-agent-prefix", "--agent-token", "legacy-token", "--agent-uri", "legacy-uri"},
			want: options{
				agentToken: "legacy-token",
				uiPrefix:   "app", apiPrefix: "api", agentPrefix: "legacy-agent-prefix", rootDomain: "testkube.io",
				uiURI: "https://app.testkube.io", apiURI: "https://api.testkube.io", agentURI: "legacy-uri",
			},
		},
		{
			name: "deprecated --agent-uri-override still applies",
			args: []string{"--agent-uri-override", "https://legacy.example.com:443"},
			want: options{
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "testkube.io",
				uiURI: "https://app.testkube.io", apiURI: "https://api.testkube.io", agentURI: "https://legacy.example.com:443",
			},
		},
		{
			name: "--runner-uri-override applies",
			args: []string{"--runner-uri-override", "https://runner.example.com:443"},
			want: options{
				uiPrefix: "app", apiPrefix: "api", agentPrefix: "agent", rootDomain: "testkube.io",
				uiURI: "https://app.testkube.io", apiURI: "https://api.testkube.io", agentURI: "https://runner.example.com:443",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var opts HelmOptions
			cmd := &cobra.Command{
				Use: "test",
				Run: func(cmd *cobra.Command, args []string) {
					ProcessMasterFlags(cmd, &opts, &config.Data{})
				},
			}
			PopulateMasterFlags(cmd, &opts, false)
			PopulateHelmFlags(cmd, &opts)
			cmd.Flags().Bool("skip-tls", false, "")
			cmd.Flags().Bool("insecure", false, "")
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(tt.args)

			require.NoError(t, cmd.Execute())
			assert.Equal(t, tt.want, options{
				insecure:    opts.Master.Insecure,
				dryRun:      opts.DryRun,
				noConfirm:   opts.NoConfirm,
				agentToken:  opts.Master.AgentToken,
				uiPrefix:    opts.Master.UiUrlPrefix,
				apiPrefix:   opts.Master.ApiUrlPrefix,
				agentPrefix: opts.Master.AgentUrlPrefix,
				rootDomain:  opts.Master.RootDomain,
				uiURI:       opts.Master.URIs.Ui,
				apiURI:      opts.Master.URIs.Api,
				agentURI:    opts.Master.URIs.Agent,
			})
		})
	}
}

func TestMasterOrgEnvNameFlags(t *testing.T) {
	const (
		orgID = "tkcorg_1111111111111111"
		envID = "tkcenv_1111111111111111"
	)

	tests := []struct {
		name              string
		args              []string
		want              config.Master
		wantConflictFlags []string
	}{
		{
			name: "name flags bind to master options",
			args: []string{"--org-name", "platform", "--env-name", "staging"},
			want: config.Master{OrgName: "platform", EnvName: "staging"},
		},
		{
			name: "name flags default to empty",
			args: []string{},
			want: config.Master{},
		},
		{
			name:              "an id and a name for the same level conflict",
			args:              []string{"--org-id", orgID, "--org-name", "platform"},
			wantConflictFlags: []string{"org-id", "org-name"},
		},
		{
			name:              "an env id and an env name conflict",
			args:              []string{"--env-id", envID, "--env-name", "staging"},
			wantConflictFlags: []string{"env-id", "env-name"},
		},
		{
			name: "an org id pairs with an env name across levels",
			args: []string{"--org-id", orgID, "--env-name", "staging"},
			want: config.Master{OrgId: orgID, EnvName: "staging"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var opts HelmOptions
			cmd := &cobra.Command{Use: "test", Run: func(cmd *cobra.Command, args []string) {}}
			PopulateMasterFlags(cmd, &opts, false)
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(tt.args)

			err := cmd.Execute()

			if len(tt.wantConflictFlags) > 0 {
				require.Error(t, err)
				for _, flag := range tt.wantConflictFlags {
					assert.Contains(t, err.Error(), flag)
				}
				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.want, config.Master{
				OrgId:   opts.Master.OrgId,
				OrgName: opts.Master.OrgName,
				EnvId:   opts.Master.EnvId,
				EnvName: opts.Master.EnvName,
			})
		})
	}
}
