package controller

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	aiv1 "github.com/kubeshop/testkube/api/ai/v1alpha1"
	insightsv1 "github.com/kubeshop/testkube/api/insights/v1alpha1"
	qualitygatesv1 "github.com/kubeshop/testkube/api/qualitygates/v1alpha1"
	gitopssync "github.com/kubeshop/testkube/internal/sync"
	"github.com/kubeshop/testkube/pkg/capabilities"
	"github.com/kubeshop/testkube/pkg/controlplane/declarative"
)

// boardClient returns a copy of Board, without its type, as a cache read may. List returns Others,
// the boards of the other namespaces, selected by name as the cache does.
type boardClient struct {
	Board  *insightsv1.Board
	Err    error
	Others []insightsv1.Board
}

func (c boardClient) Get(_ context.Context, _ client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	if c.Err != nil {
		return c.Err
	}
	b := c.Board.DeepCopy()
	b.TypeMeta = metav1.TypeMeta{}
	*obj.(*insightsv1.Board) = *b
	return nil
}

func (c boardClient) List(_ context.Context, list client.ObjectList, opts ...client.ListOption) error {
	boards, ok := list.(*insightsv1.BoardList)
	if !ok {
		return nil
	}
	selector := (&client.ListOptions{}).ApplyOptions(opts).FieldSelector
	for _, b := range c.Others {
		if selector == nil || selector.Matches(fields.Set{nameIndexField: b.Name}) {
			boards.Items = append(boards.Items, *b.DeepCopy())
		}
	}
	return nil
}

type fakeControlPlaneResourceStore struct {
	Sent          declarative.Object
	Target        gitopssync.Target
	DeletedKind   declarative.Kind
	Deleted       string
	DeletedTarget gitopssync.Target
	Err           error
	// SendErr, when set, is returned by the updates instead of Err.
	SendErr error
	// SendErrs are returned by the next updates, one each, before SendErr and Err.
	SendErrs []error
	// Sends counts the updates.
	Sends int
}

func (s *fakeControlPlaneResourceStore) UpdateOrCreateControlPlaneResource(_ context.Context, target gitopssync.Target, obj declarative.Object) error {
	s.Sent, s.Target = obj, target
	s.Sends++
	if len(s.SendErrs) > 0 {
		err := s.SendErrs[0]
		s.SendErrs = s.SendErrs[1:]
		return err
	}
	if s.SendErr != nil {
		return s.SendErr
	}
	return s.Err
}

func (s *fakeControlPlaneResourceStore) DeleteControlPlaneResource(_ context.Context, target gitopssync.Target, kind declarative.Kind, name string) error {
	s.DeletedKind, s.Deleted, s.DeletedTarget = kind, name, target
	return s.Err
}

// controlPlaneResourceSyncReconciler returns the sync of kind, with the Environments of
// testTarget.
func controlPlaneResourceSyncReconciler(reader, configMaps client.Reader, store ControlPlaneResourceStore, kind declarative.Kind, paused *pausedResources, synced *SyncedResources) *controlPlaneResourceSync {
	scheme := runtime.NewScheme()
	if err := insightsv1.AddToScheme(scheme); err != nil {
		panic(err)
	}
	if err := aiv1.AddToScheme(scheme); err != nil {
		panic(err)
	}
	if err := qualitygatesv1.AddToScheme(scheme); err != nil {
		panic(err)
	}
	list, err := newList(scheme, kind)
	if err != nil {
		panic(err)
	}
	return &controlPlaneResourceSync{
		reader:        reader,
		configMaps:    configMaps,
		store:         store,
		kind:          kind,
		newList:       list,
		resolveTarget: testTarget,
		paused:        paused,
		synced:        synced,
	}
}

// indexedResources is a fake cache holding objs, indexed by name as the sync controllers index it.
func indexedResources(scheme *runtime.Scheme, objs ...client.Object) client.Client {
	b := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...)
	indexed := map[reflect.Type]bool{}
	for _, obj := range objs {
		if indexed[reflect.TypeOf(obj)] {
			continue
		}
		indexed[reflect.TypeOf(obj)] = true
		b = b.WithIndex(obj, nameIndexField, func(o client.Object) []string { return []string{o.GetName()} })
	}
	return b.Build()
}

func boardKind(t *testing.T) declarative.Kind {
	t.Helper()
	kinds := SyncedControlPlaneKinds([]capabilities.Capability{capabilities.CapabilityControlPlaneResources})
	require.Len(t, kinds, 1, "boards are the only kind the base capability syncs")
	require.Equal(t, "boards", kinds[0].Resource)
	return kinds[0]
}

func resources(kinds []declarative.Kind) []string {
	out := make([]string, 0, len(kinds))
	for _, k := range kinds {
		out = append(out, k.Resource)
	}
	return out
}

// A kind is synced only to a Control Plane that advertises the capability of its family, so an
// older one, or one that serves no AI resources, never gets a kind it refuses. A kind comes after
// the kinds it refers to.
func TestSyncedControlPlaneKinds(t *testing.T) {
	assert.Empty(t, SyncedControlPlaneKinds(nil))
	assert.Equal(t, []string{"boards"}, resources(SyncedControlPlaneKinds([]capabilities.Capability{
		capabilities.CapabilityControlPlaneResources,
	})))
	assert.Equal(t, []string{"mcpservers", "llmproviders", "aiagents"}, resources(SyncedControlPlaneKinds([]capabilities.Capability{
		capabilities.CapabilityControlPlaneResourcesAI,
	})))
	assert.Equal(t, []string{"boards", "mcpservers", "llmproviders", "aiagents"}, resources(SyncedControlPlaneKinds([]capabilities.Capability{
		capabilities.CapabilityControlPlaneResourcesAI,
		capabilities.CapabilityControlPlaneResources,
	})))
	assert.Equal(t, []string{"qualitygates"}, resources(SyncedControlPlaneKinds([]capabilities.Capability{
		capabilities.CapabilityControlPlaneResourcesQualityGates,
	})))
}

