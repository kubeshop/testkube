package kubernetesworker

import (
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/executiondata"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/controller"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
)

// progressState is how far the execution got.
type progressState struct {
	step       string
	status     testkube.TestWorkflowStatus
	stepStatus testkube.TestWorkflowStepStatus
}

// podState is what the status notifications tell about the pod.
type podState struct {
	nodeName string
	ip       string
	ready    bool
}

// statusReader turns the notifications of a watch into status notifications. It keeps the last state, so
// only a change gives a status notification.
type statusReader struct {
	ctrl      controller.Controller
	signature []testkube.TestWorkflowSignature
	// outputs forwards the outputs instructions of the steps.
	outputs  bool
	progress progressState
	pod      podState
}

func newStatusReader(ctrl controller.Controller, signature []testkube.TestWorkflowSignature, outputs bool) *statusReader {
	return &statusReader{
		ctrl:      ctrl,
		signature: signature,
		outputs:   outputs,
		progress: progressState{
			status:     testkube.QUEUED_TestWorkflowStatus,
			stepStatus: testkube.QUEUED_TestWorkflowStepStatus,
		},
	}
}

// next returns the status notification for n, or nil when nothing changed.
func (r *statusReader) next(n controller.Notification) *executionworkertypes.StatusNotification {
	// Forward the outputs of the steps, so a parallel step can read what its workers published
	if r.outputs && n.Output != nil && n.Output.Name == executiondata.OutputsInstructionName {
		return &executionworkertypes.StatusNotification{Output: controller.InstructionToInternal(n.Output)}
	}

	pod, progress := r.readPod(), r.readProgress(n.Result)
	progressChanged := progress != r.progress
	if !progressChanged && pod == r.pod {
		return nil
	}
	r.pod, r.progress = pod, progress

	notification := &executionworkertypes.StatusNotification{
		Ref:      progress.step,
		NodeName: pod.nodeName,
		PodIp:    pod.ip,
		Ready:    pod.ready,
	}
	// A change of the pod alone carries no result
	if progressChanged {
		notification.Result = n.Result
	}
	return notification
}

func (r *statusReader) readPod() podState {
	nodeName, _ := r.ctrl.NodeName()
	ip, _ := r.ctrl.PodIP()
	ready, _ := r.ctrl.ContainersReady()
	return podState{nodeName: nodeName, ip: ip, ready: ready}
}

// readProgress returns the progress that result shows, or the last one when there is no result.
func (r *statusReader) readProgress(result *testkube.TestWorkflowResult) progressState {
	if result == nil {
		return r.progress
	}
	step := result.Current(r.signature)
	stepResult := result.Initialization
	if step != "" {
		stepResult = common.Ptr(result.Steps[step])
	}
	return progressState{
		step:       step,
		status:     common.ResolvePtr(result.Status, testkube.QUEUED_TestWorkflowStatus),
		stepStatus: common.ResolvePtr(stepResult.Status, testkube.QUEUED_TestWorkflowStepStatus),
	}
}
