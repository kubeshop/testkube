package agents

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/gookit/color"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apiextensionsclient "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	common2 "github.com/kubeshop/testkube/cmd/kubectl-testkube/commands/common"
	"github.com/kubeshop/testkube/cmd/kubectl-testkube/config"
	"github.com/kubeshop/testkube/internal/common"
	cloudclient "github.com/kubeshop/testkube/pkg/cloud/client"
	"github.com/kubeshop/testkube/pkg/k8sclient"
	"github.com/kubeshop/testkube/pkg/ui"
)

type internalAgent struct {
	Pod       corev1.Pod
	Container corev1.Container
	Ready     bool
	Detected  bool

	AgentID        corev1.EnvVar
	EnvironmentID  corev1.EnvVar
	OrganizationID corev1.EnvVar
	CloudURL       corev1.EnvVar

	Registered *cloudclient.Agent
}

type internalAgents []internalAgent

// ToAgentList extracts the registered agent data for JSON/YAML serialization
func (list internalAgents) ToAgentList() []cloudclient.Agent {
	result := make([]cloudclient.Agent, 0, len(list))
	for _, agent := range list {
		if agent.Registered != nil {
			result = append(result, *agent.Registered)
		}
	}
	return result
}

type unknownAgentInfo struct {
	PodName        string `json:"podName"`
	Namespace      string `json:"namespace"`
	AgentID        string `json:"agentId,omitempty"`
	OrganizationID string `json:"organizationId,omitempty"`
	EnvironmentID  string `json:"environmentId,omitempty"`
	Ready          bool   `json:"ready"`
}

// ToUnknownAgentList extracts pod-level data for unknown agents (JSON/YAML serialization)
func (list internalAgents) ToUnknownAgentList() []unknownAgentInfo {
	result := make([]unknownAgentInfo, 0, len(list))
	for _, agent := range list {
		result = append(result, unknownAgentInfo{
			PodName:        agent.Pod.Name,
			Namespace:      agent.Pod.Namespace,
			AgentID:        agent.AgentID.Value,
			OrganizationID: agent.OrganizationID.Value,
			EnvironmentID:  agent.EnvironmentID.Value,
			Ready:          agent.Ready,
		})
	}
	return result
}

func (list internalAgents) Table() (header []string, output [][]string) {
	return list.TableWithEnvironments(false)
}

func (list internalAgents) TableWithEnvironments(showEnvironments bool) (header []string, output [][]string) {
	if showEnvironments {
		header = []string{"Name", "Environment", "Capabilities", "Labels", "Runner Mode", "Maintenance", "License", "Runner ID", "Version", "Last Seen"}
	} else {
		header = []string{"Name", "Capabilities", "Labels", "Runner Mode", "Maintenance", "License", "Runner ID", "Version", "Last Seen"}
	}

	for _, e := range list {
		agentName := e.AgentID.Value
		agentEnvironments := "-"
		agentCapabilities := "-"
		agentLabels := "-"
		agentRunnerMode := "-"
		agentMaintenance := "-"
		agentLicense := "-"
		agentID := e.AgentID.Value
		agentVersion := "-"
		agentLastSeen := "-"

		if e.Registered != nil {
			agentName = e.Registered.Name
			agentCapabilities = getAgentCapabilitiesString(e.Registered)
			if agentCapabilities == "" {
				agentCapabilities = "-"
			}

			// Environments
			if len(e.Registered.Environments) > 0 {
				envNames := make([]string, 0, len(e.Registered.Environments))
				for _, env := range e.Registered.Environments {
					if env.Name != "" {
						envNames = append(envNames, env.Name)
					} else {
						envNames = append(envNames, env.Slug)
					}
				}
				agentEnvironments = strings.Join(envNames, ", ")
			}

			// Labels
			if len(e.Registered.Labels) > 0 {
				agentLabelsEntries := make([]string, 0, len(e.Registered.Labels))
				for k, v := range e.Registered.Labels {
					agentLabelsEntries = append(agentLabelsEntries, fmt.Sprintf("%s=%s", k, v))
				}
				agentLabels = strings.Join(agentLabelsEntries, " ")
			}

			// Runner Mode and License (only for execution-capable agents)
			if hasExecutionCapability(e.Registered) {
				agentRunnerMode = getAgentRunnerMode(e.Registered)
				agentLicense = getAgentLicenseType(e.Registered)
			}

			agentMaintenance = MaintenanceModeLabel(e.Registered.MaintenanceMode)

			// Agent ID
			agentID = e.Registered.ID

			// Version
			agentVersion = e.Registered.Version

			// Last Seen
			agentLastSeen = formatLastSeen(e.Registered)
		}

		if showEnvironments {
			output = append(output, []string{
				agentName,
				agentEnvironments,
				agentCapabilities,
				agentLabels,
				agentRunnerMode,
				agentMaintenance,
				agentLicense,
				agentID,
				agentVersion,
				agentLastSeen,
			})
		} else {
			output = append(output, []string{
				agentName,
				agentCapabilities,
				agentLabels,
				agentRunnerMode,
				agentMaintenance,
				agentLicense,
				agentID,
				agentVersion,
				agentLastSeen,
			})
		}
	}
	return
}

