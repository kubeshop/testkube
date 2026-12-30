package crd

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8syaml "sigs.k8s.io/yaml"

	executorv1 "github.com/kubeshop/testkube/api/executor/v1"
	testtriggersv1 "github.com/kubeshop/testkube/api/testtriggers/v1"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
)

func TestExecuteTemplateQuotesSelectorRegexFields(t *testing.T) {
	t.Parallel()

	resource := testkube.CONTENT_TestTriggerResources
	action := testkube.RUN_TestTriggerActions
	execution := testkube.TEST_TestTriggerExecutions

	trigger := testkube.TestTrigger{
		Name:      "sample-trigger",
		Namespace: "testkube",
		Resource:  &resource,
		Event:     "modified",
		Action:    &action,
		Execution: &execution,
		ResourceSelector: &testkube.TestTriggerSelector{
			NameRegex:      "*resource",
			NamespaceRegex: "*prod",
		},
		TestSelector: &testkube.TestTriggerSelector{
			Name:           "sample-test",
			NameRegex:      "*name",
			NamespaceRegex: "*tests",
		},
	}

	output, err := ExecuteTemplate(TemplateTestTrigger, trigger)
	if err != nil {
		t.Fatalf("execute template: %v", err)
	}

	if want := "namespaceRegex: \"*prod\""; !strings.Contains(output, want) {
		t.Fatalf("expected rendered YAML to contain %q, got:\n%s", want, output)
	}

	if want := "namespaceRegex: \"*tests\""; !strings.Contains(output, want) {
		t.Fatalf("expected rendered YAML to contain %q, got:\n%s", want, output)
	}

	if want := "nameRegex: \"*resource\""; !strings.Contains(output, want) {
		t.Fatalf("expected rendered YAML to contain %q, got:\n%s", want, output)
	}

	if want := "nameRegex: \"*name\""; !strings.Contains(output, want) {
		t.Fatalf("expected rendered YAML to contain %q, got:\n%s", want, output)
	}

	var parsed struct {
		Spec struct {
			ResourceSelector struct {
				NameRegex      string `yaml:"nameRegex"`
				NamespaceRegex string `yaml:"namespaceRegex"`
			} `yaml:"resourceSelector"`
			TestSelector struct {
				NameRegex      string `yaml:"nameRegex"`
				NamespaceRegex string `yaml:"namespaceRegex"`
			} `yaml:"testSelector"`
		} `yaml:"spec"`
	}

	if err := yaml.Unmarshal([]byte(output), &parsed); err != nil {
		t.Fatalf("unmarshal rendered YAML: %v", err)
	}

	if parsed.Spec.ResourceSelector.NamespaceRegex != "*prod" {
		t.Fatalf("expected resourceSelector namespaceRegex to round-trip, got %q", parsed.Spec.ResourceSelector.NamespaceRegex)
	}

	if parsed.Spec.ResourceSelector.NameRegex != "*resource" {
		t.Fatalf("expected resourceSelector nameRegex to round-trip, got %q", parsed.Spec.ResourceSelector.NameRegex)
	}

	if parsed.Spec.TestSelector.NamespaceRegex != "*tests" {
		t.Fatalf("expected testSelector namespaceRegex to round-trip, got %q", parsed.Spec.TestSelector.NamespaceRegex)
	}

	if parsed.Spec.TestSelector.NameRegex != "*name" {
		t.Fatalf("expected testSelector nameRegex to round-trip, got %q", parsed.Spec.TestSelector.NameRegex)
	}
}