// A Quality Gate is synced like any Control Plane resource: normalized with the shared rules, so
// its checks say whether they are required, and sent to the Environment of its namespace.
func TestControlPlaneResourceSyncReconciler_QualityGate(t *testing.T) {
	kinds := SyncedControlPlaneKinds([]capabilities.Capability{capabilities.CapabilityControlPlaneResourcesQualityGates})
	require.Len(t, kinds, 1)
	scheme := runtime.NewScheme()
	require.NoError(t, qualitygatesv1.AddToScheme(scheme))
	gate := &qualitygatesv1.QualityGate{
		ObjectMeta: metav1.ObjectMeta{Name: "release", Namespace: "testkube"},
		Spec: qualitygatesv1.QualityGateSpec{
			Subject: []string{"release"},
			Checks: []qualitygatesv1.QualityGateCheck{{
				Name:        "e2e",
				WorkflowRef: &qualitygatesv1.QualityGateWorkflowRef{Name: "cloud-ui-e2e"},
			}},
		},
	}
	store := &fakeControlPlaneResourceStore{}

	_, err := controlPlaneResourceSyncReconciler(indexedResources(scheme, gate), nil, store, kinds[0], newPausedResources(), nil).Reconcile(t.Context(), request("release"))
	require.NoError(t, err)

	sent, ok := store.Sent.(*qualitygatesv1.QualityGate)
	require.True(t, ok)
	assert.Equal(t, "QualityGate", sent.Kind)
	require.Len(t, sent.Spec.Checks, 1)
	require.NotNil(t, sent.Spec.Checks[0].Required)
	assert.True(t, *sent.Spec.Checks[0].Required)
}

func request(name string) reconcile.Request {
	return reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "testkube", Name: name}}
}

// A board is normalized with the shared rules before it is sent, so the Control Plane gets what a
// testkube apply of the same manifest would send.
func TestControlPlaneResourceSyncReconcilerUpdateOrCreate(t *testing.T) {
	board := &insightsv1.Board{ObjectMeta: metav1.ObjectMeta{Name: "release-health", Namespace: "testkube"}}
	store := &fakeControlPlaneResourceStore{}

	_, err := controlPlaneResourceSyncReconciler(boardClient{Board: board}, nil, store, boardKind(t), newPausedResources(), nil).Reconcile(t.Context(), request("release-health"))
	require.NoError(t, err)

	sent, ok := store.Sent.(*insightsv1.Board)
	require.True(t, ok)
	assert.Equal(t, "Board", sent.Kind, "the type is set again for the shared rules")
	assert.Equal(t, "release-health", sent.Spec.DisplayName, "normalized: the display name defaults to the name")
}

// An invalid board is never sent, and is not retried: only a change in Git fixes it.
func TestControlPlaneResourceSyncReconcilerInvalid(t *testing.T) {
	board := &insightsv1.Board{ObjectMeta: metav1.ObjectMeta{Name: "Not A Name"}}
	store := &fakeControlPlaneResourceStore{}

	_, err := controlPlaneResourceSyncReconciler(boardClient{Board: board}, nil, store, boardKind(t), newPausedResources(), nil).Reconcile(t.Context(), request("Not A Name"))
	require.Error(t, err)
	assert.True(t, errors.Is(err, reconcile.TerminalError(nil)), "terminal: %v", err)
	assert.Nil(t, store.Sent)
}

// deletedBoard returns the runner's record of a board whose delete event it saw.
func deletedBoard(name string) *pausedResources {
	paused := newPausedResources()
	paused.predicate().Delete(event.DeleteEvent{Object: &insightsv1.Board{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "testkube"}}})
	return paused
}

func TestControlPlaneResourceSyncReconcilerDelete(t *testing.T) {
	store := &fakeControlPlaneResourceStore{}
	paused := deletedBoard("release-health")

	_, err := controlPlaneResourceSyncReconciler(boardClient{Err: fakeNotFoundErr}, nil, store, boardKind(t), paused, nil).Reconcile(t.Context(), request("release-health"))
	require.NoError(t, err)
	assert.Equal(t, "release-health", store.Deleted)
	assert.Equal(t, "boards", store.DeletedKind.Resource)

	// Sent once: a later read of the missing board has nothing to send.
	again := &fakeControlPlaneResourceStore{}
	_, err = controlPlaneResourceSyncReconciler(boardClient{Err: fakeNotFoundErr}, nil, again, boardKind(t), paused, nil).Reconcile(t.Context(), request("release-health"))
	require.NoError(t, err)
	assert.Empty(t, again.Deleted)
}

