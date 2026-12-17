// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//	https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package commands

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pkg/errors"
	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	commontcl "github.com/kubeshop/testkube/cmd/tcl/testworkflow-toolkit/common"
	"github.com/kubeshop/testkube/cmd/tcl/testworkflow-toolkit/spawn"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/data"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/instructions"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/artifacts"
	toolkitcommon "github.com/kubeshop/testkube/cmd/testworkflow-toolkit/common"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/env"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/env/config"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/transfer"
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/credentials"
	"github.com/kubeshop/testkube/pkg/executiondata"
	"github.com/kubeshop/testkube/pkg/expressions"
	"github.com/kubeshop/testkube/pkg/paralleldata"
	"github.com/kubeshop/testkube/pkg/tcl/expressionstcl"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/constants"
	"github.com/kubeshop/testkube/pkg/ui"
)

// ParallelOptions contains all dependencies for parallel execution
type ParallelOptions struct {
	Storage artifacts.InternalArtifactStorage
	// StepId is the id of the parallel step. When it is set, the step records what its workers
	// published, so the later steps can read it with parallel().
	StepId string
}

// DefaultParallelOptions creates options with production dependencies
func DefaultParallelOptions(cfg *config.ConfigV2) (*ParallelOptions, error) {
	cloud, err := env.Cloud()
	if err != nil {
		return nil, errors.Wrap(err, "could not create cloud client")
	}

	storage := artifacts.InternalStorageForAgent(
		cloud,
		cfg.Internal().Execution.EnvironmentId,
		cfg.Internal().Execution.Id,
		cfg.Internal().Workflow.Name,
		cfg.Ref(),
	)

	return &ParallelOptions{
		Storage: storage,
	}, nil
}

const (
	// DefaultWorkerTimeout is the default timeout for worker execution.
	// Workers that exceed this timeout are forcefully terminated.
	DefaultWorkerTimeout = 30 * time.Minute

	// UpdatesPerWorker is the expected number of status updates per worker.
	// Used to calculate buffer size for the updates channel to prevent blocking.
	// Typical updates: started, status change, completed = 3 updates.
	UpdatesPerWorker = 3
)

// WorkerRegistry manages worker status and lifecycle.
// Implementations must be thread-safe as multiple goroutines update worker state concurrently.
type WorkerRegistry interface {
	// SetStatus updates the execution status for a worker
	SetStatus(index int64, status *testkube.TestWorkflowStatus)
	// SetAddress stores the pod IP address for a worker
	SetAddress(index int64, address string)
	// Destroy removes all registry entries for a worker
	Destroy(index int64)
	// Count returns the number of registered workers
	Count() int64
	// AllPaused returns true if all registered workers are in paused state
	AllPaused() bool
	// Indexes returns all registered worker indices
	Indexes() []int64
}

// ParallelStatus represents the current status of a parallel worker.
// Serialized as JSON and sent via PrintOutput for UI updates.
type ParallelStatus struct {
	Index       int                              `json:"index"`
	Description string                           `json:"description,omitempty"`
	Current     string                           `json:"current,omitempty"`
	Logs        string                           `json:"logs,omitempty"`
	Status      testkube.TestWorkflowStatus      `json:"status,omitempty"`
	Signature   []testkube.TestWorkflowSignature `json:"signature,omitempty"`
	Result      *testkube.TestWorkflowResult     `json:"result,omitempty"`
}

// AsMap converts ParallelStatus to a map for JSON output.
// Used by the runner package to serialize status updates.
func (s ParallelStatus) AsMap() (v map[string]interface{}) {
	serialized, _ := json.Marshal(s)
	_ = json.Unmarshal(serialized, &v)
	return
}

// Update represents a worker status update sent through the updates channel.
// Used for communication between WorkerExecutor and ResumeOrchestrator.
type Update struct {
	index  int64                        // Worker index
	result *testkube.TestWorkflowResult // Current execution result (nil if no change)
	done   bool                         // True when worker execution completes
	err    error                        // Execution error if any
}

func NewParallelCmd() *cobra.Command {
	var base64Encoded bool
	var stepId string

	cmd := &cobra.Command{
		Use:   "parallel <spec>",
		Short: "Run parallel steps",
		Args:  cobra.ExactArgs(1),

		Run: func(cmd *cobra.Command, args []string) {
			cfg, err := config.LoadConfigV2()
			if err != nil {
				toolkitcommon.ExitOnError("loading configuration", err)
			}

			err = RunParallel(cmd.Context(), args[0], cfg, base64Encoded, stepId)
			if err != nil {
				toolkitcommon.Fail(err)
			}
			os.Exit(0)
		},
	}

	cmd.Flags().BoolVar(&base64Encoded, "base64", false, "spec is base64 encoded")
	cmd.Flags().StringVar(&stepId, "id", "", "id of the step, which names the workers in parallel()")

	return cmd
}

// ParallelExecutionResult contains the results of parallel execution.
// Used to determine overall success/failure of the parallel command.
type ParallelExecutionResult struct {
	TotalWorkers int64 // Total number of workers executed
	// FailedWorkers counts the workers that failed on their own.
	FailedWorkers int64
	// StoppedWorkers counts the workers that fail-fast stopped or did not start.
	StoppedWorkers int64
	FirstFailure   *WorkerFailure // The worker that failed first, nil when no worker failed
	// Workers holds what the workers published.
	Workers paralleldata.Group
}

// WorkerFailure is the cause of a worker that did not pass.
type WorkerFailure struct {
	Index   int64
	Reason  testkube.StopReason
	Message string
}

// WorkersFailedError is the failure of a parallel step. It names the worker that failed first,
// because the count alone does not tell the user what to fix. The workers that fail-fast stopped
// have their own count, because they did not fail on their own.
type WorkersFailedError struct {
	Failed  int64
	Stopped int64
	Total   int64
	First   *WorkerFailure
}

func (e *WorkersFailedError) Error() string {
	text := fmt.Sprintf("%d of %d workers failed", e.Failed, e.Total)
	if e.Stopped > 0 {
		text += ", and failFast stopped " + stoppedWorkers(e.Stopped, e.Failed+e.Stopped == e.Total)
	}
	text += "."
	if e.First != nil {
		text += fmt.Sprintf(" Worker %d: %s", e.First.Index+1, endSentence(e.First.Message))
	}
	return text
}

// stoppedWorkers names the workers that fail-fast stopped. When they are all the workers that did
// not fail, they are "the other" workers.
func stoppedWorkers(count int64, allOthers bool) string {
	switch {
	case allOthers && count == 1:
		return "the other worker"
	case allOthers:
		return fmt.Sprintf("the other %d", count)
	case count == 1:
		return "1 other worker"
	default:
		return fmt.Sprintf("%d other workers", count)
	}
}

// Reason returns the code of the worker that failed first, so an infrastructure failure of the
// worker is not read as a failure of the test. It is empty when the code has no type, so the step
// does not report a code that the classifier cannot read.
func (e *WorkersFailedError) Reason() testkube.StopReason {
	if e.First == nil || testkube.StatusDetailsTypeOf("", string(e.First.Reason)) == testkube.StatusDetailsTypeUnknown {
		return ""
	}
	return e.First.Reason
}

// workerFailures counts the workers that passed and the workers that failed on their own, and it
// keeps the cause of the first worker that failed.
type workerFailures struct {
	mu     sync.Mutex
	first  *WorkerFailure
	failed int64
	passed int64
}

// add records a worker that did not pass. A worker that another worker stopped is not a cause, so
// stopped leaves it out.
func (f *workerFailures) add(index int64, result *testkube.TestWorkflowResult, err error, stopped bool) {
	if stopped {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed++
	if f.first == nil {
		f.first = workerFailure(index, result, err)
	}
}

func (f *workerFailures) pass() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.passed++
}

