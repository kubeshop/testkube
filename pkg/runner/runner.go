package runner

import (
	"context"
	errors2 "errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/pkg/errors"
	"golang.org/x/sync/singleflight"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	"github.com/kubeshop/testkube/cmd/tcl/testworkflow-toolkit/commands"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/artifacts"
	"github.com/kubeshop/testkube/internal/app/api/metrics"
	"github.com/kubeshop/testkube/internal/config"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/controlplaneclient"
	"github.com/kubeshop/testkube/pkg/event"
	"github.com/kubeshop/testkube/pkg/expressions"
	"github.com/kubeshop/testkube/pkg/log"
	configRepo "github.com/kubeshop/testkube/pkg/repository/config"
	"github.com/kubeshop/testkube/pkg/retry"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/registry"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/stage"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowresolver"
)

const (
	GetNotificationsRetryCount = 10
	GetNotificationsRetryDelay = 500 * time.Millisecond

	SaveEndResultRetryCount     = 100
	SaveEndResultRetryBaseDelay = 500 * time.Millisecond

	GetExecutionRetryCount = 200
	GetExecutionRetryDelay = 500 * time.Millisecond

	MonitorRetryCount = 10
	MonitorRetryDelay = 500 * time.Millisecond

	CleanupResourcesRetryCount = 5
	CleanupResourcesRetryDelay = 500 * time.Millisecond

	AbortExecutionRetryCount = 5
	AbortExecutionRetryDelay = 500 * time.Millisecond

	RecoverLogsRetryOnFailureDelay = 300 * time.Millisecond
	RecoverLogsRetryMaxAttempts    = 5

	inlinedGlobalTemplateName = "<inline-global-template>"

	RecoveryRef = "recovery"
)

type RunnerExecute interface {
	Execute(request executionworkertypes.ExecuteRequest) (*executionworkertypes.ExecuteResult, error)
}

//go:generate go tool mockgen -destination=./mock_runner.go -package=runner "github.com/kubeshop/testkube/pkg/runner" Runner
type Runner interface {
	RunnerExecute
	Monitor(ctx context.Context, organizationId, environmentId, id string) error
	Notifications(ctx context.Context, id string) executionworkertypes.NotificationsWatcher
	Pause(id string) error
	Resume(id string) error
	// Abort stops the execution and records the actor and the cause the control plane
	// sent. Both can be empty. An empty actor names the control plane.
	Abort(id string, actor string, reason string) error
	// Cancel stops the execution and records the actor and the cause the control plane
	// sent. Both can be empty. An empty actor names the user.
	Cancel(id string, actor string, reason string) error
}

type runner struct {
	worker             executionworkertypes.Worker
	client             controlplaneclient.Client
	configRepository   configRepo.Repository
	emitter            event.Interface
	metrics            metrics.Metrics
	proContext         config.ProContext // TODO: Include Agent ID in pro context
	reportMetricsLocal bool
	storageSkipVerify  bool
	logArchiveRequired bool
	getGlobalTemplate  GlobalTemplateFactory

	watching sync.Map
	sf       singleflight.Group

	// cleanupRetryDelay overrides the wait between Destroy retries; zero falls back to CleanupResourcesRetryDelay.
	cleanupRetryDelay time.Duration
	// abortRetryDelay overrides the wait between AbortExecution retries; zero falls back to AbortExecutionRetryDelay.
	abortRetryDelay time.Duration
}

func New(
	worker executionworkertypes.Worker,
	configRepository configRepo.Repository,
	client controlplaneclient.Client,
	emitter event.Interface,
	metrics metrics.Metrics,
	proContext config.ProContext,
	reportMetricsLocal bool,
	storageSkipVerify bool,
	logArchiveRequired bool,
	getGlobalTemplate GlobalTemplateFactory,
) Runner {
	return &runner{
		worker:             worker,
		configRepository:   configRepository,
		client:             client,
		emitter:            emitter,
		metrics:            metrics,
		proContext:         proContext,
		reportMetricsLocal: reportMetricsLocal,
		storageSkipVerify:  storageSkipVerify,
		logArchiveRequired: logArchiveRequired,
		getGlobalTemplate:  getGlobalTemplate,
	}
}