// A board read missing before its delete event is seen is not deleted yet: the informer drops it
// from the cache before it hands the event over, so a reconcile queued earlier can run in between,
// while an annotation added just before the delete is still unseen. It looks again once the event
// is seen, and does what the event's final state says.
func TestControlPlaneResourceSyncReconcilerDeleteWaitsForItsEvent(t *testing.T) {
	board := &insightsv1.Board{ObjectMeta: metav1.ObjectMeta{Name: "release-health", Namespace: "testkube"}}
	reconcileMissing := func(paused *pausedResources) (reconcile.Result, *fakeControlPlaneResourceStore) {
		store := &fakeControlPlaneResourceStore{}
		result, err := controlPlaneResourceSyncReconciler(boardClient{Err: fakeNotFoundErr}, nil, store, boardKind(t), paused, nil).Reconcile(t.Context(), request("release-health"))
		require.NoError(t, err)
		return result, store
	}

	// Annotated and deleted: the queued reconcile runs before the delete event's predicate.
	paused := newPausedResources()
	paused.predicate().Create(event.CreateEvent{Object: board})
	result, store := reconcileMissing(paused)
	assert.Empty(t, store.Deleted, "not sent before the delete event")
	assert.Equal(t, deleteEventWait, result.RequeueAfter, "looked at again")

	annotated := board.DeepCopy()
	annotated.Annotations = map[string]string{noGitOpsSyncAnnotation: "true"}
	paused.predicate().Delete(event.DeleteEvent{Object: annotated})
	result, store = reconcileMissing(paused)
	assert.Empty(t, store.Deleted, "paused by the final state")
	assert.Zero(t, result.RequeueAfter)

	// Deleted without the annotation: sent once the event is seen.
	paused = newPausedResources()
	paused.predicate().Create(event.CreateEvent{Object: board})
	_, store = reconcileMissing(paused)
	assert.Empty(t, store.Deleted)
	paused.predicate().Delete(event.DeleteEvent{Object: board})
	_, store = reconcileMissing(paused)
	assert.Equal(t, "release-health", store.Deleted)
}

// A delete seen during a watch interruption carries a final state that may be stale, such as the
// board as it was before the annotation was added, so its delete is not sent, by that reconcile or
// any retry. A new board of the same name is synced and deleted again as usual.
func TestControlPlaneResourceSyncReconcilerUnknownDeleteIsNotSent(t *testing.T) {
	board := &insightsv1.Board{ObjectMeta: metav1.ObjectMeta{Name: "release-health", Namespace: "testkube"}}
	reconcileMissing := func(paused *pausedResources) *fakeControlPlaneResourceStore {
		store := &fakeControlPlaneResourceStore{}
		_, err := controlPlaneResourceSyncReconciler(boardClient{Err: fakeNotFoundErr}, nil, store, boardKind(t), paused, nil).Reconcile(t.Context(), request("release-health"))
		require.NoError(t, err)
		return store
	}

	paused := newPausedResources()
	paused.predicate().Create(event.CreateEvent{Object: board})
	// The board was annotated and deleted while the watch was down; the tombstone holds it unannotated.
	paused.predicate().Delete(event.DeleteEvent{Object: board, DeleteStateUnknown: true})
	assert.Empty(t, reconcileMissing(paused).Deleted, "stale state: not sent")
	assert.Empty(t, reconcileMissing(paused).Deleted, "nor by a retry")

	paused.predicate().Create(event.CreateEvent{Object: board})
	paused.predicate().Delete(event.DeleteEvent{Object: board})
	assert.Equal(t, "release-health", reconcileMissing(paused).Deleted, "a known delete is sent")
}

func TestControlPlaneResourceSyncReconcilerDeleteWhenMarkedForDeletion(t *testing.T) {
	now := metav1.Now()
	board := &insightsv1.Board{ObjectMeta: metav1.ObjectMeta{Name: "release-health", DeletionTimestamp: &now, Finalizers: []string{"keep"}}}
	store := &fakeControlPlaneResourceStore{}

	_, err := controlPlaneResourceSyncReconciler(boardClient{Board: board}, nil, store, boardKind(t), newPausedResources(), nil).Reconcile(t.Context(), request("release-health"))
	require.NoError(t, err)
	assert.Equal(t, "release-health", store.Deleted)
	assert.Nil(t, store.Sent)
}

// An ownership conflict is terminal for updates and deletes alike; any other failure is retried.
func TestControlPlaneResourceSyncReconcilerRejection(t *testing.T) {
	board := &insightsv1.Board{ObjectMeta: metav1.ObjectMeta{Name: "release-health"}}
	conflict := &fakeControlPlaneResourceStore{Err: gitopssync.ErrOwnershipConflict}

	_, err := controlPlaneResourceSyncReconciler(boardClient{Board: board}, nil, conflict, boardKind(t), newPausedResources(), nil).Reconcile(t.Context(), request("release-health"))
	assert.True(t, errors.Is(err, reconcile.TerminalError(nil)), "update: %v", err)
	_, err = controlPlaneResourceSyncReconciler(boardClient{Err: fakeNotFoundErr}, nil, conflict, boardKind(t), deletedBoard("release-health"), nil).Reconcile(t.Context(), request("release-health"))
	assert.True(t, errors.Is(err, reconcile.TerminalError(nil)), "delete: %v", err)

	unavailable := &fakeControlPlaneResourceStore{Err: errors.New("unavailable")}
	_, err = controlPlaneResourceSyncReconciler(boardClient{Board: board}, nil, unavailable, boardKind(t), newPausedResources(), nil).Reconcile(t.Context(), request("release-health"))
	require.Error(t, err)
	assert.False(t, errors.Is(err, reconcile.TerminalError(nil)), "retried: %v", err)
}

