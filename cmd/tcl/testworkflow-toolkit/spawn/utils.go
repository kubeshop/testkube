// Copyright 2024 Testkube.
//
// Licensed as a Testkube Pro file under the Testkube Community
// License (the "License"); you may not use this file except in compliance with
// the License. You may obtain a copy of the License at
//
//	https://github.com/kubeshop/testkube/blob/main/licenses/TCL.txt

package spawn

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/errors"
	corev1 "k8s.io/api/core/v1"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	commontcl "github.com/kubeshop/testkube/cmd/tcl/testworkflow-toolkit/common"
	"github.com/kubeshop/testkube/cmd/testworkflow-init/data"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/artifacts"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/env"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/env/config"
	"github.com/kubeshop/testkube/cmd/testworkflow-toolkit/transfer"
	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/credentials"
	"github.com/kubeshop/testkube/pkg/expressions"
	"github.com/kubeshop/testkube/pkg/expressions/libs"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/controller"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/kubernetesworker"
	"github.com/kubeshop/testkube/pkg/testworkflows/protectedpaths"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/constants"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/presets"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor/stage"
)

const (
	LogsRetryOnFailureDelay = 300 * time.Millisecond
	LogsRetryMaxAttempts    = 5
)

var (
	executionWorker   executionworkertypes.Worker
	executionWorkerMu sync.Mutex
)

func buildKubernetesWorkerConfig(cfg *testworkflowconfig.InternalConfig, debug bool) kubernetesworker.Config {
	return kubernetesworker.Config{
		Cluster: kubernetesworker.ClusterConfig{
			Id:               cfg.Worker.ClusterID,
			DefaultNamespace: cfg.Worker.Namespace, // TODO: Use current execution namespace?
			DefaultRegistry:  cfg.Worker.DefaultRegistry,
			// TODO: Fetch all the namespaces with service accounts?
			Namespaces: map[string]kubernetesworker.NamespaceConfig{
				cfg.Worker.Namespace: {
					DefaultServiceAccountName:  cfg.Worker.DefaultServiceAccount,
					AllowedServiceAccountNames: cfg.Worker.AllowedServiceAccounts,
				},
			},
		},
		ImageInspector: kubernetesworker.ImageInspectorConfig{
			CacheEnabled: cfg.Worker.ImageInspectorPersistenceEnabled,
			CacheKey:     cfg.Worker.ImageInspectorPersistenceCacheKey,
			CacheTTL:     cfg.Worker.ImageInspectorPersistenceCacheTTL,
		},
		Connection:             cfg.Worker.Connection,
		FeatureFlags:           cfg.Worker.FeatureFlags,
		RunnerId:               cfg.Worker.RunnerID,
		CommonEnvVariables:     cfg.Worker.CommonEnvVariables,
		LogAbortedDetails:      debug,
		AllowLowSecurityFields: cfg.Worker.AllowLowSecurityFields,
		// The children of a parallel step or a service go through the same security gate as their parent.
		AllowPrivilegedContainers:    cfg.Worker.AllowPrivilegedContainers,
		AllowHostPathVolumes:         cfg.Worker.AllowHostPathVolumes,
		AllowStepServiceAccountToken: cfg.Worker.AllowStepServiceAccountToken,
		SkipSecretsCleanup:           true,
		// Keep "*" from covering the agent service account in the pods of parallel workers and services as well.
		AgentServiceAccountName: cfg.Worker.ProtectedServiceAccount,
		AgentNamespace:          cfg.Worker.Namespace,
		DisableResourceMetrics:  cfg.Worker.DisableResourceMetrics,
		EmptyDirSizeLimit:       cfg.Worker.EmptyDirSizeLimit,
		DefaultImagePullPolicy:  cfg.Worker.DefaultImagePullPolicy,
		DefaultRunnerResources:  cfg.Worker.DefaultRunnerResources,
		TLSRetry: controller.TLSRetryConfig{
			MaxAttempts:  cfg.Worker.LogsTLSRetryMaxAttempts,
			InitialDelay: cfg.Worker.LogsTLSRetryInitialDelay,
			MaxDelay:     cfg.Worker.LogsTLSRetryMaxDelay,
		},
	}
}