// stoppedByFailFast reports whether another worker stopped this one. The shared context alone cannot
// tell, because two workers can fail on their own before the first one cancels it. A worker whose
// result failed, that a component other than fail-fast stopped, or that holds a cause of its own,
// for example oom-killed, is a cause.
func stoppedByFailFast(canceled bool, result *testkube.TestWorkflowResult) bool {
	if !canceled || result == nil {
		return canceled
	}
	if result.Status != nil && *result.Status == testkube.FAILED_TestWorkflowStatus {
		return false
	}
	details := result.StatusDetails
	if details == nil {
		return true
	}
	switch testkube.StopReason(details.Reason) {
	case "", testkube.StopReasonFailFast, testkube.StopReasonUnknown:
	default:
		return false
	}
	return details.Actor == "" || details.Actor == string(testkube.StopActorFailFast)
}

// workerFailure returns the cause of a worker from its final result. A worker with no result names
// only the error.
func workerFailure(index int64, result *testkube.TestWorkflowResult, err error) *WorkerFailure {
	failure := &WorkerFailure{Index: index}
	if result != nil && result.StatusDetails != nil {
		failure.Reason = testkube.StopReason(result.StatusDetails.Reason)
		failure.Message = statusCause(result.StatusDetails)
	}
	if failure.Message == "" && err != nil {
		failure.Message = err.Error()
	}
	if failure.Message == "" {
		failure.Message = "the worker failed"
	}
	return failure
}

// statusCause returns the cause from the status details of an execution that a step started: the
// message, else the words of the code. It is empty when the details hold no cause.
func statusCause(details *testkube.TestWorkflowStatusDetails) string {
	if details == nil {
		return ""
	}
	cause := details.Message
	if cause == "" && details.Reason != "" {
		cause = testkube.Cause{Reason: details.Reason}.String()
	}
	return strings.TrimSpace(cause)
}

// endSentence ends the text with a period when it does not end a sentence already. The step
// message puts the message of a child as it is, so a child sentence keeps its own end.
func endSentence(text string) string {
	const sentenceEnds = ".!?"
	text = strings.TrimSpace(text)
	if text == "" || strings.ContainsRune(sentenceEnds, rune(text[len(text)-1])) {
		return text
	}
	return text + "."
}

// RunParallel executes parallel workers and returns an error if any failures occur.
// This is the main entry point for parallel execution, handling the complete lifecycle:
// 1. Parse and validate the parallel specification
// 2. Calculate the number of workers based on matrix/shards/count
// 3. Build individual worker specifications with resolved expressions
// 4. Execute workers with configured parallelism limits
// 5. Monitor execution and handle failures
//
// The base64Encoded flag indicates the spec was encoded to prevent testworkflow-init
// from prematurely resolving expressions like {{ matrix.* }} or {{ shard.* }}.
// Returns nil if all workers succeed, error if any fail or on configuration errors.
func RunParallel(ctx context.Context, specContent string, cfg *config.ConfigV2, base64Encoded bool, stepId string) error {
	opts, err := DefaultParallelOptions(cfg)
	if err != nil {
		return err
	}
	opts.StepId = stepId
	return RunParallelWithOptions(ctx, specContent, cfg, base64Encoded, opts)
}

// RunParallelWithOptions executes parallel workers with injected dependencies.
// See RunParallel for base64Encoded parameter explanation.
func RunParallelWithOptions(ctx context.Context, specContent string, cfg *config.ConfigV2, base64Encoded bool, opts *ParallelOptions) error {
	// Load state and credentials once at the beginning
	data.GetState() // Load state to ensure StateMachine is populated
	stateMachine := data.StateMachine
	credentialMachine := credentials.NewCredentialMachine(data.Credentials())

	parallel, params, parallelism, err := parseAndValidateSpec(specContent, cfg, base64Encoded, stateMachine, credentialMachine)
	if err != nil {
		return err
	}

	if params.Count == 0 {
		fmt.Printf("0 instances requested (combinations=%d, count=%d), skipping\n", params.MatrixCount, params.ShardCount)
		publishWorkers(cfg, opts.StepId, paralleldata.Group{})
		return nil
	}

	fmt.Println("Parallelism: " + params.String(parallelism))

	// The workers resolve parallel() against the parallel steps that finished in this pod, except the
	// parallel steps a worker declares itself, which it resolves in its own pod (see resolveWorkerSpec).
	groups := data.ParallelGroups()

	workers, transferSrv, err := prepareWorkers(parallel, params, cfg, stateMachine, groups, credentialMachine)
	if err != nil {
		return err
	}

	if err := StartTransferServer(transferSrv); err != nil {
		return errors.Wrap(err, "starting transfer server")
	}

	if len(workers) == 0 {
		fmt.Println("nothing to run")
		publishWorkers(cfg, opts.StepId, paralleldata.Group{Count: params.Count})
		return nil
	}

	run := &parallelRun{
		workers:           workers,
		params:            params,
		parallelism:       parallelism,
		failFast:          parallel.FailFast,
		cfg:               cfg,
		storage:           opts.Storage,
		stateMachine:      stateMachine,
		credentialMachine: credentialMachine,
		groups:            groups,
	}
	result := run.execute(ctx)
	// Failed workers are recorded too, so an aggregate can read what each shard got to
	publishWorkers(cfg, opts.StepId, result.Workers)

	if result.FailedWorkers == 0 && result.StoppedWorkers == 0 {
		fmt.Printf("Successfully finished %d workers.\n", result.TotalWorkers)
	} else {
		fmt.Printf("Failed to finish %d out of %d expected workers.\n", result.FailedWorkers+result.StoppedWorkers, result.TotalWorkers)
		return &WorkersFailedError{Failed: result.FailedWorkers, Stopped: result.StoppedWorkers, Total: result.TotalWorkers, First: result.FirstFailure}
	}

	return nil
}

// publishWorkers records what the workers published for the later steps of the pod. It is a hint, so
// it is stored in the state of the pod and not saved on the execution record. A step with no id cannot
// be addressed, so it records nothing.
func publishWorkers(cfg *config.ConfigV2, stepId string, group paralleldata.Group) {
	if stepId == "" {
		return
	}
	if group.Workers == nil {
		group.Workers = []paralleldata.Worker{}
	}
	instructions.PrintHintDetails(cfg.Ref(), paralleldata.InstructionName(stepId), group)
}

// resolveWorkerSpec resolves the specification of a worker in place: a *testworkflowsv1.StepParallel
// while the workers are built, and the *testworkflowsv1.TestWorkflowSpec of one worker in the final
// resolution. parallel() reads the parallel steps that finished in this pod, except the ones the worker
// resolves in a pod of its own.
//
// Every nested parallel step runs its steps in pods of its own, so each level of nesting is a scope. A
// parallel step a level declares shadows a group of this pod with the same id in that level and in the
// levels nested in it, never in the levels around it, which run in other pods. So the specification is
// resolved level by level, outermost first:
//
//  1. The names of the steps of the level are resolved, and saved on the specification. The processor
//     of the worker derives the id of a step from its name as it is then - `Shard {{ index }}` is
//     `shard_0` in the first worker - so the ids can only be read once the names are resolved.
//  2. The ids of the parallel steps the level declares are added to those of the levels around it.
//  3. The level is resolved with those ids shadowed, without the steps of its nested parallel steps.
//     The rest of a nested parallel step is resolved here, because this level runs it.
//  4. The steps of each nested parallel step are resolved as a level of their own.
//
// A name that still holds an expression has an id nobody knows yet. Before the final resolution, the
// level, and the levels nested in it, then leave parallel() to it. The final resolution is the last
// one, so it takes the id from the name as it is, which is what the processor of the worker does.
func resolveWorkerSpec(spec interface{}, groups map[string]paralleldata.Group, final bool, machines ...expressions.Machine) error {
	var lists []*[]testworkflowsv1.Step
	switch v := spec.(type) {
	case *testworkflowsv1.StepParallel:
		lists = []*[]testworkflowsv1.Step{&v.Setup, &v.Steps, &v.After}
	case *testworkflowsv1.TestWorkflowSpec:
		lists = []*[]testworkflowsv1.Step{&v.Setup, &v.Steps, &v.After}
	default:
		return fmt.Errorf("unsupported worker specification %T", spec)
	}
	scope := workerScope{groups: groups, final: final, machines: machines}
	return scope.resolve([]interface{}{spec}, lists, map[string]bool{}, false)
}