func TestExecuteTemplateRendersContentSelectorGit(t *testing.T) {
	t.Parallel()

	resource := testkube.CONTENT_TestTriggerResources
	action := testkube.RUN_TestTriggerActions
	execution := testkube.TEST_TestTriggerExecutions

	trigger := testkube.TestTrigger{
		Name:      "sample-trigger",
		Namespace: "testkube",
		Resource:  &resource,
		Event:     "modified",
		Action:    &action,
		Execution: &execution,
		TestSelector: &testkube.TestTriggerSelector{
			Name: "sample-test",
		},
		ContentSelector: &testkube.TestTriggerContentSelector{
			Git: &testkube.TestTriggerContentGit{
				Uri:      "https://github.com/example/repo.git",
				Branches: []string{"main"},
				UsernameFrom: &testkube.EnvVarSource{
					SecretKeyRef: &testkube.EnvVarSourceSecretKeyRef{Name: "git-creds", Key: "username"},
				},
				PullRequest: &testkube.TestTriggerContentGitPullRequest{Types: []string{"opened"}},
			},
		},
	}

	output, err := ExecuteTemplate(TemplateTestTrigger, trigger)
	if err != nil {
		t.Fatalf("execute template: %v", err)
	}

	var parsed struct {
		Spec struct {
			ContentSelector struct {
				Git struct {
					Uri          string   `yaml:"uri"`
					Branches     []string `yaml:"branches"`
					UsernameFrom struct {
						SecretKeyRef struct {
							Name string `yaml:"name"`
							Key  string `yaml:"key"`
						} `yaml:"secretKeyRef"`
					} `yaml:"usernameFrom"`
					PullRequest struct {
						Types []string `yaml:"types"`
					} `yaml:"pullRequest"`
				} `yaml:"git"`
			} `yaml:"contentSelector"`
		} `yaml:"spec"`
	}

	if err := yaml.Unmarshal([]byte(output), &parsed); err != nil {
		t.Fatalf("unmarshal rendered YAML: %v", err)
	}

	if parsed.Spec.ContentSelector.Git.Uri != "https://github.com/example/repo.git" {
		t.Fatalf("expected contentSelector.git.uri to round-trip, got %q", parsed.Spec.ContentSelector.Git.Uri)
	}

	if len(parsed.Spec.ContentSelector.Git.Branches) != 1 || parsed.Spec.ContentSelector.Git.Branches[0] != "main" {
		t.Fatalf("expected contentSelector.git.branches to round-trip, got %v", parsed.Spec.ContentSelector.Git.Branches)
	}

	if parsed.Spec.ContentSelector.Git.UsernameFrom.SecretKeyRef.Name != "git-creds" || parsed.Spec.ContentSelector.Git.UsernameFrom.SecretKeyRef.Key != "username" {
		t.Fatalf("expected contentSelector.git.usernameFrom.secretKeyRef to round-trip, got name=%q key=%q", parsed.Spec.ContentSelector.Git.UsernameFrom.SecretKeyRef.Name, parsed.Spec.ContentSelector.Git.UsernameFrom.SecretKeyRef.Key)
	}

	if len(parsed.Spec.ContentSelector.Git.PullRequest.Types) != 1 || parsed.Spec.ContentSelector.Git.PullRequest.Types[0] != "opened" {
		t.Fatalf("expected contentSelector.git.pullRequest.types to round-trip, got %v", parsed.Spec.ContentSelector.Git.PullRequest.Types)
	}
}

func TestExecuteTemplateQuotesWebhookConfigAndParameters(t *testing.T) {
	t.Parallel()

	webhook := testkube.Webhook{
		Name:            "sample-webhook",
		Namespace:       "testkube",
		Uri:             "http://localhost:8080/events",
		PayloadTemplate: "{\"text\": \"event id {{ .Id }}\"}\n",
		Config: map[string]testkube.WebhookConfigValue{
			// "yes" parses as a boolean in YAML 1.1 unless it is quoted
			"flag": {Value: &testkube.BoxedString{Value: "yes"}},
		},
		Parameters: []testkube.WebhookParameterSchema{
			{
				Name:        "var",
				Description: "some: description",
				Example:     "12345",
				// "0" is a string in the API model, but renders as a YAML integer unless it is quoted
				Default_: &testkube.BoxedString{Value: "0"},
				Pattern:  "[0-9]*",
			},
		},
	}

	webhook.QuoteTextFields()

	output, err := ExecuteTemplate(TemplateWebhook, webhook)
	if err != nil {
		t.Fatalf("execute template: %v", err)
	}

	var parsed struct {
		Spec struct {
			Config map[string]struct {
				Value string `yaml:"value"`
			} `yaml:"config"`
			Parameters []struct {
				Description string `yaml:"description"`
				Example     string `yaml:"example"`
				// decoded as any so that an unquoted scalar shows up as a non-string type
				Default any    `yaml:"default"`
				Pattern string `yaml:"pattern"`
			} `yaml:"parameters"`
			PayloadTemplate string `yaml:"payloadTemplate"`
		} `yaml:"spec"`
	}

	if err := yaml.Unmarshal([]byte(output), &parsed); err != nil {
		t.Fatalf("generated YAML does not parse: %v\n%s", err, output)
	}

	if got := parsed.Spec.Config["flag"].Value; got != "yes" {
		t.Errorf("config flag value should round-trip as a string, got %q\n%s", got, output)
	}

	if got := parsed.Spec.PayloadTemplate; got != "{\"text\": \"event id {{ .Id }}\"}\n" {
		t.Errorf("payload template should round-trip verbatim, got %q\n%s", got, output)
	}

	if len(parsed.Spec.Parameters) != 1 {
		t.Fatalf("expected 1 parameter, got %d\n%s", len(parsed.Spec.Parameters), output)
	}

	parameter := parsed.Spec.Parameters[0]
	if parameter.Description != "some: description" {
		t.Errorf("parameter description should round-trip, got %q\n%s", parameter.Description, output)
	}
	if parameter.Example != "12345" {
		t.Errorf("parameter example should round-trip, got %q\n%s", parameter.Example, output)
	}
	if parameter.Default != any("0") {
		t.Errorf("parameter default should round-trip as the string \"0\", got %#v\n%s", parameter.Default, output)
	}
	if parameter.Pattern != "[0-9]*" {
		t.Errorf("parameter pattern should round-trip without extra quoting, got %q\n%s", parameter.Pattern, output)
	}
}

