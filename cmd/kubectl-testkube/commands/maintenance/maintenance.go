// Package maintenance holds the CLI commands for the maintenance mode of the Control Plane:
// testkube set maintenance-mode and testkube get maintenance-mode. The mode of one runner is set
// with testkube update runner --maintenance-mode. pkg/maintenance describes the modes.
package maintenance

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/agents"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/common"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/common/render"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/config"
	cloudclient "github.com/kubeshop/testkube/pkg/cloud/client"
	"github.com/kubeshop/testkube/pkg/maintenance"
	"github.com/kubeshop/testkube/pkg/ui"
)

const unsupportedMessage = "the Control Plane does not support maintenance mode; upgrade it to a version that does"

// modeDescriptions explains each mode in the confirmation prompt.
var modeDescriptions = map[maintenance.Mode]string{
	maintenance.None:     "normal operation: new executions, crons, triggers and webhooks run again",
	maintenance.Cordon:   "no new executions, crons, triggers or webhooks; running executions finish and still report their status, logs and artifacts",
	maintenance.ReadOnly: "only reads and the dashboard work; nothing is written and no executions, crons, triggers or webhooks run",
}

// RunnerMode is a runner whose maintenance mode is not none.
type RunnerMode struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Mode string `json:"mode"`
}

// Status is what testkube get maintenance-mode prints.
type Status struct {
	ControlPlane cloudclient.MaintenanceStatus `json:"controlPlane"`
	Runners      []RunnerMode                  `json:"runners"`
}

func newClient(cmd *cobra.Command) (*cloudclient.MaintenanceClient, error) {
	// GetClient refreshes the stored token when it has expired.
	if _, _, err := common.GetClient(cmd); err != nil {
		return nil, fmt.Errorf("connecting to the Control Plane: %w", err)
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, fmt.Errorf("loading config: %w", err)
	}
	if cfg.CloudContext.ApiKey == "" {
		return nil, errors.New("no api key found in config: the maintenance mode needs a context logged in to a Control Plane")
	}
	return cloudclient.NewMaintenanceClient(cfg.CloudContext.ApiUri, cfg.CloudContext.ApiKey, common.ResolveSkipTLS(cmd, &cfg)), nil
}

// explain turns a 404 from an older Control Plane into a message that says so.
func explain(err error) error {
	var statusErr *cloudclient.StatusError
	if errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusNotFound {
		return fmt.Errorf("%s: %w", unsupportedMessage, err)
	}
	return err
}

// NewSetMaintenanceModeCmd is testkube set maintenance-mode.
func NewSetMaintenanceModeCmd() *cobra.Command {
	var yes bool

	cmd := &cobra.Command{
		Use:   "maintenance-mode <" + strings.Join(maintenance.Names, "|") + ">",
		Short: "Set the maintenance mode of the whole Control Plane",
		Long: `Set the maintenance mode of the whole Control Plane, for every organization and runner.

  none       normal operation
  cordon     no new executions, crons, triggers or webhooks; running executions finish
  read-only  only reads and the dashboard; nothing is written

Setting it needs a super admin. The mode the Control Plane was started with (MAINTENANCE_MODE)
is a floor that this command cannot lower. Set the mode of one runner with
'testkube update runner <name> --maintenance-mode <mode>'.`,
		Args:      cobra.ExactArgs(1),
		ValidArgs: maintenance.Names,
		Run: func(cmd *cobra.Command, args []string) {
			mode, err := maintenance.Parse(args[0])
			if err != nil {
				common.HandleCLIError(common.NewCLIError(
					common.TKErrInvalidRuntimeParameter,
					"Invalid maintenance mode",
					"Use one of: "+strings.Join(maintenance.Names, ", "),
					err,
				))
			}

			if !yes && !ui.Confirm(fmt.Sprintf("Set the Control Plane to %s mode (%s)?", mode, modeDescriptions[mode])) {
				return
			}

			client, err := newClient(cmd)
			if err != nil {
				common.HandleCLIError(common.NewCLIError(common.TKErrMaintenanceSetFailed, "Error setting the maintenance mode", common.MaintenanceHint, err))
			}
			status, err := client.Set(cmd.Context(), mode.String())
			if err != nil {
				common.HandleCLIError(common.NewCLIError(common.TKErrMaintenanceSetFailed, "Error setting the maintenance mode", common.MaintenanceHint, explain(err)))
			}

			ui.Success("Control Plane maintenance mode set to", status.Override)
			if status.Mode != status.Override {
				ui.Warn("The Control Plane stays in", status.Mode, "mode: it was started with MAINTENANCE_MODE="+status.Floor+", which this command cannot lower.")
			}
			ui.Info("Runners and agents pick up the change within their MAINTENANCE_POLL_INTERVAL (15s by default).")
		},
	}

	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "skip confirmation prompt")
	return cmd
}

