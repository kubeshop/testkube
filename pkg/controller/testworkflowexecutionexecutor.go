package controller

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	testkubev1 "github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/cloud"
	"github.com/kubeshop/testkube/pkg/maintenance"
	"github.com/kubeshop/testkube/pkg/mapper/testworkflows"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowexecutor"
)

// maintenanceRequeueInterval is how long the controller waits before asking again to schedule an
// execution that a maintenance mode refused. The agent reads the mode about as often
// (MAINTENANCE_POLL_INTERVAL), so a shorter wait would only repeat the refusal.
const maintenanceRequeueInterval = 30 * time.Second

type TestWorkflowExecutor interface {
	Execute(ctx context.Context, request *cloud.ScheduleRequest) ([]testkubev1.TestWorkflowExecution, error)
}

func NewTestWorkflowExecutionExecutorController(mgr ctrl.Manager, exec TestWorkflowExecutor, namespace string) error {
	if err := ctrl.NewControllerManagedBy(mgr).
		For(&testworkflowsv1.TestWorkflowExecution{}).
		WithEventFilter(predicate.And(predicate.GenerationChangedPredicate{}, inNamespace(namespace))).
		Complete(testWorkflowExecutionExecutor(mgr.GetClient(), mgr.GetEventRecorder("testworkflowexecution-controller"), exec)); err != nil {
		return fmt.Errorf("create new controller for TestWorkflowExecution: %w", err)
	}
	return nil
}

// inNamespace keeps the events of objects in namespace. The agent runs executions only in its own
// namespace. The API server scopes the TestWorkflowExecution cache to it, and this filter guards a
// manager whose cache spans more namespaces.
func inNamespace(namespace string) predicate.Predicate {
	return predicate.NewPredicateFuncs(func(obj client.Object) bool {
		return obj.GetNamespace() == namespace
	})
}