// agentsTableWithEnv is a wrapper type for displaying agents with optional environments column
type agentsTableWithEnv struct {
	agents           internalAgents
	showEnvironments bool
}

// Table implements ui.TableData interface
func (t agentsTableWithEnv) Table() (header []string, output [][]string) {
	return t.agents.TableWithEnvironments(t.showEnvironments)
}

// unknownAgentsTable is a wrapper type for displaying unknown agents
type unknownAgentsTable struct {
	agents internalAgents
}

// Table implements ui.TableData interface for unknown agents with simplified columns
func (t unknownAgentsTable) Table() (header []string, output [][]string) {
	header = []string{"Pod Name", "Namespace", "Runner ID", "Org ID", "Env ID", "Ready"}
	for _, e := range t.agents {
		podName := e.Pod.Name
		namespace := e.Pod.Namespace
		agentID := e.AgentID.Value
		orgID := e.OrganizationID.Value
		envID := e.EnvironmentID.Value
		ready := ui.Red("No")

		if e.Ready {
			ready = ui.Green("Yes")
		}

		// Show "-" for empty values
		if agentID == "" {
			agentID = "-"
		}
		if orgID == "" {
			orgID = "-"
		}
		if envID == "" {
			envID = "-"
		}

		output = append(output, []string{
			podName,
			namespace,
			agentID,
			orgID,
			envID,
			ready,
		})
	}
	return
}

// getAgentCapabilitiesString returns a string representation of agent capabilities
func getAgentCapabilitiesString(agent *cloudclient.Agent) string {
	if agent == nil || len(agent.Capabilities) == 0 {
		return ""
	}
	caps := make([]string, len(agent.Capabilities))
	for i, cap := range agent.Capabilities {
		caps[i] = string(cap)
	}
	return strings.Join(caps, ",")
}

// hasCapability checks if agent has specific capability
func hasCapability(agent *cloudclient.Agent, capability cloudclient.AgentCapability) bool {
	if agent == nil {
		return false
	}
	for _, cap := range agent.Capabilities {
		if cap == capability {
			return true
		}
	}
	return false
}

func hasExecutionCapability(agent *cloudclient.Agent) bool {
	return hasCapability(agent, cloudclient.AgentCapabilityExecution) ||
		hasCapability(agent, cloudclient.AgentCapabilityRunner)
}

// getAgentRunnerMode returns the runner mode based on runnerPolicy
func getAgentRunnerMode(agent *cloudclient.Agent) string {
	if agent == nil || agent.RunnerPolicy == nil {
		return "Global"
	}

	match := agent.RunnerPolicy.RequiredMatch
	if len(match) == 0 {
		return "Global"
	}

	if len(match) == 1 {
		switch match[0] {
		case "global":
			return "Global"
		case "name":
			return "Independent"
		case "group":
			return "Group"
		}
	}

	return "Custom Policy"
}

// getAgentLicenseType returns "Floating" or "Fixed"
func getAgentLicenseType(agent *cloudclient.Agent) string {
	if agent == nil {
		return "-"
	}
	if agent.Floating {
		return "Floating"
	}
	return "Fixed"
}

// formatLastSeen formats the last accessed timestamp
func formatLastSeen(agent *cloudclient.Agent) string {
	if agent == nil || agent.AccessedAt == nil {
		return "Never"
	}
	duration := time.Since(*agent.AccessedAt)
	return formatDuration(duration) + " ago"
}

// formatDuration formats a duration in a human-readable way
func formatDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	days := int(d.Hours() / 24)
	return fmt.Sprintf("%dd", days)
}

func GetKubernetesNamespaces() ([]string, error) {
	kubeClient, err := k8sclient.ConnectToK8s()
	if err != nil {
		return nil, errors.Wrap(err, "connecting to kubernetes")
	}

	listNs, err := kubeClient.CoreV1().Namespaces().List(context.Background(), metav1.ListOptions{})
	if err != nil {
		return nil, errors.Wrap(err, "listing namespaces in kubernetes")
	}
	return common.MapSlice(listNs.Items, func(ns corev1.Namespace) string {
		return ns.Name
	}), nil
}