func TestExecuteTemplateRendersMatchAndListener(t *testing.T) {
	action := testkube.RUN_TestTriggerActions
	execution := testkube.TESTWORKFLOW_TestTriggerExecutions

	trigger := testkube.TestTrigger{
		Name:      "match-trigger",
		Namespace: "testkube",
		ResourceRef: &testkube.TestTriggerResourceRef{
			Group:   "argoproj.io",
			Version: "v1alpha1",
			Kind:    "Rollout",
		},
		Event:     "modified",
		Action:    &action,
		Execution: &execution,
		TestSelector: &testkube.TestTriggerSelector{
			Name: "sample-workflow",
		},
		Match: []testkube.TestTriggerFieldCondition{
			{Path: ".status.phase", Operator: "changed_to", Value: "Healthy"},
			{Path: ".spec.paused", Operator: "exists"},
		},
		Listener: &testkube.ExecutionTarget{Match: map[string][]string{"id": {"tkcagnt_a", "tkcagnt_b"}}},
	}

	output, err := ExecuteTemplate(TemplateTestTrigger, trigger)
	if err != nil {
		t.Fatalf("execute template: %v", err)
	}

	var parsed struct {
		Spec struct {
			Match []struct {
				Path     string `yaml:"path"`
				Operator string `yaml:"operator"`
				Value    string `yaml:"value"`
			} `yaml:"match"`
			Listener struct {
				Match map[string][]string `yaml:"match"`
			} `yaml:"listener"`
		} `yaml:"spec"`
	}
	if err := yaml.Unmarshal([]byte(output), &parsed); err != nil {
		t.Fatalf("generated YAML does not parse: %v\n%s", err, output)
	}

	if len(parsed.Spec.Match) != 2 {
		t.Fatalf("expected 2 match conditions, got %d\n%s", len(parsed.Spec.Match), output)
	}
	if parsed.Spec.Match[0].Path != ".status.phase" || parsed.Spec.Match[0].Operator != "changed_to" || parsed.Spec.Match[0].Value != "Healthy" {
		t.Errorf("match[0] mismatch: %+v", parsed.Spec.Match[0])
	}
	if parsed.Spec.Match[1].Value != "" {
		t.Errorf("valueless operator should not render a value: %+v", parsed.Spec.Match[1])
	}
	ids := parsed.Spec.Listener.Match["id"]
	if len(ids) != 2 || ids[0] != "tkcagnt_a" || ids[1] != "tkcagnt_b" {
		t.Errorf("listener match.id mismatch: %v", ids)
	}
}