// A resource carrying testkube.io/no-gitops-sync is not deleted in the Control Plane when its custom
// resource goes: the Control Plane does not store the annotation, so the runner, which saw it last,
// does not send the delete. One whose annotation was removed, or that never had it, is deleted.
func TestControlPlaneResourceSyncReconcilerPausedDelete(t *testing.T) {
	marked := func(value string) *insightsv1.Board {
		return &insightsv1.Board{ObjectMeta: metav1.ObjectMeta{
			Name: "release-health", Namespace: "testkube",
			Annotations: map[string]string{noGitOpsSyncAnnotation: value},
		}}
	}
	gone := func(paused *pausedResources) *fakeControlPlaneResourceStore {
		store := &fakeControlPlaneResourceStore{}
		_, err := controlPlaneResourceSyncReconciler(boardClient{Err: fakeNotFoundErr}, nil, store, boardKind(t), paused, nil).Reconcile(t.Context(), request("release-health"))
		require.NoError(t, err)
		return store
	}

	// Seen last with the annotation: the delete is not sent, nor by any later read of the missing
	// resource, such as a retry queued before the delete.
	paused := newPausedResources()
	paused.predicate().Delete(event.DeleteEvent{Object: marked("true")})
	assert.Empty(t, gone(paused).Deleted)
	assert.Empty(t, gone(paused).Deleted, "a retry is paused too")

	// A new resource of the same name, without the annotation, is synced and deleted again.
	unmarked := marked("true")
	unmarked.Annotations = nil
	paused.predicate().Create(event.CreateEvent{Object: unmarked})
	paused.predicate().Delete(event.DeleteEvent{Object: unmarked})
	assert.Equal(t, "release-health", gone(paused).Deleted, "an event clears the pause")

	// The annotation removed before the delete, or not true, deletes it.
	paused = newPausedResources()
	paused.predicate().Create(event.CreateEvent{Object: marked("true")})
	paused.predicate().Update(event.UpdateEvent{ObjectOld: marked("true"), ObjectNew: marked("false")})
	paused.predicate().Delete(event.DeleteEvent{Object: marked("false")})
	assert.Equal(t, "release-health", gone(paused).Deleted)
	paused.predicate().Delete(event.DeleteEvent{Object: marked("yes")})
	assert.Equal(t, "release-health", gone(paused).Deleted, "read as the Control Plane reads it")

	// Marked for deletion with the annotation: not sent either.
	now := metav1.Now()
	finalizing := marked("true")
	finalizing.DeletionTimestamp, finalizing.Finalizers = &now, []string{"keep"}
	store := &fakeControlPlaneResourceStore{}
	_, err := controlPlaneResourceSyncReconciler(boardClient{Board: finalizing}, nil, store, boardKind(t), newPausedResources(), nil).Reconcile(t.Context(), request("release-health"))
	require.NoError(t, err)
	assert.Empty(t, store.Deleted)
	assert.Nil(t, store.Sent)
}

// A board counts as synced once the Control Plane took it, and stops counting once it is deleted,
// pauses its sync, turns invalid or is refused. A failure that is retried leaves the count as it
// was.
func TestControlPlaneResourceSyncReconcilerCountsSynced(t *testing.T) {
	synced := NewSyncedResources()
	reconcileWith := func(c boardClient, store *fakeControlPlaneResourceStore) {
		_, _ = controlPlaneResourceSyncReconciler(c, nil, store, boardKind(t), newPausedResources(), synced).Reconcile(t.Context(), request("release-health"))
	}
	board := &insightsv1.Board{ObjectMeta: metav1.ObjectMeta{Name: "release-health", Namespace: "testkube"}}
	assert.Nil(t, synced.Counts())

	reconcileWith(boardClient{Board: board}, &fakeControlPlaneResourceStore{})
	assert.Equal(t, map[string]int{"boards": 1}, synced.Counts())
	reconcileWith(boardClient{Board: board}, &fakeControlPlaneResourceStore{Err: errors.New("unavailable")})
	assert.Equal(t, map[string]int{"boards": 1}, synced.Counts(), "retried: unchanged")
	reconcileWith(boardClient{Board: board}, &fakeControlPlaneResourceStore{Err: gitopssync.ErrOwnershipConflict})
	assert.Nil(t, synced.Counts(), "another runner's")

	reconcileWith(boardClient{Board: board}, &fakeControlPlaneResourceStore{})
	paused := board.DeepCopy()
	paused.Annotations = map[string]string{noGitOpsSyncAnnotation: "true"}
	reconcileWith(boardClient{Board: paused}, &fakeControlPlaneResourceStore{})
	assert.Nil(t, synced.Counts(), "paused")

	reconcileWith(boardClient{Board: board}, &fakeControlPlaneResourceStore{})
	invalid := board.DeepCopy()
	invalid.Spec.Reports = []insightsv1.BoardReport{{ID: "no-kind"}}
	reconcileWith(boardClient{Board: invalid}, &fakeControlPlaneResourceStore{})
	assert.Nil(t, synced.Counts(), "turned invalid")

	reconcileWith(boardClient{Board: board}, &fakeControlPlaneResourceStore{})
	reconcileWith(boardClient{Err: fakeNotFoundErr}, &fakeControlPlaneResourceStore{})
	assert.Nil(t, synced.Counts(), "deleted")
}

type fakeAccessReviews struct {
	denied string
	// deniedNamespace denies every verb in one namespace.
	deniedNamespace string
	err             error
	asked           []authorizationv1.ResourceAttributes
}

func (f *fakeAccessReviews) Create(_ context.Context, review *authorizationv1.SelfSubjectAccessReview, _ metav1.CreateOptions) (*authorizationv1.SelfSubjectAccessReview, error) {
	f.asked = append(f.asked, *review.Spec.ResourceAttributes)
	if f.err != nil {
		return nil, f.err
	}
	out := review.DeepCopy()
	out.Status.Allowed = review.Spec.ResourceAttributes.Verb != f.denied && review.Spec.ResourceAttributes.Namespace != f.deniedNamespace
	return out, nil
}

// A kind is synced only when the runner may both list and watch it in its namespace.
func TestCanListAndWatch(t *testing.T) {
	reviews := &fakeAccessReviews{}
	allowed, err := canListAndWatch(t.Context(), reviews, "testkube", "insights.testkube.io", "boards")
	require.NoError(t, err)
	assert.True(t, allowed)
	assert.Equal(t, []authorizationv1.ResourceAttributes{
		{Namespace: "testkube", Verb: "list", Group: "insights.testkube.io", Resource: "boards"},
		{Namespace: "testkube", Verb: "watch", Group: "insights.testkube.io", Resource: "boards"},
	}, reviews.asked)

	allowed, err = canListAndWatch(t.Context(), &fakeAccessReviews{denied: "watch"}, "testkube", "insights.testkube.io", "boards")
	require.NoError(t, err)
	assert.False(t, allowed)
}