// ExecutionWorker returns an execution worker using the global configuration.
func ExecutionWorker() executionworkertypes.Worker {
	executionWorkerMu.Lock()
	defer executionWorkerMu.Unlock()

	if executionWorker == nil {
		cfg := config.Config()
		executionWorker = executionworker.NewKubernetes(env.Kubernetes(), presets.NewPro(env.ImageInspector()), buildKubernetesWorkerConfig(cfg, config.Debug()))
	}
	return executionWorker
}

func MapDynamicListToStringList(list []interface{}) []string {
	result := make([]string, len(list))
	for i := range list {
		if v, ok := list[i].(string); ok {
			result[i] = v
		} else {
			b, _ := json.Marshal(list[i])
			result[i] = string(b)
		}
	}
	return result
}

// ExpressionError is an error of an expression in the definition of a step, for example a
// transfer path that cannot resolve. The user fixes it in the workflow. An error while the step
// packs or sends files is not one.
type ExpressionError struct {
	Err error
}

func (e *ExpressionError) Error() string {
	return e.Err.Error()
}

func (e *ExpressionError) Unwrap() error {
	return e.Err
}

func ProcessTransfer(transferSrv transfer.Server, transfer []testworkflowsv1.StepParallelTransfer, machines ...expressions.Machine) ([]testworkflowsv1.ContentTarball, error) {
	if len(transfer) == 0 {
		return nil, nil
	}
	result := make([]testworkflowsv1.ContentTarball, 0, len(transfer))
	for ti, t := range transfer {
		// Parse 'from' clause
		from, err := expressions.EvalTemplate(t.From, machines...)
		if err != nil {
			return nil, &ExpressionError{Err: errors.Wrapf(err, "%d.from", ti)}
		}

		// Parse 'to' clause
		to := from
		if t.To != "" {
			to, err = expressions.EvalTemplate(t.To, machines...)
			if err != nil {
				return nil, &ExpressionError{Err: errors.Wrapf(err, "%d.to", ti)}
			}
		}

		// Parse 'files' clause
		patterns := []string{"**/*"}
		if t.Files != nil && !t.Files.Dynamic {
			patterns = MapDynamicListToStringList(t.Files.Static)
		} else if t.Files != nil && t.Files.Dynamic {
			patternsExpr, err := expressions.EvalExpression(t.Files.Expression, machines...)
			if err != nil {
				return nil, &ExpressionError{Err: errors.Wrapf(err, "%d.files", ti)}
			}
			patternsList, err := patternsExpr.Static().SliceValue()
			if err != nil {
				return nil, &ExpressionError{Err: errors.Wrapf(err, "%d.files", ti)}
			}
			patterns = make([]string, len(patternsList))
			for pi, p := range patternsList {
				if s, ok := p.(string); ok {
					patterns[pi] = s
				} else {
					p, err := json.Marshal(s)
					if err != nil {
						return nil, &ExpressionError{Err: errors.Wrapf(err, "%d.files.%d", ti, pi)}
					}
					patterns[pi] = string(p)
				}
			}
		}

		// The toolkit may hold the service account token: it never packs a secret or system path (TKC-8236).
		if protectedpaths.OverlapsSystem(from) {
			return nil, &ExpressionError{Err: fmt.Errorf("%d.from: %q is a protected path and cannot be transferred", ti, from)}
		}
		entry, err := transferSrv.Include(from, patterns)
		if err != nil {
			return nil, errors.Wrapf(err, "%d", ti)
		}
		result = append(result, testworkflowsv1.ContentTarball{Url: entry.Url, Path: to, Mount: t.Mount})
	}
	return result, nil
}

// GetResourceId generates a resource ID using the global configuration.
func GetResourceId(prefix string, index int64) string {
	return fmt.Sprintf("%s-%s%d", config.Config().Resource.Id, prefix, index)
}

