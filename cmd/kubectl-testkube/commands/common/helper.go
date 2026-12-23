package common

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"github.com/pkg/errors"
	"github.com/skratchdot/open-golang/open"
	"github.com/spf13/cobra"

	"github.com/kubeshop/testkube/cmd/kubectl-testkube/cloudlogin"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/config"
	cloudclient "github.com/kubeshop/testkube/pkg/cloud/client"
	tkhttp "github.com/kubeshop/testkube/pkg/http"
	"github.com/kubeshop/testkube/pkg/process"
	"github.com/kubeshop/testkube/pkg/ui"
	"github.com/kubeshop/testkube/pkg/utils"
)

// Names of the CLI flags that turn the bundled services off.
const (
	flagNoMinio    = "no-minio"
	flagNoMongo    = "no-mongo"
	flagNoPostgres = "no-postgres"
)

// kubeconfigCheckHint is the hint of the errors returned when the cluster cannot be checked.
const kubeconfigCheckHint = "Check does the kubeconfig file (~/.kube/config) exist and has correct permissions and is the Kubernetes cluster reachable and has Ready nodes by running 'kubectl get nodes' "

type HelmOptions struct {
	Name, Namespace, Chart, Values          string
	NoMinio, NoMongo, NoPostgres, NoConfirm bool
	MinioReplicas, PostgresReplicas         int
	SetOptions, ArgOptions                  map[string]string

	// On-prem
	LicenseKey    string
	DemoValuesURL string

	Master config.Master
	// For debug
	DryRun         bool
	MultiNamespace bool
	NoCRDs         bool
	EmbeddedNATS   bool

	// ReuseValues keeps the values of the installed release (`helm upgrade --reuse-values`).
	// Helm applies --set over reused values, so the CLI then sends only the settings of the
	// flags in ExplicitFlags; a flag default would otherwise overwrite what the user set.
	ReuseValues   bool
	ExplicitFlags map[string]bool
}

// sendsFlag says whether the Helm setting derived from a flag is sent: always, unless the
// release's values are reused and the user did not pass the flag.
func (o HelmOptions) sendsFlag(name string) bool {
	return !o.ReuseValues || o.ExplicitFlags[name]
}

// sendsAnyFlag is sendsFlag for a setting composed from several flags: it is sent when the
// user passed any of them. A composed value is never empty on its own, since the CLI fills
// the missing parts with defaults, so its presence says nothing about what the user asked for.
func (o HelmOptions) sendsAnyFlag(names ...string) bool {
	if !o.ReuseValues {
		return true
	}
	for _, name := range names {
		if o.ExplicitFlags[name] {
			return true
		}
	}
	return false
}

// The flags each control plane address of a runner is composed from.
var (
	rootDomainFlags = []string{"root-domain", "pro-root-domain", "cloud-root-domain"}
	agentURIFlags   = append([]string{"runner-uri-override", "agent-uri-override", "runner-uri", "agent-uri", "runner-prefix", "agent-prefix", "cloud-agent-prefix"}, rootDomainFlags...)
	uiURIFlags      = append([]string{"ui-uri-override", "ui-prefix", "cloud-ui-prefix"}, rootDomainFlags...)
	agentTokenFlags = []string{"runner-token", "agent-token"}
)

// RunnerEndpointFlags lists the flags that the control plane address and key of a runner are
// composed from, so that a test can check the upgrade command defines every one of them.
func RunnerEndpointFlags() []string {
	flags := append([]string{}, agentURIFlags...)
	flags = append(flags, uiURIFlags...)
	return append(flags, agentTokenFlags...)
}

type HelmGenericOptions struct {
	DryRun      bool
	ValuesFile  string
	Args        []string
	ReleaseName string

	RegistryURL    string
	RepositoryName string
	ChartName      string

	Namespace string
	Values    map[string]interface{}
}

const (
	github           = "GitHub"
	gitlab           = "GitLab"
	google           = "Google"
	emailLink        = "Email (magic link)"
	latestReleaseUrl = "https://api.github.com/repos/kubeshop/testkube/releases/latest"
)

func (o HelmOptions) GetApiURI() string {
	return o.Master.URIs.Api
}

func ShowOperatorDeprecationWarning(manager string, noCRDs bool) {
	ui.Warn("Testkube Operator is deprecated and will not be installed.")
	ui.Warn(fmt.Sprintf("%s now manages the related operations.", manager))
	if noCRDs {
		ui.Warn("CRD installation is disabled and the existing Testkube CRDs in the cluster will be reused.")
	} else {
		ui.Warn("Testkube CRDs will be installed by this command.")
	}
	ui.NL()
}

func HelmUpgradeOrInstallTestkubeOnPremDemo(options HelmOptions, runnerSecretKey string) *CLIError {
	helmPath, cliErr := lookupHelmPath()
	if cliErr != nil {
		return cliErr
	}

	if err := updateHelmRepo(helmPath, options.DryRun, true); err != nil {
		return err
	}

	if options.SetOptions == nil {
		options.SetOptions = make(map[string]string)
	}
	options.SetOptions[demoRunnerBootstrapSecretKeyPath] = runnerSecretKey

	// For default setup, change the Agent host to a cluster service endpoint,
	// so it will be possible to install runners in different namespaces.
	if options.SetOptions["testkube-cloud-api.api.agent.host"] == "" && options.Namespace != "" {
		if options.SetOptions == nil {
			options.SetOptions = make(map[string]string)
		}
		options.SetOptions["testkube-cloud-api.api.agent.host"] = fmt.Sprintf("testkube-enterprise-api.%s.svc.cluster.local", options.Namespace)
	}

	// Similarly for Minio, to access by runners in different namespaces
	if options.SetOptions["testkube-cloud-api.api.minio.signing.hostname"] == "" && options.Namespace != "" {
		if options.SetOptions == nil {
			options.SetOptions = make(map[string]string)
		}
		options.SetOptions["testkube-cloud-api.api.minio.signing.hostname"] = fmt.Sprintf("testkube-enterprise-minio.%s.svc.cluster.local:9000", options.Namespace)
	}

	args := prepareTestkubeOnPremDemoArgs(options)
	output, err := runHelmCommand(helmPath, args, options.DryRun)
	if err != nil {
		return err
	}

	ui.Debug("Helm install testkube output", output)
	return nil

}

const (
	demoRunnerName                   = "demo-runner"
	demoRunnerID                     = "tkcrun_demo-runner"
	demoRunnerOrgID                  = "tkcorg_demo"
	demoRunnerEnvID                  = "tkcenv_my-first-environment"
	demoRunnerBootstrapSecretKeyPath = "testkube-cloud-api.api.features.bootstrapConfig.config.organizations[0].runners[0].secret_key"
	demoRunnerDeploymentName         = "testkube-demo-runner"
	demoControlPlaneDeploymentName   = "testkube-enterprise-api"
	demoRunnerAPIKeyEnvVar           = "TESTKUBE_PRO_API_KEY"
)

func GenerateDemoAgentSecretKey() string {
	return "tkckey_agent_" + utils.RandAlphanum(32)
}

