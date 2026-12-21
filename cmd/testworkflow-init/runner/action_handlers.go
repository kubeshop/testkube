package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kubeshop/testkube/cmd/testworkflow-init/commands"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/constants"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/data"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/instructions"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/orchestration"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/runtime"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/artifacts"
	"github.com/kubeshop/testkube/pkg/executiondata"
	"github.com/kubeshop/testkube/pkg/expressions"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/action/actiontypes/lite"
	"github.com/kubeshop/testkube/pkg/utilization"
	"github.com/kubeshop/testkube/pkg/utilization/core"
)

func handleDeclareAction(step *data.StepData, action *lite.ActionDeclare) {
	step.SetId(action.Id).SetCondition(action.Condition).SetParents(action.Parents)
}

func handlePauseAction(step *data.StepData, action *lite.ActionPause) {
	step.SetPausedOnStart(true)
}

func handleResultAction(step *data.StepData, action *lite.ActionResult) {
	step.SetResult(action.Value)
}

func handleTimeoutAction(step *data.StepData, action *lite.ActionTimeout) {
	step.SetTimeout(action.Timeout)
}

func handleRetryAction(step *data.StepData, action *lite.ActionRetry) {
	step.SetRetryPolicy(data.RetryPolicy{
		Count: action.Count,
		Until: action.Until,
	})
}

func handleContainerTransition(execCtx context.Context, container *lite.LiteActionContainer, actions []lite.LiteAction, currentIndex int, state interface{ GetStep(string) *data.StepData }, stdout interface{ SetSensitiveWords([]string) }) (*lite.LiteActionContainer, error) {
	orchestration.Setup.SetConfig(container.Config)
	err := orchestration.Setup.AdvanceEnv(execCtx)
	if err != nil {
		for _, next := range actions[currentIndex:] {
			if next.Type() != lite.ActionTypeStart || *next.Start == "" {
				continue
			}
			step := state.GetStep(*next.Start)
			orchestration.Start(step)
			break
		}
		return nil, err
	}
	stdout.SetSensitiveWords(orchestration.Setup.GetSensitiveWords())
	return container, nil
}

// handleSetupAction processes ActionTypeSetup (Group 0).
// Copies binaries to shared volume and initializes environment.
func handleSetupAction(action *lite.ActionSetup, ctx *ExecutionContext) (bool, error) {
	select {
	case <-ctx.Context.Done():
		return false, ctx.Context.Err()
	default:
	}

	err := orchestration.Setup.UseEnv(ctx.Context, constants.EnvGroupDebug)
	if err != nil {
		return false, err
	}
	ctx.Stdout.SetSensitiveWords(orchestration.Setup.GetSensitiveWords())

	step := ctx.State.GetStep(constants.InitStepName)
	err = commands.Setup(*action)
	if err == nil {
		step.SetStatus(constants.StepStatusPassed)
	} else {
		step.SetStatus(constants.StepStatusFailed)
	}
	orchestration.End(step)

	return err == nil, err
}

