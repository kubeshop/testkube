package data

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/cmd/testworkflow-init/constants"
	"github.com/kubeshop/testkube/pkg/expressions"
)

// TKC-8236: expressions in parallel and services specs keep reading the workflow env from the data variable.
func TestEnvMachineReadsWorkflowEnvData(t *testing.T) {
	t.Setenv("ONLY_BASE", "base")
	t.Setenv("SHADOWED", "base")
	t.Setenv(constants.EnvWorkflowEnv, `{"FROM_WORKFLOW":"wf","SHADOWED":"wf"}`)

	resolve := func(tpl string) string {
		v, err := expressions.EvalTemplate(tpl, EnvMachine)
		require.NoError(t, err)
		return v
	}
	assert.Equal(t, "wf", resolve("{{env.FROM_WORKFLOW}}"))
	assert.Equal(t, "wf", resolve("{{env.SHADOWED}}"))
	assert.Equal(t, "base", resolve("{{env.ONLY_BASE}}"))

}
