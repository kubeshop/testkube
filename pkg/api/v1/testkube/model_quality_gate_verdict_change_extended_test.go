package testkube

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestQualityGateVerdictEventType(t *testing.T) {
	cases := map[string]EventType{
		"passed":  BECOME_QUALITYGATE_PASSED_EventType,
		"blocked": BECOME_QUALITYGATE_BLOCKED_EventType,
		"pending": BECOME_QUALITYGATE_PENDING_EventType,
		"held":    BECOME_QUALITYGATE_HELD_EventType,
	}
	for verdict, want := range cases {
		got, ok := QualityGateVerdictEventType(verdict)
		assert.True(t, ok, verdict)
		assert.Equal(t, want, got, verdict)
		assert.True(t, got.IsQualityGateVerdict(), verdict)
		assert.False(t, got.IsBecome(), "%s is decided by the Control Plane, not by execution history", verdict)
	}

	for _, verdict := range []string{"", "failed", "Passed"} {
		_, ok := QualityGateVerdictEventType(verdict)
		assert.False(t, ok, verdict)
	}
	assert.False(t, BECOME_TESTWORKFLOW_FAILED_EventType.IsQualityGateVerdict())
}

func TestQualityGateVerdictChange_Labels(t *testing.T) {
	change := &QualityGateVerdictChange{
		GateName: "release",
		Tags:     map[string]string{"team": "core", "release": "from-tag"},
		Subject:  map[string]string{"release": "1.4", QualityGateSelectorLabel: "spoofed"},
	}

	assert.Equal(t, map[string]string{
		"team":                   "core",
		"release":                "1.4",
		QualityGateSelectorLabel: "release",
	}, change.Labels())

	var none *QualityGateVerdictChange
	assert.Nil(t, none.Labels())
}

func TestEvent_Valid_QualityGateVerdictChange(t *testing.T) {
	blocked := BECOME_QUALITYGATE_BLOCKED_EventType
	event := Event{
		Type_: &blocked,
		QualityGateVerdictChange: &QualityGateVerdictChange{
			GateName: "release",
			Tags:     map[string]string{"team": "core", "release": "from-tag"},
			Subject:  map[string]string{"release": "1.4"},
		},
	}

	cases := []struct {
		name     string
		selector string
		types    []EventType
		valid    bool
	}{
		{name: "no selector", types: []EventType{blocked}, valid: true},
		{name: "other verdict", types: []EventType{BECOME_QUALITYGATE_PASSED_EventType}, valid: false},
		{name: "execution event type", types: []EventType{END_TESTWORKFLOW_FAILED_EventType}, valid: false},
		{name: "gate name", selector: "qualitygate=release", types: []EventType{blocked}, valid: true},
		{name: "other gate", selector: "qualitygate=staging", types: []EventType{blocked}, valid: false},
		{name: "subject value", selector: "release=1.4", types: []EventType{blocked}, valid: true},
		{name: "where tag", selector: "team=core", types: []EventType{blocked}, valid: true},
		{name: "subject wins over tag", selector: "release=from-tag", types: []EventType{blocked}, valid: false},
		{name: "absent key", selector: "env=prod", types: []EventType{blocked}, valid: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, valid := event.Valid("", tc.selector, tc.types)
			assert.Equal(t, tc.valid, valid)
		})
	}
}