// handleExecuteAction executes ActionTypeExecute with retry logic, timeout handling,
// and metrics collection. Handles both toolkit and regular command execution.
func handleExecuteAction(action *lite.ActionExecute, ctx *ExecutionContext) ActionResult {
	data.SaveState()

	step := ctx.State.GetStep(action.Ref)
	if step.IsFinished() {
		return ActionResult{ContinueExecution: true}
	}

	if orchestration.Executions.IsAborted() {
		step.SetStatus(constants.StepStatusAborted)
		return ActionResult{ContinueExecution: true}
	}

	err := orchestration.Setup.UseCurrentEnv(ctx.Context)
	if err != nil {
		return ActionResult{
			ContinueExecution: false,
			Error:             err,
			ErrorCode:         constants.CodeInputError,
		}
	}
	exportWorkflowEnv(action.Kubernetes)
	if action.Toolkit {
		serialized, _ := json.Marshal(toolkitInternalConfig(ctx.InternalConfig))
		_ = os.Setenv("TK_CFG", string(serialized))
		_ = os.Setenv(constants.EnvStepErrorFile, constants.StepErrorPath)
		_ = os.Setenv(constants.EnvStepReasonFile, constants.StepReasonPath)
	} else {
		_ = os.Unsetenv("TK_REF")
		_ = os.Unsetenv("TK_CFG")
		_ = os.Unsetenv(constants.EnvStepErrorFile)
		_ = os.Unsetenv(constants.EnvStepReasonFile)
	}

	leaf := []*data.StepData{step}
	for i := range step.Parents {
		leaf = append(leaf, ctx.State.GetStep(step.Parents[i]))
	}

	paused := make([]string, 0)
	delayedPauses := ctx.GetDelayedPauses()
	if slices.Contains(delayedPauses, action.Ref) {
		paused = append(paused, action.Ref)
	}
	for _, parentRef := range step.Parents {
		if slices.Contains(delayedPauses, parentRef) {
			paused = append(paused, parentRef)
		}
	}

	if len(paused) > 0 {
		ctx.ClearDelayedPauses()
		_ = handlePause(*step.StartedAt, step, ctx)
	}

	var hasTimeout, hasOwnTimeout atomic.Bool
	finalizeTimeout := func() {
		timedOut := orchestration.GetTimedOut(leaf...)
		if timedOut == nil {
			return
		}

		for _, r := range timedOut {
			r.SetStatus(constants.StepStatusTimeout)
			sub := ctx.State.GetSubSteps(r.Ref)
			hasTimeout.Store(true)
			if step.Ref == r.Ref {
				hasOwnTimeout.Store(true)
			}
			for i := range sub {
				if sub[i].IsFinished() {
					continue
				}
				if sub[i].IsStarted() {
					sub[i].SetStatus(constants.StepStatusTimeout)
				} else {
					sub[i].SetStatus(constants.StepStatusSkipped)
				}
			}
		}
		_ = orchestration.Executions.Kill()
	}

	finalizeTimeout()

	if step.IsFinished() {
		// The timeout of the step or of a parent group can end before the step starts. The run command does not run then.
		if *step.Status == constants.StepStatusTimeout {
			orchestration.FinishTimedOutExecution(step)
		}
		return ActionResult{ContinueExecution: true}
	}

	for {
		select {
		case <-ctx.Context.Done():
			step.SetStatus(constants.StepStatusAborted)
			return ActionResult{ContinueExecution: false, ExitCode: int(constants.CodeAborted)}
		default:
		}

		step.Status = nil

		if orchestration.Executions.IsAborted() {
			step.SetStatus(constants.StepStatusAborted)
			break
		}

		// Clear stale outputs from previous attempts and prepare fresh directory
		if step.Id != "" {
			data.GetState().ClearStepOutputs(step.Id)
			if err := data.PrepareOutputsDir(); err != nil {
				return ActionResult{
					ContinueExecution: false,
					Error:             err,
					ErrorCode:         constants.CodeInternal,
				}
			}
		}

		hasTimeout.Store(false)
		hasOwnTimeout.Store(false)
		stopTimeoutWatcher := orchestration.WatchTimeout(finalizeTimeout, leaf...)

		// WithMetricsRecorder will run a goroutine which will identify the process of the underlying binary which gets executed,
		// it will then scrape the metrics of the process and store them as artifacts in the internal folder.
		config := newMetricsRecorderConfig(step.Ref, action.Toolkit, ctx.ContainerResources)
		utilization.WithMetricsRecorder(
			config,
			func() {
				commands.Run(ctx.Context, *action, *ctx.CurrentContainer)
			},
			scrapeMetricsPostProcessor(ctx.Context, config.Dir, step.Ref, ctx.InternalConfig),
		)

		stopTimeoutWatcher()

		if hasOwnTimeout.Load() {
			orchestration.Executions.ClearAbortedStatus()
		}

		_ = orchestration.Executions.Kill()

		// A signal from outside aborted the execution group, so the next attempt cannot run.
		// Stop before the iteration hint, because that hint starts a new attempt and clears the message of this attempt.
		if orchestration.Executions.IsAborted() {
			break
		}

		if !shouldRetry(ctx.Context, step, hasTimeout.Load(), hasOwnTimeout.Load(), ctx.Stdout) {
			break
		}

		step.Iteration++
		ctx.Stdout.HintDetails(step.Ref, constants.InstructionIteration, step.Iteration)
		message := fmt.Sprintf("Exit code: %d", step.ExitCode)
		if hasOwnTimeout.Load() {
			message = "Timed out"
		}
		ctx.StdoutUnsafe.Printf("\n%s • Retrying: attempt #%d (of %d):\n", message, step.Iteration, step.Retry.Count)

		now := time.Now()
		step.StartedAt = &now
	}

	// Scan per-step outputs directory after execution
	if step.Id != "" {
		values, err := data.ScanStepOutputs(step.Id)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warn: failed to scan step outputs: %s\n", err.Error())
		}
		// Publish them as workflow-level outputs too, so that a parent workflow
		// running this one via `execute` can read them back from the execution record.
		//
		// The instruction travels through the obfuscated log stream, so a value holding
		// a sensitive word would arrive partially masked. Publish a marker in place of
		// those, rather than something the reader would silently misread: the real value
		// stays in this workflow's state, while a workflow reading the output resolves
		// the marker and fails instead of quietly using an empty value.
		// Classified against every sensitive value, not the masking set: a value too short
		// to be worth masking in the logs is still a secret that may not be published.
		publishable, withheld := data.PartitionSensitiveOutputs(values, orchestration.Setup.GetSensitiveValues())
		workflowName := data.GetState().InternalConfig.Workflow.Name
		for _, name := range withheld {
			marker := executiondata.WithheldMarker(workflowName, name)
			ctx.StdoutUnsafe.Warnf("warn: step output %q holds a sensitive value, so it is not published outside this workflow: a workflow reading it gets %s and fails\n", name, marker)
			publishable[name] = marker
		}
		if len(publishable) > 0 {
			ctx.Stdout.Printf("%s", instructions.SprintOutput(step.Ref, executiondata.OutputsInstructionName, publishable))
		}
	}

	return ActionResult{ContinueExecution: true}
}

