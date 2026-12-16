package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	nethttp "net/http"
	"time"

	"github.com/kubeshop/testkube/pkg/http"
)

// maintenancePath is the install-wide maintenance mode of the Control Plane. It is not under an
// organization: one mode covers every organization of the install.
const maintenancePath = "/maintenance"

// MaintenanceStatus is the maintenance mode of the Control Plane (pkg/maintenance).
type MaintenanceStatus struct {
	// Mode is the effective mode: the stricter of Floor and Override.
	Mode string `json:"mode"`
	// Floor is the mode the Control Plane was started with (its MAINTENANCE_MODE setting). The CLI
	// cannot lower it.
	Floor string `json:"floor,omitempty"`
	// Override is the mode last set through this API.
	Override  string     `json:"override,omitempty"`
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
	UpdatedBy string     `json:"updatedBy,omitempty"`
}

type maintenanceInput struct {
	Mode string `json:"mode"`
}

// MaintenanceClient reads and sets the maintenance mode of the Control Plane.
type MaintenanceClient struct {
	BaseUrl string
	Client  http.HttpClient
	Token   string
}

func NewMaintenanceClient(baseUrl, token string, insecure ...bool) *MaintenanceClient {
	return &MaintenanceClient{BaseUrl: baseUrl, Client: http.NewClient(insecure...), Token: token}
}

// Get returns the maintenance mode. A Control Plane without maintenance support answers with a
// *StatusError of 404.
func (c *MaintenanceClient) Get(ctx context.Context) (MaintenanceStatus, error) {
	return c.do(ctx, nethttp.MethodGet, nil)
}

// Set sets the override mode and returns the resulting status. It needs a super admin.
func (c *MaintenanceClient) Set(ctx context.Context, mode string) (MaintenanceStatus, error) {
	body, err := json.Marshal(maintenanceInput{Mode: mode})
	if err != nil {
		return MaintenanceStatus{}, err
	}
	return c.do(ctx, nethttp.MethodPut, body)
}

func (c *MaintenanceClient) do(ctx context.Context, method string, body []byte) (MaintenanceStatus, error) {
	url := c.BaseUrl + maintenancePath
	req, err := nethttp.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
	if err != nil {
		return MaintenanceStatus{}, err
	}
	setBearerAuth(req, c.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.Client.Do(req)
	if err != nil {
		return MaintenanceStatus{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode > 299 {
		return MaintenanceStatus{}, newStatusError(url, resp)
	}

	var status MaintenanceStatus
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return MaintenanceStatus{}, fmt.Errorf("decode maintenance status: %w", err)
	}
	return status, nil
}
