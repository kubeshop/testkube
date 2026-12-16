package kubernetesworker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/cmd/testworkflow-init/instructions"
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/executiondata"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/controller"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/registry"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/stage"
)

const statusTestTimeout = 5 * time.Second

// statusController is a controller with a pod state and a watch that the test drives.
type statusController struct {
	controller.Controller
	ch chan controller.ChannelMessage[controller.Notification]

	mu       sync.Mutex
	nodeName string
	podIp    string
	ready    bool
}

func (c *statusController) Watch(context.Context, bool, bool) <-chan controller.ChannelMessage[controller.Notification] {
	return c.ch
}

func (c *statusController) Signature() []stage.Signature { return nil }

func (c *statusController) NodeName() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.nodeName, nil
}

func (c *statusController) PodIP() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.podIp, nil
}

func (c *statusController) ContainersReady() (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ready, nil
}

func (c *statusController) setPod(nodeName, podIp string, ready bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nodeName, c.podIp, c.ready = nodeName, podIp, ready
}

func (c *statusController) send(value controller.Notification) {
	c.ch <- controller.ChannelMessage[controller.Notification]{Value: value}
}

type statusRegistry struct {
	registry.ControllersRegistry
	ctrl     controller.Controller
	err      error
	recycled chan struct{}
}

func (r *statusRegistry) Connect(context.Context, string, executionworkertypes.Hints) (controller.Controller, func(), error) {
	return r.ctrl, func() { close(r.recycled) }, r.err
}

func newStatusWorker() (*worker, *statusController, *statusRegistry) {
	// The buffer lets a test send a message that gives no notification and go on.
	ctrl := &statusController{ch: make(chan controller.ChannelMessage[controller.Notification], 10)}
	reg := &statusRegistry{ctrl: ctrl, recycled: make(chan struct{})}
	return &worker{registry: reg}, ctrl, reg
}

func nextStatus(t *testing.T, watcher executionworkertypes.StatusNotificationsWatcher) executionworkertypes.StatusNotification {
	t.Helper()
	select {
	case v, ok := <-watcher.Channel():
		require.True(t, ok, "the watcher closed before the expected notification")
		return v
	case <-time.After(statusTestTimeout):
		require.Fail(t, "no notification")
	}
	return executionworkertypes.StatusNotification{}
}

func requireStatusEnd(t *testing.T, watcher executionworkertypes.StatusNotificationsWatcher, reg *statusRegistry) {
	t.Helper()
	select {
	case v, ok := <-watcher.Channel():
		require.False(t, ok, "unexpected notification: %+v", v)
	case <-time.After(statusTestTimeout):
		require.Fail(t, "the watcher did not close")
	}
	select {
	case <-reg.recycled:
	case <-time.After(statusTestTimeout):
		require.Fail(t, "the controller was not recycled")
	}
}

func statusResult(status testkube.TestWorkflowStatus, initialization testkube.TestWorkflowStepStatus) *testkube.TestWorkflowResult {
	return &testkube.TestWorkflowResult{
		Status:         common.Ptr(status),
		Initialization: &testkube.TestWorkflowStepResult{Status: common.Ptr(initialization)},
	}
}

func TestWorker_StatusNotifications(t *testing.T) {
	w, ctrl, reg := newStatusWorker()
	watcher := w.StatusNotifications(context.Background(), "id", executionworkertypes.StatusNotificationsOptions{})
	require.NoError(t, watcher.Err())

	// Nothing differs from the initial state, so there is no notification for this message.
	ctrl.send(controller.Notification{Log: "line"})

	queued := statusResult(testkube.QUEUED_TestWorkflowStatus, testkube.RUNNING_TestWorkflowStepStatus)
	ctrl.send(controller.Notification{Result: queued})
	assert.Equal(t, executionworkertypes.StatusNotification{Result: queued}, nextStatus(t, watcher), "a changed step status carries the result")

	// A change of the pod alone carries no result, also when the message has one.
	ctrl.setPod("node-1", "10.0.0.1", false)
	ctrl.send(controller.Notification{Result: queued})
	assert.Equal(t, executionworkertypes.StatusNotification{NodeName: "node-1", PodIp: "10.0.0.1"}, nextStatus(t, watcher))

	ctrl.setPod("node-1", "10.0.0.1", true)
	ctrl.send(controller.Notification{Log: "line"})
	assert.Equal(t, executionworkertypes.StatusNotification{NodeName: "node-1", PodIp: "10.0.0.1", Ready: true}, nextStatus(t, watcher))

	// The same state again gives nothing, and neither do outputs that the caller did not ask for.
	ctrl.send(controller.Notification{Result: queued})
	ctrl.send(controller.Notification{Output: &instructions.Instruction{Name: executiondata.OutputsInstructionName}})

	passed := statusResult(testkube.PASSED_TestWorkflowStatus, testkube.PASSED_TestWorkflowStepStatus)
	ctrl.send(controller.Notification{Result: passed})
	assert.Equal(t, executionworkertypes.StatusNotification{NodeName: "node-1", PodIp: "10.0.0.1", Ready: true, Result: passed}, nextStatus(t, watcher))

	close(ctrl.ch)
	requireStatusEnd(t, watcher, reg)
	assert.NoError(t, watcher.Err())
}