func GetControlPlaneEnvironments(cmd *cobra.Command) (map[string]cloudclient.Environment, error) {
	_, _, err := common2.GetClient(cmd)
	if err != nil {
		return nil, errors.Wrap(err, "connecting to cloud")
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, errors.Wrap(err, "loading config")
	}
	if cfg.CloudContext.ApiKey == "" {
		return nil, errors.New("no api key found in config")
	}
	skipTLS := common2.ResolveSkipTLS(cmd, &cfg)

	envs, err := common2.GetEnvironments(cfg.CloudContext.ApiUri, cfg.CloudContext.ApiKey, cfg.CloudContext.OrganizationId, skipTLS)
	if err != nil {
		return nil, errors.Wrap(err, "getting environments")
	}
	envsMap := make(map[string]cloudclient.Environment)
	for _, env := range envs {
		envsMap[env.Id] = env
	}
	return envsMap, nil
}

func GetControlPlaneAgents(cmd *cobra.Command, includeDeleted bool) ([]cloudclient.Agent, error) {
	_, _, err := common2.GetClient(cmd)
	if err != nil {
		return nil, errors.Wrap(err, "connecting to cloud")
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, errors.Wrap(err, "loading config")
	}
	if cfg.CloudContext.ApiKey == "" {
		return nil, errors.New("no api key found in config")
	}
	skipTLS := common2.ResolveSkipTLS(cmd, &cfg)

	// Pass empty string for type to get all agent types including superagents
	registeredAgents, err := common2.GetAgents(cfg.CloudContext.ApiUri, cfg.CloudContext.ApiKey, cfg.CloudContext.OrganizationId, "", includeDeleted, skipTLS)
	if err != nil {
		return nil, errors.Wrap(err, "getting agents")
	}

	return registeredAgents, nil
}

func FilterAgentsByEnvironment(agents []cloudclient.Agent, environmentID string) []cloudclient.Agent {
	if environmentID == "" {
		return agents
	}

	filtered := make([]cloudclient.Agent, 0, len(agents))
	for _, agent := range agents {
		for _, env := range agent.Environments {
			if env.ID == environmentID {
				filtered = append(filtered, agent)
				break
			}
		}
	}

	return filtered
}

func GetControlPlaneAgent(cmd *cobra.Command, idOrName string) (*cloudclient.Agent, error) {
	_, _, err := common2.GetClient(cmd)
	if err != nil {
		return nil, errors.Wrap(err, "connecting to cloud")
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, errors.Wrap(err, "loading config")
	}
	if cfg.CloudContext.ApiKey == "" {
		return nil, errors.New("no api key found in config")
	}
	skipTLS := common2.ResolveSkipTLS(cmd, &cfg)

	agent, err := common2.GetAgent(cfg.CloudContext.ApiUri, cfg.CloudContext.ApiKey, cfg.CloudContext.OrganizationId, idOrName, skipTLS)
	if err != nil {
		return nil, errors.Wrap(err, "getting agent")
	}
	return &agent, nil
}

func DeleteControlPlaneAgent(cmd *cobra.Command, idOrName string) error {
	_, _, err := common2.GetClient(cmd)
	if err != nil {
		return errors.Wrap(err, "connecting to cloud")
	}
	cfg, err := config.Load()
	if err != nil {
		return errors.Wrap(err, "loading config")
	}
	if cfg.CloudContext.ApiKey == "" {
		return errors.New("no api key found in config")
	}
	skipTLS := common2.ResolveSkipTLS(cmd, &cfg)

	err = common2.DeleteAgent(cfg.CloudContext.ApiUri, cfg.CloudContext.ApiKey, cfg.CloudContext.OrganizationId, idOrName, skipTLS)
	if err != nil {
		return errors.Wrap(err, "getting agent")
	}
	return nil
}

func GetControlPlaneAgentSecretKey(cmd *cobra.Command, idOrName string) (string, error) {
	_, _, err := common2.GetClient(cmd)
	if err != nil {
		return "", errors.Wrap(err, "connecting to cloud")
	}
	cfg, err := config.Load()
	if err != nil {
		return "", errors.Wrap(err, "loading config")
	}
	if cfg.CloudContext.ApiKey == "" {
		return "", errors.New("no api key found in config")
	}
	skipTLS := common2.ResolveSkipTLS(cmd, &cfg)

	secretKey, err := common2.GetAgentSecretKey(cfg.CloudContext.ApiUri, cfg.CloudContext.ApiKey, cfg.CloudContext.OrganizationId, idOrName, skipTLS)
	if err != nil {
		return "", errors.Wrap(err, "getting secret key")
	}
	return secretKey, nil
}

