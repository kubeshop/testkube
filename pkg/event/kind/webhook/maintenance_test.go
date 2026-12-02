package webhook

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/maintenance"
)

func TestWebhookListener_MatchMaintenance(t *testing.T) {
	eventType := testkube.END_TESTWORKFLOW_SUCCESS_EventType
	event := testkube.Event{
		Type_:                 &eventType,
		TestWorkflowExecution: &testkube.TestWorkflowExecution{Id: executionID},
	}
	cases := []struct {
		state maintenance.State
		want  bool
	}{
		{state: nil, want: true},
		{state: maintenance.Static(maintenance.None), want: true},
		{state: maintenance.Static(maintenance.Drain), want: false},
		{state: maintenance.Static(maintenance.ReadOnly), want: false},
	}
	for _, c := range cases {
		t.Run(maintenance.Current(c.state).String(), func(t *testing.T) {
			l := NewWebhookListener("l1", "http://localhost", "", []testkube.EventType{eventType}, "", "", nil, false, nil, nil,
				ListenerWithMaintenance(c.state))
			assert.Equal(t, c.want, l.Match(event))
		})
	}
}