func TestWorker_StatusNotifications_Outputs(t *testing.T) {
	w, ctrl, reg := newStatusWorker()
	watcher := w.StatusNotifications(context.Background(), "id", executionworkertypes.StatusNotificationsOptions{Outputs: true})

	ctrl.send(controller.Notification{Output: &instructions.Instruction{Ref: "step", Name: "other"}})
	ctrl.send(controller.Notification{Output: &instructions.Instruction{
		Ref: "step", Name: executiondata.OutputsInstructionName, Value: map[string]any{"duration": "12"},
	}})
	assert.Equal(t, executionworkertypes.StatusNotification{Output: &testkube.TestWorkflowOutput{
		Ref: "step", Name: executiondata.OutputsInstructionName, Value: map[string]any{"duration": "12"},
	}}, nextStatus(t, watcher))

	close(ctrl.ch)
	requireStatusEnd(t, watcher, reg)
}

func TestWorker_StatusNotifications_Errors(t *testing.T) {
	t.Run("a watch error ends the notifications", func(t *testing.T) {
		w, ctrl, reg := newStatusWorker()
		watcher := w.StatusNotifications(context.Background(), "id", executionworkertypes.StatusNotificationsOptions{})
		watchErr := errors.New("watch failed")
		ctrl.ch <- controller.ChannelMessage[controller.Notification]{Error: watchErr}
		requireStatusEnd(t, watcher, reg)
		assert.ErrorIs(t, watcher.Err(), watchErr)
	})

	t.Run("a job timeout is a resource that is not found", func(t *testing.T) {
		w, _, reg := newStatusWorker()
		reg.err = controller.ErrJobTimeout
		watcher := w.StatusNotifications(context.Background(), "id", executionworkertypes.StatusNotificationsOptions{})
		assert.ErrorIs(t, watcher.Err(), registry.ErrResourceNotFound)
	})

	t.Run("a reader that stops does not block the cleanup", func(t *testing.T) {
		w, ctrl, reg := newStatusWorker()
		ctx, cancel := context.WithCancel(context.Background())
		w.StatusNotifications(ctx, "id", executionworkertypes.StatusNotificationsOptions{})
		ctrl.send(controller.Notification{Result: statusResult(testkube.RUNNING_TestWorkflowStatus, testkube.RUNNING_TestWorkflowStepStatus)})
		cancel()
		select {
		case <-reg.recycled:
		case <-time.After(statusTestTimeout):
			require.Fail(t, "the controller was not recycled")
		}
	})
}

func TestStatusReader_ReadsTheCurrentStep(t *testing.T) {
	reader := newStatusReader(&statusController{}, []testkube.TestWorkflowSignature{{Ref: "one"}, {Ref: "two"}}, false)
	result := func(current string) *testkube.TestWorkflowResult {
		return &testkube.TestWorkflowResult{
			Status:         common.Ptr(testkube.RUNNING_TestWorkflowStatus),
			Initialization: &testkube.TestWorkflowStepResult{FinishedAt: time.Now()},
			Steps: map[string]testkube.TestWorkflowStepResult{
				current: {QueuedAt: time.Now(), Status: common.Ptr(testkube.RUNNING_TestWorkflowStepStatus)},
			},
		}
	}

	for _, step := range []string{"one", "two"} {
		n := reader.next(controller.Notification{Result: result(step)})
		require.NotNil(t, n)
		assert.Equal(t, step, n.Ref)
	}
	assert.Nil(t, reader.next(controller.Notification{Result: result("two")}))
}