func ResolveDemoAgentSecretKey(namespace string, dryRun bool) (string, *CLIError) {
	if dryRun {
		return GenerateDemoAgentSecretKey(), nil
	}

	runnerExists, err := KubectlResourceExists(namespace, "deployment", demoRunnerDeploymentName)
	if err != nil {
		return "", NewCLIError(
			TKErrKubectlCommandFailed,
			"Checking for an existing Testkube demo runner",
			"Check that the kubeconfig (~/.kube/config) has correct permissions and the cluster is reachable by running 'kubectl get nodes'.",
			err,
		)
	}

	var runnerKey string
	if runnerExists {
		var keyErr *CLIError
		runnerKey, keyErr = readDemoRunnerSecretKey(namespace)
		if keyErr != nil {
			return "", keyErr
		}
	}

	cpExists := false
	if !runnerExists {
		cpExists, err = KubectlResourceExists(namespace, "deployment", demoControlPlaneDeploymentName)
		if err != nil {
			return "", NewCLIError(
				TKErrKubectlCommandFailed,
				"Checking for an existing Testkube Control Plane",
				"Check that the kubeconfig (~/.kube/config) has correct permissions and the cluster is reachable by running 'kubectl get nodes'.",
				err,
			)
		}
	}

	reuseKey, generate, cliErr := decideDemoAgentSecretKey(runnerExists, runnerKey, cpExists, namespace)
	if cliErr != nil {
		return "", cliErr
	}
	if generate {
		return GenerateDemoAgentSecretKey(), nil
	}
	return reuseKey, nil
}

func decideDemoAgentSecretKey(runnerExists bool, runnerKey string, cpExists bool, namespace string) (reuseKey string, generate bool, cliErr *CLIError) {
	if runnerExists {
		if runnerKey != "" {
			return runnerKey, false, nil
		}
		return "", false, NewCLIError(
			TKErrInvalidInstallConfig,
			"Existing Testkube demo runner has no readable runner key",
			fmt.Sprintf("To fix: recreate the cluster, or delete the %q namespace, then run 'testkube init demo' once. (A demo runner already exists but its runner key can't be read, so this install can't reuse it and a fresh key would not match the Control Plane.)", namespace),
			fmt.Errorf("demo runner %q found but %s env is empty", demoRunnerDeploymentName, demoRunnerAPIKeyEnvVar),
		)
	}

	if cpExists {
		return "", false, NewCLIError(
			TKErrInvalidInstallConfig,
			"Testkube Control Plane already installed without a matching demo runner",
			fmt.Sprintf("To fix: recreate the cluster, or delete the %q namespace, then run 'testkube init demo' once. (The Control Plane already bootstrapped a runner whose key can't be recovered, so installing a fresh key here would be rejected.)", namespace),
			fmt.Errorf("control plane %q present without demo runner %q", demoControlPlaneDeploymentName, demoRunnerDeploymentName),
		)
	}

	return "", true, nil
}

func readDemoRunnerSecretKey(namespace string) (string, *CLIError) {
	kubectlPath, cliErr := lookupKubectlPath()
	if cliErr != nil {
		return "", cliErr
	}
	return demoRunnerSecretKey(func(args ...string) (string, *CLIError) {
		return runKubectlCommand(kubectlPath, append(args, "--namespace="+namespace))
	})
}

// demoRunnerSecretKey reads the runner key from the deployment or, with a chart that keeps it in a Secret, from there.
func demoRunnerSecretKey(kubectl func(args ...string) (string, *CLIError)) (string, *CLIError) {
	env := fmt.Sprintf(`{.spec.template.spec.containers[*].env[?(@.name=="%s")]`, demoRunnerAPIKeyEnvVar)
	out, cliErr := kubectl("get", "deployment", demoRunnerDeploymentName, "-o", "jsonpath="+env+".value}")
	if cliErr != nil {
		return "", cliErr
	}
	if key := strings.TrimSpace(out); key != "" {
		return key, nil
	}

	out, cliErr = kubectl("get", "deployment", demoRunnerDeploymentName, "-o", "jsonpath="+env+".valueFrom.secretKeyRef.name}")
	if cliErr != nil {
		return "", cliErr
	}
	secretName := strings.TrimSpace(out)
	if secretName == "" {
		return "", nil
	}
	out, cliErr = kubectl("get", "secret", secretName, "-o", fmt.Sprintf("jsonpath={.data.%s}", demoRunnerAPIKeyEnvVar))
	if cliErr != nil {
		return "", cliErr
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(out))
	if err != nil {
		return "", NewCLIError(
			TKErrInvalidInstallConfig,
			"Reading the key of the existing Testkube demo runner",
			fmt.Sprintf("Check the Secret %q in the namespace of the demo.", secretName),
			err,
		)
	}
	return strings.TrimSpace(string(key)), nil
}

func HelmUpgradeOrInstallTestkubeOnPremDemoRunner(options HelmOptions, runnerSecretKey string) *CLIError {
	return HelmUpgradeOrInstallGeneric(demoRunnerHelmOptions(options.Namespace, runnerSecretKey, options.DryRun))
}

func demoRunnerHelmOptions(namespace, runnerSecretKey string, dryRun bool) HelmGenericOptions {
	return HelmGenericOptions{
		DryRun:         dryRun,
		RegistryURL:    "https://kubeshop.github.io/helm-charts",
		RepositoryName: "kubeshop",
		ChartName:      "testkube-runner",
		ReleaseName:    "testkube-" + demoRunnerName,
		Namespace:      namespace,
		Args:           []string{"--wait"},
		Values: map[string]interface{}{
			"fullnameOverride":  demoRunnerDeploymentName,
			"runner.id":         demoRunnerID,
			"runner.name":       demoRunnerName,
			"runner.orgId":      demoRunnerOrgID,
			"runner.envId":      demoRunnerEnvID,
			"runner.secret":     runnerSecretKey,
			"cloud.url":         fmt.Sprintf("testkube-enterprise-api.%s.svc.cluster.local:8089", namespace),
			"cloud.tls.enabled": false,
			"listener.enabled":  true,
		},
	}
}

func HelmUpgradeOrInstallTestkubeAgent(options HelmOptions, cfg config.Data, isMigration bool) *CLIError {
	helmPath, cliErr := lookupHelmPath()
	if cliErr != nil {
		return cliErr
	}

	// disable mongo, minio, and postgres for cloud
	options.NoMinio = true
	options.NoMongo = true
	options.NoPostgres = true

	// use config if set
	if cfg.CloudContext.AgentKey != "" && options.Master.AgentToken == "" {
		options.Master.AgentToken = cfg.CloudContext.AgentKey
	}

	if options.Master.AgentToken == "" {
		return NewCLIError(
			TKErrInvalidInstallConfig,
			"Invalid install config",
			"Provide the runner token by setting the '--runner-token' flag",
			errors.New("runner key is required"))
	}

	if cliErr := updateHelmRepo(helmPath, options.DryRun, false); cliErr != nil {
		return cliErr
	}

	args := prepareTestkubeProHelmArgs(options, isMigration)
	_, err := runHelmCommand(helmPath, args, options.DryRun)
	if err != nil {
		return err
	}

	return nil
}

func HelmUpgradeOrInstallGeneric(options HelmGenericOptions) *CLIError {
	helmPath, err := lookupHelmPath()
	if err != nil {
		return err
	}

	if err = updateHelmRepoGeneric(helmPath, options.RegistryURL, options.RepositoryName, options.DryRun); err != nil {
		return err
	}

	args := []string{
		"upgrade", "--install", "--create-namespace",
		"--namespace", options.Namespace,
	}
	if options.ValuesFile != "" {
		args = append(args, "--values", options.ValuesFile)
	}
	args = append(args, options.ReleaseName, fmt.Sprintf("%s/%s", options.RepositoryName, options.ChartName))
	for k, v := range options.Values {
		switch v.(type) {
		case int64, int32, int, uint32, uint64, bool:
			args = append(args, "--set", fmt.Sprintf("%s=%v", k, v))
		default:
			if serialized, err := json.Marshal(v); err == nil {
				args = append(args, "--set-json", fmt.Sprintf("%s=%s", k, serialized))
			} else {
				args = append(args, "--set", fmt.Sprintf("%s=%v", k, v))
			}
		}
	}
	args = append(args, options.Args...)
	output, err := runHelmCommand(helmPath, args, options.DryRun)
	if err != nil {
		return err
	}

	ui.Debug("Helm install testkube output", output)
	return nil
}