// A cluster that forbids the access review itself makes the kind unavailable, which the caller
// skips, rather than an error that stops the runner; any other failure is still an error.
func TestCanListAndWatch_ReviewForbidden(t *testing.T) {
	forbidden := apierrors.NewForbidden(schema.GroupResource{Group: "authorization.k8s.io", Resource: "selfsubjectaccessreviews"}, "", errors.New("RBAC: access denied"))
	allowed, err := canListAndWatch(t.Context(), &fakeAccessReviews{err: forbidden}, "testkube", "insights.testkube.io", "boards")
	require.ErrorIs(t, err, errAccessReviewForbidden)
	assert.False(t, allowed)

	unavailable := apierrors.NewServiceUnavailable("apiserver is starting")
	_, err = canListAndWatch(t.Context(), &fakeAccessReviews{err: unavailable}, "testkube", "insights.testkube.io", "boards")
	require.Error(t, err)
	assert.NotErrorIs(t, err, errAccessReviewForbidden)
}

// The ConfigMap watch of the Skill sync is enabled only when the manager's scheme knows core/v1
// ConfigMaps and the runner may list and watch them; otherwise the kind is still synced, without
// the watch, rather than failing the runner at startup.
func TestCanWatchSkillSources(t *testing.T) {
	withConfigMaps := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(withConfigMaps))
	forbidden := apierrors.NewForbidden(schema.GroupResource{Group: "authorization.k8s.io", Resource: "selfsubjectaccessreviews"}, "", errors.New("RBAC: access denied"))
	skill := declarative.Kind{GroupVersion: aiv1.GroupVersion, Kind: aiv1.SkillKind}

	cases := map[string]struct {
		scheme  *runtime.Scheme
		reviews *fakeAccessReviews
		want    bool
		wantErr bool
		asked   int
	}{
		"scheme without core/v1":    {scheme: runtime.NewScheme(), reviews: &fakeAccessReviews{}, want: false, asked: 0},
		"allowed":                   {scheme: withConfigMaps, reviews: &fakeAccessReviews{}, want: true, asked: 2},
		"may not watch":             {scheme: withConfigMaps, reviews: &fakeAccessReviews{denied: "watch"}, want: false, asked: 2},
		"access review forbidden":   {scheme: withConfigMaps, reviews: &fakeAccessReviews{err: forbidden}, want: false, asked: 1},
		"access review unavailable": {scheme: withConfigMaps, reviews: &fakeAccessReviews{err: apierrors.NewServiceUnavailable("starting")}, wantErr: true, asked: 1},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := canWatchSkillSources(t.Context(), tc.scheme, tc.reviews, []string{"testkube"}, skill, zap.NewNop().Sugar())
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tc.want, got)
			assert.Len(t, tc.reviews.asked, tc.asked)
		})
	}
}

func requestIn(namespace, name string) reconcile.Request {
	return reconcile.Request{NamespacedName: types.NamespacedName{Namespace: namespace, Name: name}}
}

// boardIn returns a board created at second created, in namespace.
func boardIn(namespace string, created int64) *insightsv1.Board {
	return &insightsv1.Board{ObjectMeta: metav1.ObjectMeta{
		Name: "release-health", Namespace: namespace, CreationTimestamp: metav1.Unix(created, 0),
		UID: types.UID("board-" + namespace),
	}}
}

// deletedBoardIn returns the runner's record of a board of namespace whose delete event it saw.
func deletedBoardIn(namespace, name string) *pausedResources {
	paused := newPausedResources()
	paused.predicate().Delete(event.DeleteEvent{Object: &insightsv1.Board{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}})
	return paused
}

// A board is sent to the Environment of its namespace, with the namespace, and so is its delete.
func TestControlPlaneResourceSyncReconciler_Target(t *testing.T) {
	for namespace, want := range map[string]gitopssync.Target{
		"testkube": {Namespace: "testkube"},
		"team-b":   {Namespace: "team-b", EnvironmentID: "env-b"},
	} {
		t.Run(namespace, func(t *testing.T) {
			store := &fakeControlPlaneResourceStore{}
			_, err := controlPlaneResourceSyncReconciler(boardClient{Board: boardIn(namespace, 1)}, nil, store, boardKind(t), newPausedResources(), nil).Reconcile(t.Context(), requestIn(namespace, "release-health"))
			require.NoError(t, err)
			assert.Equal(t, want, store.Target)

			_, err = controlPlaneResourceSyncReconciler(boardClient{Err: fakeNotFoundErr}, nil, store, boardKind(t), deletedBoardIn(namespace, "release-health"), nil).Reconcile(t.Context(), requestIn(namespace, "release-health"))
			require.NoError(t, err)
			assert.Equal(t, want, store.DeletedTarget)
		})
	}
}

