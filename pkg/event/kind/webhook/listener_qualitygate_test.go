package webhook

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	v1 "github.com/kubeshop/testkube/internal/app/api/metrics"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	cloudwebhook "github.com/kubeshop/testkube/pkg/cloud/data/webhook"
)

func qualityGateBlockedEvent() testkube.Event {
	return testkube.Event{
		Id:         "snapshot-2",
		GroupId:    "env-1",
		Type_:      testkube.EventTypePtr(testkube.BECOME_QUALITYGATE_BLOCKED_EventType),
		Resource:   new(testkube.QUALITYGATEEVALUATION_EventResource),
		ResourceId: "evaluation-1",
		QualityGateVerdictChange: &testkube.QualityGateVerdictChange{
			GateId:          "gate-1",
			GateName:        "release",
			EvaluationId:    "evaluation-1",
			SnapshotId:      "snapshot-2",
			Subject:         map[string]string{"release": "1.4"},
			PreviousVerdict: "pending",
			Verdict:         "blocked",
			BlockingChecks:  []string{"e2e"},
		},
	}
}

func TestWebhookListener_QualityGateVerdictChange(t *testing.T) {
	blocked := []testkube.EventType{testkube.BECOME_QUALITYGATE_BLOCKED_EventType}

	t.Run("matches only its verdict and selector", func(t *testing.T) {
		event := qualityGateBlockedEvent()
		cases := []struct {
			name     string
			selector string
			events   []testkube.EventType
			match    bool
		}{
			{name: "subscribed verdict", events: blocked, match: true},
			{name: "other verdict", events: []testkube.EventType{testkube.BECOME_QUALITYGATE_PASSED_EventType}, match: false},
			{name: "gate selector", selector: "qualitygate=release", events: blocked, match: true},
			{name: "subject selector", selector: "release=1.4", events: blocked, match: true},
			{name: "other gate", selector: "qualitygate=staging", events: blocked, match: false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				l := NewWebhookListener("l1", "http://localhost", tc.selector, tc.events, "", "", nil, false, nil, nil, ListenerWithEnvID("env-1"))
				assert.Equal(t, tc.match, l.Match(event))
			})
		}
	})

	t.Run("sends the change in the default payload", func(t *testing.T) {
		var received testkube.Event
		svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&received))
		}))
		defer svr.Close()

		mockCtrl := gomock.NewController(t)
		repo := cloudwebhook.NewMockWebhookRepository(mockCtrl)
		repo.EXPECT().CollectExecutionResult(gomock.Any(), gomock.Any(), "l1", "", http.StatusOK).Times(1)
		l := NewWebhookListener("l1", svr.URL, "", blocked, "", "", nil, false, nil, nil,
			listenerWithMetrics(v1.NewMetrics()), listenerWithWebhookResultsRepository(repo))

		r := l.Notify(qualityGateBlockedEvent())

		assert.Equal(t, "", r.Error())
		require.NotNil(t, received.QualityGateVerdictChange)
		assert.Equal(t, "blocked", received.QualityGateVerdictChange.Verdict)
		assert.Equal(t, "pending", received.QualityGateVerdictChange.PreviousVerdict)
		assert.Nil(t, received.TestWorkflowExecution)
	})

	t.Run("renders the gate in a payload template", func(t *testing.T) {
		var body string
		svr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			data, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			body = string(data)
		}))
		defer svr.Close()

		template := `{{ .QualityGateVerdictChange.GateName }} {{ .QualityGateVerdictChange.PreviousVerdict }}->{{ .QualityGateVerdictChange.Verdict }} {{ .QualityGateURL }}`
		l := NewWebhookListener("l1", svr.URL, "", blocked, "", template, nil, false, nil, nil,
			listenerWithMetrics(v1.NewMetrics()),
			ListenerWithDashboardURI("https://app.testkube.io"), ListenerWithOrgID("org-1"), ListenerWithEnvID("env-1"))

		r := l.Notify(qualityGateBlockedEvent())

		assert.Equal(t, "", r.Error())
		assert.Equal(t, "release pending->blocked https://app.testkube.io/organization/org-1/environment/env-1/dashboard/quality-gates/gate-1", body)
	})
}