// CreateResourceConfig creates a resource configuration using the global configuration.
func CreateResourceConfig(prefix string, index int64) testworkflowconfig.ResourceConfig {
	cfg := config.Config()
	id := GetResourceId(prefix, index)
	fsPrefix := fmt.Sprintf("%s/%s%d", config.Ref(), prefix, index+1)
	if cfg.Resource.FsPrefix != "" {
		fsPrefix = fmt.Sprintf("%s/%s", cfg.Resource.FsPrefix, fsPrefix)
	}
	return testworkflowconfig.ResourceConfig{
		Id:       id,
		RootId:   cfg.Resource.RootId,
		FsPrefix: fsPrefix,
	}
}

func GetServiceByResourceId(jobName string) (string, int64) {
	regex := regexp.MustCompile(`-(.+?)-(\d+)$`)
	v := regex.FindSubmatch([]byte(jobName))
	if v == nil {
		return "", 0
	}
	index, err := strconv.ParseInt(string(v[2]), 10, 64)
	if err != nil {
		return "", 0
	}
	return string(v[1]), index
}

func ExecuteParallel[T any](ctx context.Context, run func(int64, string, *T) bool, items []T, namespaces []string, parallelism int64) int64 {
	var wg sync.WaitGroup
	wg.Add(len(items))
	ch := make(chan struct{}, parallelism)
	success := atomic.Int64{}
	skipped := atomic.Int64{}

	// Execute all operations
	for index := range items {
		// Prioritize context cancellation check before acquiring a slot
		select {
		case <-ctx.Done():
			skipped.Add(int64(len(items) - index))
			for j := index; j < len(items); j++ {
				wg.Done()
			}
			goto wait
		default:
		}
		// Wait for a parallelism slot, but also check for context cancellation
		select {
		case ch <- struct{}{}:
			// Got a slot, proceed with execution
		case <-ctx.Done():
			// Context cancelled — skip this and all remaining items
			skipped.Add(int64(len(items) - index))
			for j := index; j < len(items); j++ {
				wg.Done()
			}
			goto wait
		}
		go func(index int) {
			if run(int64(index), namespaces[index], &items[index]) {
				success.Add(1)
			}
			<-ch
			wg.Done()
		}(index)
	}
wait:
	wg.Wait()
	return int64(len(items)) - success.Load() - skipped.Load()
}

// SaveLogs saves execution logs to the artifact storage.
func SaveLogs(parentCtx context.Context, storage artifacts.InternalArtifactStorage, namespace, id, prefix string, index int64) (string, error) {
	filePath := fmt.Sprintf("logs/%s%d.log", prefix, index)

	var err error
	for i := 0; i < LogsRetryMaxAttempts; i++ {
		ctx, ctxCancel := context.WithCancel(parentCtx)
		reader := ExecutionWorker().Logs(ctx, id, executionworkertypes.LogsOptions{
			Hints: executionworkertypes.Hints{
				Namespace: namespace,
			},
			NoFollow: true,
		})
		err = reader.Err()
		if err == nil {
			err = storage.SaveStream(filePath, reader)
		}
		ctxCancel()
		if err == nil {
			break
		}
		time.Sleep(LogsRetryOnFailureDelay)
	}

	return filePath, err
}

// CreateLogger creates a logger function that prefixes output with instance information.
func CreateLogger(name, description string, index, count int64) func(...string) {
	label := commontcl.InstanceLabel(name, index, count)
	if description != "" {
		label += " (" + description + ")"
	}
	return func(s ...string) {
		fmt.Printf("%s: %s\n", label, strings.Join(s, ": "))
	}
}

