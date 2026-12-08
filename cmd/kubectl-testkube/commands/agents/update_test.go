package agents

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/cloud/client"
)

func TestBuildUpdateAgentInputDeleteLabelWithoutRunnerPolicy(t *testing.T) {
	agent := &client.Agent{
		Labels: map[string]string{
			"testkube.io/source": "helm",
			"team":               "qa",
		},
	}

	input, err := buildUpdateAgentInput(agent, nil, []string{"testkube.io/source"}, "", "")

	require.NoError(t, err)
	require.NotNil(t, input.Labels)
	require.Equal(t, map[string]string{"team": "qa"}, *input.Labels)
	require.Nil(t, input.RunnerPolicy)
}

func TestBuildUpdateAgentInputDeleteLabelWithEmptyRunnerPolicy(t *testing.T) {
	agent := &client.Agent{
		Labels:       map[string]string{"testkube.io/source": "helm"},
		RunnerPolicy: &client.RunnerPolicy{},
	}

	input, err := buildUpdateAgentInput(agent, nil, []string{"testkube.io/source"}, "", "")

	require.NoError(t, err)
	require.NotNil(t, input.Labels)
	require.Empty(t, *input.Labels)
	require.NotNil(t, input.RunnerPolicy)
	require.Empty(t, input.RunnerPolicy.RequiredMatch)
}

func TestBuildUpdateAgentInputDoesNotDeleteGroupLabelFromGroupRunner(t *testing.T) {
	agent := &client.Agent{
		Labels:       map[string]string{"group": "payments"},
		RunnerPolicy: &client.RunnerPolicy{RequiredMatch: []string{"group"}},
	}

	_, err := buildUpdateAgentInput(agent, nil, []string{"group"}, "", "")

	require.EqualError(t, err, "cannot delete group label when runner mode is group")
}

func TestBuildUpdateAgentInputSetsGroupName(t *testing.T) {
	agent := &client.Agent{}

	input, err := buildUpdateAgentInput(agent, nil, nil, "group", "payments")

	require.NoError(t, err)
	require.NotNil(t, input.Labels)
	require.Equal(t, "payments", (*input.Labels)["group"])
	require.NotNil(t, input.RunnerPolicy)
	require.Equal(t, []string{"group"}, input.RunnerPolicy.RequiredMatch)
}

func TestParseMaintenanceModeFlag(t *testing.T) {
	cases := []struct {
		name    string
		args    []string
		want    *string
		wantErr bool
	}{
		{name: "not given leaves the mode", args: nil, want: nil},
		{name: "cordon", args: []string{"--maintenance-mode", "cordon"}, want: common.Ptr("cordon")},
		{name: "normalized", args: []string{"--maintenance-mode", "readonly"}, want: common.Ptr("read-only")},
		{name: "empty clears it", args: []string{"--maintenance-mode", ""}, want: common.Ptr("none")},
		{name: "invalid", args: []string{"--maintenance-mode", "off"}, wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cmd := NewUpdateAgentCommand()
			require.NoError(t, cmd.ParseFlags(c.args))

			got, err := parseMaintenanceModeFlag(cmd, cmd.Flag("maintenance-mode").Value.String())

			if c.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}
