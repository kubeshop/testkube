package testworkflowexecutor

import (
	"context"
	"encoding/json"
	"io"
	"math"

	"github.com/pkg/errors"
	"google.golang.org/grpc"
	"google.golang.org/grpc/encoding/gzip"
	"google.golang.org/grpc/metadata"

	agentclient "github.com/kubeshop/testkube/pkg/agent/client"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/cloud"
	"github.com/kubeshop/testkube/pkg/event"
	"github.com/kubeshop/testkube/pkg/maintenance"
	"github.com/kubeshop/testkube/pkg/runner"
)

const (
	ConfigSizeLimit = 3 * 1024 * 1024
)

//go:generate go tool mockgen -destination=./executor_mock.go -package=testworkflowexecutor "github.com/kubeshop/testkube/pkg/testworkflows/testworkflowexecutor" TestWorkflowExecutor
type TestWorkflowExecutor interface {
	Execute(ctx context.Context, req *cloud.ScheduleRequest) ([]testkube.TestWorkflowExecution, error)
}

type executor struct {
	grpcClient           cloud.TestKubeCloudAPIClient
	apiKey               string
	organizationId       string
	defaultEnvironmentId string
	agentId              string
	emitter              event.Interface
	runner               runner.RunnerExecute
	maintenance          maintenance.State
}

// Option configures the executor.
type Option func(*executor)

// WithMaintenance makes Execute refuse with an error wrapping maintenance.ErrMaintenance while
// state is in cordon or read-only. It covers every local source of executions: the API, the
// TestWorkflowExecution controller, crons and triggers.
func WithMaintenance(state maintenance.State) Option {
	return func(e *executor) {
		e.maintenance = state
	}
}

func New(
	grpcClient cloud.TestKubeCloudAPIClient,
	apiKey string,
	emitter event.Interface,
	runner runner.RunnerExecute,
	organizationId string,
	defaultEnvironmentId string,
	agentId string,
	opts ...Option,
) TestWorkflowExecutor {
	e := &executor{
		agentId:              agentId,
		grpcClient:           grpcClient,
		apiKey:               apiKey,
		emitter:              emitter,
		runner:               runner,
		organizationId:       organizationId,
		defaultEnvironmentId: defaultEnvironmentId,
	}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

// ScheduleInterruptedError reports that the reply stream of a schedule request broke after the
// request was accepted. Executions may have been created even though the reply is incomplete, so
// callers must not repeat the request.
type ScheduleInterruptedError struct {
	Err error
}

func (e *ScheduleInterruptedError) Error() string { return e.Err.Error() }

func (e *ScheduleInterruptedError) Unwrap() error { return e.Err }

func (e *executor) Execute(ctx context.Context, req *cloud.ScheduleRequest) ([]testkube.TestWorkflowExecution, error) {
	if err := maintenance.CheckNewWork(e.maintenance); err != nil {
		return nil, err
	}
	environmentId := e.defaultEnvironmentId

	ch := make(chan *testkube.TestWorkflowExecution)
	opts := []grpc.CallOption{grpc.UseCompressor(gzip.Name), grpc.MaxCallRecvMsgSize(math.MaxInt32)}
	ctx = agentclient.AddAPIKeyMeta(ctx, e.apiKey)
	ctx = metadata.AppendToOutgoingContext(ctx, "environment-id", environmentId)
	ctx = metadata.AppendToOutgoingContext(ctx, "organization-id", e.organizationId)
	ctx = metadata.AppendToOutgoingContext(ctx, "agent-id", e.agentId)
	resp, err := e.grpcClient.ScheduleExecution(ctx, req, opts...)
	resultStream := NewStream(ch)
	if err != nil {
		close(ch)
		return nil, err
	}
	go func() {
		defer close(ch)
		var item *cloud.ScheduleResponse
		for {
			item, err = resp.Recv()
			if err != nil {
				if !errors.Is(err, io.EOF) {
					resultStream.addError(err)
				}
				break
			}
			var r testkube.TestWorkflowExecution
			err = json.Unmarshal(item.Execution, &r)
			if err != nil {
				resultStream.addError(err)
				break
			}
			ch <- &r
		}
	}()

	results := make([]testkube.TestWorkflowExecution, 0)
	for v := range resultStream.Channel() {
		results = append(results, *v)
	}

	if resultStream.Error() != nil {
		// The scheduler saves the executions before it replies, so a broken reply stream does not
		// mean that nothing was scheduled. Return what was received and tag the error.
		return results, &ScheduleInterruptedError{Err: resultStream.Error()}
	}

	return results, nil
}
