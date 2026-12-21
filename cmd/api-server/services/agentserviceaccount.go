package services

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// InClusterTokenPath is the service account token of the agent pod.
const InClusterTokenPath = "/var/run/secrets/kubernetes.io/serviceaccount/token"

// ResolveAgentServiceAccount returns the service account of the agent, which "*" in an allow list never covers
// (TKC-8236): the configured name (TESTKUBE_AGENT_SERVICE_ACCOUNT, from the downward API), or else the subject of
// the agent's own in-cluster token. The token is only decoded, not verified: it is the agent's own file.
func ResolveAgentServiceAccount(configured, namespace, tokenPath string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	raw, err := os.ReadFile(tokenPath)
	if err != nil {
		return "", fmt.Errorf("reading the agent token: %w", err)
	}
	parts := strings.Split(strings.TrimSpace(string(raw)), ".")
	if len(parts) != 3 {
		return "", fmt.Errorf("the agent token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", fmt.Errorf("decoding the agent token: %w", err)
	}
	var claims struct {
		Sub string `json:"sub"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", fmt.Errorf("decoding the agent token: %w", err)
	}
	ns, name, ok := strings.Cut(strings.TrimPrefix(claims.Sub, "system:serviceaccount:"), ":")
	if !ok || !strings.HasPrefix(claims.Sub, "system:serviceaccount:") || name == "" {
		return "", fmt.Errorf("the agent token subject %q is not a service account", claims.Sub)
	}
	if ns != namespace {
		return "", fmt.Errorf("the agent token belongs to namespace %q, not %q", ns, namespace)
	}
	return name, nil
}

// withoutWildcard drops "*" from the allow lists, when the agent service account is unknown and "*" could cover it.
func withoutWildcard(allowed map[string][]string) map[string][]string {
	result := make(map[string][]string, len(allowed))
	for ns, names := range allowed {
		for _, name := range names {
			if name != "*" {
				result[ns] = append(result[ns], name)
			}
		}
	}
	return result
}