func HelmUninstall(namespace string, releaseName string) *CLIError {
	helmPath, err := lookupHelmPath()
	if err != nil {
		return err
	}
	args := []string{"uninstall", "--wait", "--namespace", namespace, releaseName}
	output, err := runHelmCommand(helmPath, args, false)
	if err != nil {
		return err
	}

	ui.Debug("Helm uninstall testkube output", output)
	return nil
}

func HelmUpgradeOrInstallTestkube(options HelmOptions) *CLIError {
	helmPath, err := lookupHelmPath()
	if err != nil {
		return err
	}

	if err = updateHelmRepo(helmPath, options.DryRun, false); err != nil {
		return err
	}

	args := prepareTestkubeHelmArgs(options)
	output, err := runHelmCommand(helmPath, args, options.DryRun)
	if err != nil {
		return err
	}

	ui.Debug("Helm install testkube output", output)
	return nil
}

func lookupHelmPath() (string, *CLIError) {
	helmPath, err := exec.LookPath("helm")
	if err != nil {
		return "", NewCLIError(
			TKErrMissingDependencyHelm,
			"Required dependency not found: helm",
			"Install Helm by following this guide: https://helm.sh/docs/intro/install/",
			err,
		)
	}
	return helmPath, nil
}

func updateHelmRepoGeneric(helmPath, registryURL, registryName string, dryRun bool) *CLIError {
	_, err := runHelmCommand(helmPath, []string{"repo", "add", registryName, registryURL}, dryRun)
	errMsg := fmt.Sprintf("Error: repository name (%s) already exists, please specify a different name", registryName)
	if err != nil && !strings.Contains(err.Error(), errMsg) {
		return err
	}

	_, err = runHelmCommand(helmPath, []string{"repo", "update"}, dryRun)
	if err != nil {
		return err
	}

	return nil
}

func updateHelmRepo(helmPath string, dryRun, isOnPrem bool) *CLIError {
	if isOnPrem {
		return updateHelmRepoGeneric(helmPath, "https://kubeshop.github.io/testkube-cloud-charts", "testkubeenterprise", dryRun)
	}
	return updateHelmRepoGeneric(helmPath, "https://kubeshop.github.io/helm-charts", "kubeshop", dryRun)
}

// It cleans existing migrations job with long TTL
func CleanExistingCompletedMigrationJobs(namespace string) (cliErr *CLIError) {
	kubectlPath, cliErr := lookupKubectlPath()
	if cliErr != nil {
		return cliErr
	}

	// Clean the job only when it's found and it's state is successful - ignore pending migrations.
	cmd := []string{"get", "job", "testkube-enterprise-api-migrations", "-n", namespace, "-o", "jsonpath={.status.succeeded}"}
	succeeded, _ := runKubectlCommand(kubectlPath, cmd)
	if succeeded == "1" {
		cmd = []string{"delete", "job", "testkube-enterprise-api-migrations", "--namespace", namespace}
		_, err := runKubectlCommand(kubectlPath, cmd)
		if err != nil {
			return NewCLIError(
				TKErrCleanOldMigrationJobFailed,
				"Can't clean old migrations job",
				"Migration job can't be deleted from some reason, check for errors in installation namespace, check execution. As a workaround try to delete job manually and retry installation/upgrade process",
				err,
			).WithExecutedCommand(strings.Join(cmd, " "))
		}
	}

	return nil
}

func runHelmCommand(helmPath string, args []string, dryRun bool) (commandOutput string, cliErr *CLIError) {
	cmd := strings.Join(append([]string{helmPath}, args...), " ")
	ui.DebugNL()
	ui.Debug("Helm command:")
	ui.Debug(cmd)

	output, err := process.ExecuteWithOptions(process.Options{Command: helmPath, Args: args, DryRun: dryRun})
	ui.DebugNL()
	ui.Debug("Helm output:")
	ui.Debug(string(output))
	if err != nil {
		return "", NewCLIError(
			TKErrHelmCommandFailed,
			"Helm command failed",
			"Retry the command with a bigger timeout by setting --helm-arg timeout=30m, if the error still persists, reach out to Testkube support",
			err,
		).WithExecutedCommand(cmd)
	}
	return string(output), nil
}

func appendHelmArgs(args []string, options HelmOptions, settings map[string]string) []string {
	for key, value := range settings {
		if _, ok := options.SetOptions[key]; !ok {
			args = append(args, "--set", fmt.Sprintf("%s=%s", key, value))
		}
	}

	for key, value := range options.SetOptions {
		args = append(args, "--set", fmt.Sprintf("%s=%s", key, value))
	}

	for key, value := range options.ArgOptions {
		args = append(args, fmt.Sprintf("--%s", key))
		if value != "" {
			args = append(args, value)
		}
	}

	return args
}

func prepareTestkubeOnPremDemoArgs(options HelmOptions) []string {
	args := []string{
		"upgrade", "--install",
		"--create-namespace",
		"--namespace", options.Namespace,
	}

	settings := map[string]string{
		"global.enterpriseLicenseKey": options.LicenseKey,
	}

	args = append(appendHelmArgs(args, options, settings), "--values", options.DemoValuesURL,
		"--wait",
		"testkube", "testkubeenterprise/testkube-enterprise")

	return args
}

// prepareTestkubeProHelmArgs prepares Helm arguments for Testkube Pro installation.
func prepareTestkubeProHelmArgs(options HelmOptions, isMigration bool) []string {
	// a runner disables MinIO, MongoDB and PostgreSQL on purpose, so they are sent even when
	// the release's values are reused
	explicit := map[string]bool{flagNoMinio: true, flagNoMongo: true, flagNoPostgres: true}
	for name := range options.ExplicitFlags {
		explicit[name] = true
	}
	options.ExplicitFlags = explicit

	args, settings := prepareCommonHelmArgs(options)

	if options.sendsAnyFlag(agentURIFlags...) {
		settings["testkube-api.cloud.url"] = options.Master.URIs.Agent
	}
	if options.sendsAnyFlag(agentTokenFlags...) {
		settings["testkube-api.cloud.key"] = options.Master.AgentToken
	}
	if options.sendsAnyFlag(uiURIFlags...) {
		settings["testkube-api.cloud.uiUrl"] = options.Master.URIs.Ui
	}

	if isMigration {
		settings["testkube-api.cloud.migrate"] = "true"
	}

	if options.Master.EnvId != "" {
		settings["testkube-api.cloud.envId"] = options.Master.EnvId
	}

	if options.Master.OrgId != "" {
		settings["testkube-api.cloud.orgId"] = options.Master.OrgId
	}

	return appendHelmArgs(args, options, settings)
}

// prepareTestkubeHelmArgs prepares Helm arguments for Testkube OS installation.
func prepareTestkubeHelmArgs(options HelmOptions) []string {
	args, settings := prepareCommonHelmArgs(options)
	if !options.ReuseValues {
		settings["testkube-api.logs.storage"] = "minio"
	}
	return appendHelmArgs(args, options, settings)
}