func testWorkflowExecutionExecutor(client client.Client, recorder events.EventRecorder, exec TestWorkflowExecutor) reconcile.Reconciler {
	return reconcile.Func(func(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
		// Get and validate the TestWorkflowExecution.
		var twe testworkflowsv1.TestWorkflowExecution
		err := client.Get(ctx, req.NamespacedName, &twe)
		switch {
		case errors.IsNotFound(err):
			return ctrl.Result{}, nil
		case err != nil:
			return ctrl.Result{}, err
		case twe.Spec.TestWorkflow == nil:
			return ctrl.Result{}, nil
		case twe.Generation == twe.Status.Generation:
			return ctrl.Result{}, nil
		case twe.Spec.ExecutionRequest == nil:
			twe.Spec.ExecutionRequest = &testworkflowsv1.TestWorkflowExecutionRequest{}
		}

		// Wrangle the Kubernetes type into the internal representation used by the executor.
		interface_ := testkubev1.API_TestWorkflowRunningContextInterfaceType
		actor := testkubev1.TESTWORKFLOWEXECUTION_TestWorkflowRunningContextActorType
		runningContext := &testkubev1.TestWorkflowRunningContext{
			Interface_: &testkubev1.TestWorkflowRunningContextInterface{
				Type_: &interface_,
			},
			Actor: &testkubev1.TestWorkflowRunningContextActor{
				Name:  twe.Name,
				Type_: &actor,
			},
		}
		rc, user := testworkflowexecutor.GetNewRunningContext(runningContext, nil)

		scheduleExecution := cloud.ScheduleExecution{ExecutionName: twe.Spec.ExecutionRequest.Name}
		if twe.Spec.ExecutionRequest.Target != nil {
			target := &cloud.ExecutionTarget{
				Replicate:       twe.Spec.ExecutionRequest.Target.Replicate,
				SchedulerPolicy: string(twe.Spec.ExecutionRequest.Target.SchedulerPolicy),
			}
			if twe.Spec.ExecutionRequest.Target.Match != nil {
				target.Match = make(map[string]*cloud.ExecutionTargetLabels)
				for k, v := range twe.Spec.ExecutionRequest.Target.Match {
					target.Match[k] = &cloud.ExecutionTargetLabels{Labels: v}
				}
			}
			if twe.Spec.ExecutionRequest.Target.Not != nil {
				target.Not = make(map[string]*cloud.ExecutionTargetLabels)
				for k, v := range twe.Spec.ExecutionRequest.Target.Not {
					target.Not[k] = &cloud.ExecutionTargetLabels{Labels: v}
				}
			}
			scheduleExecution.Targets = []*cloud.ExecutionTarget{target}
		}
		scheduleExecution.Selector = &cloud.ScheduleResourceSelector{Name: twe.Spec.TestWorkflow.Name}
		scheduleExecution.Config = testworkflows.MapConfigValueKubeToAPI(twe.Spec.ExecutionRequest.Config)

		_, err = exec.Execute(ctx, &cloud.ScheduleRequest{
			Executions:           []*cloud.ScheduleExecution{&scheduleExecution},
			DisableWebhooks:      twe.Spec.ExecutionRequest.DisableWebhooks,
			Tags:                 twe.Spec.ExecutionRequest.Tags,
			RunningContext:       rc,
			KubernetesObjectName: twe.Spec.ExecutionRequest.TestWorkflowExecutionName,
			User:                 user,
		})

		if maintenance.IsError(err) {
			// Refused only until the maintenance ends: keep the generation open and ask again,
			// so the execution starts afterwards instead of being dropped for good.
			recorder.Eventf(&twe, nil, corev1.EventTypeNormal, "WaitingForMaintenance", "ScheduleExecution", "%s", err.Error())
			return ctrl.Result{RequeueAfter: maintenanceRequeueInterval}, nil
		}
		if err != nil {
			execErr := fmt.Errorf("executing test workflow from execution %q: %w", twe.Name, err)
			// Update the status with the error and set Generation to prevent infinite retries.
			var statusTWE testworkflowsv1.TestWorkflowExecution
			if getErr := client.Get(ctx, req.NamespacedName, &statusTWE); getErr != nil {
				return ctrl.Result{}, fmt.Errorf("getting fresh execution %q for error status update: %w (original error: %w)", twe.Name, getErr, execErr)
			}
			statusTWE.Status.Generation = twe.Generation
			statusTWE.Status.Error = err.Error()
			if updateErr := client.Status().Update(ctx, &statusTWE); updateErr != nil {
				return ctrl.Result{}, fmt.Errorf("updating error status for execution %q: %w (original error: %w)", twe.Name, updateErr, execErr)
			}
			recorder.Eventf(&statusTWE, nil, corev1.EventTypeWarning, "ExecutionNotScheduled", "ScheduleExecution", "%s", err.Error())
			return ctrl.Result{}, nil
		}

		// Update the status generation to prevent re-execution on operator restart.
		var statusTWE testworkflowsv1.TestWorkflowExecution
		if err := client.Get(ctx, req.NamespacedName, &statusTWE); err != nil {
			return ctrl.Result{}, fmt.Errorf("getting fresh execution %q for status update: %w", twe.Name, err)
		}
		statusTWE.Status.Generation = twe.Generation
		statusTWE.Status.Error = ""
		if err := client.Status().Update(ctx, &statusTWE); err != nil {
			return ctrl.Result{}, fmt.Errorf("updating status generation for execution %q: %w", twe.Name, err)
		}

		recorder.Eventf(&statusTWE, nil, corev1.EventTypeNormal, "ExecutionScheduled", "ScheduleExecution", "Scheduled test workflow %q", twe.Spec.TestWorkflow.Name)

		log := ctrl.LoggerFrom(ctx)
		log.Info("executed test workflow", "name", twe.Spec.TestWorkflow.Name)

		return ctrl.Result{}, nil
	})
}
