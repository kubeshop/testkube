package grpc

import (
	"context"
	"fmt"

	syncagent "github.com/kubeshop/testkube/internal/sync"
	"github.com/kubeshop/testkube/pkg/controlplane/declarative"
	syncv1 "github.com/kubeshop/testkube/pkg/proto/testkube/sync/v1"
)

// UpdateOrCreateControlPlaneResource sends a Control Plane resource, such as an Insights board, to
// the Environment of target. The object goes as declarative.ApplyPayload makes it for a PUT to the
// declarative endpoints, so the Control Plane reads it with the same rules, labelled with its source
// namespace as the other kinds are. The caller normalizes it first.
func (c Client) UpdateOrCreateControlPlaneResource(ctx context.Context, target syncagent.Target, obj declarative.Object) error {
	kind, err := declarative.KindOf(obj)
	if err != nil {
		return err
	}
	// The object belongs to the caller, so the label goes on a copy.
	labelled, ok := obj.DeepCopyObject().(declarative.Object)
	if !ok {
		return fmt.Errorf("copy %s %q", kind.Kind, obj.GetName())
	}
	labelled.SetLabels(withSourceNamespace(labelled.GetLabels(), target.Namespace))
	payload, err := declarative.ApplyPayload(labelled)
	if err != nil {
		return fmt.Errorf("encode %s %q: %w", kind.Kind, obj.GetName(), err)
	}
	resource, name := kind.Resource, obj.GetName()

	callCtx, cancel := c.callContext(ctx, target)
	defer cancel()

	if _, err := c.client.UpdateOrCreate(callCtx, &syncv1.UpdateOrCreateRequest{
		Namespace: optionalString(target.Namespace),
		Payload: &syncv1.UpdateOrCreateRequest_ControlPlaneResource{
			ControlPlaneResource: &syncv1.ControlPlaneResource{
				Resource: &resource,
				Name:     &name,
				Payload:  payload,
			},
		},
	}, c.callOpts...); err != nil {
		return fmt.Errorf("send request to update or create %s: %w", kind.Kind, translateError(err))
	}
	return nil
}

// DeleteControlPlaneResource tells the Environment of target that a Control Plane resource has been
// removed from the namespace of target.
func (c Client) DeleteControlPlaneResource(ctx context.Context, target syncagent.Target, kind declarative.Kind, name string) error {
	resource := kind.Resource

	callCtx, cancel := c.callContext(ctx, target)
	defer cancel()

	if _, err := c.client.Delete(callCtx, &syncv1.DeleteRequest{
		Id: &syncv1.DeleteRequest_ControlPlaneResource{
			ControlPlaneResource: &syncv1.ControlPlaneResourceId{
				Resource:  &resource,
				Name:      &name,
				Namespace: optionalString(target.Namespace),
			},
		},
	}, c.callOpts...); err != nil {
		return fmt.Errorf("send request to delete %s: %w", kind.Kind, translateError(err))
	}
	return nil
}