// NewGetMaintenanceModeCmd is testkube get maintenance-mode.
func NewGetMaintenanceModeCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "maintenance-mode",
		Aliases: []string{"maintenance"},
		Short:   "Get the maintenance mode of the Control Plane and of its runners",
		Args:    cobra.NoArgs,
		Run: func(cmd *cobra.Command, _ []string) {
			client, err := newClient(cmd)
			if err != nil {
				common.HandleCLIError(common.NewCLIError(common.TKErrMaintenanceGetFailed, "Error getting the maintenance mode", common.MaintenanceHint, err))
			}
			cpStatus, err := client.Get(cmd.Context())
			if err != nil {
				common.HandleCLIError(common.NewCLIError(common.TKErrMaintenanceGetFailed, "Error getting the maintenance mode", common.MaintenanceHint, explain(err)))
			}
			registered, err := agents.GetControlPlaneAgents(cmd, false)
			if err != nil {
				common.HandleCLIError(common.NewCLIError(common.TKErrRunnerGetFailed, "Error listing the runners", common.RunnerLookupHint, err))
			}

			status := Status{ControlPlane: cpStatus, Runners: runnersInMaintenance(registered)}
			if render.OutputType(cmd.Flag("output").Value.String()) != render.OutputPretty {
				err = render.Obj(cmd, status, os.Stdout)
				if err != nil {
					common.HandleCLIError(common.NewCLIError(common.TKErrOutputRenderFailed, "Error rendering the maintenance mode", "Check the '--output' and '--go-template' flags", err))
				}
				return
			}
			printStatus(status)
		},
	}
}

func runnersInMaintenance(registered []cloudclient.Agent) []RunnerMode {
	result := make([]RunnerMode, 0)
	for _, a := range registered {
		mode := agents.MaintenanceModeLabel(a.MaintenanceMode)
		if mode == maintenance.None.String() {
			continue
		}
		result = append(result, RunnerMode{ID: a.ID, Name: a.Name, Mode: mode})
	}
	return result
}

func printStatus(status Status) {
	cp := status.ControlPlane
	ui.Warn("Control Plane:  ", agents.MaintenanceModeLabel(cp.Mode))
	ui.Warn("  Started with: ", agents.MaintenanceModeLabel(cp.Floor))
	ui.Warn("  Set by CLI:   ", agents.MaintenanceModeLabel(cp.Override))
	if cp.UpdatedAt != nil {
		updated := cp.UpdatedAt.In(time.Local).Format(time.RFC822Z)
		if cp.UpdatedBy != "" {
			updated += " by " + cp.UpdatedBy
		}
		ui.Warn("  Last change:  ", updated)
	}
	if len(status.Runners) == 0 {
		ui.Warn("Runners:        ", "none in maintenance")
		return
	}
	ui.Warn("Runners in maintenance:")
	for _, r := range status.Runners {
		ui.Print("   ", r.Name, ui.LightGray("("+r.ID+")"), r.Mode)
	}
}