func (r *runner) observeExecutionMetrics(execution testkube.TestWorkflowExecution) {
	if !r.reportMetricsLocal || execution.Result == nil || !execution.Result.IsFinished() {
		return
	}
	if execution.SilentMode != nil && execution.SilentMode.Metrics {
		return
	}

	r.metrics.IncAndObserveExecuteTestWorkflow(execution, r.proContext.DashboardURI)
}

func (r *runner) monitor(ctx context.Context, organizationId string, environmentId string, execution testkube.TestWorkflowExecution) error {
	defer r.watching.Delete(execution.Id)

	// Scoped logger carrying human-readable context (workflow name, trigger/source) so every
	// log line emitted while monitoring this execution is easy to identify. Env / org are
	// added so any Errorw the customer sees carries the tenant coordinates needed to route
	// the incident, matching the ask in TKC-6551.
	logger := log.DefaultLogger.With(execution.LogFields()...).With(
		"organizationId", organizationId,
		"environmentId", environmentId,
	)

	var notifications executionworkertypes.NotificationsWatcher
	for i := 0; i < GetNotificationsRetryCount; i++ {
		notifications = r.worker.Notifications(ctx, execution.Id, executionworkertypes.NotificationsOptions{})
		if notifications.Err() == nil {
			break
		}
		if errors.Is(notifications.Err(), registry.ErrResourceNotFound) {
			// TODO: should it mark as job was aborted then?
			return registry.ErrResourceNotFound
		}
		time.Sleep(GetNotificationsRetryDelay)
	}

	if notifications.Err() != nil {
		return errors.Wrapf(notifications.Err(), "failed to listen for '%s' execution notifications", execution.Id)
	}

	logs, err := NewExecutionLogsWriter(r.client, environmentId, execution.Id, execution.Workflow.Name, r.logArchiveRequired, r.storageSkipVerify)
	if err != nil {
		return err
	}
	saver, err := NewExecutionSaver(ctx, r.client, execution.Id, organizationId, environmentId, r.proContext.Agent.ID, logs)
	if err != nil {
		return err
	}
	defer logs.Cleanup()

	type SubRef struct {
		GroupId string
		Name    string
		Index   int
	}
	services := make(map[SubRef]struct{})
	parallel := make(map[SubRef]struct{})
	currentRef := ""
	var lastResult *testkube.TestWorkflowResult
	for n := range notifications.Channel() {
		if n.Output != nil {
			// Track running services
			if n.Output.Name == "service" {
				status, _ := n.Output.Value["status"].(string)
				done, _ := n.Output.Value["done"].(bool)
				groupId, _ := n.Output.Value["group"].(string)
				name, _ := n.Output.Value["name"].(string)
				findex, _ := n.Output.Value["index"].(float64) // JSON marshaler decodes numbers as float64
				index := int(findex)
				if status == string(commands.ServiceStatusQueued) {
					services[SubRef{GroupId: groupId, Name: name, Index: index}] = struct{}{}
				} else if done {
					delete(services, SubRef{GroupId: groupId, Index: index})
				}
			}

			// Track running parallel steps
			if n.Output.Name == "parallel" {
				status, _ := (n.Output.Value["status"]).(string)
				findex, _ := n.Output.Value["index"].(float64) // JSON marshaler decodes numbers as float64
				index := int(findex)
				if status == string(testkube.RUNNING_TestWorkflowStatus) {
					parallel[SubRef{GroupId: n.Output.Ref, Index: index}] = struct{}{}
				} else if testkube.TestWorkflowStatus(status).Finished() {
					delete(parallel, SubRef{GroupId: n.Output.Ref, Index: index})
				}
			}

			// Save the information
			saver.AppendOutput(*n.Output)
		} else if n.Result != nil {
			lastResult = n.Result
			// Don't send final result until everything is finished
			if n.Result.IsFinished() {
				continue
			}
			saver.UpdateResult(*n.Result)
		} else {
			if n.Ref != currentRef && n.Ref != "" {
				currentRef = n.Ref
				err = logs.WriteStart(n.Ref)
				if err != nil {
					logger.Errorw("failed to write start logs", "ref", n.Ref)
					continue
				}
			}
			_, err = logs.Write([]byte(n.Log))
			if err != nil {
				logger.Errorw("failed to write logs", "ref", n.Ref)
				continue
			}
		}
	}

	// Ignore further monitoring if it has been canceled
	if ctx.Err() != nil {
		return ctx.Err()
	}

	if notifications.Err() != nil {
		logger.Errorw("error from TestWorkflow watcher", "error", notifications.Err())
	}

	if lastResult == nil || !lastResult.IsFinished() {
		logger.Errorw("not finished TestWorkflow result received, trying to recover...")
		watcher := r.worker.Notifications(ctx, execution.Id, executionworkertypes.NotificationsOptions{
			NoFollow: true,
		})
		if watcher.Err() == nil {
			for n := range watcher.Channel() {
				if n.Result != nil {
					lastResult = n.Result
				}
			}
		}

		if lastResult == nil {
			lastResult = execution.Result
		}
		if lastResult == nil {
			lastResult = &testkube.TestWorkflowResult{}
		}
		if !lastResult.IsFinished() {
			logger.Errorw("failed to recover TestWorkflow result, marking as fatal error...")
			lastResult.Fatal(errors.New("failed to recover TestWorkflow result"), testkube.StopReasonUnknown, true, time.Now())
			// The saver stores this result as the final one, so it needs the object like every
			// other terminal result. The runner knows only that it could not read the execution.
			sigSequence := stage.MapSignatureListToInternal(stage.MapSignatureToSequence(stage.MapSignatureList(execution.Signature)))
			lastResult.StatusDetails = lastResult.ClassifyStatus(sigSequence, testkube.Stop{
				Code:   string(testkube.ABORTED_TestWorkflowStatus),
				Actor:  testkube.StopActorRunner,
				Reason: testkube.StopReasonUnknown,
			})
		}
	}

	// Recover missing data in case the execution has crashed
	if lastResult.IsAborted() || lastResult.IsCanceled() {
		// Service logs
		if len(services) > 0 {
			logger.Warnw("TestWorkflow execution has been aborted or canceled, while some services are still running. Recovering their logs.", "count", len(services))
			for svc := range services {
				err := r.recoverServiceData(ctx, saver, environmentId, &execution, commands.ServiceInfo{
					Group: svc.GroupId,
					Index: int64(svc.Index),
					Name:  svc.Name,
				})
				if err == nil {
					logger.Infow("recovered TestWorkflow execution service logs", "serviceName", svc.Name, "serviceIndex", svc.Index)
				} else {
					logger.Errorw("failed to recover TestWorkflow execution service logs", "serviceName", svc.Name, "serviceIndex", svc.Index, "error", err)
				}
			}
		}

		// Parallel steps logs
		if len(parallel) > 0 {
			logger.Warnw("TestWorkflow execution has been aborted or canceled, while some parallel steps are still running. Recovering their logs.", "count", len(parallel))
			for step := range parallel {
				err := r.recoverParallelStepData(ctx, saver, environmentId, &execution, step.GroupId, int(step.Index))
				if err == nil {
					logger.Infow("recovered TestWorkflow execution parallel step logs", "stepRef", step.GroupId, "stepIndex", step.Index)
				} else {
					logger.Errorw("failed to recover TestWorkflow execution parallel step logs", "stepRef", step.GroupId, "stepIndex", step.Index, "error", err)
				}
			}
		}
	}

	logger.Infow("Saving execution")
	for i := 0; i < SaveEndResultRetryCount; i++ {
		err = saver.End(ctx, *lastResult)
		if err == nil {
			break
		}
		sleepDuration := time.Duration(i/10) * SaveEndResultRetryBaseDelay
		logger.Warnw(
			"failed to end execution and save execution data, retrying...",
			"retryCount", i,
			"retryDelay", sleepDuration,
			"error", err,
		)
		time.Sleep(sleepDuration)
	}

	// Handle fatal error
	if err != nil {
		logger.Errorw("failed to save execution data", "error", err)
		return errors.Wrapf(err, "failed to save execution '%s' data", execution.Id)
	}

	execution.Result = lastResult
	r.observeExecutionMetrics(execution)

	if err := r.destroyResources(context.Background(), execution.Id); err != nil {
		logger.Errorw("failed to cleanup TestWorkflow resources after retries", "error", err)
	}

	return nil
}