// maxForwardedGroupsSize bounds the groups passed to a worker. They travel in the internal configuration,
// which the init process reads from one environment variable, and Linux caps one at 128 KiB.
const maxForwardedGroupsSize = 64 * 1024

// forwardedGroups returns the groups of this pod that a worker has to carry with it: the ones a parallel()
// call of its final specification still reads, because an argument resolves only inside the worker, such as
// env.INDEX. A nested worker gets them through this one, so its steps count too.
//
// A group with the id of a parallel step the worker declares is left out. The worker reads its own step, and
// until that step ends the call has to fail rather than read the group of this pod.
func forwardedGroups(spec *testworkflowsv1.TestWorkflowSpec, groups map[string]paralleldata.Group) (map[string]paralleldata.Group, error) {
	if len(groups) == 0 {
		return nil, nil
	}
	refs, dynamic := paralleldata.References(spec)
	if !dynamic && len(refs) == 0 {
		return nil, nil
	}
	declared := levelParallelIds([]*[]testworkflowsv1.Step{&spec.Setup, &spec.Steps, &spec.After})

	forwarded := make(map[string]paralleldata.Group)
	for id, group := range groups {
		if (dynamic || refs[id]) && !slices.Contains(declared, id) {
			forwarded[id] = group
		}
	}
	serialized, err := json.Marshal(forwarded)
	if err != nil {
		return nil, errors.Wrap(err, "passing the outputs of the earlier parallel steps")
	}
	if len(serialized) > maxForwardedGroupsSize {
		return nil, fmt.Errorf("the worker reads the outputs of %s with parallel() arguments that resolve only inside the worker, and their %d bytes are over the limit of %d: use arguments that resolve before the worker starts, such as index, matrix or shard",
			strings.Join(slices.Sorted(maps.Keys(forwarded)), ", "), len(serialized), maxForwardedGroupsSize)
	}
	return forwarded, nil
}

type workerScope struct {
	groups   map[string]paralleldata.Group
	final    bool
	machines []expressions.Machine
}

// resolve resolves one level: the targets, whose steps are lists, inside the levels that declared the
// ids in shadowed. With unknown set, a level around it has an id nobody knows yet, so parallel() is left.
func (w workerScope) resolve(targets []interface{}, lists []*[]testworkflowsv1.Step, shadowed map[string]bool, unknown bool) error {
	// A name reads the scope of its own level: it cannot read a step of the level, which has not run yet
	if !w.resolveNames(lists, w.parallelMachine(shadowed, unknown)) {
		unknown = true
	}

	declared := make(map[string]bool, len(shadowed))
	for id := range shadowed {
		declared[id] = true
	}
	for _, id := range levelParallelIds(lists) {
		declared[id] = true
	}

	nested := levelParallelSteps(lists)
	bodies := make([][3][]testworkflowsv1.Step, len(nested))
	for i, parallel := range nested {
		bodies[i] = [3][]testworkflowsv1.Step{parallel.Setup, parallel.Steps, parallel.After}
		parallel.Setup, parallel.Steps, parallel.After = nil, nil, nil
	}
	machines := append(append([]expressions.Machine{}, w.machines...), w.parallelMachine(declared, unknown))
	var err error
	for _, target := range targets {
		if err = expressions.Simplify(target, machines...); err != nil {
			break
		}
	}
	for i, parallel := range nested {
		parallel.Setup, parallel.Steps, parallel.After = bodies[i][0], bodies[i][1], bodies[i][2]
	}
	if err != nil {
		return err
	}

	// The setup, steps and after steps of a parallel step share the id namespace of its workers
	for _, parallel := range nested {
		body := []*[]testworkflowsv1.Step{&parallel.Setup, &parallel.Steps, &parallel.After}
		if err := w.resolve([]interface{}{body[0], body[1], body[2]}, body, declared, unknown); err != nil {
			return err
		}
	}
	return nil
}

// parallelMachine resolves parallel() against the groups of this pod with the ids shadowed. With unknown
// set, it resolves nothing.
func (w workerScope) parallelMachine(shadowed map[string]bool, unknown bool) expressions.Machine {
	if unknown {
		return paralleldata.NewScopedMachine(nil, nil)
	}
	return paralleldata.NewScopedMachine(w.groups, shadowed)
}

// resolveNames resolves the names of the steps of the level in place. It reports false when a name could
// not be resolved, unless this is the final resolution, which keeps such a name as it is.
func (w workerScope) resolveNames(lists []*[]testworkflowsv1.Step, parallelMachine expressions.Machine) bool {
	machines := append([]expressions.Machine{parallelMachine}, w.machines...)
	resolved := true
	walkLevel(lists, func(step *testworkflowsv1.Step) {
		if !strings.Contains(step.Name, "{{") {
			return
		}
		name, err := expressions.EvalTemplate(step.Name, machines...)
		if err == nil {
			step.Name = name
		} else if !w.final {
			resolved = false
		}
	})
	return resolved
}

// walkLevel calls fn for every step of the level, including the steps of its groups, but not the steps
// of its nested parallel steps, which are levels of their own.
func walkLevel(lists []*[]testworkflowsv1.Step, fn func(step *testworkflowsv1.Step)) {
	var walk func(steps []testworkflowsv1.Step)
	walk = func(steps []testworkflowsv1.Step) {
		for i := range steps {
			fn(&steps[i])
			walk(steps[i].Setup)
			walk(steps[i].Steps)
		}
	}
	for _, list := range lists {
		walk(*list)
	}
}

// levelParallelSteps returns the nested parallel steps of the level.
func levelParallelSteps(lists []*[]testworkflowsv1.Step) []*testworkflowsv1.StepParallel {
	var steps []*testworkflowsv1.StepParallel
	walkLevel(lists, func(step *testworkflowsv1.Step) {
		if step.Parallel != nil {
			steps = append(steps, step.Parallel)
		}
	})
	return steps
}

// levelParallelIds returns the ids of the parallel steps the level declares. A step without an explicit id
// gets the id the processor derives from its name, with the suffix that tells apart steps with the same
// name. The ids are resolved on a copy, and a definition error is left for the processor of the worker.
func levelParallelIds(lists []*[]testworkflowsv1.Step) []string {
	spec := &testworkflowsv1.TestWorkflowSpec{}
	copies := []*[]testworkflowsv1.Step{&spec.Setup, &spec.Steps, &spec.After}
	for i, list := range lists {
		for _, step := range *list {
			*copies[i] = append(*copies[i], *step.DeepCopy())
		}
	}
	_ = testworkflowprocessor.ResolveAndValidateStepIds(spec)
	var ids []string
	walkLevel(copies, func(step *testworkflowsv1.Step) {
		if step.Parallel == nil {
			return
		}
		if id := testworkflowprocessor.ResolveStepId(step.StepMeta); id != "" {
			ids = append(ids, id)
		}
	})
	return ids
}