// CreateBaseMachine creates a base expression machine with all available context.
func CreateBaseMachine() expressions.Machine {
	cfg := config.Config()
	orgSlug := cfg.Execution.OrganizationSlug
	if orgSlug == "" {
		orgSlug = cfg.Execution.OrganizationId
	}
	envSlug := cfg.Execution.EnvironmentSlug
	if envSlug == "" {
		envSlug = cfg.Execution.EnvironmentId
	}
	return expressions.CombinedMachines(
		data.GetBaseTestWorkflowMachine(),
		testworkflowconfig.CreateCloudMachine(&cfg.ControlPlane, orgSlug, envSlug),
		testworkflowconfig.CreateExecutionMachine(&cfg.Execution),
		testworkflowconfig.CreateWorkflowMachine(&cfg.Workflow),
		credentials.NewCredentialMachine(data.Credentials()),
	)
}

// CreateBaseMachineWithoutEnv creates a base expression machine that preserves
// env.* expressions for later resolution. Use this when building specs for services
// or workers that may have different environment variables than the parent.
// Unlike CreateBaseMachine, this does NOT include EnvMachine, so {{ env.X }}
// expressions remain unresolved and will be evaluated at runtime in the target container.
func CreateBaseMachineWithoutEnv() expressions.Machine {
	cfg := config.Config()
	orgSlug := cfg.Execution.OrganizationSlug
	if orgSlug == "" {
		orgSlug = cfg.Execution.OrganizationId
	}
	envSlug := cfg.Execution.EnvironmentSlug
	if envSlug == "" {
		envSlug = cfg.Execution.EnvironmentId
	}

	// Get file machine for filesystem access
	var wd, err = os.Getwd()
	if err != nil {
		wd = "/"
	}
	fileMachine := libs.NewFsMachine(protectedpaths.RootFS(), wd)

	// Load state to ensure StateMachine is populated
	data.GetState()

	return expressions.CombinedMachines(
		fileMachine,       // File system access (NO EnvMachine - preserves env.* expressions)
		data.StateMachine, // State access for output.*, services.*, status
		testworkflowconfig.CreateCloudMachine(&cfg.ControlPlane, orgSlug, envSlug),
		testworkflowconfig.CreateExecutionMachine(&cfg.Execution),
		testworkflowconfig.CreateWorkflowMachine(&cfg.Workflow),
		credentials.NewCredentialMachine(data.Credentials()),
	)
}

// createBaseMachineWithoutEnv creates a base machine without environment resolution.
// This is used during the parallel command's initial expression resolution phase
// where we need to preserve env.* expressions for later evaluation by workers.
// Additional machines can be provided to extend the base machine.
func createBaseMachineWithoutEnv(
	cfg *testworkflowconfig.InternalConfig,
	additionalMachines ...expressions.Machine,
) expressions.Machine {
	orgSlug := cfg.Execution.OrganizationSlug
	if orgSlug == "" {
		orgSlug = cfg.Execution.OrganizationId
	}
	envSlug := cfg.Execution.EnvironmentSlug
	if envSlug == "" {
		envSlug = cfg.Execution.EnvironmentId
	}

	// Get the base machine components without EnvMachine
	var wd, err = os.Getwd()
	if err != nil {
		wd = "/"
	}
	fileMachine := libs.NewFsMachine(protectedpaths.RootFS(), wd)

	// Create base machines list
	machines := []expressions.Machine{
		fileMachine, // File system access
		testworkflowconfig.CreateCloudMachine(&cfg.ControlPlane, orgSlug, envSlug),
		testworkflowconfig.CreateExecutionMachine(&cfg.Execution),
		testworkflowconfig.CreateWorkflowMachine(&cfg.Workflow),
	}

	// Append any additional machines provided
	machines = append(machines, additionalMachines...)

	return expressions.CombinedMachines(machines...)
}

func CreateResultMachine(result testkube.TestWorkflowResult) expressions.Machine {
	status := "queued"
	if result.Status != nil {
		if *result.Status == testkube.PASSED_TestWorkflowStatus {
			status = ""
		} else {
			status = string(*result.Status)
		}
	}
	return expressions.NewMachine().
		Register("status", status).
		Register("always", true).
		Register("never", false).
		Register("failed", status != "").
		Register("error", status != "").
		Register("passed", status == "").
		Register("success", status == "")
}