// prepareCommonHelmArgs prepares common Helm arguments for both OS and Pro installation.
func prepareCommonHelmArgs(options HelmOptions) ([]string, map[string]string) {
	args := []string{
		"upgrade", "--install", "--create-namespace",
		"--namespace", options.Namespace,
	}

	if options.ReuseValues {
		args = append(args, "--reuse-values")
	}

	settings := map[string]string{}
	flagSettings := []struct{ flag, key, value string }{
		{"multi-namespace", "testkube-api.multinamespace.enabled", fmt.Sprintf("%t", options.MultiNamespace)},
		{flagNoMinio, "testkube-api.minio.enabled", fmt.Sprintf("%t", !options.NoMinio)},
		{"no-crds", "testkube-operator.installCRD", fmt.Sprintf("%t", !options.NoCRDs)},
		// --no-mongo is deprecated and never installs MongoDB: the API no longer supports it. It
		// still turns the bundled MongoDB off when sent (a runner, or a passed flag). Neither flag
		// sets testkube-api.*, so an external database configured in the values is kept.
		{flagNoMongo, "mongodb.enabled", "false"},
		{flagNoPostgres, "postgresql.enabled", fmt.Sprintf("%t", !options.NoPostgres)},
	}
	for _, s := range flagSettings {
		if options.sendsFlag(s.flag) {
			settings[s.key] = s.value
		}
	}

	if options.MinioReplicas > 0 {
		settings["testkube-api.minio.replicas"] = fmt.Sprintf("%d", options.MinioReplicas)
	}

	if options.PostgresReplicas > 0 {
		settings["postgresql.primary.replicaCount"] = fmt.Sprintf("%d", options.PostgresReplicas)
	}

	if options.Values != "" {
		args = append(args, "--values", options.Values)
	}

	// if embedded nats is enabled disable nats chart
	if options.EmbeddedNATS && options.sendsFlag("embedded-nats") {
		settings["testkube-api.nats.enabled"] = "false"
		settings["testkube-api.nats.embedded"] = "true"
	}

	args = append(args, options.Name, options.Chart)
	return args, settings
}

func PopulateHelmFlags(cmd *cobra.Command, options *HelmOptions) {
	cmd.Flags().StringVar(&options.Chart, "chart", "kubeshop/testkube", "chart name (usually you don't need to change it)")
	cmd.Flags().StringVar(&options.Name, "name", "testkube", "installation name (usually you don't need to change it)")
	cmd.Flags().StringVar(&options.Namespace, "namespace", "testkube", "namespace where to install")
	cmd.Flags().StringVar(&options.Values, "values", "", "path to Helm values file")

	cmd.Flags().BoolVar(&options.NoMinio, flagNoMinio, false, "don't install MinIO")
	cmd.Flags().BoolVar(&options.NoMongo, flagNoMongo, true, "don't install MongoDB (deprecated: MongoDB is never installed)")
	cmd.Flags().MarkDeprecated(flagNoMongo, "MongoDB is no longer supported and is never installed; Testkube uses PostgreSQL")
	cmd.Flags().BoolVar(&options.NoPostgres, flagNoPostgres, false, "don't install PostgreSQL")
	cmd.Flags().BoolVar(&options.NoConfirm, "no-confirm", false, "don't ask for confirmation - unatended installation mode")
	cmd.Flags().BoolVar(&options.DryRun, "dry-run", false, "dry run mode - only print commands that would be executed")
	cmd.Flags().BoolVar(&options.EmbeddedNATS, "embedded-nats", false, "embedded NATS server in agent")
}

func PopulateLoginDataToContext(orgID, envID, tokenType, token, refreshToken, dockerContainerName string, options HelmOptions, cfg config.Data) error {
	cfg.CloudContext.SkipTLS = cfg.SkipTLS
	if options.Master.AgentToken != "" {
		cfg.CloudContext.AgentKey = options.Master.AgentToken
	}
	if options.Master.URIs.Agent != "" {
		cfg.CloudContext.AgentUri = options.Master.URIs.Agent
	}
	if options.Master.URIs.Ui != "" {
		cfg.CloudContext.UiUri = options.Master.URIs.Ui
	}
	if options.Master.URIs.Api != "" {
		cfg.CloudContext.ApiUri = options.Master.URIs.Api
		if options.Master.URIs.Agent == "" {
			cfg.CloudContext.AgentUri = options.Master.URIs.Api
		}
	}
	if options.Master.URIs.Auth != "" {
		cfg.CloudContext.AuthUri = options.Master.URIs.Auth
	}
	cfg.ContextType = config.ContextTypeCloud
	cfg.CloudContext.OrganizationId = orgID
	cfg.CloudContext.EnvironmentId = envID
	cfg.CloudContext.TokenType = tokenType
	if token != "" {
		cfg.CloudContext.ApiKey = token
	}
	if refreshToken != "" {
		cfg.CloudContext.RefreshToken = refreshToken
	}
	cfg.CloudContext.DockerContainerName = dockerContainerName
	if options.Master.CallbackPort != 0 {
		cfg.CloudContext.CallbackPort = options.Master.CallbackPort
	}

	cfg, err := PopulateOrgAndEnvNames(cfg, orgID, envID, options.Master.URIs.Api)
	if err != nil {
		return errors.Wrap(err, "error populating org and env names")
	}

	return config.Save(cfg)
}

func PopulateAgentDataToContext(options HelmOptions, cfg config.Data) error {
	updated := false
	if options.Master.AgentToken != "" {
		cfg.CloudContext.AgentKey = options.Master.AgentToken
		updated = true
	}
	if options.Master.URIs.Agent != "" {
		cfg.CloudContext.AgentUri = options.Master.URIs.Agent
		updated = true
	}
	if options.Master.URIs.Ui != "" {
		cfg.CloudContext.UiUri = options.Master.URIs.Ui
		updated = true
	}
	if options.Master.URIs.Api != "" {
		cfg.CloudContext.ApiUri = options.Master.URIs.Api
		if options.Master.URIs.Agent == "" {
			cfg.CloudContext.AgentUri = options.Master.URIs.Api
		}
		updated = true
	}
	if options.Master.URIs.Auth != "" {
		cfg.CloudContext.AuthUri = options.Master.URIs.Auth
		updated = true
	}
	if options.Master.IdToken != "" {
		cfg.CloudContext.ApiKey = options.Master.IdToken
		updated = true
	}
	if options.Master.EnvId != "" {
		cfg.CloudContext.EnvironmentId = options.Master.EnvId
		updated = true
	}
	if options.Master.OrgId != "" {
		cfg.CloudContext.OrganizationId = options.Master.OrgId
		updated = true
	}
	if options.Master.CallbackPort != 0 {
		cfg.CloudContext.CallbackPort = options.Master.CallbackPort
		updated = true
	}

	if updated {
		return config.Save(cfg)
	}

	return nil
}

func IsUserLoggedIn(cfg config.Data, options HelmOptions) bool {
	if options.Master.URIs.Api != cfg.CloudContext.ApiUri {
		//different environment
		return false
	}

	if cfg.CloudContext.ApiKey != "" && cfg.CloudContext.RefreshToken != "" {
		// users with refresh token don't need to login again
		// since on expired token they will be logged in automatically
		return true
	}
	return false
}

func UpdateTokens(cfg config.Data, tokenType, token, refreshToken string) error {
	var updated bool
	if token != cfg.CloudContext.ApiKey {
		cfg.CloudContext.ApiKey = token
		updated = true
	}
	if refreshToken != cfg.CloudContext.RefreshToken {
		cfg.CloudContext.RefreshToken = refreshToken
		updated = true
	}
	if tokenType != "" && tokenType != cfg.CloudContext.TokenType {
		cfg.CloudContext.TokenType = tokenType
		updated = true
	}

	if updated {
		return config.Save(cfg)
	}

	return nil
}

