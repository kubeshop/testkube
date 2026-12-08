package triggers

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	testtriggersv1 "github.com/kubeshop/testkube/api/testtriggers/v1"
	"github.com/kubeshop/testkube/internal/app/api/metrics"
	"github.com/kubeshop/testkube/pkg/log"
	"github.com/kubeshop/testkube/pkg/maintenance"
)

func TestService_match_maintenance(t *testing.T) {
	event := &watcherEvent{
		resource:  "pod",
		name:      "test-pod",
		Namespace: "testkube",
		eventType: "modified",
	}
	trigger := &testtriggersv1.TestTrigger{
		ObjectMeta: metav1.ObjectMeta{Namespace: "testkube", Name: "pod-trigger"},
		Spec: testtriggersv1.TestTriggerSpec{
			Resource:          "pod",
			ResourceSelector:  testtriggersv1.TestTriggerSelector{Name: "test-pod"},
			Event:             "modified",
			Action:            "run",
			Execution:         "testworkflow",
			ConcurrencyPolicy: "allow",
			TestSelector:      testtriggersv1.TestTriggerSelector{Name: "some-test"},
		},
	}
	key := newStatusKey(triggerSourceV1, trigger.Namespace, trigger.Name)

	cases := []struct {
		mode      maintenance.Mode
		wantFired int
	}{
		{mode: maintenance.None, wantFired: 1},
		{mode: maintenance.Cordon, wantFired: 0},
		{mode: maintenance.ReadOnly, wantFired: 0},
	}
	for _, c := range cases {
		t.Run(c.mode.String(), func(t *testing.T) {
			fired := 0
			s := &Service{
				triggerExecutor: func(context.Context, *watcherEvent, *internalTrigger) error {
					fired++
					return nil
				},
				triggerStatus: map[statusKey]*triggerStatus{key: {trigger: convertV1ToInternal(trigger)}},
				logger:        log.DefaultLogger,
				metrics:       metrics.NewMetrics(),
			}
			WithMaintenance(maintenance.Static(c.mode))(s)

			require.NoError(t, s.match(context.Background(), event))
			assert.Equal(t, c.wantFired, fired)
		})
	}
}

// switchingMode is a maintenance.State the test changes.
type switchingMode struct{ mode atomic.Int32 }

func (m *switchingMode) Mode() maintenance.Mode { return maintenance.Mode(m.mode.Load()) }

// Requirement: an event received during maintenance is dropped, even when the maintenance ends
// while the trigger waits for the resource's conditions.
func TestService_match_maintenanceDropsBeforeTheConditionWait(t *testing.T) {
	trueStatus := testtriggersv1.TRUE_TestTriggerConditionStatuses
	state := &switchingMode{}
	state.mode.Store(int32(maintenance.Cordon))
	conditionChecks := 0
	event := &watcherEvent{
		resource:  "pod",
		name:      "test-pod",
		Namespace: "testkube",
		eventType: "modified",
		conditionsGetter: func() ([]testtriggersv1.TestTriggerCondition, error) {
			conditionChecks++
			// The maintenance ends while the trigger waits.
			state.mode.Store(int32(maintenance.None))
			return []testtriggersv1.TestTriggerCondition{{Type_: "Ready", Status: &trueStatus}}, nil
		},
	}
	trigger := &testtriggersv1.TestTrigger{
		ObjectMeta: metav1.ObjectMeta{Namespace: "testkube", Name: "pod-trigger"},
		Spec: testtriggersv1.TestTriggerSpec{
			Resource:          "pod",
			ResourceSelector:  testtriggersv1.TestTriggerSelector{Name: "test-pod"},
			Event:             "modified",
			Action:            "run",
			Execution:         "testworkflow",
			ConcurrencyPolicy: "allow",
			TestSelector:      testtriggersv1.TestTriggerSelector{Name: "some-test"},
			ConditionSpec: &testtriggersv1.TestTriggerConditionSpec{
				Conditions: []testtriggersv1.TestTriggerCondition{{Type_: "Ready", Status: &trueStatus}},
			},
		},
	}
	key := newStatusKey(triggerSourceV1, trigger.Namespace, trigger.Name)
	fired := 0
	s := &Service{
		triggerExecutor: func(context.Context, *watcherEvent, *internalTrigger) error {
			fired++
			return nil
		},
		triggerStatus:                 map[statusKey]*triggerStatus{key: {trigger: convertV1ToInternal(trigger)}},
		logger:                        log.DefaultLogger,
		metrics:                       metrics.NewMetrics(),
		defaultConditionsCheckTimeout: time.Second,
		defaultConditionsCheckBackoff: time.Millisecond,
	}
	WithMaintenance(state)(s)

	require.NoError(t, s.match(context.Background(), event))
	assert.Zero(t, conditionChecks, "the trigger does not wait for conditions during maintenance")
	assert.Zero(t, fired, "an event received during maintenance does not fire later")
}

// A content trigger with the Replace policy aborts the running executions before it fires. Cordon
// leaves running executions alone, so the maintenance check must come first.
func TestService_fireContentTrigger_maintenanceSkipsBeforeReplace(t *testing.T) {
	trigger := &internalTrigger{Namespace: "testkube", Name: "git-trigger", ConcurrencyPolicy: concurrencyPolicyReplace}
	status := &triggerStatus{trigger: trigger}
	status.addTestWorkflowExecutionID("exec-1")
	fired := false
	s := &Service{
		triggerExecutor: func(context.Context, *watcherEvent, *internalTrigger) error {
			fired = true
			return nil
		},
		logger:  log.DefaultLogger,
		metrics: metrics.NewMetrics(),
	}
	WithMaintenance(maintenance.Static(maintenance.Cordon))(s)

	require.NoError(t, s.fireContentTrigger(context.Background(), &watcherEvent{}, trigger, status))
	assert.False(t, fired)
	assert.True(t, status.hasActiveTests(), "the running execution is not aborted")
}