func (r *runner) destroyResources(ctx context.Context, executionID string) error {
	delay := r.cleanupRetryDelay
	if delay == 0 {
		delay = CleanupResourcesRetryDelay
	}
	return retry.Policy{Attempts: CleanupResourcesRetryCount, Delay: delay}.Do(ctx, func() error {
		return r.worker.Destroy(ctx, executionID, executionworkertypes.DestroyOptions{})
	})
}

func (r *runner) recoverServiceLogs(ctx context.Context, saver ExecutionSaver, environmentId string, execution *testkube.TestWorkflowExecution, svc commands.ServiceInfo) error {
	storage := artifacts.InternalStorageForAgent(r.client, environmentId, execution.Id, execution.Workflow.Name, RecoveryRef)
	filePath := fmt.Sprintf("logs/%s-%s/%d.log", svc.Group, svc.Name, svc.Index)
	ctx, ctxCancel := context.WithCancel(ctx)
	defer ctxCancel()

	// Load the logs and save as the artifacts
	reader := r.worker.Logs(ctx, fmt.Sprintf("%s-%s-%d", execution.Id, svc.Name, svc.Index), executionworkertypes.LogsOptions{
		Hints:    executionworkertypes.Hints{Namespace: execution.Namespace},
		NoFollow: true,
	})
	if err := reader.Err(); err != nil {
		return err
	}
	if err := storage.SaveStream(filePath, reader); err != nil {
		return err
	}

	// Add information in the execution about the logs
	saver.AppendOutput(testkube.TestWorkflowOutput{
		Ref:  RecoveryRef,
		Name: "service",
		Value: commands.ServiceInfo{
			Group: svc.Group,
			Index: svc.Index,
			Name:  svc.Name,
			Logs:  storage.FullPath(filePath),
			Done:  true,
		}.AsMap(),
	})
	return nil
}