func PopulateOrgAndEnvNames(cfg config.Data, orgId, envId, apiUrl string) (config.Data, error) {
	if orgId != "" {
		cfg.CloudContext.OrganizationId = orgId
		// reset env when the org is changed
		if envId == "" {
			cfg.CloudContext.EnvironmentId = ""
		}
	}
	if envId != "" {
		cfg.CloudContext.EnvironmentId = envId
	}

	// A name lookup needs an id. Get("") would request the collection endpoint
	// instead, which either 404s or decodes the list into an empty record, so
	// an id that is not set has no name to fetch and no stale name to keep.
	// The context is saved incomplete and ValidateCloudContext reports that at
	// the end of the command - reaching the Control Plane adds nothing here.
	if cfg.CloudContext.OrganizationId == "" {
		cfg.CloudContext.OrganizationName = ""
		cfg.CloudContext.EnvironmentName = ""
		return cfg, nil
	}

	orgClient := cloudclient.NewOrganizationsClient(apiUrl, cfg.CloudContext.ApiKey, cfg.SkipTLS || cfg.CloudContext.SkipTLS)
	org, err := orgClient.Get(cfg.CloudContext.OrganizationId)
	if err != nil {
		return cfg, errors.Wrap(err, "error getting organization")
	}
	cfg.CloudContext.OrganizationName = org.Name

	// Changing the organization above resets the environment, so this is the
	// common case of "switch org now, pick the environment later".
	if cfg.CloudContext.EnvironmentId == "" {
		cfg.CloudContext.EnvironmentName = ""
		return cfg, nil
	}

	envsClient := cloudclient.NewEnvironmentsClient(apiUrl, cfg.CloudContext.ApiKey, cfg.CloudContext.OrganizationId, cfg.SkipTLS || cfg.CloudContext.SkipTLS)
	env, err := envsClient.Get(cfg.CloudContext.EnvironmentId)
	if err != nil {
		return cfg, errors.Wrap(err, "error getting environment")
	}
	cfg.CloudContext.EnvironmentName = env.Name

	return cfg, nil
}

func PopulateCloudConfig(cfg config.Data, apiKey string, dockerContainerName *string, opts *HelmOptions) config.Data {
	if apiKey != "" {
		cfg.CloudContext.ApiKey = apiKey
	}

	cfg.CloudContext.ApiUri = opts.Master.URIs.Api
	cfg.CloudContext.UiUri = opts.Master.URIs.Ui
	cfg.CloudContext.AgentUri = opts.Master.URIs.Agent
	if dockerContainerName != nil {
		cfg.CloudContext.DockerContainerName = *dockerContainerName
	}
	cfg.CloudContext.CallbackPort = opts.Master.CallbackPort
	cfg.CloudContext.SkipTLS = cfg.SkipTLS

	return cfg
}

// LoginUser runs the interactive login method selector and returns the chosen
// tokenType together with the tokens. Picking "Email (magic link)" delegates to
// the email-link flow; everything else uses the Dex OIDC flow.
func LoginUser(authUri, apiUri string, customConnector bool, port int, skipTLS ...bool) (tokenType, idToken, refreshToken string, err error) {
	ui.H1("Login")
	allowInsecureTLS := len(skipTLS) == 1 && skipTLS[0]
	connectorID := ""
	if !customConnector {
		if !ui.StdinIsInteractive() {
			// Logging in means choosing a method and then following a browser flow, neither
			// of which an unattended run can do. Fail here rather than returning, so the
			// caller's generic "is the browser reachable" hint does not bury this one.
			ui.Failf("cannot log in without a terminal.\n\n" +
				"  For CI or an agent, authenticate with an API key instead of logging in:\n" +
				"    testkube set context --api-key <key> --org-id <org-id> --env-id <env-id>\n\n" +
				"  Create the key in the dashboard, under Organization Management, API Tokens.\n" +
				"  To log in as yourself, run this from a terminal.")
		}
		connectorID = ui.Select("Choose your login method", []string{github, gitlab, google, emailLink})
	}

	if connectorID == emailLink {
		emailAddr := ui.TextInput("Enter your email", "")
		if emailAddr == "" {
			return "", "", "", fmt.Errorf("email is required for magic-link login")
		}
		idToken, refreshToken, err = LoginUserEmailLink(apiUri, emailAddr, port, allowInsecureTLS)
		if err != nil {
			return "", "", "", err
		}
		return config.TokenTypeEmailLink, idToken, refreshToken, nil
	}

	ui.Debug("Logging into cloud with parameters", authUri, connectorID)
	authUrl, tokenChan, err := cloudlogin.CloudLogin(context.Background(), authUri, strings.ToLower(connectorID), port, allowInsecureTLS)
	if err != nil {
		return "", "", "", fmt.Errorf("cloud login: %w", err)
	}

	ui.Paragraph("Your browser should open automatically. If not, please open this link in your browser:")
	ui.Link(authUrl)
	ui.Paragraph("(just login and get back to your terminal)")
	ui.Paragraph("")

	if ok := ui.Confirm("Continue"); !ok {
		return "", "", "", fmt.Errorf("login cancelled")
	}

	ui.Debug("Opening login page in browser to get a token", authUrl)
	open.Run(authUrl)

	idToken, refreshToken, err = uiGetToken(tokenChan)
	if err != nil {
		return "", "", "", fmt.Errorf("getting token: %w", err)
	}
	return config.TokenTypeOIDC, idToken, refreshToken, nil
}

// extractAndCleanDomain extracts domain from email and removes dots and hyphens for connector ID
func extractAndCleanDomain(email string) (string, error) {
	if !strings.Contains(email, "@") || strings.Count(email, "@") != 1 {
		return "", fmt.Errorf("invalid email format")
	}

	parts := strings.Split(email, "@")
	if len(parts) != 2 || parts[1] == "" {
		return "", fmt.Errorf("invalid email domain")
	}

	domain := parts[1]

	cleanedDomain := strings.ToLower(domain)
	cleanedDomain = strings.ReplaceAll(cleanedDomain, ".", "")
	cleanedDomain = strings.ReplaceAll(cleanedDomain, "-", "")

	return cleanedDomain, nil
}

// validateSSOConnector checks if SSO connector exists for the domain
func validateSSOConnector(authUri, domain string, skipTLS bool) error {
	if !strings.HasSuffix(authUri, "/") {
		authUri += "/"
	}

	validateURL := fmt.Sprintf("%sauth/validate?connector_id=%s", authUri, url.QueryEscape(domain))

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, validateURL, nil)
	if err != nil {
		return fmt.Errorf("failed to validate SSO connector request: %w", err)
	}

	resp, err := tkhttp.NewClient(skipTLS).Do(req)
	if err != nil {
		return fmt.Errorf("failed to validate SSO connector: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("SSO not configured for domain %s (HTTP %d)", domain, resp.StatusCode)
	}

	return nil
}

func LoginUserSSO(apiUrl, authUrl, email string, port int, skipTLS ...bool) (string, string, error) {
	ui.H1("SSO Login")
	allowInsecureTLS := len(skipTLS) == 1 && skipTLS[0]

	// Validate email format and extract domain
	domain, err := extractAndCleanDomain(email)
	if err != nil {
		return "", "", fmt.Errorf("invalid email format: %w", err)
	}

	// Validate that SSO is configured for this domain using API URL
	err = validateSSOConnector(apiUrl, domain, allowInsecureTLS)
	if err != nil {
		return "", "", fmt.Errorf("SSO validation failed: %w", err)
	}

	ui.Debug("Logging into cloud with SSO for domain ", domain)
	ssoAuthURL, tokenChan, err := cloudlogin.CloudLoginSSO(context.Background(), apiUrl, authUrl, domain, port, allowInsecureTLS)
	if err != nil {
		return "", "", fmt.Errorf("SSO login: %w", err)
	}

	ui.Paragraph("Your browser should open automatically. If not, please open this link in your browser:")
	ui.Link(ssoAuthURL)
	ui.Paragraph("(just login and get back to your terminal)")
	ui.Paragraph("")

	if ok := ui.Confirm("Continue"); !ok {
		return "", "", fmt.Errorf("login cancelled")
	}

	ui.Debug("Opening SSO login page in browser", ssoAuthURL)
	// open browser with login page and redirect to localhost
	open.Run(ssoAuthURL)

	idToken, refreshToken, err := uiGetToken(tokenChan)
	if err != nil {
		return "", "", fmt.Errorf("getting token: %w", err)
	}
	return idToken, refreshToken, nil
}

