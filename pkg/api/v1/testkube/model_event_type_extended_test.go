package testkube

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAllEventTypes_IncludesQualityGateVerdictChanges(t *testing.T) {
	want := []EventType{
		BECOME_QUALITYGATE_PASSED_EventType,
		BECOME_QUALITYGATE_BLOCKED_EventType,
		BECOME_QUALITYGATE_PENDING_EventType,
		BECOME_QUALITYGATE_HELD_EventType,
	}

	for _, eventType := range want {
		assert.Contains(t, AllEventTypes, eventType)
		assert.False(t, eventType.IsBecome(), "%s is decided by the Control Plane, not by execution history", eventType)
	}

	blocked := BECOME_QUALITYGATE_BLOCKED_EventType
	event := Event{
		Type_: &blocked,
		QualityGateVerdictChange: &QualityGateVerdictChange{
			GateName: "release",
		},
	}
	types, valid := event.Valid("", "", AllEventTypes)
	require.True(t, valid)
	assert.Equal(t, []EventType{blocked}, types)
}

func TestEventType_IsBecome(t *testing.T) {
	t.Run("should return true for become events", func(t *testing.T) {
		events := map[EventType]bool{
			START_TESTWORKFLOW_EventType:     false,
			BECOME_TESTWORKFLOW_UP_EventType: true,
		}

		for eventType, expected := range events {
			// given
			e := Event{Type_: &eventType}

			// when
			become := e.Type_.IsBecome()

			// then
			assert.Equal(t, expected, become)
		}
	})
}

func TestEventType_MapBecomeToRegular(t *testing.T) {
	t.Run("should return event types for become events", func(t *testing.T) {
		events := map[EventType][]EventType{
			START_TESTWORKFLOW_EventType:     nil,
			BECOME_TESTWORKFLOW_UP_EventType: {END_TESTWORKFLOW_SUCCESS_EventType},
		}

		for eventType, expected := range events {
			// given
			e := Event{Type_: &eventType}

			// when
			types := e.Type_.MapBecomeToRegular()

			// then
			assert.Equal(t, expected, types)
		}
	})
}

func TestEventType_IsBecomeTestWorkflowExecutionStatus(t *testing.T) {
	t.Run("should return true for become test workflow execution status", func(t *testing.T) {
		events := []struct {
			eventType EventType
			status    TestWorkflowStatus
			result    bool
		}{
			{
				eventType: BECOME_TESTWORKFLOW_UP_EventType,
				status:    FAILED_TestWorkflowStatus,
				result:    true,
			},
			{
				eventType: END_TESTWORKFLOW_SUCCESS_EventType,
				status:    FAILED_TestWorkflowStatus,
				result:    false,
			},
			{
				eventType: BECOME_TESTWORKFLOW_UP_EventType,
				status:    PASSED_TestWorkflowStatus,
				result:    false,
			},
		}

		for _, expected := range events {
			// given
			e := Event{Type_: &expected.eventType}

			// when
			become := e.Type_.IsBecomeTestWorkflowExecutionStatus(expected.status)

			// then
			assert.Equal(t, expected.result, become)
		}
	})
}
