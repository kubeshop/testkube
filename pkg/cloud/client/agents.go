package client

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	nethttp "net/http"
	"net/url"
	"time"

	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/http"
)

const (
	AgentRunnerType = "run"
	AgentGitOpsType = "sync"
)

func NewAgentsClient(baseUrl, token, orgID string, insecure ...bool) *AgentsClient {
	return &AgentsClient{
		RESTClient: RESTClient[AgentInput, Agent]{
			BaseUrl: baseUrl,
			Path:    "/organizations/" + orgID + "/agents",
			Client:  http.NewClient(insecure...),
			Token:   token,
		},
	}
}

type AgentInput struct {
	Name         string             `json:"name,omitempty"`
	Disabled     *bool              `json:"disabled,omitempty"`
	Type         string             `json:"type,omitempty"`
	Labels       *map[string]string `json:"labels,omitempty"`
	Environments []string           `json:"environments,omitempty"`
	RunnerPolicy *RunnerPolicy      `json:"runnerPolicy,omitempty"`
	Floating     bool               `json:"floating,omitempty"`
	Capabilities []AgentCapability  `json:"capabilities"`
	// MaintenanceMode is none, cordon or read-only (pkg/maintenance). Nil leaves it as it is.
	MaintenanceMode *string `json:"maintenanceMode,omitempty"`
}

type AgentCapability string

const (
	AgentCapabilityExecution     AgentCapability = "execution"
	AgentCapabilityRunner        AgentCapability = "runner"
	AgentCapabilityListener      AgentCapability = "listener"
	AgentCapabilityGitops        AgentCapability = "gitops"
	AgentCapabilityWebhooks      AgentCapability = "webhooks"
	AgentCapabilityCloudWebhooks AgentCapability = "cloud-webhooks"
)

type RunnerPolicy struct {
	RequiredMatch []string `json:"requiredMatch,omitempty"`
}

type Agent struct {
	// The unique identifier for the agent.
	ID string `json:"id"`
	// The unique name for the agent.
	Name      string `json:"name"`
	Version   string `json:"version"`
	Namespace string `json:"namespace"`
	// Is the Agent disabled?.
	Disabled     bool               `json:"disabled"`
	Floating     bool               `json:"floating"`
	Type         string             `json:"type"`
	Labels       map[string]string  `json:"labels"`
	Environments []AgentEnvironment `json:"environments"`
	Capabilities []AgentCapability  `json:"capabilities,omitempty"`
	AccessedAt   *time.Time         `json:"accessedAt,omitempty"`
	DeletedAt    *time.Time         `json:"deletedAt,omitempty"`
	CreatedAt    time.Time          `json:"createdAt"`
	SecretKey    string             `json:"secretKey"`
	RunnerPolicy *RunnerPolicy      `json:"runnerPolicy,omitempty"`
	// MaintenanceMode is none, cordon or read-only (pkg/maintenance). A Control Plane without
	// maintenance support leaves it empty, which means none.
	MaintenanceMode string `json:"maintenanceMode,omitempty"`
}

type AgentEnvironment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

type AgentsClient struct {
	RESTClient[AgentInput, Agent]
}

func (c AgentsClient) secretKeyPath(idOrName, gracePeriod string) string {
	path := c.BaseUrl + c.Path + "/" + idOrName + "/secret-key"
	if gracePeriod != "" {
		path += "?gracePeriod=" + url.QueryEscape(gracePeriod)
	}
	return path
}

func (c AgentsClient) GetSecretKey(idOrName string) (string, error) {
	path := c.secretKeyPath(idOrName, "")
	req, err := nethttp.NewRequestWithContext(context.Background(), nethttp.MethodGet, path, nil)
	if err != nil {
		return "", err
	}
	req.Header.Add("Authorization", "Bearer "+c.Token)
	resp, err := c.Client.Do(req)
	if err != nil {
		return "", err
	}

	if resp.StatusCode > 299 {
		d, err := io.ReadAll(resp.Body)
		if err != nil {
			return "", fmt.Errorf("error getting %s: can't read response: %s", c.Path, err)
		}
		return "", fmt.Errorf("error getting %s: %s", path, d)
	}

	var e struct {
		SecretKey string `json:"secretKey"`
	}
	err = json.NewDecoder(resp.Body).Decode(&e)
	return e.SecretKey, err
}

type RegenerateSecretKeyResponse struct {
	SecretKey       string     `json:"secretKey"`
	GracePeriod     string     `json:"gracePeriod,omitempty"`
	OldKeyExpiresAt *time.Time `json:"oldKeyExpiresAt,omitempty"`
}

func (c AgentsClient) RegenerateSecretKey(idOrName, gracePeriod string) (RegenerateSecretKeyResponse, error) {
	path := c.secretKeyPath(idOrName, gracePeriod)
	req, err := nethttp.NewRequestWithContext(context.Background(), nethttp.MethodDelete, path, nil)
	if err != nil {
		return RegenerateSecretKeyResponse{}, err
	}
	req.Header.Add("Authorization", "Bearer "+c.Token)

	resp, err := c.Client.Do(req)
	if err != nil {
		return RegenerateSecretKeyResponse{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode > 299 {
		d, err := io.ReadAll(resp.Body)
		if err != nil {
			return RegenerateSecretKeyResponse{}, fmt.Errorf("error regenerating secret key %s: can't read response: %s", c.Path, err)
		}
		return RegenerateSecretKeyResponse{}, fmt.Errorf("error regenerating secret key %s: %s", path, d)
	}

	var result RegenerateSecretKeyResponse
	err = json.NewDecoder(resp.Body).Decode(&result)
	return result, err
}

func (c AgentsClient) CreateRunner(envId string, name string, labels map[string]string, floating bool) (Agent, error) {
	agent := AgentInput{
		Environments: []string{envId},
		Name:         name,
		Type:         AgentRunnerType,
		Labels:       common.Ptr(labels),
		Floating:     floating,
		Capabilities: []AgentCapability{AgentCapabilityExecution, AgentCapabilityRunner},
	}
	return c.Create(agent)
}

func (c AgentsClient) CreateGitOpsAgent(envId string, name string, labels map[string]string) (Agent, error) {
	agent := AgentInput{
		Environments: []string{envId},
		Name:         name,
		Type:         AgentGitOpsType,
		Labels:       common.Ptr(labels),
		Capabilities: []AgentCapability{AgentCapabilityGitops},
	}
	return c.Create(agent)
}