func LoginUserEmailLink(apiUrl, email string, port int, skipTLS ...bool) (string, string, error) {
	ui.Debug("Requesting email-link for", email)
	allowInsecureTLS := len(skipTLS) == 1 && skipTLS[0]

	// Bound the callback server's lifetime to the same 5-minute budget as
	// uiGetToken so a user walking away doesn't leak the loopback listener.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	tokenChan, err := cloudlogin.CloudLoginEmailLink(ctx, apiUrl, email, port, allowInsecureTLS)
	if err != nil {
		return "", "", fmt.Errorf("email link login: %w", err)
	}

	ui.Paragraph(fmt.Sprintf("We've sent a sign-in link to %s.", email))
	ui.Paragraph("Open the email on this machine and click the link to complete login.")
	ui.Paragraph("(the CLI will continue automatically once the link is clicked)")
	ui.Paragraph("")

	idToken, refreshToken, err := uiGetToken(tokenChan)
	if err != nil {
		return "", "", fmt.Errorf("getting token: %w", err)
	}
	if idToken == "" || refreshToken == "" {
		return "", "", fmt.Errorf("email-link login did not return tokens")
	}
	return idToken, refreshToken, nil
}

func uiGetToken(tokenChan chan cloudlogin.Tokens) (string, string, error) {
	// wait for token received to browser
	s := ui.NewSpinner("waiting for auth token")

	var token cloudlogin.Tokens
	select {
	case token = <-tokenChan:
		s.Success()
	case <-time.After(5 * time.Minute):
		s.Fail("Timeout waiting for auth token")
		return "", "", fmt.Errorf("timeout waiting for auth token")
	}
	ui.NL()

	return token.IDToken, token.RefreshToken, nil
}

func GetCurrentKubernetesContext() (string, *CLIError) {
	kubectlPath, cliErr := lookupKubectlPath()
	if cliErr != nil {
		return "", cliErr
	}

	output, err := runKubectlCommand(kubectlPath, []string{"config", "current-context"})
	if err != nil {
		return "", err
	}

	return strings.TrimSpace(output), nil
}

func KubectlScaleDeployment(namespace, deployment string, replicas int) (string, error) {
	kubectl, cliErr := lookupKubectlPath()
	if cliErr != nil {
		return "", cliErr
	}

	// kubectl patch --namespace=$n deployment $1 -p "{\"spec\":{\"replicas\": $2}}"
	out, err := process.Execute(kubectl, "patch", "--namespace", namespace, "deployment", deployment, "-p", fmt.Sprintf("{\"spec\":{\"replicas\": %d}}", replicas))
	if err != nil {
		return "", err
	}

	return strings.TrimSpace(string(out)), nil
}

func KubectlScaleStatefulSet(namespace, statefulset string, replicas int) (string, error) {
	kubectl, cliErr := lookupKubectlPath()
	if cliErr != nil {
		return "", cliErr
	}

	// kubectl patch --namespace=$n statefulset $1 -p "{\"spec\":{\"replicas\": $2}}"
	out, err := process.Execute(kubectl, "patch", "--namespace", namespace, "statefulset", statefulset, "-p", fmt.Sprintf("{\"spec\":{\"replicas\": %d}}", replicas))
	if err != nil {
		return "", err
	}

	return strings.TrimSpace(string(out)), nil
}

// KubectlResourceExists checks whether a Kubernetes resource of the given type and name exists
// in the specified namespace. It returns true when the resource is found.
func KubectlResourceExists(namespace, resourceType, name string) (bool, error) {
	kubectl, cliErr := lookupKubectlPath()
	if cliErr != nil {
		return false, cliErr
	}

	out, err := process.Execute(kubectl, "get", resourceType, name, "--namespace", namespace, "--ignore-not-found")
	if err != nil {
		return false, err
	}

	return strings.TrimSpace(string(out)) != "", nil
}

// DetectDatabaseType inspects the given namespace and returns which database is deployed:
// config.DatabaseTypeMongoDB, config.DatabaseTypePostgreSQL, or "" if neither is found.
// PostgreSQL wins when both are deployed: the API runs on PostgreSQL only, and a MongoDB
// next to it is the source of a conversion.
func DetectDatabaseType(namespace string) (string, *CLIError) {
	if exists, err := KubectlResourceExists(namespace, "statefulset", "testkube-postgresql"); err != nil {
		return "", NewCLIError(
			TKErrMissingDependencyDatabase,
			"Checking statefulset: PostgreSQL",
			kubeconfigCheckHint,
			err,
		)
	} else if exists {
		return config.DatabaseTypePostgreSQL, nil
	}
	if exists, err := KubectlResourceExists(namespace, "deployment", "testkube-mongodb"); err != nil {
		return "", NewCLIError(
			TKErrMissingDependencyDatabase,
			"Checking deployment: MongoDB",
			kubeconfigCheckHint,
			err,
		)
	} else if exists {
		return config.DatabaseTypeMongoDB, nil
	}
	return "", nil
}

func KubectlLogs(namespace string, labels map[string]string) error {
	kubectl, err := lookupKubectlPath()
	if err != nil {
		return err
	}

	args := []string{
		"logs",
		"--all-containers",
		"-n", namespace,
		"--max-log-requests=100",
		"--tail=10000000",
		"--ignore-errors=true",
	}

	for k, v := range labels {
		args = append(args, fmt.Sprintf("-l %s=%s", k, v))
	}

	ui.ShellCommand(kubectl, args...)
	ui.NL()

	return process.ExecuteAndStreamOutput(kubectl, args...)
}

func KubectlPrintEvents(namespace string) error {
	kubectl, cliErr := lookupKubectlPath()
	if cliErr != nil {
		return cliErr
	}

	args := []string{
		"get",
		"events",
		"-n", namespace,
	}

	ui.ShellCommand(kubectl, args...)
	ui.NL()

	err := process.ExecuteAndStreamOutput(kubectl, args...)
	if err != nil {
		return err
	}

	args = []string{
		"get",
		"events",
		"-A",
	}

	ui.ShellCommand(kubectl, args...)
	ui.NL()

	return process.ExecuteAndStreamOutput(kubectl, args...)
}

func KubectlVersion() (client string, server string, err error) {
	kubectl, err := exec.LookPath("kubectl")
	if err != nil {
		return "", "", err
	}

	args := []string{
		"version",
		"-o", "json",
	}

	if ui.IsVerbose() {
		ui.ShellCommand(kubectl, args...)
		ui.NL()
	}

	out, eerr := process.Execute(kubectl, args...)
	if eerr != nil {
		return "", "", eerr
	}

	type Version struct {
		ClientVersion struct {
			Version string `json:"gitVersion,omitempty"`
		} `json:"clientVersion,omitempty"`
		ServerVersion struct {
			Version string `json:"gitVersion,omitempty"`
		} `json:"serverVersion,omitempty"`
	}

	var v Version

	out, err = extractJSONObject(out)
	if err != nil {
		return "", "", err
	}

	err = json.Unmarshal(out, &v)
	if err != nil {
		return "", "", err
	}

	return strings.TrimLeft(v.ClientVersion.Version, "v"), strings.TrimLeft(v.ServerVersion.Version, "v"), nil
}

func KubectlDescribePods(namespace string) error {
	kubectl, err := lookupKubectlPath()
	if err != nil {
		return err
	}

	args := []string{
		"describe",
		"pods",
		"-n", namespace,
	}

	if ui.IsVerbose() {
		ui.ShellCommand(kubectl, args...)
		ui.NL()
	}

	return process.ExecuteAndStreamOutput(kubectl, args...)
}

func KubectlPrintPods(namespace string) error {
	kubectl, err := lookupKubectlPath()
	if err != nil {
		return err
	}

	args := []string{
		"get",
		"pods",
		"-n", namespace,
		"--show-labels",
	}

	if ui.IsVerbose() {
		ui.ShellCommand(kubectl, args...)
		ui.NL()
	}

	return process.ExecuteAndStreamOutput(kubectl, args...)
}