func (r *runner) recoverServiceData(ctx context.Context, saver ExecutionSaver, environmentId string, execution *testkube.TestWorkflowExecution, svc commands.ServiceInfo) (err error) {
	for i := 0; i < RecoverLogsRetryMaxAttempts; i++ {
		if i > 0 {
			// Wait a bit before retrying
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(RecoverLogsRetryOnFailureDelay):
			}
		}

		// Try to recover logs
		if err = r.recoverServiceLogs(ctx, saver, environmentId, execution, svc); err == nil {
			return nil
		}
	}
	return err
}

func (r *runner) recoverParallelStepLogs(ctx context.Context, saver ExecutionSaver, environmentId string, execution *testkube.TestWorkflowExecution, ref string, index int) error {
	storage := artifacts.InternalStorageForAgent(r.client, environmentId, execution.Id, execution.Workflow.Name, RecoveryRef)
	jobName := fmt.Sprintf("%s-%s-%d", execution.Id, ref, index)
	filePath := fmt.Sprintf("logs/%s/%d.log", ref, index)
	ctx, ctxCancel := context.WithCancel(ctx)
	defer ctxCancel()

	// Load the logs and save as the artifacts
	reader := r.worker.Logs(ctx, jobName, executionworkertypes.LogsOptions{
		Hints:    executionworkertypes.Hints{Namespace: execution.Namespace},
		NoFollow: true,
	})
	if err := reader.Err(); err != nil {
		return err
	}
	if err := storage.SaveStream(filePath, reader); err != nil {
		return err
	}
	status := commands.ParallelStatus{
		Index:  index,
		Logs:   storage.FullPath(filePath),
		Status: testkube.ABORTED_TestWorkflowStatus,
	}

	// Load the last acknowledged result of the step and mark it as aborted
	summary, err := r.worker.Get(ctx, jobName, executionworkertypes.GetOptions{
		Hints: executionworkertypes.Hints{Namespace: execution.Namespace},
	})
	if err == nil {
		sigSequence := stage.MapSignatureListToInternal(stage.MapSignatureToSequence(stage.MapSignatureList(summary.Signature)))
		status.Result = &summary.Result
		// The heal keeps a cause that the worker result already holds. The reason comes from the parent execution and its signature.
		parentSigSequence := stage.MapSignatureListToInternal(stage.MapSignatureToSequence(stage.MapSignatureList(execution.Signature)))
		cause, causeReason := recordedCause(execution.Result, parentSigSequence)
		healRecoveredResult(status.Result, sigSequence, summary.Execution.ScheduledAt, cause, causeReason)
	}

	// Add information in the execution about the logs
	saver.AppendOutput(testkube.TestWorkflowOutput{
		Ref:   ref,
		Name:  "parallel",
		Value: status.AsMap(),
	})
	return nil
}