// Of two boards of one name in watched namespaces, only the one created first syncs: a board is one
// record of the Organization, so they would overwrite each other, even when their namespaces sync
// into different Environments.
func TestControlPlaneResourceSyncReconciler_NameCollision(t *testing.T) {
	first, second := boardIn("team-a", 1), boardIn("testkube", 2)
	synced := NewSyncedResources()

	store := &fakeControlPlaneResourceStore{}
	_, err := controlPlaneResourceSyncReconciler(boardClient{Board: second, Others: []insightsv1.Board{*first}}, nil, store, boardKind(t), newPausedResources(), synced).Reconcile(t.Context(), requestIn("testkube", "release-health"))
	require.ErrorIs(t, err, gitopssync.ErrNameCollision)
	assert.True(t, errors.Is(err, reconcile.TerminalError(nil)), "terminal: %v", err)
	assert.Nil(t, store.Sent)
	assert.Nil(t, synced.Counts())

	_, err = controlPlaneResourceSyncReconciler(boardClient{Board: first, Others: []insightsv1.Board{*second}}, nil, store, boardKind(t), newPausedResources(), synced).Reconcile(t.Context(), requestIn("team-a", "release-health"))
	require.NoError(t, err)
	assert.Equal(t, "team-a", store.Target.Namespace)

	store = &fakeControlPlaneResourceStore{}
	_, err = controlPlaneResourceSyncReconciler(boardClient{Board: boardIn("team-b", 2), Others: []insightsv1.Board{*first}}, nil, store, boardKind(t), newPausedResources(), nil).Reconcile(t.Context(), requestIn("team-b", "release-health"))
	require.ErrorIs(t, err, gitopssync.ErrNameCollision, "another Environment shares the board")
	assert.ErrorContains(t, err, "shared by every Environment of the Organization")
	assert.Nil(t, store.Sent)
}

// skillIn returns an inline Skill created at second created, in namespace.
func skillIn(namespace string, created int64) *aiv1.Skill {
	return &aiv1.Skill{
		ObjectMeta: metav1.ObjectMeta{Name: "k6-load-testing", Namespace: namespace, CreationTimestamp: metav1.Unix(created, 0)},
		Spec:       aiv1.SkillSpec{Description: "Use when writing a k6 load test.", Content: "# k6\n"},
	}
}

// A kind that belongs to one Environment, such as a Skill, collides only within the Environment: the
// Skills of one name in namespaces of different Environments are different records, so both sync,
// and the delete of one is not handed over to the other.
func TestControlPlaneResourceSyncReconciler_EnvironmentKindsCollideWithinTheirEnvironment(t *testing.T) {
	scheme := skillScheme(t)
	kind := syncedKind(t, "skills")
	inTeamA, inTeamB, inTestkube := skillIn("team-a", 1), skillIn("team-b", 2), skillIn("testkube", 3)
	resources := indexedResources(scheme, inTeamA, inTeamB, inTestkube)

	store := &fakeControlPlaneResourceStore{}
	_, err := controlPlaneResourceSyncReconciler(resources, nil, store, kind, newPausedResources(), nil).Reconcile(t.Context(), requestIn("team-b", "k6-load-testing"))
	require.NoError(t, err, "another Environment")
	assert.Equal(t, gitopssync.Target{Namespace: "team-b", EnvironmentID: "env-b"}, store.Target)

	_, err = controlPlaneResourceSyncReconciler(resources, nil, store, kind, newPausedResources(), nil).Reconcile(t.Context(), requestIn("testkube", "k6-load-testing"))
	require.ErrorIs(t, err, gitopssync.ErrNameCollision, "the same Environment as team-a")
	assert.NotContains(t, err.Error(), "Organization")

	onlyTeamB := indexedResources(scheme, inTeamB)
	paused := newPausedResources()
	paused.predicate().Delete(event.DeleteEvent{Object: inTeamA})
	store = &fakeControlPlaneResourceStore{}
	_, err = controlPlaneResourceSyncReconciler(onlyTeamB, nil, store, kind, paused, nil).Reconcile(t.Context(), requestIn("team-a", "k6-load-testing"))
	require.NoError(t, err)
	assert.Nil(t, store.Sent, "not handed over to another Environment")
	assert.Equal(t, gitopssync.Target{Namespace: "team-a"}, store.DeletedTarget)
}

// The delete of the board that holds the Control Plane record hands the record to the board of the
// same name that wins next among the watched namespaces, whatever Environment it syncs into, and sends
// it to its own Environment. A next board that pauses its sync, is invalid or is rejected cannot take
// it, so the record is deleted; a failure that is retried is returned.
func TestControlPlaneResourceSyncReconciler_DeleteHandsOver(t *testing.T) {
	next := boardIn("testkube", 2)
	paused := next.DeepCopy()
	paused.Annotations = map[string]string{noGitOpsSyncAnnotation: "true"}
	invalid := next.DeepCopy()
	invalid.Spec.Reports = []insightsv1.BoardReport{{ID: "no-kind"}}

	deleteFirst := func(t *testing.T, store *fakeControlPlaneResourceStore, synced *SyncedResources, others ...insightsv1.Board) error {
		_, err := controlPlaneResourceSyncReconciler(boardClient{Err: fakeNotFoundErr, Others: others}, nil, store, boardKind(t), deletedBoardIn("team-a", "release-health"), synced).Reconcile(t.Context(), requestIn("team-a", "release-health"))
		return err
	}

	t.Run("to the next board", func(t *testing.T) {
		store := &fakeControlPlaneResourceStore{}
		synced := NewSyncedResources()
		require.NoError(t, deleteFirst(t, store, synced, *next))
		assert.Empty(t, store.Deleted)
		require.NotNil(t, store.Sent)
		assert.Equal(t, gitopssync.Target{Namespace: "testkube"}, store.Target)
		assert.Equal(t, "release-health", store.Sent.(*insightsv1.Board).Spec.DisplayName, "normalized")
		assert.Equal(t, map[string]int{"boards": 1}, synced.Counts())
	})
	t.Run("to the next board of another Environment", func(t *testing.T) {
		store := &fakeControlPlaneResourceStore{}
		require.NoError(t, deleteFirst(t, store, nil, *next, *boardIn("team-b", 0)))
		assert.Empty(t, store.Deleted)
		assert.Equal(t, gitopssync.Target{Namespace: "team-b", EnvironmentID: "env-b"}, store.Target, "the oldest board wins, sent to its Environment")
	})
	for name, tc := range map[string]struct {
		others  []insightsv1.Board
		sendErr error
	}{
		"paused":   {others: []insightsv1.Board{*paused}},
		"invalid":  {others: []insightsv1.Board{*invalid}},
		"rejected": {others: []insightsv1.Board{*next}, sendErr: gitopssync.ErrOwnershipConflict},
		"none":     {},
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeControlPlaneResourceStore{SendErr: tc.sendErr}
			require.NoError(t, deleteFirst(t, store, nil, tc.others...))
			assert.Equal(t, "release-health", store.Deleted)
			assert.Equal(t, gitopssync.Target{Namespace: "team-a"}, store.DeletedTarget)
		})
	}
	t.Run("retried", func(t *testing.T) {
		store := &fakeControlPlaneResourceStore{SendErr: errors.New("unavailable")}
		err := deleteFirst(t, store, nil, *next)
		require.Error(t, err)
		assert.False(t, errors.Is(err, reconcile.TerminalError(nil)), "retried: %v", err)
		assert.Empty(t, store.Deleted)
	})
}