func RotateControlPlaneAgentKey(cmd *cobra.Command, idOrName string, gracePeriod string) (cloudclient.RegenerateSecretKeyResponse, error) {
	_, _, err := common2.GetClient(cmd)
	if err != nil {
		return cloudclient.RegenerateSecretKeyResponse{}, errors.Wrap(err, "connecting to cloud")
	}
	cfg, err := config.Load()
	if err != nil {
		return cloudclient.RegenerateSecretKeyResponse{}, errors.Wrap(err, "loading config")
	}
	if cfg.CloudContext.ApiKey == "" {
		return cloudclient.RegenerateSecretKeyResponse{}, errors.New("no api key found in config")
	}
	skipTLS := common2.ResolveSkipTLS(cmd, &cfg)

	result, err := common2.RegenerateAgentSecretKey(cfg.CloudContext.ApiUri, cfg.CloudContext.ApiKey, cfg.CloudContext.OrganizationId, idOrName, gracePeriod, skipTLS)
	if err != nil {
		return cloudclient.RegenerateSecretKeyResponse{}, errors.Wrap(err, "rotating agent secret key")
	}
	return result, nil
}

func CreateAgent(cmd *cobra.Command, input cloudclient.AgentInput) (*cloudclient.Agent, error) {
	_, _, err := common2.GetClient(cmd)
	if err != nil {
		return nil, errors.Wrap(err, "connecting to cloud")
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, errors.Wrap(err, "loading config")
	}
	if cfg.CloudContext.ApiKey == "" {
		return nil, errors.New("no api key found in config")
	}
	skipTLS := common2.ResolveSkipTLS(cmd, &cfg)

	agent, err := common2.CreateAgent(cfg.CloudContext.ApiUri, cfg.CloudContext.ApiKey, cfg.CloudContext.OrganizationId, input, skipTLS)
	if err != nil {
		return nil, errors.Wrap(err, "creating agent")
	}
	return &agent, nil
}

func UpdateAgent(cmd *cobra.Command, idOrName string, input cloudclient.AgentInput) (*cloudclient.Agent, error) {
	_, _, err := common2.GetClient(cmd)
	if err != nil {
		return nil, errors.Wrap(err, "connecting to cloud")
	}
	cfg, err := config.Load()
	if err != nil {
		return nil, errors.Wrap(err, "loading config")
	}
	if cfg.CloudContext.ApiKey == "" {
		return nil, errors.New("no api key found in config")
	}
	skipTLS := common2.ResolveSkipTLS(cmd, &cfg)

	err = common2.UpdateAgent(cfg.CloudContext.ApiUri, cfg.CloudContext.ApiKey, cfg.CloudContext.OrganizationId, idOrName, input, skipTLS)
	if err != nil {
		return nil, errors.Wrap(err, "updating agent")
	}
	agent, err := common2.GetAgent(cfg.CloudContext.ApiUri, cfg.CloudContext.ApiKey, cfg.CloudContext.OrganizationId, idOrName, skipTLS)
	if err != nil {
		return nil, errors.Wrap(err, "getting updated agent")
	}
	return &agent, nil
}

func GetKubernetesAgents(namespaces []string) (internalAgents, error) {
	kubeClient, err := k8sclient.ConnectToK8s()
	if err != nil {
		return nil, errors.Wrap(err, "connecting to kubernetes")
	}

	// Get the available agents
	var agents []internalAgent
	for _, ns := range namespaces {
		pods, err := kubeClient.CoreV1().Pods(ns).List(context.Background(), metav1.ListOptions{})
		if err != nil {
			return nil, errors.Wrap(err, "listing pods in kubernetes")
		}

		// Detect Agents
		// TODO: Handle current status + IDs from secrets [via health API]
	loop:
		for _, pod := range pods.Items {
			for _, container := range pod.Spec.Containers {
				for _, env := range container.Env {
					if env.Name == "TESTKUBE_PRO_AGENT_ID" || env.Name == "TESTKUBE_CLOUD_AGENT_ID" {
						a := internalAgent{Pod: pod, Container: container, Detected: true}
						for _, c := range a.Pod.Status.Conditions {
							if c.Type == corev1.PodReady {
								a.Ready = c.Status == corev1.ConditionTrue
							}
						}
						for _, env := range a.Container.Env {
							switch env.Name {
							case "TESTKUBE_PRO_AGENT_ID", "TESTKUBE_CLOUD_AGENT_ID":
								a.AgentID = env
							case "TESTKUBE_PRO_ENV_ID", "TESTKUBE_CLOUD_ENV_ID":
								a.EnvironmentID = env
							case "TESTKUBE_PRO_ORG_ID", "TESTKUBE_CLOUD_ORG_ID":
								a.OrganizationID = env
							case "TESTKUBE_PRO_URL", "TESTKUBE_CLOUD_URL":
								a.CloudURL = env
							}
						}

						agents = append(agents, a)
						continue loop
					}
				}
			}
		}
	}

	return agents, nil
}