func handlePause(ts time.Time, step *data.StepData, ctx *ExecutionContext) error {
	if step.PausedStart != nil {
		return nil
	}
	err := orchestration.Executions.Pause()
	if err != nil {
		ctx.StdoutUnsafe.Warnf("warn: pause: %s\n", err.Error())
	}
	orchestration.Pause(step, *step.StartedAt)
	for _, parentRef := range step.Parents {
		parent := ctx.State.GetStep(parentRef)
		orchestration.Pause(parent, *step.StartedAt)
	}
	return err
}

func newMetricsRecorderConfig(stepRef string, skip bool, containerResources testworkflowconfig.ContainerResourceConfig) utilization.Config {
	s := data.GetState()
	metricsDir := filepath.Join(constants.InternalPath, "metrics", stepRef)
	return utilization.Config{
		Dir:  metricsDir,
		Skip: skip || s.InternalConfig.Worker.DisableResourceMetrics,
		ExecutionConfig: utilization.ExecutionConfig{
			Workflow:  s.InternalConfig.Workflow.Name,
			Step:      stepRef,
			Execution: s.InternalConfig.Execution.Id,
			Resource:  s.InternalConfig.Resource.Id,
		},
		Format: core.FormatInflux,
		ContainerResources: core.ContainerResources{
			Requests: core.ResourceList{
				CPU:    appendSuffixIfNeeded(containerResources.Requests.CPU, "m"),
				Memory: containerResources.Requests.Memory,
			},
			Limits: core.ResourceList{
				CPU:    appendSuffixIfNeeded(containerResources.Limits.CPU, "m"),
				Memory: containerResources.Limits.Memory,
			},
		},
	}
}

func appendSuffixIfNeeded(s, suffix string) string {
	if s == "" {
		return s
	}
	if strings.HasSuffix(s, suffix) {
		return s
	}
	return s + suffix
}

