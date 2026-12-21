package commands

import (
	"github.com/spf13/cobra"

	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/agents"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/artifacts"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/common"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/common/validator"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/context"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/controlplaneresources"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/maintenance"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/testtriggers"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/testworkflows"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/testworkflowtemplates"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/webhooks"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/webhooktemplates"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/workflowtriggers"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/config"
	"github.com/kubeshop/testkube/pkg/ui"
)

func NewGetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:         "get <resourceName>",
		Aliases:     []string{"g"},
		Short:       "Get resources",
		Long:        `Get available resources, get single item or list`,
		Annotations: map[string]string{cmdGroupAnnotation: cmdGroupCommands},
		Run: func(cmd *cobra.Command, args []string) {
			err := cmd.Help()
			ui.PrintOnError("Displaying help", err)
		},
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			cfg, err := config.Load()
			ui.ExitOnError("loading config", err)
			common.UiContextHeader(cmd, cfg)

			validator.PersistentPreRunVersionCheck(cmd, common.Version)

		},
	}

	cmd.AddCommand(webhooks.NewGetWebhookCmd())
	cmd.AddCommand(webhooktemplates.NewGetWebhookTemplateCmd())
	cmd.AddCommand(workflowtriggers.NewGetWorkflowTriggerCmd())
	cmd.AddCommand(testtriggers.NewGetTestTriggerCmd())
	cmd.AddCommand(artifacts.NewListArtifactsCmd())
	cmd.AddCommand(context.NewGetContextCmd())
	cmd.AddCommand(testworkflows.NewGetTestWorkflowsCmd())
	cmd.AddCommand(testworkflows.NewGetTestWorkflowExecutionsCmd())
	cmd.AddCommand(testworkflowtemplates.NewGetTestWorkflowTemplatesCmd())
	cmd.AddCommand(agents.NewGetAgentCommand())
	cmd.AddCommand(maintenance.NewGetMaintenanceModeCmd())
	cmd.AddCommand(controlplaneresources.NewGetCmds(controlplaneresources.NewClient)...)

	cmd.PersistentFlags().StringP("output", "o", "pretty", "output type can be one of json|yaml|pretty|go")
	cmd.PersistentFlags().StringP("go-template", "", "{{.}}", "go template to render")

	return cmd
}