func CombineAgents(kubernetesAgents internalAgents, controlPlaneAgents []cloudclient.Agent) internalAgents {
	controlPlaneAgentsMap := make(map[string]*cloudclient.Agent)
	found := make(map[string]bool)
	for i := range controlPlaneAgents {
		normalizeLegacySuperAgent(&controlPlaneAgents[i])
		controlPlaneAgentsMap[controlPlaneAgents[i].ID] = &controlPlaneAgents[i]
	}

	for i := range kubernetesAgents {
		if kubernetesAgents[i].AgentID.Value != "" {
			kubernetesAgents[i].Registered = controlPlaneAgentsMap[kubernetesAgents[i].AgentID.Value]
			found[kubernetesAgents[i].AgentID.Value] = true
		}
	}

	for i := range controlPlaneAgents {
		if !found[controlPlaneAgents[i].ID] {
			kubernetesAgents = append(kubernetesAgents, internalAgent{
				Registered: &controlPlaneAgents[i],
			})
		}
	}

	return kubernetesAgents
}

// normalizeLegacySuperAgent fills in capabilities for legacy superagents that
// were migrated from the old architecture. The control plane returns these with
// an empty capabilities list, but they actually serve all roles.
func normalizeLegacySuperAgent(agent *cloudclient.Agent) {
	if agent == nil || agent.Labels["runnertype"] != "superagent" {
		return
	}
	if len(agent.Capabilities) == 0 {
		agent.Capabilities = []cloudclient.AgentCapability{
			cloudclient.AgentCapabilityExecution,
			cloudclient.AgentCapabilityRunner,
			cloudclient.AgentCapabilityListener,
			cloudclient.AgentCapabilityGitops,
			cloudclient.AgentCapabilityWebhooks,
		}
	}
}

type ControlPlaneConfig struct {
	URL            string
	Secure         bool
	SkipVerify     bool
	OrganizationID string
	EnvironmentID  string
	Agent          cloudclient.Agent
}

// firstVersionWithoutSecretsAccess is the first release whose toolkit works without rights on Secrets.
var firstVersionWithoutSecretsAccess = semver.MustParse("2.18.0-0")

// setLegacyJobSecretsAccess gives the job service account the Secrets rights that images older than the installed
// chart, which is always the latest one, still need. A version that is not semantic counts as current.
func setLegacyJobSecretsAccess(values map[string]interface{}, version string) {
	v, err := semver.NewVersion(version)
	if err == nil && v.LessThan(firstVersionWithoutSecretsAccess) {
		values["legacyJobSecretsAccess"] = true
	}
}

func CreateHelmOptions(
	controlPlane ControlPlaneConfig,
	installationNamespace string,
	version string,
	dryRun bool,
	additionalValues map[string]interface{},
) common2.HelmGenericOptions {
	envId := ""
	for _, v := range controlPlane.Agent.Environments {
		if v.ID == controlPlane.EnvironmentID {
			envId = v.ID
		}
	}
	if envId == "" && len(controlPlane.Agent.Environments) == 1 {
		envId = controlPlane.Agent.Environments[0].ID
	}
	values := map[string]interface{}{
		// Creating initial templates
		"global.testWorkflows.createServiceAccountTemplates": false,
		"global.testWorkflows.createOfficialTemplates":       false,
		"global.testWorkflows.globalTemplate.enabled":        false,

		// Setting the names
		"fullnameOverride": fmt.Sprintf("testkube-%s", controlPlane.Agent.Name),

		// Setting the connection
		"cloud.url":         controlPlane.URL,
		"cloud.tls.enabled": controlPlane.Secure,
		"cloud.key":         controlPlane.Agent.SecretKey,
		"cloud.agentId":     controlPlane.Agent.ID,
		"cloud.orgId":       controlPlane.OrganizationID,
		"cloud.envId":       envId,

		// Disabling unnecessary features
		"nats.enabled":    false,
		"nats.embedded":   true,
		"minio.enabled":   false,
		"enableK8sEvents": false,

		// Enable runner
		"multinamespace.enabled":    true, // TODO: Make its behavior default on next.enabled?
		"next.enabled":              true,
		"next.cloudStorage":         true,
		"next.legacyAgent.enabled":  false,
		"next.webhooks.enabled":     false,
		"next.testTriggers.enabled": false,
		"next.runner.enabled":       false,
		"next.legacyTests.enabled":  false,
	}
	maps.Copy(values, additionalValues)
	if version != "" {
		values["image.tag"] = version
		values["twToolkitImage.tag"] = version
		values["twInitImage.tag"] = version
		setLegacyJobSecretsAccess(values, version)
	}
	return common2.HelmGenericOptions{
		DryRun:         dryRun,
		RegistryURL:    "https://kubeshop.github.io/helm-charts",
		RepositoryName: "kubeshop",
		ChartName:      "testkube-api",
		ReleaseName:    fmt.Sprintf("testkube-%s", controlPlane.Agent.Name),

		Namespace: installationNamespace,
		Args:      []string{"--wait"},
		Values:    values,
	}
}

