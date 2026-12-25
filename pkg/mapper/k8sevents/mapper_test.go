package k8sevents

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
)

func TestSanitizeLabels(t *testing.T) {
	tests := []struct {
		name     string
		input    map[string]string
		expected map[string]string
	}{
		{
			name:     "nil labels",
			input:    nil,
			expected: nil,
		},
		{
			name:     "empty labels",
			input:    map[string]string{},
			expected: map[string]string{},
		},
		{
			name: "valid labels",
			input: map[string]string{
				"app":                   "testkube",
				"environment":           "production",
				"testkube.io/test-name": "my-test",
			},
			expected: map[string]string{
				"app":                   "testkube",
				"environment":           "production",
				"testkube.io/test-name": "my-test",
			},
		},
		{
			name: "labels with fullwidth periods (issue from bug report)",
			input: map[string]string{
				"acme．com/incident-policy":    "critical",
				"acme．com/owner":              "team-platform",
				"argocd．argoproj．io/instance": "my-app",
			},
			expected: map[string]string{
				"acme-com/incident-policy":    "critical",
				"acme-com/owner":              "team-platform",
				"argocd-argoproj-io/instance": "my-app",
			},
		},
		{
			name: "label value with invalid characters",
			input: map[string]string{
				"app": "test@app#name",
			},
			expected: map[string]string{
				"app": "test-app-name",
			},
		},
		{
			name: "label key with invalid characters in prefix",
			input: map[string]string{
				"test@domain.com/app": "value",
			},
			expected: map[string]string{
				"test-domain.com/app": "value",
			},
		},
		{
			name: "label with value starting and ending with hyphens",
			input: map[string]string{
				"app": "-test-app-",
			},
			expected: map[string]string{
				"app": "test-app",
			},
		},
		{
			name: "label with empty value after sanitization",
			input: map[string]string{
				"app": "---",
			},
			expected: map[string]string{},
		},
		{
			name: "label with invalid key that becomes empty after sanitization",
			input: map[string]string{
				"@@@": "value",
			},
			expected: map[string]string{},
		},
		{
			name: "label with very long value",
			input: map[string]string{
				"app": strings.Repeat("a", 100),
			},
			expected: map[string]string{
				"app": strings.Repeat("a", 63), // LabelValueMaxLength is 63
			},
		},
		{
			name: "mixed valid and invalid labels",
			input: map[string]string{
				"valid-key":                 "valid-value",
				"acme．com/invalid-key":      "value",
				"another-key":               "@@@",
				"testkube.io/workflow-name": "my-workflow",
			},
			expected: map[string]string{
				"valid-key":                 "valid-value",
				"acme-com/invalid-key":      "value",
				"testkube.io/workflow-name": "my-workflow",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := sanitizeLabels(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestSanitizeLabelKey(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "empty key",
			input:    "",
			expected: "",
		},
		{
			name:     "valid simple key",
			input:    "app",
			expected: "app",
		},
		{
			name:     "valid qualified key",
			input:    "kubernetes.io/app-name",
			expected: "kubernetes.io/app-name",
		},
		{
			name:     "key with fullwidth period in prefix",
			input:    "acme．com/app",
			expected: "acme-com/app",
		},
		{
			name:     "key with multiple fullwidth periods",
			input:    "argocd．argoproj．io/instance",
			expected: "argocd-argoproj-io/instance",
		},
		{
			name:     "key with invalid characters in prefix",
			input:    "test@domain.com/name",
			expected: "test-domain.com/name",
		},
		{
			name:     "key with invalid characters in name part",
			input:    "domain.com/test@name",
			expected: "domain.com/test-name",
		},
		{
			name:     "key with only invalid characters",
			input:    "@@@/###",
			expected: "",
		},
		{
			name:     "key without prefix but with slash",
			input:    "/name",
			expected: "name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := sanitizeLabelKey(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestSanitizeDNSSubdomain(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "empty string",
			input:    "",
			expected: "",
		},
		{
			name:     "valid subdomain",
			input:    "example.com",
			expected: "example.com",
		},
		{
			name:     "subdomain with fullwidth periods",
			input:    "acme．com",
			expected: "acme-com",
		},
		{
			name:     "subdomain with multiple fullwidth periods",
			input:    "argocd．argoproj．io",
			expected: "argocd-argoproj-io",
		},
		{
			name:     "subdomain with invalid characters",
			input:    "test@domain.com",
			expected: "test-domain.com",
		},
		{
			name:     "subdomain with leading/trailing hyphens",
			input:    "-example.com-",
			expected: "example.com",
		},
		{
			name:     "only invalid characters",
			input:    "@@@",
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := sanitizeDNSSubdomain(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestSanitizeDNSLabel(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "empty string",
			input:    "",
			expected: "",
		},
		{
			name:     "valid label",
			input:    "my-app",
			expected: "my-app",
		},
		{
			name:     "label with invalid characters",
			input:    "test@app",
			expected: "test-app",
		},
		{
			name:     "label with leading/trailing hyphens",
			input:    "-test-",
			expected: "test",
		},
		{
			name:     "only invalid characters",
			input:    "@@@",
			expected: "",
		},
		{
			name:     "label with dots (invalid for DNS label)",
			input:    "test.app",
			expected: "test-app",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := sanitizeDNSLabel(tt.input)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestMapAPIToCRD_QualityGateVerdictChange(t *testing.T) {
	eventTime := time.Date(2026, 12, 25, 14, 1, 55, 0, time.UTC)
	cases := []struct {
		eventType testkube.EventType
		action    string
	}{
		{testkube.BECOME_QUALITYGATE_PASSED_EventType, "passed"},
		{testkube.BECOME_QUALITYGATE_BLOCKED_EventType, "blocked"},
		{testkube.BECOME_QUALITYGATE_PENDING_EventType, "pending"},
		{testkube.BECOME_QUALITYGATE_HELD_EventType, "held"},
	}

	for _, tc := range cases {
		t.Run(string(tc.eventType), func(t *testing.T) {
			eventType := tc.eventType
			event := testkube.Event{
				Id:    "d696c639-6938-4977-931a-23736d6bd58d",
				Type_: &eventType,
				QualityGateVerdictChange: &testkube.QualityGateVerdictChange{
					GateId:          "898c4076-5553-4ab2-bb67-2905ec91dfa3",
					GateName:        "qg-followup",
					EvaluationId:    "bb5eadda-6568-4eb8-8114-617abef01fae",
					PreviousVerdict: "pending",
					Verdict:         tc.action,
					Tags:            map[string]string{"team": "core"},
					Subject:         map[string]string{"release": "2.0"},
				},
			}

			got := MapAPIToCRD(event, "tk-dev", eventTime)

			require.NotEmpty(t, got.Action, "Kubernetes rejects an Event with an empty action")
			assert.Equal(t, tc.action, got.Action)
			assert.Equal(t, string(tc.eventType), got.Reason)
			assert.Equal(t, "QualityGate", got.InvolvedObject.Kind)
			assert.Equal(t, "qg-followup", got.InvolvedObject.Name)
			assert.Equal(t, "tk-dev", got.InvolvedObject.Namespace)
			assert.Equal(t, map[string]string{
				"team":                            "core",
				"release":                         "2.0",
				testkube.QualityGateSelectorLabel: "qg-followup",
			}, got.Labels)
			assert.Contains(t, got.Message, "evaluationId=bb5eadda-6568-4eb8-8114-617abef01fae")
			assert.Contains(t, got.Message, "pending->"+tc.action)
		})
	}
}
