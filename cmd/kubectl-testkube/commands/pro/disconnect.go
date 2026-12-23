package pro

import (
	"fmt"

	"github.com/pterm/pterm"

	"github.com/spf13/cobra"

	"github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/common"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/config"
	"github.com/kubeshop/testkube/pkg/ui"
)

// mongoUnsupportedWarning is shown before disconnect restores an installation whose data is in
// MongoDB, so the user can stop and migrate first. Disconnect scales the original API server back
// up with the image it had, so an older API server resumes on MongoDB. One upgraded to a
// PostgreSQL-only version (v3.0.0 or later) does not check whether the data was moved: with only a
// MongoDB connection it refuses to start, and with a PostgreSQL connection it starts without the
// history still in MongoDB. The CLI cannot tell which version runs, so the warning is conditional.
const mongoUnsupportedWarning = "This installation stores its data in MongoDB. If its testkube-api-server has been upgraded " +
	"to v3.0.0 or later, complete the migration to PostgreSQL before you disconnect: that API server " +
	"no longer runs on MongoDB, so with only a MongoDB connection it refuses to start, and with a " +
	"PostgreSQL connection it starts without the history still in MongoDB. Run 'helm upgrade' on " +
	"the Testkube release: the chart prints the steps that move the data with its convert Job. " +
	"An older API server resumes on MongoDB as before."

// disconnectReplicas holds the replica counts disconnect restores for the support services that
// "pro connect" scaled down.
type disconnectReplicas struct {
	minio    int
	mongo    int
	postgres int
}

func NewDisconnectCmd() *cobra.Command {
	var replicas disconnectReplicas

	cmd := &cobra.Command{
		Use:     "disconnect",
		Aliases: []string{"d"},
		Short:   "Switch back to Testkube Core OSS mode, based on active .kube/config file",
		Run: func(cmd *cobra.Command, args []string) {
			runDisconnect(cmd, replicas)
		},
	}

	cmd.Flags().IntVar(&replicas.minio, "minio-replicas", 1, "MinIO replicas to restore on disconnect")
	cmd.Flags().IntVar(&replicas.mongo, "mongo-replicas", 1, "MongoDB replicas to restore on disconnect")
	cmd.Flags().IntVar(&replicas.postgres, "postgres-replicas", 1, "PostgreSQL replicas to restore on disconnect")
	return cmd
}

func runDisconnect(cmd *cobra.Command, replicas disconnectReplicas) {
	ui.H1("Disconnecting your Pro environment:")
	ui.Paragraph("Rolling back to your clusters Testkube Core OSS installation")
	ui.Paragraph("If you need more details click into following link: " + docsUrl)
	ui.H2("You can safely switch between connecting Pro and disconnecting without losing your data.")

	cfg, err := config.Load()
	if err != nil {
		pterm.Error.Printfln("Failed to load config file: %s", err.Error())
		return
	}

	skipTLS := common.ResolveSkipTLS(cmd, &cfg)

	printDisconnectStatus(cfg)

	if cfg.CloudContext.DatabaseType == config.DatabaseTypeMongoDB {
		ui.Warn(mongoUnsupportedWarning)
	}

	if ok := ui.Confirm("Shall we disconnect your Pro environment now?"); !ok {
		return
	}

	ui.NL(2)

	removeRunner(cfg.CloudContext, skipTLS)
	restoreServices(cfg.Namespace, cfg.CloudContext.DatabaseType, replicas)
	resetConfig(cfg)

	ui.NL()
	ui.Success("Disconnect finished successfully")
	ui.NL()
}

// printDisconnectStatus shows the context that disconnect is about to leave.
func printDisconnectStatus(cfg config.Data) {
	var clusterContext string
	if cfg.ContextType == config.ContextTypeKubeconfig {
		var cliErr *common.CLIError
		clusterContext, cliErr = common.GetCurrentKubernetesContext()
		common.HandleCLIError(cliErr)
	}

	ui.H1("Current status of your Testkube instance")

	ui.Properties([][]string{
		{"Testkube mode"},
		{"Context", contextDescription["cloud"]},
		{"Kubectl context", clusterContext},
		{"Namespace", cfg.Namespace},
		{ui.Separator, ""},

		{"Testkube is connected to Pro organizations environment"},
		{"Organization Id", cfg.CloudContext.OrganizationId},
		{"Environment Id", cfg.CloudContext.EnvironmentId},
	})
}