func CreateRunnerHelmOptions(
	controlPlane ControlPlaneConfig,
	installationNamespace string,
	version string,
	dryRun bool,
	additionalValues map[string]interface{},
) common2.HelmGenericOptions {
	values := map[string]interface{}{
		// Setting the connection
		"runner.secret":        controlPlane.Agent.SecretKey,
		"runner.orgId":         controlPlane.OrganizationID,
		"runner.id":            controlPlane.Agent.ID,
		"cloud.url":            controlPlane.URL,
		"cloud.tls.enabled":    controlPlane.Secure,
		"cloud.tls.skipVerify": controlPlane.SkipVerify,
	}
	maps.Copy(values, additionalValues)
	if version != "" {
		values["images.agent.tag"] = version
		values["images.toolkit.tag"] = version
		values["images.init.tag"] = version
		setLegacyJobSecretsAccess(values, version)
	}
	return common2.HelmGenericOptions{
		DryRun:         dryRun,
		RegistryURL:    "https://kubeshop.github.io/helm-charts",
		RepositoryName: "kubeshop",
		ChartName:      "testkube-runner",
		ReleaseName:    fmt.Sprintf("testkube-%s", controlPlane.Agent.Name),

		Namespace: installationNamespace,
		Args:      []string{"--wait"},
		Values:    values,
	}
}

func CreateCRDsHelmOptions(
	installationNamespace string,
	releaseName string,
	dryRun bool,
	additionalValues map[string]interface{},
) common2.HelmGenericOptions {
	values := map[string]interface{}{
		"enabled":    false,
		"installCRD": true,
	}
	maps.Copy(values, additionalValues)
	return common2.HelmGenericOptions{
		DryRun:         dryRun,
		RegistryURL:    "https://kubeshop.github.io/helm-charts",
		RepositoryName: "kubeshop",
		ChartName:      "testkube-operator",
		ReleaseName:    releaseName,

		Namespace: installationNamespace,
		Args:      []string{"--wait"},
		Values:    values,
	}
}

// MaintenanceModeLabel returns the maintenance mode as the CLI prints it. An empty mode, from a
// Control Plane without maintenance support, is none.
func MaintenanceModeLabel(mode string) string {
	if mode == "" {
		return "none"
	}
	return mode
}

func PrintControlPlaneAgent(agent cloudclient.Agent) {
	agentSecretKey := agent.SecretKey
	if agent.SecretKey == "" {
		agentSecretKey = ui.LightGray("<encrypted>")
	}
	ui.Warn("ID:            ", agent.ID)
	ui.Warn("Name:          ", agent.Name)
	ui.Warn("Created:       ", agent.CreatedAt.In(time.Local).Format(time.RFC822Z)+" "+ui.LightGray("("+time.Since(agent.CreatedAt).Truncate(time.Second).String()+")"))
	if agent.DeletedAt != nil {
		ui.Warn(ui.Red("Deleted:       "), agent.DeletedAt.In(time.Local).Format(time.RFC822Z)+" "+ui.LightGray("("+time.Since(*agent.DeletedAt).Truncate(time.Second).String()+")"))
	} else if agent.Disabled {
		ui.Warn("Disabled:      ", color.Bold.Render(color.Red.Render("disabled")))
		ui.Warn("Secret Key:    ", agentSecretKey)
	} else {
		ui.Warn("Disabled:      ", "no")
		ui.Warn("Secret Key:    ", agentSecretKey)
	}
	ui.Warn("Maintenance:   ", MaintenanceModeLabel(agent.MaintenanceMode))
	if agent.AccessedAt == nil {
		ui.Warn("Last Activity: ", ui.LightGray("never"))
	} else {
		ui.Warn("Last Activity: ", agent.AccessedAt.In(time.Local).Format(time.RFC822Z)+" "+ui.LightGray("("+time.Since(*agent.AccessedAt).Truncate(time.Second).String()+")"))
	}

	if agent.DeletedAt != nil {
		ui.Print("\n" + color.Bold.Render(color.Red.Render("These details are historical. The Runner has been deleted.")) + "\n")
	}

	ui.Warn("Last Version:  ", agent.Version)
	ui.Warn("Last Namespace:", agent.Namespace)
	ui.Warn("Environments:")
	for _, env := range agent.Environments {
		ui.Print("   ", env.Name, ui.LightGray("("+env.ID+")"))
	}
	if len(agent.Environments) == 0 {
		ui.Print("   none")
	}
	ui.Warn("Labels:")
	maxLabelSize := 0
	for k := range agent.Labels {
		if len(k) > maxLabelSize {
			maxLabelSize = len(k)
		}
	}
	for k, v := range agent.Labels {
		ui.Warn("   "+strings.Repeat(" ", maxLabelSize-len(k))+k, ui.LightGray("= ")+v)
	}
	if len(agent.Labels) == 0 {
		ui.Print("   none")
	}

	if agent.RunnerPolicy != nil && len(agent.RunnerPolicy.RequiredMatch) > 0 {
		ui.Warn("Policy:")
		ui.Warn("   Required Matching Labels:", strings.Join(agent.RunnerPolicy.RequiredMatch, ", "))
	}
}

