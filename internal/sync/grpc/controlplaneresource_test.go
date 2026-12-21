package grpc_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	commonv1 "github.com/kubeshop/testkube/api/common/v1"
	insightsv1 "github.com/kubeshop/testkube/api/insights/v1alpha1"
	gitopssync "github.com/kubeshop/testkube/internal/sync"
	"github.com/kubeshop/testkube/pkg/controlplane/declarative"
)

func syncedBoard() *insightsv1.Board {
	board := declarative.Kinds()[0].New().(*insightsv1.Board)
	board.ObjectMeta = metav1.ObjectMeta{
		Name:            "release-health",
		Namespace:       "testkube",
		ResourceVersion: "42",
		Annotations:     map[string]string{"testkube.io/gitops-owner": "runner-1"},
	}
	board.Spec.DisplayName = "Release health"
	board.Status = commonv1.ControlPlaneResourceStatus{ID: "board-1", GitOpsOwner: &commonv1.GitOpsOwner{AgentID: "forged"}}
	return board
}

// A Control Plane resource is sent as a PUT to the declarative endpoints would send it: named by
// its kind's resource and its name, with what the cluster manages and its status left out, and the
// annotations that carry ownership kept. It is labelled with its source namespace, which also goes
// in the request, and the object itself is left as it was.
func TestUpdateOrCreateControlPlaneResource(t *testing.T) {
	var srv testSrv
	client := startGRPCTestConnection(t, &srv)

	board := syncedBoard()
	require.NoError(t, client.UpdateOrCreateControlPlaneResource(t.Context(), gitopssync.Target{Namespace: "testkube"}, board))

	got := srv.ControlPlaneResource
	require.NotNil(t, got)
	assert.Equal(t, "boards", got.GetResource())
	assert.Equal(t, "release-health", got.GetName())
	assert.Equal(t, "testkube", srv.Namespace)
	assert.Empty(t, srv.EnvironmentID, "the Environment of the token is not named")
	var sent map[string]any
	require.NoError(t, json.Unmarshal(got.GetPayload(), &sent))
	assert.Equal(t, "insights.testkube.io/v1alpha1", sent["apiVersion"])
	assert.Equal(t, "Board", sent["kind"])
	assert.Equal(t, map[string]any{
		"name":        "release-health",
		"labels":      map[string]any{gitopssync.SourceNamespaceLabel: "testkube"},
		"annotations": map[string]any{"testkube.io/gitops-owner": "runner-1"},
	}, sent["metadata"])
	assert.NotContains(t, sent, "status", "ownership is never taken from the payload")
	assert.Empty(t, board.GetLabels(), "the caller's object is not changed")
}

// A resource of a namespace mapped to another Environment goes there.
func TestUpdateOrCreateControlPlaneResource_OtherEnvironment(t *testing.T) {
	var srv testSrv
	client := startGRPCTestConnection(t, &srv)

	require.NoError(t, client.UpdateOrCreateControlPlaneResource(t.Context(), gitopssync.Target{Namespace: "team-b", EnvironmentID: "env-b"}, syncedBoard()))

	assert.Equal(t, "team-b", srv.Namespace)
	assert.Equal(t, "env-b", srv.EnvironmentID)
}

func TestDeleteControlPlaneResource(t *testing.T) {
	var srv testSrv
	client := startGRPCTestConnection(t, &srv)

	require.NoError(t, client.DeleteControlPlaneResource(t.Context(), gitopssync.Target{Namespace: "team-b", EnvironmentID: "env-b"}, declarative.Kinds()[0], "release-health"))

	got := srv.Deleted.GetControlPlaneResource()
	require.NotNil(t, got)
	assert.Equal(t, "boards", got.GetResource())
	assert.Equal(t, "release-health", got.GetName())
	assert.Equal(t, "team-b", got.GetNamespace())
	assert.Equal(t, "env-b", srv.EnvironmentID)
}

// Without a namespace the field is left unset, so the Control Plane falls back to the agent's.
func TestDeleteControlPlaneResource_NoNamespace(t *testing.T) {
	var srv testSrv
	client := startGRPCTestConnection(t, &srv)

	require.NoError(t, client.DeleteControlPlaneResource(t.Context(), gitopssync.Target{}, declarative.Kinds()[0], "release-health"))

	got := srv.Deleted.GetControlPlaneResource()
	require.NotNil(t, got)
	assert.Nil(t, got.Namespace)
}

// A rejection is translated as for every other kind, so the reconciler stops retrying it.
func TestControlPlaneResourceRejection(t *testing.T) {
	srv := testSrv{Err: status.Error(codes.FailedPrecondition, `owned by "prod-sync" (runner-2)`)}
	client := startGRPCTestConnection(t, &srv)

	err := client.UpdateOrCreateControlPlaneResource(t.Context(), gitopssync.Target{}, syncedBoard())
	assert.True(t, errors.Is(err, gitopssync.ErrOwnershipConflict), err)
	err = client.DeleteControlPlaneResource(t.Context(), gitopssync.Target{}, declarative.Kinds()[0], "release-health")
	assert.True(t, errors.Is(err, gitopssync.ErrOwnershipConflict), err)

	srv.Err = status.Error(codes.InvalidArgument, "spec.reports[0].kind: Unsupported value")
	err = client.UpdateOrCreateControlPlaneResource(t.Context(), gitopssync.Target{}, syncedBoard())
	assert.True(t, errors.Is(err, gitopssync.ErrInvalidResource), err)
}