// workerOutputs collects what the workers published while they run. Workers run concurrently, so
// it is guarded by a mutex.
type workerOutputs struct {
	mu      sync.Mutex
	workers map[int64]*paralleldata.Worker
}

func newWorkerOutputs() *workerOutputs {
	return &workerOutputs{workers: make(map[int64]*paralleldata.Worker)}
}

func (w *workerOutputs) get(index int64) *paralleldata.Worker {
	if w.workers[index] == nil {
		w.workers[index] = &paralleldata.Worker{Index: index, Outputs: make(map[string]string)}
	}
	return w.workers[index]
}

// merge adds an outputs instruction of the worker. The instructions arrive in the order the steps
// emitted them, so a later step wins, and a replayed instruction changes nothing.
func (w *workerOutputs) merge(index int64, output testkube.TestWorkflowOutput) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	executiondata.MergeOutputs(w.get(index).Outputs, output)
}

// finish records the final status of the worker.
func (w *workerOutputs) finish(index int64, status *testkube.TestWorkflowStatus) {
	if w == nil || status == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.get(index).Status = *status
}

// group returns the workers ordered by index.
func (w *workerOutputs) group(count int64) paralleldata.Group {
	group := paralleldata.Group{Count: count, Workers: []paralleldata.Worker{}}
	if w == nil {
		return group
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for index := int64(0); index < count; index++ {
		if worker, ok := w.workers[index]; ok {
			group.Workers = append(group.Workers, *worker)
		}
	}
	return group
}

// parseAndValidateSpec parses the input spec and calculates execution parameters.
// Uses a machine without env resolution to preserve {{env.X}} expressions for workers.
// Returns the normalized spec, calculated parameters (worker count, matrix, shards) and the resolved parallelism.
func parseAndValidateSpec(specContent string, cfg *config.ConfigV2, base64Encoded bool, stateMachine expressions.Machine, credentialMachine expressions.Machine) (*testworkflowsv1.StepParallel, *commontcl.ParamsSpec, int64, error) {
	parser := &ParallelSpecParser{}
	parallel, err := parser.ParseSpec(specContent, base64Encoded)
	if err != nil {
		return nil, nil, 0, &DefinitionError{Subject: parallelSubject, Err: err}
	}

	parser.NormalizeParallelSpec(parallel)

	// Preserve env.* expressions for parallel workers
	baseMachine := spawn.ParallelCreateBaseMachineWithoutEnv(cfg, stateMachine, data.ExecutionDataMachine(), data.ParallelDataMachine(), credentialMachine)

	params, err := commontcl.GetParamsSpec(parallel.Matrix, parallel.Shards, parallel.Count, parallel.MaxCount, baseMachine)
	if err != nil {
		return nil, nil, 0, &DefinitionError{Subject: parallelSubject, Err: err}
	}

	parallelism, err := readParallelism(parallel.Parallelism, baseMachine)
	if err != nil {
		return nil, nil, 0, &DefinitionError{Subject: parallelSubject, Err: err}
	}

	return parallel, params, parallelism, nil
}

// readParallelism resolves how many workers may run at once.
// Both an unset value and 0 mean unlimited, because a stored workflow may hold 0.
func readParallelism(value *testworkflowsv1.ConfigValue, machines ...expressions.Machine) (int64, error) {
	if value == nil {
		return spawn.DefaultParallelism, nil
	}
	parallelism, err := commontcl.ReadCount(*value, machines...)
	if err != nil {
		return 0, fmt.Errorf("parallelism: %w", err)
	}
	if parallelism == 0 {
		return spawn.DefaultParallelism, nil
	}
	return parallelism, nil
}

// parallelSubject names the parallel step in an error of its definition.
const parallelSubject = "The parallel step"

// prepareWorkers initializes transfer server and builds worker specifications.
// Creates a transfer server for file sharing between parent and workers.
// Uses expression machine without env resolution to preserve environment expressions.
// Returns worker specs and initialized transfer server.
func prepareWorkers(parallel *testworkflowsv1.StepParallel, params *commontcl.ParamsSpec, cfg *config.ConfigV2, stateMachine expressions.Machine, groups map[string]paralleldata.Group, credentialMachine expressions.Machine) ([]WorkerSpec, transfer.Server, error) {
	transferSrv := transfer.NewServer(constants.DefaultTransferDirPath, cfg.IP(), constants.DefaultTransferPort)

	// Preserve env.* expressions for parallel workers
	baseMachine := spawn.ParallelCreateBaseMachineWithoutEnv(cfg, stateMachine, data.ExecutionDataMachine(), credentialMachine)

	builder := NewParallelWorkersBuilder(transferSrv, baseMachine, params, cfg)
	builder.parallelGroups = groups
	workers, err := builder.BuildWorkerSpecs(parallel)
	if err != nil {
		return nil, nil, definitionOrRuntime(parallelSubject, err)
	}

	return workers, transferSrv, nil
}

// ParallelSpecParser handles parsing of parallel specifications
type ParallelSpecParser struct{}

// ParseSpec parses the parallel spec from command arguments.
// Supports two input formats:
//   - Base64 encoded JSON (--base64 flag): Used by the processor to prevent testworkflow-init
//     from prematurely resolving expressions like {{ matrix.value }} or {{ shard.index }}
//   - Raw JSON (legacy): Direct JSON as argument (kept for backward compatibility)
//
// Returns parsed StepParallel or error if parsing fails.
func (p *ParallelSpecParser) ParseSpec(specContent string, base64Encoded bool) (*testworkflowsv1.StepParallel, error) {
	if specContent == "" {
		return nil, errors.New("no spec provided")
	}

	var parallel testworkflowsv1.StepParallel
	if base64Encoded {
		// Decode spec that was base64-encoded to hide expressions from testworkflow-init
		err := expressionstcl.DecodeBase64JSON(specContent, &parallel)
		if err != nil {
			return nil, errors.Wrap(err, "decoding parallel spec")
		}
	} else {
		if err := json.Unmarshal([]byte(specContent), &parallel); err != nil {
			return nil, errors.Wrap(err, "parsing parallel spec")
		}
	}

	return &parallel, nil
}

// NormalizeParallelSpec normalizes the parallel spec by injecting short syntax.
// Transforms StepOperations/StepControl at the parallel level into the first step.
// Also ensures required fields have default values (Content, Pod, ServiceAccount).
// Preserves StepExecuteStrategy (Count, MaxCount, Matrix, Shards) as these define execution parameters.
func (p *ParallelSpecParser) NormalizeParallelSpec(parallel *testworkflowsv1.StepParallel) {
	// Move top-level operations into a first step to maintain execution order
	// This allows users to specify operations directly on the parallel block
	// which will execute before any explicit steps
	if !reflect.ValueOf(parallel.StepControl).IsZero() || !reflect.ValueOf(parallel.StepOperations).IsZero() {
		parallel.Steps = append([]testworkflowsv1.Step{{
			StepControl:    parallel.StepControl,
			StepOperations: parallel.StepOperations,
		}}, parallel.Steps...)
		parallel.StepControl = testworkflowsv1.StepControl{}
		parallel.StepOperations = testworkflowsv1.StepOperations{}
	}

	// StepExecuteStrategy (Count, MaxCount, Matrix, Shards) contains core parallel execution parameters and must be preserved
	if parallel.Content == nil {
		parallel.Content = &testworkflowsv1.Content{}
	}

	if parallel.Pod == nil {
		parallel.Pod = &testworkflowsv1.PodConfig{}
	}
	if parallel.Pod.ServiceAccountName == "" {
		// Use templated expression that will be resolved to the actual service account
		parallel.Pod.ServiceAccountName = "{{internal.serviceaccount.default}}"
	}
}

// WorkerSpec contains specifications for a single parallel worker.
// Created by ParallelWorkersBuilder with all expressions resolved.
type WorkerSpec struct {
	Index        int64                            // Zero-based worker index
	Spec         testworkflowsv1.TestWorkflowSpec // Complete workflow spec for this worker
	Namespace    string                           // Kubernetes namespace for execution
	Description  string                           // Human-readable description with resolved expressions
	LogCondition *string                          // Condition for log collection (always/never/failed)
}

// ParallelWorkersBuilder builds worker specifications
type ParallelWorkersBuilder struct {
	transferSrv transfer.Server
	baseMachine expressions.Machine
	paramsSpec  *commontcl.ParamsSpec
	cfg         *config.ConfigV2
	// parallelGroups are the parallel steps that finished in this pod, which the workers read with parallel().
	parallelGroups map[string]paralleldata.Group
}

// NewParallelWorkersBuilder creates a new workers builder
func NewParallelWorkersBuilder(transferSrv transfer.Server, baseMachine expressions.Machine, paramsSpec *commontcl.ParamsSpec, cfg *config.ConfigV2) *ParallelWorkersBuilder {
	return &ParallelWorkersBuilder{
		transferSrv: transferSrv,
		baseMachine: baseMachine,
		paramsSpec:  paramsSpec,
		cfg:         cfg,
	}
}

// BuildWorkerSpecs builds specifications for all parallel workers.
// Creates a WorkerSpec for each worker instance with:
// - Resolved expressions (index, matrix, shard values)
// - Configured file transfers (tarballs)
// - Proper namespace assignment
// - Log collection conditions
// Returns slice of WorkerSpec or error if building fails.
func (b *ParallelWorkersBuilder) BuildWorkerSpecs(parallel *testworkflowsv1.StepParallel) ([]WorkerSpec, error) {
	specs := make([]WorkerSpec, b.paramsSpec.Count)

	for i := int64(0); i < b.paramsSpec.Count; i++ {
		spec, err := b.buildSingleWorkerSpec(parallel, i)
		if err != nil {
			return nil, errors.Wrapf(err, "building worker %d", i)
		}
		specs[i] = spec
	}

	return specs, nil
}

// buildSingleWorkerSpec creates specification for a single worker instance.
// Resolves all expressions using the worker's index and matrix/shard values.
// Processes file transfers by creating tarballs and adding to content.
// Handles fetch operations by appending collection steps.
// Preserves log conditions for conditional log collection.
func (b *ParallelWorkersBuilder) buildSingleWorkerSpec(parallel *testworkflowsv1.StepParallel, index int64) (WorkerSpec, error) {
	machines := []expressions.Machine{b.baseMachine, b.paramsSpec.MachineAt(index)}

	var logCondition *string
	if parallel.Logs != nil {
		// Preserve log condition expression for later evaluation
		logCondition = common.Ptr(*parallel.Logs)
	}

	spec := parallel.DeepCopy()
	if err := resolveWorkerSpec(spec, b.parallelGroups, false, machines...); err != nil {
		return WorkerSpec{}, &spawn.ExpressionError{Err: err}
	}

	// Transfer and fetch run in this pod, where parallel() reads only the steps that finished here
	machines = append(machines, paralleldata.NewScopedMachine(b.parallelGroups, nil))

	// An output another workflow withheld resolves to a marker instead of the value it
	// was meant to carry. The worker would receive it baked into its specification, so
	// stop here - failing before anything is spawned says which output is missing far
	// more clearly than every worker failing on its own.
	if markers := executiondata.WithheldMarkersIn(&spec); len(markers) > 0 {
		return WorkerSpec{}, executiondata.WithheldError(fmt.Sprintf("worker %d of this parallel step", index), markers)
	}

	tarballs, err := spawn.ProcessTransfer(b.transferSrv, spec.Transfer, machines...)
	if err != nil {
		return WorkerSpec{}, errors.Wrap(err, "processing transfer")
	}
	spec.Content.Tarball = append(spec.Content.Tarball, tarballs...)

	fetchStep, err := spawn.ParallelProcessFetch(b.cfg, b.transferSrv, spec.Fetch, machines...)
	if err != nil {
		return WorkerSpec{}, errors.Wrap(err, "processing fetch")
	}
	if fetchStep != nil {
		// Append fetch operations as 'after' steps to collect outputs after main execution
		spec.After = append(spec.After, *fetchStep)
	}

	namespace := b.cfg.Namespace()
	if spec.Job != nil && spec.Job.Namespace != "" {
		namespace = spec.Job.Namespace
	}

	return WorkerSpec{
		Index:        index,
		Spec:         *spec.NewTestWorkflowSpec(),
		Namespace:    namespace,
		Description:  spec.Description,
		LogCondition: logCondition,
	}, nil
}

// WorkerExecutor handles execution of a single worker
type WorkerExecutor struct {
	storage         artifacts.InternalArtifactStorage
	registry        WorkerRegistry
	updates         chan<- Update
	fullBaseMachine expressions.Machine
	cfg             *config.ConfigV2
	// parallelGroups are the parallel steps that finished in this pod, which the workers read with parallel().
	parallelGroups map[string]paralleldata.Group
	// outputs collects what the workers published. When it is nil, the outputs are not read.
	outputs *workerOutputs
}

// NewWorkerExecutor creates a new worker executor
func NewWorkerExecutor(storage artifacts.InternalArtifactStorage, registry WorkerRegistry, updates chan<- Update, fullBaseMachine expressions.Machine, cfg *config.ConfigV2) *WorkerExecutor {
	return &WorkerExecutor{
		storage:         storage,
		registry:        registry,
		updates:         updates,
		fullBaseMachine: fullBaseMachine,
		cfg:             cfg,
	}
}

// ExecuteWorker executes a single worker.
// Handles the complete worker lifecycle:
// 1. Builds execution configuration with proper expression resolution
// 2. Registers worker in the registry
// 3. Deploys worker via ExecutionWorker client
// 4. Monitors execution status
// 5. Handles cleanup (logs, resources)
// Returns true if worker passed, false if failed, and error for execution issues.
// Uses non-blocking channel operations to prevent deadlocks.
func (e *WorkerExecutor) ExecuteWorker(ctx context.Context, worker WorkerSpec, paramsSpec *commontcl.ParamsSpec, onResult ...func(passed bool, result *testkube.TestWorkflowResult, err error)) (bool, error) {
	log := spawn.ParallelCreateLogger("worker", worker.Description, worker.Index, paramsSpec.Count)

	cfg := *e.cfg.Internal()
	cfg.Resource = spawn.ParallelCreateResourceConfig(e.cfg, e.cfg.Ref()+"-", worker.Index)
	cfg.Worker.Namespace = worker.Namespace
	// Build expression machine with full context hierarchy:
	// resource -> worker -> base -> PVC -> params (index/matrix/shard)
	machine := expressions.CombinedMachines(
		testworkflowconfig.CreateResourceMachine(&cfg.Resource),
		testworkflowconfig.CreateWorkerMachine(&cfg.Worker),
		e.fullBaseMachine,
		testworkflowconfig.CreatePvcMachine(cfg.Execution.PvcNames),
		paramsSpec.MachineAt(worker.Index),
	)

	// Apply final expression resolution with all context (resource, worker, PVC, params)
	_ = resolveWorkerSpec(&worker.Spec, e.parallelGroups, true, machine)
	forwarded, forwardErr := forwardedGroups(&worker.Spec, e.parallelGroups)

	// The log condition is evaluated in this pod, where parallel() reads only the steps that finished here
	machine = expressions.CombinedMachines(machine, paralleldata.NewScopedMachine(e.parallelGroups, nil))

	// Register worker with nil status to indicate it's queued but not yet started
	e.registry.SetStatus(worker.Index, nil)

	// Non-blocking update: if context cancelled, cleanup and exit
	// Otherwise send initial status update
	select {
	case <-ctx.Done():
		e.registry.Destroy(worker.Index)
		return false, ctx.Err()
	case e.updates <- Update{index: worker.Index}:
	}

	if forwardErr != nil {
		log("error", "failed to prepare resources", forwardErr.Error())
		e.registry.Destroy(worker.Index)
		return false, forwardErr
	}

	// Deploy the resource with timeout
	scheduledAt := time.Now()

	execCtx, execCancel := context.WithTimeout(ctx, DefaultWorkerTimeout)
	defer execCancel()

	result, err := spawn.ParallelExecutionWorker(e.cfg).Execute(execCtx, executionworkertypes.ExecuteRequest{
		ResourceId:   cfg.Resource.Id,
		Execution:    cfg.Execution,
		Workflow:     testworkflowsv1.TestWorkflow{ObjectMeta: metav1.ObjectMeta{Name: cfg.Workflow.Name, Labels: cfg.Workflow.Labels}, Spec: worker.Spec},
		ScheduledAt:  &scheduledAt,
		ControlPlane: cfg.ControlPlane,
		// Each worker gets unique artifact path based on its index
		ArtifactsPathPrefix: spawn.ParallelCreateResourceConfig(e.cfg, "", worker.Index).FsPrefix,
		ParallelGroups:      forwarded,
	})
	if err != nil {
		log("error", "failed to prepare resources", err.Error())
		e.registry.Destroy(worker.Index)
		return false, err
	}

	return e.monitorWorkerExecution(ctx, worker, *result, cfg, machine, paramsSpec, log, onResult...)
}

// monitorWorkerExecution monitors a worker's execution and handles status updates.
// Watches for status notifications from the execution worker.
// Sends non-blocking updates to prevent channel congestion.
// Ensures cleanup happens via defer even if monitoring fails.
// Returns true if worker passed, false otherwise.
func (e *WorkerExecutor) monitorWorkerExecution(ctx context.Context, worker WorkerSpec, result executionworkertypes.ExecuteResult, cfg testworkflowconfig.InternalConfig, machine expressions.Machine, paramsSpec *commontcl.ParamsSpec, log func(...string), onResult ...func(passed bool, result *testkube.TestWorkflowResult, err error)) (bool, error) {
	var lastResult testkube.TestWorkflowResult

	defer func() {
		e.handleWorkerCleanup(ctx, worker, lastResult, cfg, machine, paramsSpec, log)
	}()

	instructions.PrintOutput(e.cfg.Ref(), "parallel", ParallelStatus{Index: int(worker.Index), Signature: result.Signature})

	monitorCtx, monitorCancel := context.WithCancel(ctx)
	defer monitorCancel()

	notifications := spawn.ParallelExecutionWorker(e.cfg).StatusNotifications(monitorCtx, cfg.Resource.Id, executionworkertypes.StatusNotificationsOptions{
		Hints: executionworkertypes.Hints{
			Namespace:   result.Namespace,
			Signature:   result.Signature,
			ScheduledAt: &result.ScheduledAt,
		},
		Outputs: e.outputs != nil,
	})

	if notifications.Err() != nil {
		log("error", "failed to connect to the parallel worker", notifications.Err().Error())
		e.outputs.finish(worker.Index, finishedStatus(lastResult))
		return false, notifications.Err()
	}

	log("created")

	passed, err := e.processWorkerNotifications(ctx, notifications, worker, result.Signature, log, &lastResult)
	e.outputs.finish(worker.Index, finishedStatus(lastResult))
	// Notify caller of pass/fail BEFORE cleanup runs (which may take 25+ seconds).
	// This allows failFast to cancel other workers promptly.
	for _, cb := range onResult {
		cb(passed, lastResult.Clone(), err)
	}
	return passed, err
}

// finishedStatus is the status parallel() reads for a worker whose monitoring ended. A watch that was
// interrupted can leave a status that is not terminal, such as running, but the cleanup destroys the
// worker and the parallel step finishes, so the worker ended aborted.
func finishedStatus(result testkube.TestWorkflowResult) *testkube.TestWorkflowStatus {
	if result.Status != nil && result.Status.Finished() {
		return result.Status
	}
	return common.Ptr(testkube.ABORTED_TestWorkflowStatus)
}

// processWorkerNotifications processes status updates from a worker.
// Tracks node assignment, IP allocation, and execution status changes.
// Uses non-blocking channel sends to avoid deadlocks during status updates.
// Handles abnormal termination by setting ABORTED status.
// Returns worker success status and any notification errors.
func (e *WorkerExecutor) processWorkerNotifications(ctx context.Context, notifications executionworkertypes.StatusNotificationsWatcher, worker WorkerSpec, signature []testkube.TestWorkflowSignature, log func(...string), lastResult *testkube.TestWorkflowResult) (bool, error) {
	monitor := &workerMonitor{
		executor:   e,
		index:      worker.Index,
		signature:  signature,
		log:        log,
		lastResult: lastResult,
		prevStatus: testkube.QUEUED_TestWorkflowStatus,
	}
	for {
		select {
		case <-ctx.Done():
			// Context cancelled (e.g. fail-fast triggered) — mark worker as aborted
			// so the UI shows the correct status instead of the last intermediate state
			monitor.abort()
			return false, ctx.Err()
		case v, ok := <-notifications.Channel():
			if !ok {
				// The canceled context closes the watch too, and select may see that first
				if ctx.Err() != nil {
					monitor.abort()
					return false, ctx.Err()
				}
				return false, monitor.interrupted(notifications.Err())
			}
			if finished, passed := monitor.handle(ctx, v); finished {
				return passed, nil
			}
		}
	}
}

// workerMonitor follows the status notifications of one worker.
type workerMonitor struct {
	executor  *WorkerExecutor
	index     int64
	signature []testkube.TestWorkflowSignature
	log       func(...string)
	// lastResult belongs to the caller, which reads it after the monitoring ends.
	lastResult *testkube.TestWorkflowResult

	prevStatus testkube.TestWorkflowStatus
	prevStep   string
	scheduled  bool
	ipAssigned bool
}

// handle processes one notification. It reports whether the worker finished, and whether it passed.
func (m *workerMonitor) handle(ctx context.Context, v executionworkertypes.StatusNotification) (finished, passed bool) {
	if v.Output != nil {
		m.executor.outputs.merge(m.index, *v.Output)
		return false, false
	}
	if !m.scheduled && v.NodeName != "" {
		m.scheduled = true
		m.log(fmt.Sprintf("assigned to %s node", ui.LightBlue(v.NodeName)))
	}
	if !m.ipAssigned && v.PodIp != "" {
		m.ipAssigned = true
		m.executor.registry.SetAddress(m.index, v.PodIp)
	}
	if v.Result == nil {
		return false, false
	}
	return m.handleResult(ctx, v.Result)
}

// handleResult reports a change of the status or of the current step. It reports whether the worker
// finished, and whether it passed.
func (m *workerMonitor) handleResult(ctx context.Context, result *testkube.TestWorkflowResult) (finished, passed bool) {
	*m.lastResult = *result
	status := common.ResolvePtr(result.Status, testkube.QUEUED_TestWorkflowStatus)
	// Get current step reference from the workflow signature
	step := m.lastResult.Current(m.signature)
	if status == m.prevStatus && step == m.prevStep {
		return false, false
	}

	if status != m.prevStatus {
		m.log(string(status))
	}
	if !m.sendUpdate(result) {
		m.log("warning", "skipping status update due to full channel")
	}
	m.prevStep = step
	m.prevStatus = status

	if !m.lastResult.IsFinished() {
		m.print(ParallelStatus{Status: status, Current: step})
		return false, false
	}

	// If context was cancelled (fail-fast) and the worker hadn't
	// already finished on its own, override status to aborted.
	// Workers that genuinely completed (passed/failed) before
	// cancellation keep their real status.
	if ctx.Err() != nil && status != testkube.FAILED_TestWorkflowStatus && m.lastResult.FinishedAt.IsZero() {
		status = testkube.ABORTED_TestWorkflowStatus
		m.lastResult.Status = common.Ptr(status)
		result = m.lastResult.Clone()
	}
	m.print(ParallelStatus{Status: status, Result: result})
	return true, result.IsPassed()
}

// interrupted handles notifications that ended before the worker finished. It returns the error that
// ended them. Without an error the worker ended abnormally, so it is marked as aborted.
func (m *workerMonitor) interrupted(err error) error {
	if err != nil {
		m.log("error", err.Error())
		return err
	}
	m.log("could not determine status of the worker - aborting")
	if !m.abort() {
		m.log("error", "could not send final abort status")
	}
	return nil
}

// abort marks the worker as aborted. It reports whether the orchestrator got the update.
func (m *workerMonitor) abort() bool {
	m.lastResult.Status = common.Ptr(testkube.ABORTED_TestWorkflowStatus)
	if m.lastResult.FinishedAt.IsZero() {
		// Set finish time for aborted workers that didn't report completion
		m.lastResult.FinishedAt = time.Now().UTC()
	}
	m.print(ParallelStatus{Status: testkube.ABORTED_TestWorkflowStatus, Result: m.lastResult})
	return m.sendUpdate(m.lastResult.Clone())
}

// sendUpdate tries to send an update, but doesn't block if the channel is full.
// This prevents deadlock if the orchestrator is slow to process.
func (m *workerMonitor) sendUpdate(result *testkube.TestWorkflowResult) bool {
	select {
	case m.executor.updates <- Update{index: m.index, result: result}:
		return true
	default:
		return false
	}
}

func (m *workerMonitor) print(status ParallelStatus) {
	status.Index = int(m.index)
	instructions.PrintOutput(m.executor.cfg.Ref(), "parallel", status)
}

// handleWorkerCleanup performs cleanup operations for a completed worker.
// Evaluates log condition to determine if logs should be saved.
// Saves logs to artifact storage if condition is met.
// If the execution context was cancelled (e.g. fail-fast), aborts the worker
// (patches termination annotations + destroys K8s resources) instead of just destroying.
// Uses a separate cleanup context so cleanup always runs even when execution is cancelled.
// Always executes via defer to ensure cleanup even on failures.
func (e *WorkerExecutor) handleWorkerCleanup(ctx context.Context, worker WorkerSpec, lastResult testkube.TestWorkflowResult, cfg testworkflowconfig.InternalConfig, machine expressions.Machine, paramsSpec *commontcl.ParamsSpec, log func(...string)) {
	// Use a separate context for cleanup - the execution context may be cancelled
	// by fail-fast but we still need to save logs and clean up K8s resources
	cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cleanupCancel()

	cancelled := ctx.Err() != nil

	// Default behavior: save logs when no condition specified
	// Otherwise evaluate the condition expression (e.g., "failed", "always", "never")
	shouldSaveLogs := worker.LogCondition == nil
	if !shouldSaveLogs {
		var err error
		shouldSaveLogs, err = spawn.EvalLogCondition(*worker.LogCondition, lastResult, machine, e.fullBaseMachine, paramsSpec.MachineAt(worker.Index))
		if err != nil {
			log("warning", "log condition evaluation failed", err.Error())
		}
	}

	if shouldSaveLogs {
		logsFilePath, err := spawn.ParallelSaveLogs(e.cfg, cleanupCtx, e.storage, worker.Namespace, cfg.Resource.Id, "", worker.Index)
		if err == nil {
			instructions.PrintOutput(e.cfg.Ref(), "parallel", ParallelStatus{Index: int(worker.Index), Logs: e.storage.FullPath(logsFilePath)})
			log("saved logs")
		} else {
			log("warning", "problem saving the logs", err.Error())
		}
	}

	// If cancelled by fail-fast, abort the worker (patches termination annotations + destroys)
	// Otherwise just destroy resources normally
	var err error
	if cancelled {
		err = spawn.ParallelExecutionWorker(e.cfg).Abort(cleanupCtx, cfg.Resource.Id, executionworkertypes.DestroyOptions{
			Namespace: worker.Namespace,
			Actor:     testkube.StopActorFailFast,
		})
		if err == nil {
			log("aborted")
		} else {
			log("warning", "problem aborting worker", err.Error())
		}
	} else {
		err = spawn.ParallelExecutionWorker(e.cfg).Destroy(cleanupCtx, cfg.Resource.Id, executionworkertypes.DestroyOptions{
			Namespace: worker.Namespace,
		})
		if err == nil {
			log("cleaned resources")
		} else {
			log("warning", "problem cleaning up resources", err.Error())
		}
	}

	select {
	case e.updates <- Update{index: worker.Index, done: true, err: err}:
	default:
		log("warning", "could not send final update for worker", fmt.Sprintf("index=%d", worker.Index))
	}
}

// ResumeOrchestrator handles resuming paused workers
type ResumeOrchestrator struct {
	registry     WorkerRegistry
	updates      <-chan Update
	namespaces   []string
	descriptions []string
	cfg          *config.ConfigV2
}

// NewResumeOrchestrator creates a new resume orchestrator
func NewResumeOrchestrator(registry WorkerRegistry, updates <-chan Update, namespaces []string, descriptions []string, cfg *config.ConfigV2) *ResumeOrchestrator {
	return &ResumeOrchestrator{
		registry:     registry,
		updates:      updates,
		namespaces:   namespaces,
		descriptions: descriptions,
		cfg:          cfg,
	}
}

// Start starts the resume orchestration.
// Monitors worker status updates and coordinates resume operations.
// When all workers reach paused state, triggers simultaneous resume.
// Exits cleanly on context cancellation or channel closure.
// This ensures synchronized execution phases across all workers.
func (o *ResumeOrchestrator) Start(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case update, ok := <-o.updates:
			if !ok {
				return
			}

			if update.result != nil {
				o.registry.SetStatus(update.index, update.result.Status)
			}

			// Delete obsolete data
			if update.done || update.err != nil {
				o.registry.Destroy(update.index)
			}

			// Trigger synchronized resume when all active workers reach pause state
			if o.registry.Count() > 0 && o.registry.AllPaused() {
				o.resumeAllWorkers(ctx)
			}
		}
	}
}