func UiCreateAgent(
	cmd *cobra.Command,
	name string,
	labelPairs []string,
	environmentIds []string,
	isGlobalRunner bool,
	runnerGroup string,
	floating bool,
	enableExecution bool,
	enableListener bool,
	enableGitops bool,
	enableWebhooks bool,
) *cloudclient.Agent {
	if name == "" {
		name = ui.TextInput("runner name")
		if name == "" {
			common2.HandleCLIError(common2.NewCLIError(
				common2.TKErrInvalidRuntimeParameter,
				"No runner name provided",
				"Pass the runner name as an argument, for example `testkube create runner my-runner`",
				errors.New("runner name is required"),
			))
		}
	}

	// Get existing agent of that name
	if existing, err := GetControlPlaneAgent(cmd, name); err == nil {
		common2.HandleCLIError(common2.NewCLIError(
			common2.TKErrInvalidRuntimeParameter,
			"Runner already exists",
			"Choose a name that is free, or change the existing runner with `testkube update runner`",
			errors.Errorf("runner '%s' already exists", existing.Name),
		))
	}

	input := cloudclient.AgentInput{
		Name:         name,
		Labels:       common.Ptr(make(map[string]string)),
		Environments: environmentIds,
		Floating:     floating,
		Type:         "run",
	}

	// Set capabilities based on resolved flags
	if enableExecution {
		input.Capabilities = append(input.Capabilities, cloudclient.AgentCapabilityExecution, cloudclient.AgentCapabilityRunner)
	}
	if enableListener {
		input.Capabilities = append(input.Capabilities, cloudclient.AgentCapabilityListener)
	}
	if enableGitops {
		input.Capabilities = append(input.Capabilities, cloudclient.AgentCapabilityGitops)
	}
	if enableWebhooks {
		input.Capabilities = append(input.Capabilities, cloudclient.AgentCapabilityWebhooks)
	}

	if runnerGroup != "" {
		(*input.Labels)["group"] = runnerGroup
		input.RunnerPolicy = &cloudclient.RunnerPolicy{
			RequiredMatch: []string{"group"},
		}
	} else if !isGlobalRunner {
		input.RunnerPolicy = &cloudclient.RunnerPolicy{
			RequiredMatch: []string{"name"},
		}
	}

	for _, label := range labelPairs {
		k, v, _ := strings.Cut(label, "=")
		(*input.Labels)[k] = v
	}

	envs, err := GetControlPlaneEnvironments(cmd)
	if err != nil {
		common2.HandleCLIError(common2.NewCLIError(
			common2.TKErrEnvResolutionFailed,
			"Error getting the environments",
			"Check that your credentials are valid and that your user can read the environments of this organization",
			err,
		))
	}

	if len(input.Environments) == 0 {
		cfg, err := config.Load()
		if err != nil {
			common2.HandleCLIError(common2.NewCLIError(
				common2.TKErrConfigInitFailed,
				"Error loading testkube config file",
				common2.ConfigFileHint,
				err,
			))
		}
		envOpts := []string{envs[cfg.CloudContext.EnvironmentId].Slug}
		for id := range envs {
			if id != cfg.CloudContext.EnvironmentId {
				envOpts = append(envOpts, id)
			}
		}
		input.Environments = []string{ui.Select("select environment", envOpts)}
	}

	for i, envId := range input.Environments {
		_, ok := envs[envId]
		if !ok {
			for _, env := range envs {
				if env.Slug == envId {
					input.Environments[i] = env.Id
					break
				}
			}
		}
	}

	// Validate if the environments have the next architecture enabled
	for _, envId := range input.Environments {
		env, ok := envs[envId]
		if !ok {
			common2.HandleCLIError(common2.NewCLIError(
				common2.TKErrInvalidRuntimeParameter,
				"Unknown environment",
				"Pass an environment id or slug of the current organization with '--env', or select one with `testkube set context --env-id <id>`",
				errors.Errorf("unknown environment: %s", envId),
			))
		}
		if !env.NewArchitecture {
			common2.HandleCLIError(common2.NewCLIError(
				common2.TKErrInvalidRuntimeParameter,
				"Environment does not support the new architecture",
				"Upgrade the control plane of this environment, or pass an environment that runs the new architecture with '--env'",
				errors.Errorf("environment '%s' (%s) does not support the new architecture", env.Name, env.Id),
			))
		}
	}

	agent, err := CreateAgent(cmd, input)
	if err != nil {
		common2.HandleCLIError(common2.NewCLIError(
			common2.TKErrRunnerWriteFailed,
			"Error creating the runner",
			common2.RunnerWriteHint,
			err,
		))
	}

	PrintControlPlaneAgent(*agent)

	return agent
}

