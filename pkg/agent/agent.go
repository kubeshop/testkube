package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/cloudflare/backoff"
	"github.com/pkg/errors"
	"github.com/valyala/fasthttp"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/encoding/gzip"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/kubeshop/testkube/internal/common"
	"github.com/kubeshop/testkube/internal/config"
	agentclient "github.com/kubeshop/testkube/pkg/agent/client"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/cloud"
	"github.com/kubeshop/testkube/pkg/event"
)

const (
	clusterIDMeta          = "cluster-id"
	cloudMigrateMeta       = "migrate"
	orgIdMeta              = "organization-id"
	envIdMeta              = "environment-id"
	agentIdMeta            = "agent-id"
	healthcheckCommand     = "healthcheck"
	dockerImageVersionMeta = "docker-image-version"

	// Deprecated: NewArchitecture is always enabled since November 2025.
	// This is kept for backwards compatibility with older agents.
	// Feel free to permanently delete this after 2026Q1.
	newArchitectureMeta     = "exec"
	testWorkflowStorageMeta = "tw-storage"
	reconnectionLoopDelay   = 5 * time.Second

	eventStreamUnimplementedBackoffInterval = 24 * time.Hour
	eventStreamUnimplementedBackoffMax      = 7 * 24 * time.Hour
)

// buffer up to five messages per worker
const bufferSizePerWorker = 5

type Agent struct {
	client  cloud.TestKubeCloudAPIClient
	handler fasthttp.RequestHandler
	logger  *zap.SugaredLogger
	apiKey  string

	workerCount    int
	requestBuffer  chan *cloud.ExecuteRequest
	responseBuffer chan *cloud.ExecuteResponse

	events         chan testkube.Event
	sendTimeout    time.Duration
	receiveTimeout time.Duration
	healthInterval time.Duration

	clusterID          string
	clusterName        string
	dockerImageVersion string

	proContext *config.ProContext

	eventEmitter event.Interface
}

func NewAgent(logger *zap.SugaredLogger,
	handler fasthttp.RequestHandler,
	client cloud.TestKubeCloudAPIClient,
	clusterID string,
	clusterName string,
	proContext *config.ProContext,
	dockerImageVersion string,
	eventEmitter event.Interface,
) (*Agent, error) {
	return &Agent{
		handler:            handler,
		logger:             logger.With("service", "Agent", "environmentId", proContext.EnvID),
		apiKey:             proContext.APIKey,
		client:             client,
		events:             make(chan testkube.Event),
		workerCount:        proContext.WorkerCount,
		requestBuffer:      make(chan *cloud.ExecuteRequest, bufferSizePerWorker*proContext.WorkerCount),
		responseBuffer:     make(chan *cloud.ExecuteResponse, bufferSizePerWorker*proContext.WorkerCount),
		receiveTimeout:     5 * time.Minute,
		sendTimeout:        30 * time.Second,
		healthInterval:     HealthcheckInterval,
		clusterID:          clusterID,
		clusterName:        clusterName,
		proContext:         proContext,
		dockerImageVersion: dockerImageVersion,
		eventEmitter:       eventEmitter,
	}, nil
}

func (ag *Agent) Run(ctx context.Context) error {
	var wg sync.WaitGroup

	wg.Go(func() {
		_ = ag.runWithReconnect(ctx, "command loop", ag.runCommandLoop)
	})
	wg.Go(func() {
		_ = ag.runWithReconnect(ctx, "worker loop", ag.runWorkers(ag.workerCount))
	})
	wg.Go(func() {
		_ = ag.runWithReconnect(ctx, "event loop", ag.runEventLoop)
	})
	wg.Wait()

	// We can only return here if the context has been cancelled.
	return ctx.Err()
}

// RunHealthcheck sends only the health checks of Run's event loop, for an agent that does not
// run the default agent. The Control Plane derives whether an agent is online from the traffic
// it receives, and nothing else this agent runs is guaranteed to send any: a GitOps-only runner
// calls the Control Plane only when a resource changes, so it would otherwise show offline.
// No events are forwarded, because the agent is not registered as an event listener.
func (ag *Agent) RunHealthcheck(ctx context.Context) error {
	return ag.runWithReconnect(ctx, "healthcheck loop", ag.runEventLoop)
}

func (ag *Agent) RunEventReader(ctx context.Context) error {
	return ag.runWithReconnect(ctx, "event read loop", ag.runEventsReaderLoop)
}

func (ag *Agent) runWithReconnect(ctx context.Context, name string, fn func(context.Context) error) error {
	for {
		// Pre check for already finished context in case it is not correctly handled by the passed function.
		if ctx.Err() != nil {
			return ctx.Err()
		}

		ag.logger.Infow("starting reconnection loop",
			"name", name)

		err := fn(ctx)
		// A loop can end with nil or with a gRPC status after a cancel, so the context decides.
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			ag.logger.Errorw("error running agent connection",
				"name", name,
				"error", err)
		}

		ag.logger.Infow("agent connection closed, reconnecting after delay",
			"name", name,
			"delay", reconnectionLoopDelay)

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(reconnectionLoopDelay):
		}
	}
}