// resumeAllWorkers resumes all paused workers simultaneously.
// Called when all workers reach paused state to ensure synchronized execution.
// Handles resume failures by aborting failed workers.
// Checks context cancellation to avoid operations after shutdown.
func (o *ResumeOrchestrator) resumeAllWorkers(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	default:
	}

	fmt.Println("resuming all workers")
	ids := common.MapSlice(o.registry.Indexes(), func(index int64) string {
		return spawn.ParallelGetResourceId(o.cfg, o.cfg.Ref()+"-", index)
	})

	errs := spawn.ParallelExecutionWorker(o.cfg).ResumeMany(ctx, ids, executionworkertypes.ControlOptions{})
	for _, err := range errs {
		if err.Id == "" {
			fmt.Printf("warn: %s\n", err.Error)
		} else {
			// Extract worker index from resource ID to identify which worker failed
			_, index := spawn.GetServiceByResourceId(err.Id)
			spawn.ParallelCreateLogger("worker", o.descriptions[index], index, int64(len(o.descriptions)))("warning", "failed to resume", err.Error.Error())

			select {
			case <-ctx.Done():
				return
			default:
				_ = spawn.ParallelExecutionWorker(o.cfg).Abort(ctx, err.Id, executionworkertypes.DestroyOptions{
					Namespace: o.namespaces[index],
					Actor:     testkube.StopActorRunner,
					Reason:    testkube.StopReasonWorkerResumeFailed,
					Detail:    err.Error.Error(),
				})
			}
		}
	}
}