func (r *runner) recoverParallelStepData(ctx context.Context, saver ExecutionSaver, environmentId string, execution *testkube.TestWorkflowExecution, ref string, index int) (err error) {
	for i := 0; i < RecoverLogsRetryMaxAttempts; i++ {
		if i > 0 {
			// Wait a bit before retrying
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(RecoverLogsRetryOnFailureDelay):
			}
		}

		// Try to recover logs
		if err = r.recoverParallelStepLogs(ctx, saver, environmentId, execution, ref, index); err == nil {
			return nil
		}
	}
	return err
}

func (r *runner) Monitor(ctx context.Context, organizationId string, environmentId string, id string) error {
	ctx, ctxCancel := context.WithCancel(ctx)
	defer ctxCancel()

	// Check if there is any monitor attached already
	r.watching.LoadOrStore(id, false)
	if !r.watching.CompareAndSwap(id, false, true) {
		return nil
	}

	// Load the execution. Scoped logger carries the tenant coordinates so retries and the
	// final failure are attributable to a specific env / org (TKC-6551).
	logger := log.DefaultLogger.With(
		"executionId", id,
		"organizationId", organizationId,
		"environmentId", environmentId,
	)
	var execution *testkube.TestWorkflowExecution
	err := retry.Policy{Attempts: GetExecutionRetryCount, Delay: GetExecutionRetryDelay}.Do(ctx, func() (err error) {
		execution, err = r.client.GetExecution(ctx, environmentId, id)
		if err != nil {
			logger.Warnw("failed to get execution for monitoring, retrying...", "error", err)
		}
		return err
	})
	if err != nil {
		r.watching.Delete(id)
		logger.Errorw("failed to get execution for monitoring", "error", err)
		return err
	}
	return r.monitor(ctx, organizationId, environmentId, *execution)
}

func (r *runner) Notifications(ctx context.Context, id string) executionworkertypes.NotificationsWatcher {
	return r.worker.Notifications(ctx, id, executionworkertypes.NotificationsOptions{})
}

func (r *runner) Execute(request executionworkertypes.ExecuteRequest) (*executionworkertypes.ExecuteResult, error) {
	v, err, _ := r.sf.Do(request.Execution.Id, func() (interface{}, error) {
		return r.execute(request)
	})
	if err != nil {
		return nil, err
	}
	return v.(*executionworkertypes.ExecuteResult), nil
}