func (ag *Agent) outgoingContext(ctx context.Context) context.Context {
	if ag.proContext == nil {
		return ctx
	}
	// Auth related metadata
	if ag.proContext.APIKey != "" {
		ctx = agentclient.AddAPIKeyMeta(ctx, ag.proContext.APIKey)
	}
	ctx = metadata.AppendToOutgoingContext(ctx, orgIdMeta, ag.proContext.OrgID)
	ctx = metadata.AppendToOutgoingContext(ctx, envIdMeta, ag.proContext.EnvID)
	ctx = metadata.AppendToOutgoingContext(ctx, agentIdMeta, ag.proContext.Agent.ID)
	// Other metadata
	ctx = metadata.AppendToOutgoingContext(ctx, clusterIDMeta, ag.clusterID)
	ctx = metadata.AppendToOutgoingContext(ctx, cloudMigrateMeta, ag.proContext.Migrate)
	ctx = metadata.AppendToOutgoingContext(ctx, dockerImageVersionMeta, ag.dockerImageVersion)
	if ag.proContext.CloudStorage {
		ctx = metadata.AppendToOutgoingContext(ctx, testWorkflowStorageMeta, "true")
	}
	// Deprecated: always enabled
	ctx = metadata.AppendToOutgoingContext(ctx, newArchitectureMeta, "true")
	return ctx
}

func (ag *Agent) runEventsReaderLoop(ctx context.Context) (err error) {
	ctx = ag.outgoingContext(ctx)

	// creates a new Stream from the client side. ctx is used for the lifetime of the stream.
	opts := []grpc.CallOption{grpc.UseCompressor(gzip.Name), grpc.MaxCallRecvMsgSize(math.MaxInt32)}
	stream, err := ag.client.GetEventStream(ctx, &cloud.EventStreamRequest{
		Accept: []*cloud.EventResource{{Id: "*", Type: "*"}},
	}, opts...)
	if err != nil {
		ag.logger.Errorf("failed to read events stream from Control Plane: %w", err)
		return errors.Wrap(err, "failed to setup events stream")
	}

	// Backoff a day at a time up to a week.
	// This backoff is for retrying against a Control Plane that does not support
	// The required endpoint, so if we don't want to wait then instead we can just be restarted.
	b := backoff.New(eventStreamUnimplementedBackoffMax, eventStreamUnimplementedBackoffInterval)

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		msg, err := stream.Recv()
		code, ok := status.FromError(err)
		switch {
		case ok && code.Code() == codes.Unimplemented:
			// If the control plane does not have this endpoint then we can't return (otherwise we will get retried).
			// Instead we can backoff and retry again later.
			time.Sleep(b.Duration())
			continue
		case err != nil:
			return fmt.Errorf("receiving events stream from Control Plane: %w", err)
		case msg.Ping:
			// Older ping pong stream keepalive mechanism, still handled here but not all Control Planes will send this anymore.
			continue
		}
		b.Reset()

		ag.eventEmitter.Notify(eventFromCloud(msg.Event, ag.proContext.EnvID))
	}
}

// eventFromCloud rebuilds a testkube event from an event of the Control Plane's stream, in the
// agent's environment. ev.Data holds the serialized execution or resource, not the full event;
// data that does not decode leaves the event without it.
func eventFromCloud(ev *cloud.Event, envID string) testkube.Event {
	if ev.Resource == nil {
		ev.Resource = &cloud.EventResource{}
	}

	tkEvent := testkube.Event{
		Id:         ev.Id,
		Resource:   common.Ptr(testkube.EventResource(ev.Resource.Type)),
		ResourceId: ev.Resource.Id,
		Type_:      common.Ptr(testkube.EventType(ev.Type)),
		GroupId:    envID,
		External:   true,
	}

	switch ev.Resource.Type {
	case string(testkube.TESTWORKFLOWEXECUTION_EventResource):
		var v testkube.TestWorkflowExecution
		if json.Unmarshal(ev.Data, &v) == nil {
			tkEvent.TestWorkflowExecution = &v
		}
	case string(testkube.QUALITYGATEEVALUATION_EventResource):
		// The Control Plane decides a Quality Gate verdict change; the agent only delivers it.
		var v testkube.QualityGateVerdictChange
		if json.Unmarshal(ev.Data, &v) == nil {
			tkEvent.QualityGateVerdictChange = &v
		}
	}
	return tkEvent
}

func (ag *Agent) sendResponse(ctx context.Context, stream cloud.TestKubeCloudAPI_ExecuteClient, resp *cloud.ExecuteResponse) error {
	errChan := make(chan error, 1)
	go func() {
		errChan <- stream.Send(resp)
		close(errChan)
	}()

	t := time.NewTimer(ag.sendTimeout)
	select {
	case err := <-errChan:
		t.Stop()
		return err
	case <-ctx.Done():
		t.Stop()
		return ctx.Err()
	case <-t.C:
		return errors.New("send response too slow")
	}
}