func EvalLogCondition(condition string, result testkube.TestWorkflowResult, machines ...expressions.Machine) (bool, error) {
	expr, err := expressions.EvalExpression(condition, append([]expressions.Machine{CreateResultMachine(result)}, machines...)...)
	if err != nil {
		return false, errors.Wrapf(err, "invalid expression for logs condition: %s", condition)
	}
	return expr.BoolValue()
}

var (
	parallelExecutionWorkerMap   = make(map[*config.ConfigV2]executionworkertypes.Worker)
	parallelExecutionWorkerMutex sync.Mutex
)

// ParallelExecutionWorker returns an execution worker using the provided configuration
func ParallelExecutionWorker(cfg *config.ConfigV2) executionworkertypes.Worker {
	parallelExecutionWorkerMutex.Lock()
	defer parallelExecutionWorkerMutex.Unlock()

	// Check if we already have a worker for this config
	if worker, exists := parallelExecutionWorkerMap[cfg]; exists {
		return worker
	}

	// Create new worker
	internalCfg := cfg.Internal()
	worker := executionworker.NewKubernetes(env.Kubernetes(), presets.NewPro(env.ImageInspector()), buildKubernetesWorkerConfig(internalCfg, cfg.Debug()))

	// Cache the worker
	parallelExecutionWorkerMap[cfg] = worker
	return worker
}

// ParallelGetResourceId generates a resource ID using the provided configuration
func ParallelGetResourceId(cfg *config.ConfigV2, prefix string, index int64) string {
	return fmt.Sprintf("%s-%s%d", cfg.Internal().Resource.Id, prefix, index)
}

// ParallelCreateResourceConfig creates a resource configuration using the provided config
func ParallelCreateResourceConfig(cfg *config.ConfigV2, prefix string, index int64) testworkflowconfig.ResourceConfig {
	internalCfg := cfg.Internal()
	id := ParallelGetResourceId(cfg, prefix, index)
	fsPrefix := fmt.Sprintf("%s/%s%d", cfg.Ref(), prefix, index+1)
	if internalCfg.Resource.FsPrefix != "" {
		fsPrefix = fmt.Sprintf("%s/%s", internalCfg.Resource.FsPrefix, fsPrefix)
	}
	return testworkflowconfig.ResourceConfig{
		Id:       id,
		RootId:   internalCfg.Resource.RootId,
		FsPrefix: fsPrefix,
	}
}

// ParallelSaveLogs saves logs for a worker using the provided configuration
func ParallelSaveLogs(cfg *config.ConfigV2, parentCtx context.Context, storage artifacts.InternalArtifactStorage, namespace, id, prefix string, index int64) (string, error) {
	filePath := fmt.Sprintf("logs/%s%d.log", prefix, index)

	var err error
	for i := 0; i < LogsRetryMaxAttempts; i++ {
		ctx, ctxCancel := context.WithCancel(parentCtx)
		reader := ParallelExecutionWorker(cfg).Logs(ctx, id, executionworkertypes.LogsOptions{
			Hints: executionworkertypes.Hints{
				Namespace: namespace,
			},
			NoFollow: true,
		})
		err = reader.Err()
		if err == nil {
			err = storage.SaveStream(filePath, reader)
		}
		ctxCancel()
		if err == nil {
			break
		}
		time.Sleep(LogsRetryOnFailureDelay)
	}

	return filePath, err
}