func TestExecuteTemplateKeepsWebhookTextValues(t *testing.T) {
	const (
		uri      = "{{ .Config.url }}/events"
		selector = "!legacy"
	)
	labels := map[string]string{"release": "1.10"}
	annotations := map[string]string{"example.com/config": "{\"team\":\"qa\"}\n"}
	headers := map[string]string{"X-Execution": "{{ .Id }}", "X-Version": "1.10"}

	payloadTemplates := map[string]string{
		"block":              "{\n  \"id\": \"{{ .Id }}\"\n\n}\n",
		"trailing new lines": "{{ .Id }}\n\n",
		"leading spaces":     "  {\n  \"id\": \"{{ .Id }}\"\n}\n",
		"leading new line":   "\n{{ .Id }}\n",
		"leading tab":        "\t{{ .Id }}\n",
	}
	for name, payloadTemplate := range payloadTemplates {
		webhook := testkube.Webhook{
			Name: "sample", Labels: labels, Annotations: annotations,
			Uri: uri, Selector: selector, PayloadTemplate: payloadTemplate, Headers: headers,
		}
		webhook.QuoteTextFields()
		webhookTemplate := testkube.WebhookTemplate{
			Name: "sample", Labels: labels, Annotations: annotations,
			Uri: uri, Selector: selector, PayloadTemplate: payloadTemplate, Headers: headers,
		}
		webhookTemplate.QuoteTextFields()

		for tmpl, data := range map[Template]any{TemplateWebhook: webhook, TemplateWebhookTemplate: webhookTemplate} {
			t.Run(string(tmpl)+" "+name, func(t *testing.T) {
				output, err := ExecuteTemplate(tmpl, data)
				require.NoError(t, err)

				// Both kinds have these fields.
				var parsed executorv1.Webhook
				require.NoError(t, k8syaml.UnmarshalStrict([]byte(output), &parsed), output)
				assert.Equal(t, labels, parsed.Labels)
				assert.Equal(t, annotations, parsed.Annotations)
				assert.Equal(t, uri, parsed.Spec.Uri)
				assert.Equal(t, selector, parsed.Spec.Selector)
				assert.Equal(t, payloadTemplate, parsed.Spec.PayloadTemplate)
				assert.Equal(t, headers, parsed.Spec.Headers)
			})
		}
	}
}