func PrintKubernetesAgent(agent internalAgent) {
	ui.Warn("Pod Name:", agent.Pod.Name)
	ui.Warn("Ready:   ", fmt.Sprintf("%v", agent.Ready))
}

func GetCRDInstallation() (namespace string, releaseName string, installed bool, err error) {
	kubeConfig, err := k8sclient.GetK8sClientConfig()
	if err != nil {
		return "", "", false, errors.Wrap(err, "getting kubernetes config")
	}
	kubeClient, err := k8sclient.ConnectToK8s()
	if err != nil {
		return "", "", false, errors.Wrap(err, "connecting to kubernetes")
	}
	internalClient, err := apiextensionsclient.NewForConfig(kubeConfig)
	if err != nil {
		return "", "", false, errors.Wrap(err, "connecting to kubernetes")
	}

	list, err := internalClient.ApiextensionsV1().CustomResourceDefinitions().List(context.Background(), metav1.ListOptions{})
	if err != nil {
		return "", "", false, errors.Wrap(err, "discovering crds")
	}

	var crd *apiextensionsv1.CustomResourceDefinition
	for i := range list.Items {
		if list.Items[i].Spec.Group == testworkflowsv1.Group {
			crd = &list.Items[i]
			break
		}
	}
	if crd == nil {
		return "", "", false, nil
	}

	releaseName = crd.Annotations["meta.helm.sh/release-name"]
	namespace = crd.Annotations["meta.helm.sh/release-namespace"]
	if releaseName == "" || namespace == "" {
		return "", "", true, nil
	}

	secrets, err := kubeClient.CoreV1().Secrets(namespace).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		return namespace, releaseName, true, errors.Wrap(err, "getting Helm Chart release details")
	}
	var releaseSecret *corev1.Secret
	for i := range secrets.Items {
		if secrets.Items[i].Type == "helm.sh/release.v1" && secrets.Items[i].Labels["status"] == "deployed" && secrets.Items[i].Labels["name"] == releaseName {
			releaseSecret = &secrets.Items[i]
			break
		}
	}
	if releaseSecret == nil {
		return namespace, releaseName, true, fmt.Errorf("could not find details of '%s' Helm Chart release in '%s' namespace", releaseName, namespace)
	}

	releaseDataGzipped, err := base64.StdEncoding.DecodeString(string(releaseSecret.Data["release"]))
	if err != nil {
		return namespace, releaseName, true, errors.Wrapf(err, "could not decode details of '%s' Helm Chart release in '%s' namespace", releaseName, namespace)
	}
	gzipReader, err := gzip.NewReader(bytes.NewReader(releaseDataGzipped))
	if err != nil {
		return namespace, releaseName, true, errors.Wrapf(err, "could not decode details of '%s' Helm Chart release in '%s' namespace", releaseName, namespace)
	}
	defer gzipReader.Close()
	releaseData, err := io.ReadAll(gzipReader)
	if err != nil {
		return namespace, releaseName, true, errors.Wrapf(err, "could not decode details of '%s' Helm Chart release in '%s' namespace", releaseName, namespace)
	}
	var data struct {
		Chart struct {
			Metadata struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"metadata"`
		} `json:"chart"`
		Config struct {
			Enabled *bool `json:"enabled,omitempty"`
		} `json:"config"`
	}
	err = json.Unmarshal(releaseData, &data)
	if err != nil {
		return namespace, releaseName, true, errors.Wrapf(err, "could not decode details of '%s' Helm Chart release in '%s' namespace", releaseName, namespace)
	}

	// Fail if the Helm Release created by CLI
	if data.Chart.Metadata.Name != "testkube-operator" || data.Config.Enabled == nil || *data.Config.Enabled {
		return namespace, releaseName, true, fmt.Errorf("CRDs are controlled by Helm Chart '%s' release in namespace '%s' that had custom installation", releaseName, namespace)
	}

	return namespace, releaseName, true, nil
}

func HasCRDsInstalled() (bool, error) {
	kubeConfig, err := k8sclient.GetK8sClientConfig()
	if err != nil {
		return false, errors.Wrap(err, "getting kubernetes config")
	}
	internalClient, err := apiextensionsclient.NewForConfig(kubeConfig)
	if err != nil {
		return false, errors.Wrap(err, "connecting to kubernetes")
	}

	list, err := internalClient.ApiextensionsV1().CustomResourceDefinitions().List(context.Background(), metav1.ListOptions{})
	if err != nil {
		return false, errors.Wrap(err, "discovering crds")
	}
	for i := range list.Items {
		if list.Items[i].Spec.Group == testworkflowsv1.Group {
			return true, nil
		}
	}
	return false, nil
}