func KubectlGetStorageClass(namespace string) error {
	kubectl, err := lookupKubectlPath()
	if err != nil {
		return err
	}

	args := []string{
		"get",
		"storageclass",
	}

	if ui.IsVerbose() {
		ui.ShellCommand(kubectl, args...)
		ui.NL()
	}

	return process.ExecuteAndStreamOutput(kubectl, args...)
}

func KubectlGetServices(namespace string) error {
	kubectl, err := lookupKubectlPath()
	if err != nil {
		return err
	}

	args := []string{
		"get",
		"services",
		"-n", namespace,
	}

	if ui.IsVerbose() {
		ui.ShellCommand(kubectl, args...)
		ui.NL()
	}

	return process.ExecuteAndStreamOutput(kubectl, args...)
}

func KubectlDescribeServices(namespace string) error {
	kubectl, err := lookupKubectlPath()
	if err != nil {
		return err
	}

	args := []string{
		"get",
		"services",
		"-n", namespace,
		"-o", "yaml",
	}

	if ui.IsVerbose() {
		ui.ShellCommand(kubectl, args...)
		ui.NL()
	}

	return process.ExecuteAndStreamOutput(kubectl, args...)
}

func KubectlGetIngresses(namespace string) error {
	kubectl, err := lookupKubectlPath()
	if err != nil {
		return err
	}

	args := []string{
		"get",
		"ingresses",
		"-n", namespace,
	}

	ui.ShellCommand(kubectl, args...)
	ui.NL()

	return process.ExecuteAndStreamOutput(kubectl, args...)
}

func KubectlDescribeIngresses(namespace string) error {
	kubectl, err := lookupKubectlPath()
	if err != nil {
		return err
	}

	args := []string{
		"get",
		"ingresses",
		"-n", namespace,
		"-o", "yaml",
	}

	ui.ShellCommand(kubectl, args...)
	ui.NL()

	return process.ExecuteAndStreamOutput(kubectl, args...)
}

func KubectlGetNamespacesHavingSecrets(secretName string) ([]string, error) {
	kubectl, clierr := lookupKubectlPath()
	if clierr != nil {
		return nil, clierr.ActualError
	}

	args := []string{
		"get",
		"secret",
		"-A",
	}

	if ui.IsVerbose() {
		ui.ShellCommand(kubectl, args...)
		ui.NL()
	}

	out, err := process.Execute(kubectl, args...)
	if err != nil {
		return nil, err
	}

	nss := extractUniqueNamespaces(string(out), secretName)
	return nss, nil
}

func extractUniqueNamespaces(data string, secretName string) []string {
	// Split the data into lines
	lines := strings.Split(data, "\n")

	// Map to store unique namespaces
	uniq := make(map[string]bool)

	for _, line := range lines {
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		if parts[1] == secretName {
			uniq[parts[0]] = true
		}
	}

	// Convert map keys (namespaces) to a slice of strings
	list := make([]string, 0, len(uniq))
	for namespace := range uniq {
		list = append(list, namespace)
	}

	return list
}

func KubectlGetPodEnvs(selector, namespace string) (map[string]string, error) {
	kubectl, clierr := lookupKubectlPath()
	if clierr != nil {
		return nil, clierr.ActualError
	}

	args := []string{
		"get",
		"secret",
		selector,
		"-n", namespace,
		"-o", `jsonpath='{range .items[*].spec.containers[*]}{"\nContainer: "}{.name}{"\n"}{range .env[*]}{.name}={.value}{"\n"}{end}{end}'`,
	}

	if ui.IsVerbose() {
		ui.ShellCommand(kubectl, args...)
		ui.NL()
	}

	out, err := process.Execute(kubectl, args...)
	if err != nil {
		return nil, err
	}

	return convertEnvToMap(string(out)), nil
}

func KubectlGetSecret(selector, namespace string) (map[string]string, error) {
	kubectl, clierr := lookupKubectlPath()
	if clierr != nil {
		return nil, clierr.ActualError
	}

	args := []string{
		"get",
		"secret",
		selector,
		"-n", namespace,
		"-o", `jsonpath='{.data}'`,
	}

	if ui.IsVerbose() {
		ui.ShellCommand(kubectl, args...)
		ui.NL()
	}

	out, err := process.Execute(kubectl, args...)
	if err != nil {
		return nil, err
	}

	return secretsJSONToMap(string(out))
}

func lookupKubectlPath() (string, *CLIError) {
	kubectlPath, err := exec.LookPath("kubectl")
	if err != nil {
		return "", NewCLIError(
			TKErrMissingDependencyKubectl,
			"Required dependency not found: kubectl",
			"Install kubectl by following this guide: https://kubernetes.io/docs/tasks/tools/#kubectl",
			err,
		)
	}
	return kubectlPath, nil
}

func runKubectlCommand(kubectlPath string, args []string) (output string, cliErr *CLIError) {
	cmd := strings.Join(append([]string{kubectlPath}, args...), " ")
	ui.DebugNL()
	ui.Debug("Kubectl command:")
	ui.Debug(cmd)
	out, err := process.Execute(kubectlPath, args...)
	ui.DebugNL()
	ui.Debug("Kubectl output:")
	ui.Debug(string(out))
	if err != nil {
		return "", NewCLIError(
			TKErrKubectlCommandFailed,
			"Kubectl command failed",
			kubeconfigCheckHint,
			err,
		).WithExecutedCommand(cmd)
	}
	return string(out), nil
}

func UiGetNamespace(cmd *cobra.Command, defaultNamespace string) string {
	var namespace string
	var err error

	if cmd.Flag("namespace").Changed {
		namespace, err = cmd.Flags().GetString("namespace")
		ui.ExitOnError("getting namespace", err)
	} else {
		namespace = ui.TextInput("Please provide namespace for Control Plane", defaultNamespace)
	}

	return namespace
}

func RunDockerCommand(args []string) (output string, cliErr *CLIError) {
	out, err := process.Execute("docker", args...)
	if err != nil {
		return "", NewCLIError(
			TKErrDockerCommandFailed,
			"Docker command failed",
			"Check is the Docker service installed and running on your computer by executing 'docker info' ",
			err,
		).WithExecutedCommand(strings.Join(append([]string{"docker"}, args...), " "))
	}
	return string(out), nil
}

func DockerRunTestkubeAgent(options HelmOptions, cfg config.Data, dockerContainerName, dockerImage string) *CLIError {
	// use config if set
	if cfg.CloudContext.AgentKey != "" && options.Master.AgentToken == "" {
		options.Master.AgentToken = cfg.CloudContext.AgentKey
	}

	if options.Master.AgentToken == "" {
		return NewCLIError(
			TKErrInvalidInstallConfig,
			"Invalid install config",
			"Provide the runner token by setting the '--runner-token' flag",
			errors.New("runner key is required"))
	}

	args := prepareTestkubeProDockerArgs(options, dockerContainerName, dockerImage)
	output, err := RunDockerCommand(args)
	if err != nil {
		return err
	}

	ui.Debug("Docker command output:")
	ui.Debug("Arguments", args...)

	ui.Debug("Docker run testkube output", output)

	return nil
}

// prepareTestkubeProDockerArgs prepares docker arguments for Testkube Pro running.
func prepareTestkubeProDockerArgs(options HelmOptions, dockerContainerName, dockerImage string) []string {
	args := []string{
		"run",
		"--name", dockerContainerName,
		"--privileged",
		"-d",
		"-e", "CLOUD_URL=" + options.Master.URIs.Agent,
		"-e", "AGENT_KEY=" + options.Master.AgentToken,
		dockerImage,
	}

	return args
}