type metricsFile struct {
	path string
	info os.FileInfo
}

// collectMetricsFiles lists the files the metrics recorder produced in dir.
// A missing directory means the recorder had nothing to record.
func collectMetricsFiles(dir string) ([]metricsFile, error) {
	var files []metricsFile
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		files = append(files, metricsFile{path: path, info: info})
		return nil
	})
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to list metrics files in %q: %v", dir, err)
	}
	return files, nil
}

// uploadMetricsFiles saves every collected file, best effort per file: one
// unreadable or failed file should not prevent scraping the remaining metrics.
func uploadMetricsFiles(storage artifacts.InternalArtifactStorage, files []metricsFile) error {
	var errs []error
	for _, file := range files {
		f, err := os.Open(file.path)
		if err != nil {
			errs = append(errs, fmt.Errorf("failed to open metrics file %q: %v", file.path, err))
			continue
		}
		target := filepath.Join("metrics", filepath.Base(file.path))
		saveErr := storage.SaveFile(target, f, file.info)
		f.Close()
		if saveErr != nil {
			errs = append(errs, fmt.Errorf("failed to save stream to %q: %v", target, saveErr))
		}
	}
	return errors.Join(errs...)
}

func scrapeMetricsPostProcessor(ctx context.Context, path, step string, config testworkflowconfig.InternalConfig) func() error {
	return func() error {
		// When the recorder produced nothing, there is nothing to upload and
		// connecting to the storage would only stall the step for the
		// connection deadline.
		files, err := collectMetricsFiles(path)
		if err != nil || len(files) == 0 {
			return err
		}

		err = orchestration.Setup.UseCurrentEnv(ctx)
		if err != nil {
			return fmt.Errorf("failed to configure environment for scraping metrics: %v", err)
		}
		serialized, _ := json.Marshal(config)
		_ = os.Setenv("TK_CFG", string(serialized))
		_ = os.Setenv("TK_REF", step)
		defer func() {
			_ = os.Unsetenv("TK_CFG")
			_ = os.Unsetenv("TK_REF")
		}()

		storage, err := artifacts.InternalStorage()
		if err != nil {
			return fmt.Errorf("failed to create internal storage for metrics: %v", err)
		}
		return uploadMetricsFiles(storage, files)
	}
}

func shouldRetry(ctx context.Context, step *data.StepData, hasTimeout bool, hasOwnTimeout bool, stdout interface {
	Printf(format string, args ...interface{})
}) bool {
	if step.Iteration >= step.Retry.Count || (!hasOwnTimeout && hasTimeout) {
		return false
	}

	until := step.Retry.Until
	if until == "" {
		until = "passed"
	}
	expr, err := expressions.CompileAndResolve(until, data.LocalMachine, runtime.GetInternalTestWorkflowMachine(ctx), expressions.FinalizerFail)
	if err != nil {
		stdout.Printf("failed to execute retry condition: %s: %s\n", until, err.Error())
		return false
	}
	shouldStop, _ := expr.Static().BoolValue()
	return !shouldStop
}

// exportWorkflowEnv gives a toolkit step with the service account token the workflow env only as data
// (TK_WORKFLOW_ENV, read by the env.* resolver), never in its process environment (TKC-8236).
func exportWorkflowEnv(kubernetes bool) {
	if !kubernetes {
		_ = os.Unsetenv(constants.EnvWorkflowEnv)
		return
	}
	workflowEnv, _ := json.Marshal(orchestration.Setup.MoveStepEnvToData())
	_ = os.Setenv(constants.EnvWorkflowEnv, string(workflowEnv))
}

// toolkitInternalConfig returns the internal config for a toolkit step. A container that holds it in its own
// environment (the setup container, and every container with the service account token) uses that rather than the
// copy in the shared state file, which an earlier user step can write (TKC-8236).
func toolkitInternalConfig(fromState testworkflowconfig.InternalConfig) testworkflowconfig.InternalConfig {
	if fromPod := orchestration.Setup.GetInternalConfig(); fromPod.Resource.Id != "" {
		return fromPod
	}
	return fromState
}