// removeRunner uninstalls the runner chart that "pro connect" installed and deletes its agent
// record from the Control Plane. Failures are non-fatal, so disconnect can still restore OSS mode.
func removeRunner(cloud config.CloudContext, skipTLS bool) {
	if cloud.AgentReleaseName != "" && cloud.AgentNamespace != "" {
		runStep("Uninstalling runner",
			fmt.Sprintf("Failed to uninstall runner release %s (continuing with disconnect)", cloud.AgentReleaseName),
			func() error {
				if cliErr := common.HelmUninstall(cloud.AgentNamespace, cloud.AgentReleaseName); cliErr != nil {
					return cliErr
				}
				return nil
			})
	}

	if cloud.AgentName != "" && cloud.ApiUri != "" && cloud.ApiKey != "" && cloud.OrganizationId != "" {
		runStep("Deleting runner from control plane",
			fmt.Sprintf("Failed to delete runner %q from control plane (continuing with disconnect)", cloud.AgentName),
			func() error {
				return common.DeleteAgent(cloud.ApiUri, cloud.ApiKey, cloud.OrganizationId, cloud.AgentName, skipTLS)
			})
	}
}

// restoreServices scales the OSS API server and the support services that "pro connect" scaled
// down back up.
func restoreServices(ns, dbType string, replicas disconnectReplicas) {
	runStep("Scaling up testkube-api-server", "Failed to scale up testkube-api-server", func() error {
		return scaleDeployment(ns, "testkube-api-server", 1)
	})

	if replicas.minio > 0 {
		runStep("Scaling up MinIO", "Failed to scale up MinIO", func() error {
			return scaleDeployment(ns, "testkube-minio-testkube", replicas.minio)
		})
	}

	runStep("Scaling up NATS", "Failed to scale up NATS", func() error {
		return scaleStatefulSet(ns, "testkube-nats", 1)
	})

	restoreDatabase(ns, dbType, replicas)
}

// restoreDatabase scales the database recorded by "pro connect" back up.
func restoreDatabase(ns, dbType string, replicas disconnectReplicas) {
	scaleMongo := func() error { return scaleDeployment(ns, "testkube-mongodb", replicas.mongo) }
	scalePostgres := func() error { return scaleStatefulSet(ns, "testkube-postgresql", replicas.postgres) }

	switch dbType {
	case config.DatabaseTypeMongoDB:
		// MongoDB is still scaled back up: it holds the installation's data, which the
		// convert Job reads, even though the API no longer runs on it.
		if replicas.mongo > 0 {
			runStep("Scaling up MongoDB", "Failed to scale up MongoDB", scaleMongo)
		}
	case config.DatabaseTypePostgreSQL:
		if replicas.postgres > 0 {
			runStep("Scaling up PostgreSQL", "Failed to scale up PostgreSQL", scalePostgres)
		}
	default:
		// no database type recorded – fall back to attempting both so that clusters
		// connected before this feature was introduced are handled gracefully;
		// errors are silently ignored because only one DB is actually deployed
		if replicas.mongo > 0 && scaleMongo() == nil {
			ui.Success("Scaled up MongoDB")
		}
		if replicas.postgres > 0 && scalePostgres() == nil {
			ui.Success("Scaled up PostgreSQL")
		}
	}
}

// resetConfig switches the CLI config back to the kubeconfig context.
func resetConfig(cfg config.Data) {
	spinner := ui.NewSpinner("Resetting Testkube config.json")
	cfg.ContextType = config.ContextTypeKubeconfig
	cfg.CloudContext = config.CloudContext{}
	if err := config.Save(cfg); err != nil {
		spinner.Fail(fmt.Sprintf("Error updating local Testkube config file: %s", err))
		ui.Warn("Please manually remove the fields contextType and cloudContext from your config file.")
		return
	}
	spinner.Success()
}

// runStep runs one disconnect step behind a spinner and reports a failure as "<failMsg>: <error>".
func runStep(title, failMsg string, step func() error) {
	spinner := ui.NewSpinner(title)
	if err := step(); err != nil {
		spinner.Fail(fmt.Sprintf("%s: %s", failMsg, err))
		return
	}
	spinner.Success()
}

func scaleDeployment(ns, name string, replicas int) error {
	_, err := common.KubectlScaleDeployment(ns, name, replicas)
	return err
}

func scaleStatefulSet(ns, name string, replicas int) error {
	_, err := common.KubectlScaleStatefulSet(ns, name, replicas)
	return err
}