// applyGlobalTemplate merges the agent's global template into the workflow and hands its
// scheduling and metadata pod config to the services and parallel workers via the execution config.
func (r *runner) applyGlobalTemplate(request *executionworkertypes.ExecuteRequest) error {
	if r.getGlobalTemplate == nil {
		return nil
	}
	globalTemplate, err := r.getGlobalTemplate(request.Execution.EnvironmentId)
	if err != nil {
		return errors.Wrap(err, "failed to get global template")
	}
	testworkflowresolver.AddGlobalTemplateRef(&request.Workflow, testworkflowsv1.TemplateRef{
		Name: testworkflowresolver.GetDisplayTemplateName(inlinedGlobalTemplateName),
	})
	externalize := func(key, value string) (expressions.Expression, error) {
		return nil, errors.New("not supported")
	}
	err = testworkflowresolver.ApplyTemplates(&request.Workflow, map[string]*testworkflowsv1.TestWorkflowTemplate{
		inlinedGlobalTemplateName: globalTemplate,
	}, externalize)
	if err != nil || globalTemplate == nil {
		return err
	}
	// Resolve the template's own config defaults, as ApplyTemplates did for the main pod.
	resolved, err := testworkflowresolver.ApplyWorkflowTemplateConfig(globalTemplate.DeepCopy(), nil, externalize)
	if err != nil {
		return errors.Wrap(err, "failed to resolve global template config")
	}
	request.Execution.GlobalPod = spawnedPodConfig(resolved.Spec.Pod)
	return nil
}

func (r *runner) execute(request executionworkertypes.ExecuteRequest) (*executionworkertypes.ExecuteResult, error) {
	if request.Execution.OrganizationSlug == "" {
		request.Execution.OrganizationSlug = request.Execution.OrganizationId
	}
	if request.Execution.EnvironmentSlug == "" {
		request.Execution.EnvironmentSlug = request.Execution.EnvironmentId
	}
	if err := r.applyGlobalTemplate(&request); err != nil {
		return nil, err
	}

	res, err := r.worker.Execute(context.Background(), request)
	// A redundant start is monitored by the runner that started the execution first.
	if err == nil && !res.Redundant {
		go func() {
			// The full execution object isn't available here (only the ExecuteRequest), so we
			// scope with the fields we do have. Env / org make it possible to route the incident
			// to the right tenant when the retry budget is exhausted (TKC-6551).
			logger := log.DefaultLogger.With(
				"executionId", request.Execution.Id,
				"workflowName", request.Workflow.Name,
				"organizationId", request.Execution.OrganizationId,
				"environmentId", request.Execution.EnvironmentId,
			)
			err := retry.Policy{Attempts: MonitorRetryCount, Delay: MonitorRetryDelay}.Do(context.Background(), func() error {
				err := r.Monitor(context.Background(), request.Execution.OrganizationId, request.Execution.EnvironmentId, request.Execution.Id)
				if err != nil {
					logger.Warnw("failed to monitor execution, retrying...", "error", err)
				}
				return err
			})
			if err != nil {
				logger.Errorw(
					"failed to monitor execution and retry limit is reached, assuming execution is stuck and running cleanup...",
					"error", err,
				)
				// At this point, all retries have failed and nothing is monitoring the execution anymore.
				// We can assume that the execution is stuck in running state and we need to abort it.
				if err := r.abortExecution(context.Background(), request.Execution.EnvironmentId, request.Execution.Id); err != nil {
					logger.Errorw("failed to abort stuck execution", "error", err)
				}
				logger.Warnw("aborted execution stuck in running state")
			}
		}()
	}

	// Edge case, when the execution has been already triggered before there,
	// and now it's redundant call.
	if err != nil && strings.Contains(err.Error(), "already exists") {
		existing, existingErr := r.worker.Summary(context.Background(), request.Execution.Id, executionworkertypes.GetOptions{})
		if existingErr != nil {
			return nil, errors2.Join(err, existingErr)
		}
		return &executionworkertypes.ExecuteResult{
			Signature:   existing.Signature,
			ScheduledAt: existing.Execution.ScheduledAt,
			Namespace:   existing.Namespace,
			Redundant:   true,
		}, nil
	}

	return res, err
}