// workerRunner runs one worker until it ends. onResult is called with the result before the cleanup.
type workerRunner interface {
	ExecuteWorker(ctx context.Context, worker WorkerSpec, paramsSpec *commontcl.ParamsSpec, onResult ...func(passed bool, result *testkube.TestWorkflowResult, err error)) (bool, error)
}

// parallelRun holds the workers of a parallel step and what their execution needs.
type parallelRun struct {
	workers           []WorkerSpec
	params            *commontcl.ParamsSpec
	parallelism       int64
	failFast          bool
	cfg               *config.ConfigV2
	storage           artifacts.InternalArtifactStorage
	stateMachine      expressions.Machine
	credentialMachine expressions.Machine
	// groups are the parallel steps that finished in this pod, which the workers read with parallel().
	groups map[string]paralleldata.Group
}

// execute runs the workers with the parallelism limit, and blocks until all of them end.
func (r *parallelRun) execute(ctx context.Context) *ParallelExecutionResult {
	// The namespaces and descriptions keep the order of the workers
	namespaces := make([]string, len(r.workers))
	descriptions := make([]string, len(r.workers))
	for i, worker := range r.workers {
		instructions.PrintOutput(r.cfg.Ref(), "parallel", ParallelStatus{
			Index:       int(worker.Index),
			Description: worker.Description,
		})
		namespaces[i] = worker.Namespace
		descriptions[i] = worker.Description
	}

	execCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	updates := make(chan Update, len(r.workers)*UpdatesPerWorker)
	registry := spawn.NewRegistry()

	resumeOrchestrator := NewResumeOrchestrator(registry, updates, namespaces, descriptions, r.cfg)
	go resumeOrchestrator.Start(execCtx)

	fullBaseMachine := spawn.ParallelCreateBaseMachine(r.cfg, r.stateMachine, data.ExecutionDataMachine(), r.credentialMachine)
	executor := NewWorkerExecutor(r.storage, registry, updates, fullBaseMachine, r.cfg)
	executor.parallelGroups = r.groups
	executor.outputs = newWorkerOutputs()

	failures := r.runWorkers(execCtx, cancel, executor)

	// Signal orchestrator to exit by closing updates channel
	close(updates)

	result := failures.result(r.params.Count, r.failFast)
	result.Workers = executor.outputs.group(r.params.Count)
	return result
}