func (ag *Agent) receiveCommand(ctx context.Context, stream cloud.TestKubeCloudAPI_ExecuteClient) (*cloud.ExecuteRequest, error) {
	respChan := make(chan cloudResponse, 1)
	go func() {
		cmd, err := stream.Recv()
		respChan <- cloudResponse{resp: cmd, err: err}
	}()

	t := time.NewTimer(ag.receiveTimeout)
	var cmd *cloud.ExecuteRequest
	select {
	case resp := <-respChan:
		t.Stop()

		cmd = resp.resp
		err := resp.err
		if err != nil {
			ag.logger.Errorf("agent stream receive: %v", err)
			return nil, err
		}
	case <-ctx.Done():
		t.Stop()
		return nil, ctx.Err()
	case <-t.C:
		return nil, errors.New("stream receive too slow")
	}

	return cmd, nil
}

func (ag *Agent) runCommandLoop(ctx context.Context) error {
	ctx = ag.outgoingContext(ctx)

	ag.logger.Infow("initiating streaming connection with control plane")
	// creates a new Stream from the client side. ctx is used for the lifetime of the stream.
	opts := []grpc.CallOption{grpc.UseCompressor(gzip.Name), grpc.MaxCallRecvMsgSize(math.MaxInt32)}
	stream, err := ag.client.ExecuteAsync(ctx, opts...)
	if err != nil {
		ag.logger.Errorf("failed to execute: %w", err)
		return errors.Wrap(err, "failed to setup stream")
	}

	// GRPC stream have special requirements for concurrency on SendMsg, and RecvMsg calls.
	// Please check https://github.com/grpc/grpc-go/blob/master/Documentation/concurrency.md
	g, groupCtx := errgroup.WithContext(ctx)
	g.Go(func() error {
		for {
			cmd, err := ag.receiveCommand(groupCtx, stream)
			if err != nil {
				return err
			}

			ag.requestBuffer <- cmd
		}
	})

	g.Go(func() error {
		for {
			select {
			case resp := <-ag.responseBuffer:
				err := ag.sendResponse(groupCtx, stream, resp)
				if err != nil {
					return err
				}
			case <-groupCtx.Done():
				return groupCtx.Err()
			}
		}
	})

	err = g.Wait()

	return err
}

func (ag *Agent) runWorkers(numWorkers int) func(ctx context.Context) error {
	return func(ctx context.Context) error {
		g, groupCtx := errgroup.WithContext(ctx)
		for i := 0; i < numWorkers; i++ {
			g.Go(func() error {
				for {
					select {
					case cmd := <-ag.requestBuffer:
						select {
						case ag.responseBuffer <- ag.executeCommand(groupCtx, cmd):
						case <-groupCtx.Done():
							return groupCtx.Err()
						}
					case <-groupCtx.Done():
						return groupCtx.Err()
					}
				}
			})
		}
		return g.Wait()
	}
}

func (ag *Agent) executeCommand(_ context.Context, cmd *cloud.ExecuteRequest) *cloud.ExecuteResponse {
	switch cmd.Url {
	case healthcheckCommand:
		return &cloud.ExecuteResponse{MessageId: cmd.MessageId, Status: 0}
	default:
		req := &fasthttp.RequestCtx{}
		r := fasthttp.AcquireRequest()
		r.Header.SetHost("localhost")
		r.Header.SetMethod(cmd.Method)

		for k, values := range cmd.Headers {
			for _, value := range values.Header {
				r.Header.Add(k, value)
			}
		}
		r.SetBody(cmd.Body)
		uri := &fasthttp.URI{}

		err := uri.Parse(nil, []byte(cmd.Url))
		if err != nil {
			ag.logger.Errorf("agent bad command url: %w", err)
			resp := &cloud.ExecuteResponse{MessageId: cmd.MessageId, Status: 400, Body: []byte(fmt.Sprintf("bad command url: %s", err))}
			return resp
		}
		r.SetURI(uri)

		req.Init(r, nil, nil)
		ag.handler(req)

		fasthttp.ReleaseRequest(r)

		headers := make(map[string]*cloud.HeaderValue)
		for key, value := range req.Response.Header.All() {
			k := string(key)
			if _, ok := headers[k]; !ok {
				headers[k] = &cloud.HeaderValue{Header: []string{string(value)}}
			} else {
				headers[k].Header = append(headers[k].Header, string(value))
			}
		}

		resp := &cloud.ExecuteResponse{MessageId: cmd.MessageId, Headers: headers, Status: int64(req.Response.StatusCode()), Body: req.Response.Body()}

		return resp
	}
}

type cloudResponse struct {
	resp *cloud.ExecuteRequest
	err  error
}