// abortExecution aborts fetches the execution, updates its result to aborted and finishes it.
// This runs after the Monitor loop has already given up on the execution, so every
// control-plane call here is the last line of defence: a transient failure without retry
// would leave the execution stuck in running state indefinitely.
func (r *runner) abortExecution(ctx context.Context, environmentID, executionID string) error {
	var execution *testkube.TestWorkflowExecution
	delay := r.abortRetryDelay
	if delay == 0 {
		delay = AbortExecutionRetryDelay
	}
	err := retry.Policy{Attempts: AbortExecutionRetryCount, Delay: delay}.Do(ctx, func() error {
		var e error
		execution, e = r.client.GetExecution(context.Background(), environmentID, executionID)
		return e
	})
	if err != nil {
		return errors.Wrapf(err, "failed to get execution '%s'", executionID)
	}
	if execution.Result == nil {
		return errors.New("execution result is nil")
	}
	execution.Result.Fatal(errors.New(testkube.StopReasonExecutionStuck.Sentence()), testkube.StopReasonExecutionStuck, true, time.Now())
	// The runner gave up on a stuck execution, so it is the actor of the stop.
	sigSequence := stage.MapSignatureListToInternal(stage.MapSignatureToSequence(stage.MapSignatureList(execution.Signature)))
	execution.Result.StatusDetails = execution.Result.ClassifyStatus(sigSequence, testkube.Stop{
		Code:   string(testkube.ABORTED_TestWorkflowStatus),
		Actor:  testkube.StopActorRunner,
		Reason: testkube.StopReasonExecutionStuck,
	})
	err = retry.Policy{Attempts: AbortExecutionRetryCount, Delay: delay}.Do(ctx, func() error {
		return r.client.UpdateExecutionResult(ctx, environmentID, executionID, execution.Result)
	})
	if err != nil {
		return errors.Wrapf(err, "failed to update execution result '%s' to aborted", executionID)
	}

	err = retry.Policy{Attempts: AbortExecutionRetryCount, Delay: delay}.Do(ctx, func() error {
		return r.client.FinishExecutionResult(ctx, environmentID, executionID, execution.Result)
	})
	if err != nil {
		return errors.Wrapf(err, "failed to finish execution result '%s'", executionID)
	}

	err = retry.Policy{Attempts: AbortExecutionRetryCount, Delay: delay}.Do(ctx, func() error {
		return r.worker.Abort(context.Background(), executionID, executionworkertypes.DestroyOptions{
			Actor:  testkube.StopActorRunner,
			Reason: testkube.StopReasonExecutionStuck,
		})
	})
	if err != nil {
		return errors.Wrapf(err, "failed to destroy execution '%s'", executionID)
	}

	return nil
}

func (r *runner) Pause(id string) error {
	return r.worker.Pause(context.Background(), id, executionworkertypes.ControlOptions{})
}

func (r *runner) Resume(id string) error {
	return r.worker.Resume(context.Background(), id, executionworkertypes.ControlOptions{})
}

// Abort stops the execution on a request from the control plane.
func (r *runner) Abort(id string, actor string, reason string) error {
	return r.worker.Abort(context.Background(), id, executionworkertypes.DestroyOptions{
		Actor:  stopActor(actor, testkube.StopActorControlPlane),
		Reason: testkube.StopReason(reason),
	})
}

// Cancel stops the execution on a request that the control plane relays, from a user
// or from one of its own components.
func (r *runner) Cancel(id string, actor string, reason string) error {
	return r.worker.Cancel(context.Background(), id, executionworkertypes.DestroyOptions{
		Actor:  stopActor(actor, testkube.StopActorUser),
		Reason: testkube.StopReason(reason),
	})
}

// stopActor returns the actor the control plane named, or the default of the
// transition when the control plane sent none.
func stopActor(actor string, defaultActor testkube.StopActor) testkube.StopActor {
	if actor == "" {
		return defaultActor
	}
	return testkube.StopActor(actor)
}