// runWorkers runs the workers with the runner, and returns how they ended. With fail-fast, the first
// worker that fails calls cancel, which ends execCtx and so stops the others.
func (r *parallelRun) runWorkers(execCtx context.Context, cancel context.CancelFunc, runner workerRunner) *workerFailures {
	specs := make([]testworkflowsv1.TestWorkflowSpec, len(r.workers))
	namespaces := make([]string, len(r.workers))
	for i, worker := range r.workers {
		specs[i] = worker.Spec
		namespaces[i] = worker.Namespace
	}

	failures := &workerFailures{}

	// ExecuteParallel callback. Returns true if worker passed, false if failed
	run := func(index int64, namespace string, spec *testworkflowsv1.TestWorkflowSpec) bool {
		worker := r.worker(index, namespace)
		worker.Spec = *spec
		return r.executeWorker(execCtx, cancel, runner, worker, failures)
	}
	spawn.ExecuteParallel(execCtx, run, specs, namespaces, r.parallelism)
	return failures
}

// worker returns the worker with the index and the namespace.
func (r *parallelRun) worker(index int64, namespace string) WorkerSpec {
	for _, worker := range r.workers {
		if worker.Index == index && worker.Namespace == namespace {
			return worker
		}
	}
	return WorkerSpec{Index: index, Namespace: namespace}
}