func TestExecuteTemplateRendersTestTriggerMatchExpressionsAndValues(t *testing.T) {
	t.Parallel()

	resource := testkube.POD_TestTriggerResources
	action := testkube.RUN_TestTriggerActions
	execution := testkube.TESTWORKFLOW_TestTriggerExecutions
	statusTrue := testkube.TRUE_TestTriggerConditionStatuses

	trigger := testkube.TestTrigger{
		Name:      "expr-trigger",
		Namespace: "testkube",
		Labels:    map[string]string{"enabled": "true", "release": "1.10"},
		Selector: &testkube.IoK8sApimachineryPkgApisMetaV1LabelSelector{
			MatchLabels: map[string]string{"enabled": "true"},
			MatchExpressions: []testkube.IoK8sApimachineryPkgApisMetaV1LabelSelectorRequirement{
				{Key: "env", Operator: "In", Values: []string{"prod", "1.10", "true"}},
				{Key: "legacy", Operator: "DoesNotExist"},
			},
		},
		Resource: &resource,
		ResourceSelector: &testkube.TestTriggerSelector{
			LabelSelector: &testkube.IoK8sApimachineryPkgApisMetaV1LabelSelector{
				MatchLabels: map[string]string{"tier": "1.10"},
				MatchExpressions: []testkube.IoK8sApimachineryPkgApisMetaV1LabelSelectorRequirement{
					{Key: "app", Operator: "In", Values: []string{"api", "worker"}},
				},
			},
		},
		Event: "modified",
		Match: []testkube.TestTriggerFieldCondition{
			{Path: ".status.phase", Operator: "changed_to", Value: "true"},
		},
		Listener: &testkube.ExecutionTarget{
			Match:     map[string][]string{"1.10": {"1.10", "yes"}},
			Not:       map[string][]string{"on": {"yes"}},
			Replicate: []string{"1.10", "yes"},
		},
		ConditionSpec: &testkube.TestTriggerConditionSpec{
			Conditions: []testkube.TestTriggerCondition{
				{Type_: "Ready", Status: &statusTrue, Reason: "1.10"},
				{Type_: "Initialized"},
			},
		},
		ProbeSpec: &testkube.TestTriggerProbeSpec{
			Probes: []testkube.TestTriggerProbe{
				{
					Scheme:  "http",
					Host:    "localhost",
					Path:    "/health",
					Port:    8080,
					Headers: map[string]string{"X-Version": "1.10"},
				},
			},
		},
		Action: &action,
		ActionParameters: &testkube.TestTriggerActionParameters{
			Config: map[string]string{"on": "true", "yes": "1.10", "1.10": "v1"},
			Tags:   map[string]string{"on": "1", "yes": "2", "release": "1.10"},
			Target: &testkube.ExecutionTarget{
				Match:     map[string][]string{"1.10": {"1.10", "yes"}},
				Not:       map[string][]string{"on": {"yes"}},
				Replicate: []string{"1.10", "yes"},
			},
		},
		Execution: &execution,
		TestSelector: &testkube.TestTriggerSelector{
			LabelSelector: &testkube.IoK8sApimachineryPkgApisMetaV1LabelSelector{
				MatchLabels: map[string]string{"suite": "true"},
				MatchExpressions: []testkube.IoK8sApimachineryPkgApisMetaV1LabelSelectorRequirement{
					{Key: "kind", Operator: "In", Values: []string{"smoke", "e2e"}},
				},
			},
		},
	}

	output, err := ExecuteTemplate(TemplateTestTrigger, trigger)
	require.NoError(t, err)

	var parsed testtriggersv1.TestTrigger
	require.NoError(t, k8syaml.UnmarshalStrict([]byte(output), &parsed), output)

	assert.Equal(t, map[string]string{"enabled": "true", "release": "1.10"}, parsed.Labels)
	require.NotNil(t, parsed.Spec.Selector)
	assert.Equal(t, map[string]string{"enabled": "true"}, parsed.Spec.Selector.MatchLabels)
	assert.Equal(t, []metav1.LabelSelectorRequirement{
		{Key: "env", Operator: "In", Values: []string{"prod", "1.10", "true"}},
		{Key: "legacy", Operator: "DoesNotExist"},
	}, parsed.Spec.Selector.MatchExpressions)

	require.NotNil(t, parsed.Spec.ResourceSelector)
	require.NotNil(t, parsed.Spec.ResourceSelector.LabelSelector)
	assert.Equal(t, map[string]string{"tier": "1.10"}, parsed.Spec.ResourceSelector.LabelSelector.MatchLabels)
	assert.Equal(t, []metav1.LabelSelectorRequirement{
		{Key: "app", Operator: "In", Values: []string{"api", "worker"}},
	}, parsed.Spec.ResourceSelector.LabelSelector.MatchExpressions)

	require.Len(t, parsed.Spec.Match, 1)
	assert.Equal(t, "true", parsed.Spec.Match[0].Value)

	require.NotNil(t, parsed.Spec.Listener)
	assert.Equal(t, map[string][]string{"1.10": {"1.10", "yes"}}, parsed.Spec.Listener.Match)
	assert.Equal(t, map[string][]string{"on": {"yes"}}, parsed.Spec.Listener.Not)
	assert.Equal(t, []string{"1.10", "yes"}, parsed.Spec.Listener.Replicate)

	require.NotNil(t, parsed.Spec.ConditionSpec)
	require.Len(t, parsed.Spec.ConditionSpec.Conditions, 2)
	require.NotNil(t, parsed.Spec.ConditionSpec.Conditions[0].Status)
	assert.Equal(t, testtriggersv1.TestTriggerConditionStatuses("True"), *parsed.Spec.ConditionSpec.Conditions[0].Status)
	assert.Equal(t, "1.10", parsed.Spec.ConditionSpec.Conditions[0].Reason)
	assert.Nil(t, parsed.Spec.ConditionSpec.Conditions[1].Status)

	require.NotNil(t, parsed.Spec.ProbeSpec)
	require.Len(t, parsed.Spec.ProbeSpec.Probes, 1)
	assert.Equal(t, map[string]string{"X-Version": "1.10"}, parsed.Spec.ProbeSpec.Probes[0].Headers)

	require.NotNil(t, parsed.Spec.ActionParameters)
	assert.Equal(t, map[string]string{"on": "true", "yes": "1.10", "1.10": "v1"}, parsed.Spec.ActionParameters.Config)
	assert.Equal(t, map[string]string{"on": "1", "yes": "2", "release": "1.10"}, parsed.Spec.ActionParameters.Tags)
	require.NotNil(t, parsed.Spec.ActionParameters.Target)
	assert.Equal(t, map[string][]string{"1.10": {"1.10", "yes"}}, parsed.Spec.ActionParameters.Target.Match)
	assert.Equal(t, map[string][]string{"on": {"yes"}}, parsed.Spec.ActionParameters.Target.Not)
	assert.Equal(t, []string{"1.10", "yes"}, parsed.Spec.ActionParameters.Target.Replicate)

	require.NotNil(t, parsed.Spec.TestSelector)
	require.NotNil(t, parsed.Spec.TestSelector.LabelSelector)
	assert.Equal(t, map[string]string{"suite": "true"}, parsed.Spec.TestSelector.LabelSelector.MatchLabels)
	assert.Equal(t, []metav1.LabelSelectorRequirement{
		{Key: "kind", Operator: "In", Values: []string{"smoke", "e2e"}},
	}, parsed.Spec.TestSelector.LabelSelector.MatchExpressions)
}