// boardSync runs one board sync over the reconciles of a test, as the controller does, so what it
// learns of the record holders carries over. Each reconcile reads with c and sends to store.
type boardSync struct {
	t *testing.T
	s *controlPlaneResourceSync
}

func newBoardSync(t *testing.T) boardSync {
	return boardSync{t: t, s: controlPlaneResourceSyncReconciler(nil, nil, nil, boardKind(t), newPausedResources(), nil)}
}

func (b boardSync) reconcile(c boardClient, store *fakeControlPlaneResourceStore, namespace string) error {
	b.s.reader, b.s.store = c, store
	_, err := b.s.Reconcile(b.t.Context(), requestIn(namespace, "release-health"))
	return err
}

func (b boardSync) holder(namespace string) types.UID {
	holder, _ := b.s.holders.get(b.s.recordKey(namespace, "release-health"))
	return holder.uid
}

func pausedCopy(board *insightsv1.Board) *insightsv1.Board {
	out := board.DeepCopy()
	out.Annotations = map[string]string{noGitOpsSyncAnnotation: "true"}
	return out
}

func finalizingCopy(board *insightsv1.Board) *insightsv1.Board {
	now := metav1.Now()
	out := board.DeepCopy()
	out.DeletionTimestamp, out.Finalizers = &now, []string{"keep"}
	return out
}

// The delete of a board that lost the name collision check leaves the Control Plane record alone: the
// record is the older board's, which keeps it even after it paused its sync.
func TestControlPlaneResourceSyncReconciler_DeletedLoserKeepsTheRecord(t *testing.T) {
	owner, loser := boardIn("team-a", 1), boardIn("testkube", 2)
	pausedOwner := pausedCopy(owner)
	b := newBoardSync(t)
	require.NoError(t, b.reconcile(boardClient{Board: owner, Others: []insightsv1.Board{*loser}}, &fakeControlPlaneResourceStore{}, "team-a"))
	require.NoError(t, b.reconcile(boardClient{Board: pausedOwner, Others: []insightsv1.Board{*loser}}, &fakeControlPlaneResourceStore{}, "team-a"))
	require.ErrorIs(t, b.reconcile(boardClient{Board: loser, Others: []insightsv1.Board{*pausedOwner}}, &fakeControlPlaneResourceStore{}, "testkube"), gitopssync.ErrNameCollision)
	require.Equal(t, owner.UID, b.holder("testkube"), "pausing keeps the record with the owner")

	t.Run("marked for deletion", func(t *testing.T) {
		store := &fakeControlPlaneResourceStore{}
		require.NoError(t, b.reconcile(boardClient{Board: finalizingCopy(loser), Others: []insightsv1.Board{*pausedOwner}}, store, "testkube"))
		assert.Empty(t, store.Deleted)
		assert.Zero(t, store.Sends)
	})
	t.Run("deleted", func(t *testing.T) {
		b.s.paused.predicate().Delete(event.DeleteEvent{Object: loser})
		store := &fakeControlPlaneResourceStore{}
		require.NoError(t, b.reconcile(boardClient{Err: fakeNotFoundErr, Others: []insightsv1.Board{*pausedOwner}}, store, "testkube"))
		assert.Empty(t, store.Deleted, "the paused owner's record is kept")
		assert.Zero(t, store.Sends)
	})
}