// executeWorker runs one worker, records how it ended in failures, and reports whether it passed.
// With fail-fast, a worker that fails stops the others through cancel, which ends execCtx.
func (r *parallelRun) executeWorker(execCtx context.Context, cancel context.CancelFunc, runner workerRunner, worker WorkerSpec, failures *workerFailures) bool {
	// The callback runs when the worker ends, before the cleanup of the worker. The shared context is
	// read before this worker cancels it, so a canceled context means that another worker stopped
	// this one. A worker that ended with an error before a result calls no callback.
	reported := false
	passed, err := runner.ExecuteWorker(execCtx, worker, r.params, func(workerPassed bool, result *testkube.TestWorkflowResult, workerErr error) {
		reported = true
		if workerPassed {
			return
		}
		failures.add(worker.Index, result, workerErr, stoppedByFailFast(execCtx.Err() != nil, result))
		// failFast callback: cancel context immediately when a worker fails,
		// BEFORE cleanup runs, so other workers see the cancellation promptly
		if r.failFast {
			cancel()
		}
	})
	if err != nil {
		fmt.Printf("%d: error: %v\n", worker.Index, err)
	}
	if passed {
		failures.pass()
		return true
	}
	if !reported {
		stopped := execCtx.Err() != nil
		failures.add(worker.Index, nil, err, stopped)
		// A worker that fails before it has a result calls no callback, so failFast stops the
		// other workers here.
		if r.failFast && !stopped {
			cancel()
		}
	}
	return false
}

// result counts the workers that failed on their own apart from the workers that fail-fast stopped
// or did not start. Without fail-fast, or when no worker failed on its own, something outside the
// step stopped the workers, so all workers that did not pass count as failed.
func (f *workerFailures) result(total int64, failFast bool) *ParallelExecutionResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !failFast || f.failed == 0 {
		return &ParallelExecutionResult{TotalWorkers: total, FailedWorkers: total - f.passed, FirstFailure: f.first}
	}
	return &ParallelExecutionResult{
		TotalWorkers:   total,
		FailedWorkers:  f.failed,
		StoppedWorkers: total - f.failed - f.passed,
		FirstFailure:   f.first,
	}
}

// StartTransferServer starts the transfer server if needed.
// Only starts if there are files to transfer or fetch requests.
// The server enables efficient file sharing between parent and workers.
// Returns error if server fails to start.
func StartTransferServer(transferSrv transfer.Server) error {
	if transferSrv.Count() == 0 && transferSrv.RequestsCount() == 0 {
		return nil
	}

	infos := make([]string, 0)
	if transferSrv.Count() > 0 {
		infos = append(infos, fmt.Sprintf("sending %d tarballs", transferSrv.Count()))
	}
	if transferSrv.RequestsCount() > 0 {
		infos = append(infos, fmt.Sprintf("fetching %d requests", transferSrv.RequestsCount()))
	}

	fmt.Printf("Starting transfer server for %s...\n", strings.Join(infos, " and "))
	if _, err := transferSrv.Listen(); err != nil {
		return errors.Wrap(err, "failed to start transfer server")
	}
	fmt.Printf("Transfer server started.\n")
	return nil
}
