package runtime

import (
	"context"

	"github.com/kubeshop/testkube/cmd/testworkflow-init/data"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/orchestration"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/output"
	"github.com/kubeshop/testkube/pkg/credentials"
	"github.com/kubeshop/testkube/pkg/expressions"
)

// GetInternalTestWorkflowMachine resolves the runtime expressions of a step. Calls that reach the Control
// Plane, like identity_token(), end with ctx.
func GetInternalTestWorkflowMachine(ctx context.Context) expressions.Machine {
	return expressions.CombinedMachines(data.RefSuccessMachine, data.AliasMachine,
		data.GetBaseTestWorkflowMachine(),
		data.ExecutionMachine(),
		data.ExecutionDataMachine(),
		credentials.NewCredentialMachine(data.Credentials(), func(_ string, value string) {
			orchestration.Setup.AddSensitiveWords(value)
			output.Std.SetSensitiveWords(orchestration.Setup.GetSensitiveWords())
		}),
		credentials.NewIdentityTokenMachine(ctx, data.IdentityTokens(), func(_ string, token string) {
			orchestration.Setup.AddSensitiveWords(token)
			output.Std.SetSensitiveWords(orchestration.Setup.GetSensitiveWords())
		}))
}