// prepareTestkubeUpgradeDockerArgs prepares docker arguments for Testkube Upgrade running.
func prepareTestkubeUpgradeDockerArgs(options HelmOptions, dockerContainerName, latestVersion string) []string {
	args := []string{
		"exec",
		dockerContainerName,
		"helm",
		"upgrade",
		// These arguments are similar to Docker entrypoint script
		"testkube",
		"testkube/testkube",
		"--namespace",
		"testkube",
		"--set",
		"testkube-api.minio.enabled=false",
		"--set",
		"mongodb.enabled=false",
		"--set",
		"postgresql.enabled=false",
		"--set",
		"testkube-api.cloud.key=" + options.Master.AgentToken,
		"--set",
		"testkube-api.cloud.url=" + options.Master.URIs.Agent,
		"--set",
		"testkube-api.dockerImageVersion=" + latestVersion,
	}

	return args
}

func StreamDockerLogs(dockerContainerName string) *CLIError {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Use the docker CLI, as RunDockerCommand does, so binaries importing this package
	// do not link github.com/docker/docker and its daemon-side CVEs.
	// process.Execute cannot be used here: it waits for exit, and "docker logs --follow" does not exit.
	args := []string{"logs", "--follow", dockerContainerName}
	cmd := exec.CommandContext(ctx, "docker", args...)
	logs, writer := io.Pipe()
	// docker logs writes the container's stdout and stderr to its own stdout and stderr
	cmd.Stdout = writer
	cmd.Stderr = writer
	if err := cmd.Start(); err != nil {
		return NewCLIError(
			TKErrDockerLogStreamingFailed,
			"Docker log streaming failed",
			"Check is the Docker service installed and running on your computer by executing 'docker info' ",
			err,
		).WithExecutedCommand(strings.Join(append([]string{"docker"}, args...), " "))
	}
	exited := make(chan struct{})
	go func() {
		writer.CloseWithError(cmd.Wait())
		close(exited)
	}()
	// Stop the command once a marker is found, and return only after it exited so no process is left behind.
	// Closing the reader first unblocks the copy to the pipe, so the cancelled command can exit.
	defer func() {
		logs.Close()
		cancel()
		<-exited
	}()

	// Use a buffered scanner to read the logs line by line
	scanner := bufio.NewScanner(logs)
	for scanner.Scan() {
		line := scanner.Bytes()

		if ui.IsVerbose() {
			fmt.Println(string(line)) // Optional: print logs to console
		}

		if strings.Contains(string(line), "Testkube installation succeed") {
			break
		}

		if strings.Contains(string(line), "Testkube installation failed") {
			return NewCLIError(
				TKErrDockerInstallationFailed,
				"Docker installation failed",
				"Check logs of your Testkube Docker Runner container",
				errors.New(string(line)))
		}
	}

	if err := scanner.Err(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return NewCLIError(
				TKErrDockerLogStreamingFailed,
				"Docker log streaming failed",
				"Check that your Testkube Docker Runner container is up and runnning",
				err,
			).WithExecutedCommand(strings.Join(append([]string{"docker"}, args...), " "))
		}
		return NewCLIError(
			TKErrDockerLogReadingFailed,
			"Docker log reading failed",
			"Check logs of your Testkube Docker Runner container",
			err)
	}

	return nil
}

func DockerUpgradeTestkubeAgent(options HelmOptions, latestVersion string, cfg config.Data) *CLIError {
	// use config if set
	if cfg.CloudContext.AgentKey != "" && options.Master.AgentToken == "" {
		options.Master.AgentToken = cfg.CloudContext.AgentKey
	}

	if options.Master.AgentToken == "" {
		return NewCLIError(
			TKErrInvalidInstallConfig,
			"Invalid install config",
			"Provide the runner token by setting the '--runner-token' flag",
			errors.New("runner key is required"))
	}

	args := prepareTestkubeUpgradeDockerArgs(options, cfg.CloudContext.DockerContainerName, latestVersion)
	output, err := RunDockerCommand(args)
	if err != nil {
		return err
	}

	ui.Debug("Docker command output:")
	ui.Debug("Arguments", args...)

	ui.Debug("Docker run testkube output", output)

	return nil
}

type releaseMetadata struct {
	TagName string `json:"tag_name"`
}

// GetLatestVersion fetches the latest Testkube release tag from GitHub using
// a background context. It is kept for backwards-compatible callers that do
// not need to bound the call. Prefer GetLatestVersionWithContext for new code.
func GetLatestVersion() (string, error) {
	return GetLatestVersionWithContext(context.Background())
}

// GetLatestVersionWithContext fetches the latest Testkube release tag from
// GitHub honoring the provided context. The returned version has the leading
// "v" prefix stripped.
func GetLatestVersionWithContext(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestReleaseUrl, nil)
	if err != nil {
		return "", err
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	var metadata releaseMetadata
	if err := json.Unmarshal(data, &metadata); err != nil {
		return "", err
	}

	return strings.TrimPrefix(metadata.TagName, "v"), nil
}

func convertEnvToMap(input string) map[string]string {
	result := make(map[string]string)
	scanner := bufio.NewScanner(strings.NewReader(input))

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())

		// Skip empty lines
		if line == "" {
			continue
		}

		// Split on first = only
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue // Skip invalid lines
		}

		key := strings.TrimSpace(parts[0])
		value := strings.TrimSpace(parts[1])

		// Store in map
		result[key] = value
	}

	return result
}

func secretsJSONToMap(in string) (map[string]string, error) {
	res := map[string]string{}
	in = strings.TrimLeft(in, "'")
	in = strings.TrimRight(in, "'")
	err := json.Unmarshal([]byte(in), &res)

	if len(res) > 0 {
		for k := range res {
			decoded, err := base64.StdEncoding.DecodeString(res[k])
			if err != nil {
				return nil, err
			}
			res[k] = string(decoded)
		}
	}

	return res, err
}

// extractJSONObject extracts JSON from any string
func extractJSONObject(input []byte) ([]byte, error) {
	// Find the first '{' and last '}' to extract JSON object
	start := bytes.Index(input, []byte("{"))
	end := bytes.LastIndex(input, []byte("}"))

	if start == -1 || end == -1 || start > end {
		return []byte(""), fmt.Errorf("invalid JSON format")
	}

	jsonStr := input[start : end+1]

	// Validate JSON
	var prettyJSON bytes.Buffer
	if err := json.Indent(&prettyJSON, []byte(jsonStr), "", "  "); err != nil {
		return []byte(""), err
	}

	return prettyJSON.Bytes(), nil
}

// CheckLegacyName checks if the given resource type is legacy and shows a deprecation warning.
func CheckLegacyName(commandName string) {
	// Legacy resource types that are about to be deprecated
	legacyNames := map[string]bool{
		"test":                true,
		"testsuite":           true,
		"executor":            true,
		"testsource":          true,
		"template":            true,
		"execution":           true,
		"executions":          true,
		"testsuiteexecution":  true,
		"testsuiteexecutions": true,
		"testsuite-artifacts": true,
	}

	if legacyNames[commandName] {
		ui.Alert("! -------------------------------------------------------------------------------------------------------------- !")
		ui.Alert("! ⚠️ This functionality is about to be deprecated, read more at https://docs.testkube.io/articles/legacy-features !")
		ui.Alert("! -------------------------------------------------------------------------------------------------------------- !")
	}
}

// LookupHelmPath returns the path to the helm binary or a structured CLI error.
func LookupHelmPath() (string, *CLIError) {
	return lookupHelmPath()
}

// RunHelmCommand executes helm with the given args.
func RunHelmCommand(helmPath string, args []string, dryRun bool) (string, *CLIError) {
	return runHelmCommand(helmPath, args, dryRun)
}

// LookupKubectlPath returns the path to the kubectl binary or a structured CLI error.
func LookupKubectlPath() (string, *CLIError) {
	return lookupKubectlPath()
}

// RunKubectlCommand executes kubectl with the given args.
func RunKubectlCommand(kubectlPath string, args []string) (string, *CLIError) {
	return runKubectlCommand(kubectlPath, args)
}
