package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/pkg/errors"
	"google.golang.org/grpc"
	"google.golang.org/grpc/encoding/gzip"

	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
	"github.com/kubeshop/testkube/pkg/cloud"
	"github.com/kubeshop/testkube/pkg/event/kind/common"
)

var _ common.ListenerLoader = (*Agent)(nil)

// HealthcheckInterval is how often the event loop sends a health check. The Control Plane imports
// it to size the window in which it considers an agent online, so changing it changes that too.
const HealthcheckInterval = 5 * time.Second

func (ag *Agent) Kind() string {
	return "agent"
}

func (ag *Agent) Load() (listeners common.Listeners, err error) {
	listeners = append(listeners, ag)

	return listeners, nil
}

func (ag *Agent) Group() string {
	return ""
}

func (ag *Agent) Name() string {
	return "agent"
}

func (ag *Agent) Selector() string {
	return ""
}

func (ag *Agent) Events() []testkube.EventType {
	return testkube.AllEventTypes
}
func (ag *Agent) Metadata() map[string]string {
	return map[string]string{
		"name":     ag.Name(),
		"selector": "",
		"events":   fmt.Sprintf("%v", ag.Events()),
	}
}

func (ag *Agent) Match(event testkube.Event) bool {
	_, valid := event.Valid(ag.Group(), ag.Selector(), ag.Events())
	return valid
}

func (ag *Agent) Notify(event testkube.Event) (result testkube.EventResult) {
	// Avoid re-delivering Control Plane's event back to Control Plane
	if event.External {
		return testkube.NewSuccessEventResult(event.Id, "ignored external event")
	}

	event.ClusterName = ag.clusterName
	// Non blocking send
	select {
	case ag.events <- event:
		return testkube.NewSuccessEventResult(event.Id, "message sent to websocket clients")
	default:
		return testkube.NewFailedEventResult(event.Id, errors.New("message not sent"))
	}
}

func (ag *Agent) runEventLoop(ctx context.Context) error {
	ctx = ag.outgoingContext(ctx)

	opts := []grpc.CallOption{grpc.UseCompressor(gzip.Name)}
	stream, err := ag.client.Send(ctx, opts...)
	if err != nil {
		ag.logger.Errorf("failed to execute: %v", err)
		return errors.Wrap(err, "failed to setup stream")
	}

	ticker := time.NewTicker(ag.healthInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			// Return the cancel error, not nil: runWithReconnect stops only on a cancel error.
			// On nil it logs a reconnect and waits before it sees the cancel.
			return ctx.Err()
		case <-ticker.C:
			msg := &cloud.WebsocketData{Opcode: cloud.Opcode_HEALTH_CHECK, Body: nil}

			err = ag.sendEvent(ctx, stream, msg)
			if ctx.Err() != nil {
				// A cancel while a send runs is a normal stop, as ctx.Done is, so it ends with the same error.
				return ctx.Err()
			}
			if err != nil {
				ag.logger.Errorf("websocket stream send healthcheck: %w", err)

				return err
			}

		case ev := <-ag.events:
			b, err := json.Marshal(ev)
			if err != nil {
				continue
			}

			msg := &cloud.WebsocketData{Opcode: cloud.Opcode_TEXT_FRAME, Body: b}
			err = ag.sendEvent(ctx, stream, msg)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				ag.logger.Errorf("websocket stream send: %w", err)
				return err
			}
		}
	}
}

func (ag *Agent) sendEvent(ctx context.Context, stream cloud.TestKubeCloudAPI_SendClient, event *cloud.WebsocketData) error {
	errChan := make(chan error, 1)
	go func() {
		errChan <- stream.Send(event)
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
		return errors.New("too slow")
	}
}