// After an upgrade, or when a namespace is newly watched, an older board can win the name collision
// check while a newer one still owns the stored record, so the older one's update is refused for
// ownership. Deleting the newer one deletes its record, and the older one then claims it, rather than
// leaving the record orphaned and the older board blocked.
func TestControlPlaneResourceSyncReconciler_DeletedHolderNewerThanTheWinner(t *testing.T) {
	newer, older := boardIn("testkube", 2), boardIn("team-a", 1)
	conflict := fmt.Errorf("%w: owned from namespace %q", gitopssync.ErrOwnershipConflict, "testkube")

	for name, learn := range map[string]func(b boardSync){
		"holder unknown, as after a restart": func(boardSync) {},
		"holder known": func(b boardSync) {
			require.NoError(t, b.reconcile(boardClient{Board: newer}, &fakeControlPlaneResourceStore{}, "testkube"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBoardSync(t)
			learn(b)
			b.s.paused.predicate().Delete(event.DeleteEvent{Object: newer})

			store := &fakeControlPlaneResourceStore{SendErrs: []error{conflict}}
			require.NoError(t, b.reconcile(boardClient{Err: fakeNotFoundErr, Others: []insightsv1.Board{*older}}, store, "testkube"))
			assert.Equal(t, "release-health", store.Deleted, "the newer board's record is deleted")
			assert.Equal(t, gitopssync.Target{Namespace: "testkube"}, store.DeletedTarget)
			assert.Equal(t, 2, store.Sends, "the older board is sent again once the record is gone")
			assert.Equal(t, gitopssync.Target{Namespace: "team-a"}, store.Target)
			assert.Equal(t, older.UID, b.holder("team-a"))
		})
	}
}

// A handover is remembered: when a finalizing board hands its record to the next one, which then
// pauses its sync, the final delete event of the first board does not delete the record the next one
// now holds.
func TestControlPlaneResourceSyncReconciler_HandoverIsRemembered(t *testing.T) {
	first, next := boardIn("team-a", 1), boardIn("testkube", 2)
	finalizing := finalizingCopy(first)
	pausedNext := pausedCopy(next)
	b := newBoardSync(t)
	require.NoError(t, b.reconcile(boardClient{Board: first, Others: []insightsv1.Board{*next}}, &fakeControlPlaneResourceStore{}, "team-a"))

	store := &fakeControlPlaneResourceStore{}
	require.NoError(t, b.reconcile(boardClient{Board: finalizing, Others: []insightsv1.Board{*next}}, store, "team-a"))
	require.Equal(t, gitopssync.Target{Namespace: "testkube"}, store.Target, "handed over")
	require.Empty(t, store.Deleted)
	require.NoError(t, b.reconcile(boardClient{Board: pausedNext, Others: []insightsv1.Board{*finalizing}}, &fakeControlPlaneResourceStore{}, "testkube"))
	require.Equal(t, next.UID, b.holder("team-a"))

	b.s.paused.predicate().Delete(event.DeleteEvent{Object: finalizing})
	store = &fakeControlPlaneResourceStore{}
	require.NoError(t, b.reconcile(boardClient{Err: fakeNotFoundErr, Others: []insightsv1.Board{*pausedNext}}, store, "team-a"))
	assert.Empty(t, store.Deleted, "the record the paused board holds is kept")
	assert.Zero(t, store.Sends)
}

// A board deleted and created again in the same namespace, under a new UID, and deleted again before
// the runner reconciles it, is deleted from the Control Plane: the record the first one synced is
// that namespace's, and nothing is left to hold it. Before, the new UID read as another holder and
// the record was left behind.
func TestControlPlaneResourceSyncReconciler_ReplacedInTheSameNamespace(t *testing.T) {
	first := boardIn("testkube", 1)
	replacement := first.DeepCopy()
	replacement.UID, replacement.CreationTimestamp = "board-testkube-again", metav1.Unix(5, 0)
	b := newBoardSync(t)
	require.NoError(t, b.reconcile(boardClient{Board: first}, &fakeControlPlaneResourceStore{}, "testkube"))
	require.Equal(t, first.UID, b.holder("testkube"))

	b.s.paused.predicate().Delete(event.DeleteEvent{Object: first})
	b.s.paused.predicate().Create(event.CreateEvent{Object: replacement})
	b.s.paused.predicate().Delete(event.DeleteEvent{Object: replacement})
	store := &fakeControlPlaneResourceStore{}
	require.NoError(t, b.reconcile(boardClient{Err: fakeNotFoundErr}, store, "testkube"))
	assert.Equal(t, "release-health", store.Deleted)
	assert.Equal(t, gitopssync.Target{Namespace: "testkube"}, store.DeletedTarget)
	_, known := b.s.holders.get(b.s.recordKey("testkube", "release-health"))
	assert.False(t, known, "the record is gone")
}

// A kind is synced only when the runner may list and watch it in every watched namespace; one it
// may not read would stop the manager.
func TestCanListAndWatchIn(t *testing.T) {
	kind := declarative.Kind{GroupVersion: insightsv1.GroupVersion, Kind: insightsv1.BoardKind}
	reviews := &fakeAccessReviews{}
	allowed, err := canListAndWatchIn(t.Context(), reviews, []string{"testkube", "team-b"}, "insights.testkube.io", "boards", kind, zap.NewNop().Sugar())
	require.NoError(t, err)
	assert.True(t, allowed)
	namespaces := []string{}
	for _, asked := range reviews.asked {
		namespaces = append(namespaces, asked.Namespace)
	}
	assert.Equal(t, []string{"testkube", "testkube", "team-b", "team-b"}, namespaces)

	allowed, err = canListAndWatchIn(t.Context(), &fakeAccessReviews{deniedNamespace: "team-b"}, []string{"testkube", "team-b"}, "insights.testkube.io", "boards", kind, zap.NewNop().Sugar())
	require.NoError(t, err)
	assert.False(t, allowed)

	forbidden := apierrors.NewForbidden(schema.GroupResource{Group: "authorization.k8s.io", Resource: "selfsubjectaccessreviews"}, "", errors.New("RBAC: access denied"))
	allowed, err = canListAndWatchIn(t.Context(), &fakeAccessReviews{err: forbidden}, []string{"testkube"}, "insights.testkube.io", "boards", kind, zap.NewNop().Sugar())
	require.NoError(t, err)
	assert.False(t, allowed)

	_, err = canListAndWatchIn(t.Context(), &fakeAccessReviews{err: apierrors.NewServiceUnavailable("starting")}, []string{"testkube"}, "insights.testkube.io", "boards", kind, zap.NewNop().Sugar())
	require.Error(t, err)
}

// The ConfigMap watch of the Skill sync needs access in every watched namespace.
func TestCanWatchSkillSources_EveryNamespace(t *testing.T) {
	withConfigMaps := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(withConfigMaps))
	skill := declarative.Kind{GroupVersion: aiv1.GroupVersion, Kind: aiv1.SkillKind}

	got, err := canWatchSkillSources(t.Context(), withConfigMaps, &fakeAccessReviews{deniedNamespace: "team-b"}, []string{"testkube", "team-b"}, skill, zap.NewNop().Sugar())
	require.NoError(t, err)
	assert.False(t, got)
}
