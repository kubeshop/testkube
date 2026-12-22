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

// agentTokenClaims are the claims of the agent's own token that the agent uses.
type agentTokenClaims struct {
	Sub string        `json:"sub"`
	Aud tokenAudience `json:"aud"`
}

// tokenAudience is the "aud" claim of a JWT, which is a string or a list.
type tokenAudience []string

func (a *tokenAudience) UnmarshalJSON(data []byte) error {
	var one string
	if err := json.Unmarshal(data, &one); err == nil {
		*a = tokenAudience{one}
		return nil
	}
	return json.Unmarshal(data, (*[]string)(a))
}

// readAgentToken decodes the token of the agent. It does not verify it: it is the agent's own file.
func readAgentToken(tokenPath string) (*agentTokenClaims, error) {
	raw, err := os.ReadFile(tokenPath)
	if err != nil {
		return nil, fmt.Errorf("reading the agent token: %w", err)
	}
	parts := strings.Split(strings.TrimSpace(string(raw)), ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("the agent token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("decoding the agent token: %w", err)
	}
	var claims agentTokenClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, fmt.Errorf("decoding the agent token: %w", err)
	}
	return &claims, nil
}

// ResolveAPIServerAudiences returns the audiences of the Kubernetes API server. The token of the agent has all of them,
// because the kubelet requests it without an audience.
func ResolveAPIServerAudiences(tokenPath string) ([]string, error) {
	claims, err := readAgentToken(tokenPath)
	if err != nil {
		return nil, err
	}
	if len(claims.Aud) == 0 {
		return nil, fmt.Errorf("the agent token has no audience")
	}
	return claims.Aud, nil
}

// ResolveAgentServiceAccount returns the service account of the agent, which "*" in an allow list never covers:
// the configured name (TESTKUBE_AGENT_SERVICE_ACCOUNT, from the downward API), or else the subject of the agent's own
// in-cluster token.
func ResolveAgentServiceAccount(configured, namespace, tokenPath string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	claims, err := readAgentToken(tokenPath)
	if err != nil {
		return "", err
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