// ParallelProcessFetch processes fetch operations using the provided configuration
func ParallelProcessFetch(cfg *config.ConfigV2, transferSrv transfer.Server, fetch []testworkflowsv1.StepParallelFetch, machines ...expressions.Machine) (*testworkflowsv1.Step, error) {
	if len(fetch) == 0 {
		return nil, nil
	}

	result := make([]string, 0, len(fetch))
	for ti, t := range fetch {
		// Parse 'from' clause
		from, err := expressions.EvalTemplate(t.From, machines...)
		if err != nil {
			return nil, &ExpressionError{Err: errors.Wrapf(err, "%d.from", ti)}
		}

		// Parse 'to' clause
		to := from
		if t.To != "" {
			to, err = expressions.EvalTemplate(t.To, machines...)
			if err != nil {
				return nil, &ExpressionError{Err: errors.Wrapf(err, "%d.to", ti)}
			}
		}

		// Parse 'files' clause
		patterns := []string{"**/*"}
		if t.Files != nil && !t.Files.Dynamic {
			patterns = MapDynamicListToStringList(t.Files.Static)
		} else if t.Files != nil && t.Files.Dynamic {
			patternsExpr, err := expressions.EvalExpression(t.Files.Expression, machines...)
			if err != nil {
				return nil, &ExpressionError{Err: errors.Wrapf(err, "%d.files", ti)}
			}
			patternsList, err := patternsExpr.Static().SliceValue()
			if err != nil {
				return nil, &ExpressionError{Err: errors.Wrapf(err, "%d.files", ti)}
			}
			patterns = make([]string, len(patternsList))
			for pi, p := range patternsList {
				if s, ok := p.(string); ok {
					patterns[pi] = s
				} else {
					p, err := json.Marshal(s)
					if err != nil {
						return nil, &ExpressionError{Err: errors.Wrapf(err, "%d.files.%d", ti, pi)}
					}
					patterns[pi] = string(p)
				}
			}
		}

		// Fetched files land in the container of the toolkit, which may hold the service account token (TKC-8236).
		if protectedpaths.OverlapsSystem(to) {
			return nil, &ExpressionError{Err: fmt.Errorf("%d.to: %q is a protected path and cannot receive fetched files", ti, to)}
		}
		req := transferSrv.Request(to)
		result = append(result, fmt.Sprintf("%s:%s=%s", from, strings.Join(patterns, ","), req.Url))
	}

	return &testworkflowsv1.Step{
		StepMeta: testworkflowsv1.StepMeta{
			Name:      "Save the files",
			Condition: "always",
		},
		StepOperations: testworkflowsv1.StepOperations{
			Run: &testworkflowsv1.StepRun{
				ContainerConfig: testworkflowsv1.ContainerConfig{
					Image:           cfg.Internal().Worker.ToolkitImage,
					ImagePullPolicy: corev1.PullIfNotPresent,
					Command:         common.Ptr([]string{constants.DefaultToolkitPath, "transfer"}),
					Env: []testworkflowsv1.EnvVar{
						{EnvVar: corev1.EnvVar{Name: "TK_NS", Value: cfg.Namespace()}},
						{EnvVar: corev1.EnvVar{Name: "TK_REF", Value: cfg.Ref()}},
						stage.BypassToolkitCheck,
						stage.BypassPure,
					},
					Args: &result,
				},
			},
		},
	}, nil
}

// ParallelCreateLogger creates a logger function
func ParallelCreateLogger(name, description string, index, count int64) func(...string) {
	label := commontcl.InstanceLabel(name, index, count)
	if description != "" {
		label += " (" + description + ")"
	}
	return func(s ...string) {
		fmt.Printf("%s: %s\n", label, strings.Join(s, ": "))
	}
}

// ParallelCreateBaseMachine creates a base expression machine using the provided configuration
func ParallelCreateBaseMachine(cfg *config.ConfigV2, additionalMachines ...expressions.Machine) expressions.Machine {
	return createBaseMachineWithoutEnv(cfg.Internal(), additionalMachines...)
}

// ParallelCreateBaseMachineWithoutEnv creates a base machine without environment resolution.
// This preserves env.* expressions for later evaluation by workers.
func ParallelCreateBaseMachineWithoutEnv(cfg *config.ConfigV2, additionalMachines ...expressions.Machine) expressions.Machine {
	return createBaseMachineWithoutEnv(cfg.Internal(), additionalMachines...)
}
