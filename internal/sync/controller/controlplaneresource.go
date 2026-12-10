package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"go.uber.org/zap"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	aiv1 "github.com/kubeshop/testkube/api/ai/v1alpha1"
	insightsv1 "github.com/kubeshop/testkube/api/insights/v1alpha1"
	qualitygatesv1 "github.com/kubeshop/testkube/api/qualitygates/v1alpha1"
	syncagent "github.com/kubeshop/testkube/internal/sync"
	"github.com/kubeshop/testkube/pkg/capabilities"
	"github.com/kubeshop/testkube/pkg/controlplane/declarative"
)

// ControlPlaneResourceStore receives the Control Plane resources this runner syncs, each sent to
// the Environment of its namespace.
type ControlPlaneResourceStore interface {
	UpdateOrCreateControlPlaneResource(ctx context.Context, target syncagent.Target, obj declarative.Object) error
	DeleteControlPlaneResource(ctx context.Context, target syncagent.Target, kind declarative.Kind, name string) error
}

// syncedControlPlaneResource is a kind of the declarative registry that is synced, by resource,
// with the capability a Control Plane advertises when it takes that kind through the SyncService.
type syncedControlPlaneResource struct {
	resource   string
	capability capabilities.Capability
}

// syncedControlPlaneResources are the kinds a GitOps runner syncs. A kind is added here when the
// Control Plane can take it through the SyncService. A kind that refers to another comes after it
// (an AI Agent after the MCP servers it links and the Skills it refers to), so on a start
// the dependency is usually there first; when it is not, the Control Plane answers with a
// retryable error and the reference is resolved on a later attempt.
var syncedControlPlaneResources = []syncedControlPlaneResource{
	{resource: insightsv1.BoardResource, capability: capabilities.CapabilityControlPlaneResources},
	{resource: aiv1.MCPServerResource, capability: capabilities.CapabilityControlPlaneResourcesAI},
	{resource: aiv1.LLMProviderResource, capability: capabilities.CapabilityControlPlaneResourcesAI},
	{resource: aiv1.SkillResource, capability: capabilities.CapabilityControlPlaneResourcesSkills},
	{resource: aiv1.AIAgentResource, capability: capabilities.CapabilityControlPlaneResourcesAI},
	{resource: qualitygatesv1.QualityGateResource, capability: capabilities.CapabilityControlPlaneResourcesQualityGates},
}

// SyncedControlPlaneKinds returns the kinds of the declarative registry that a GitOps runner syncs
// to a Control Plane advertising the capabilities given, in the order of
// syncedControlPlaneResources.
func SyncedControlPlaneKinds(advertised []capabilities.Capability) []declarative.Kind {
	var out []declarative.Kind
	for _, synced := range syncedControlPlaneResources {
		if !slices.Contains(advertised, synced.capability) {
			continue
		}
		for _, k := range declarative.Kinds() {
			if k.Resource == synced.resource {
				out = append(out, k)
			}
		}
	}
	return out
}

// NewControlPlaneResourceSyncControllers registers a sync controller for each synced kind that the
// Control Plane takes (it advertises the kind's capability) and whose custom resource the runner
// can list and watch in every namespace of namespaces, the namespaces the manager watches; nil means
// every namespace, checked cluster-wide. A kind whose CRD is not installed, that the runner's role
// does not let it list and watch in one of them, or whose access the runner may not check (a
// cluster that forbids SelfSubjectAccessReviews), is skipped with a warning rather than failing:
// these kinds are optional, and a controller that cannot sync its cache stops the manager, and with
// it the runner. resolveTarget gives the Environment each namespace syncs into.
func NewControlPlaneResourceSyncControllers(ctx context.Context, mgr ctrl.Manager, store ControlPlaneResourceStore, namespaces []string, resolveTarget syncagent.TargetFunc, advertised []capabilities.Capability, synced *SyncedResources, logger *zap.SugaredLogger) error {
	clientset, err := kubernetes.NewForConfig(mgr.GetConfig())
	if err != nil {
		return fmt.Errorf("create client for access reviews: %w", err)
	}
	reviews := clientset.AuthorizationV1().SelfSubjectAccessReviews()
	if namespaces == nil {
		// A review without a namespace asks for every namespace.
		namespaces = []string{""}
	}
	for _, kind := range SyncedControlPlaneKinds(advertised) {
		mapping, err := mgr.GetRESTMapper().RESTMapping(kind.GroupVersionKind().GroupKind(), kind.GroupVersion.Version)
		if meta.IsNoMatchError(err) {
			logger.Warnw("not syncing a Control Plane resource kind: its CRD is not installed", "kind", kind.Kind, "group", kind.GroupVersion.Group)
			continue
		}
		if err != nil {
			return fmt.Errorf("look up the %s CRD: %w", kind.Kind, err)
		}
		allowed, err := canListAndWatchIn(ctx, reviews, namespaces, mapping.Resource.Group, mapping.Resource.Resource, kind, logger)
		if err != nil {
			return fmt.Errorf("check access to %s: %w", kind.Resource, err)
		}
		if !allowed {
			continue
		}
		watchConfigMaps := false
		if readsSkillSources(kind) {
			watchConfigMaps, err = canWatchSkillSources(ctx, mgr.GetScheme(), reviews, namespaces, kind, logger)
			if err != nil {
				return err
			}
		}
		if err := NewControlPlaneResourceSyncController(mgr, store, kind, watchConfigMaps, resolveTarget, synced); err != nil {
			return err
		}
	}
	return nil
}

// canListAndWatchIn reports whether the runner may list and watch the resource of kind in every
// namespace of namespaces, warning about the first one where it may not, or where it may not check.
func canListAndWatchIn(ctx context.Context, reviews accessReviews, namespaces []string, group, resource string, kind declarative.Kind, logger *zap.SugaredLogger) (bool, error) {
	for _, namespace := range namespaces {
		allowed, err := canListAndWatch(ctx, reviews, namespace, group, resource)
		switch {
		case errors.Is(err, errAccessReviewForbidden):
			logger.Warnw("not syncing a Control Plane resource kind: the runner may not check its access to it", "kind", kind.Kind, "group", kind.GroupVersion.Group, "namespace", namespace, "error", err)
			return false, nil
		case err != nil:
			return false, err
		case !allowed:
			logger.Warnw("not syncing a Control Plane resource kind: the runner may not list and watch it", "kind", kind.Kind, "group", kind.GroupVersion.Group, "namespace", namespace)
			return false, nil
		}
	}
	return true, nil
}

// readsSkillSources reports whether resources of kind may read Skills from ConfigMaps
// (skillFrom.configMapKeyRef).
func readsSkillSources(kind declarative.Kind) bool {
	return kind.GroupVersion == aiv1.GroupVersion && (kind.Kind == aiv1.SkillKind || kind.Kind == aiv1.AIAgentKind)
}

// canWatchSkillSources reports whether the sync of kind may watch the ConfigMaps Skills are read
// from: the manager's scheme must know ConfigMaps, and the runner must be allowed to list and
// watch them in every namespace of namespaces. Otherwise it warns, and the kind is synced without
// the watch, so a changed SKILL.md is synced only when its resource changes.
func canWatchSkillSources(ctx context.Context, scheme *runtime.Scheme, reviews accessReviews, namespaces []string, kind declarative.Kind, logger *zap.SugaredLogger) (bool, error) {
	if !scheme.Recognizes(corev1.SchemeGroupVersion.WithKind("ConfigMap")) {
		logger.Warnw("not watching the ConfigMaps Skills are read from: the controller scheme does not register core/v1 ConfigMaps, so a changed SKILL.md is synced only when its resource changes", "kind", kind.Kind)
		return false, nil
	}
	for _, namespace := range namespaces {
		allowed, err := canListAndWatch(ctx, reviews, namespace, "", "configmaps")
		if err != nil && !errors.Is(err, errAccessReviewForbidden) {
			return false, fmt.Errorf("check access to configmaps: %w", err)
		}
		if !allowed {
			logger.Warnw("not watching the ConfigMaps Skills are read from: the runner may not list and watch them, so a changed SKILL.md is synced only when its resource changes", "kind", kind.Kind, "namespace", namespace)
			return false, nil
		}
	}
	return true, nil
}

// accessReviews creates SelfSubjectAccessReviews, as the client-go client of the authorization API
// does.
type accessReviews interface {
	Create(ctx context.Context, review *authorizationv1.SelfSubjectAccessReview, opts metav1.CreateOptions) (*authorizationv1.SelfSubjectAccessReview, error)
}

// errAccessReviewForbidden is returned by canListAndWatch when the cluster refuses the runner's
// access review itself, so whether it may read the resource is unknown.
var errAccessReviewForbidden = errors.New("the runner may not create SelfSubjectAccessReviews")

// canListAndWatch reports whether the runner may list and watch the resource in namespace. A
// cluster that forbids the review itself is errAccessReviewForbidden.
func canListAndWatch(ctx context.Context, reviews accessReviews, namespace, group, resource string) (bool, error) {
	for _, verb := range []string{"list", "watch"} {
		review := &authorizationv1.SelfSubjectAccessReview{
			Spec: authorizationv1.SelfSubjectAccessReviewSpec{
				ResourceAttributes: &authorizationv1.ResourceAttributes{
					Namespace: namespace,
					Verb:      verb,
					Group:     group,
					Resource:  resource,
				},
			},
		}
		result, err := reviews.Create(ctx, review, metav1.CreateOptions{})
		if apierrors.IsForbidden(err) {
			return false, fmt.Errorf("%w: %w", errAccessReviewForbidden, err)
		}
		if err != nil {
			return false, err
		}
		if !result.Status.Allowed {
			return false, nil
		}
	}
	return true, nil
}

// noGitOpsSyncAnnotation pauses the sync of one resource. The Control Plane skips the creates and
// updates of a resource carrying it; the runner skips its deletes (pausedResources), as the
// Control Plane does not store the annotations of these kinds and so cannot.
const noGitOpsSyncAnnotation = "testkube.io/no-gitops-sync"

// syncPaused reports whether obj carries testkube.io/no-gitops-sync set to true, read as the
// Control Plane reads it.
func syncPaused(obj client.Object) bool {
	value, ok := obj.GetAnnotations()[noGitOpsSyncAnnotation]
	if !ok {
		return false
	}
	paused, err := strconv.ParseBool(value)
	return err == nil && paused
}

// deleteEventWait is how long a reconcile that reads a resource missing waits for its delete event
// before it looks again. The informer removes an object from its cache before it hands the event to
// the handlers, so the gap is short.
const deleteEventWait = time.Second

// pausedResources remembers, for every custom resource the runner has seen, what its last event
// said: whether it carried testkube.io/no-gitops-sync, and whether that event was its delete. A
// deleted resource is gone by the time it is reconciled, and the delete names it alone, so the delete
// event, which carries the object's final state, is what says whether its delete is paused.
//
// A resource read missing before its delete event is seen is not deleted yet: the informer removes
// it from its cache first, so a reconcile queued earlier can read it missing while its final state,
// such as an annotation added just before the delete, is still unseen (missingUnseen). Once the delete
// event is seen, a paused resource keeps its entry however often it is read missing, as a retry or a
// requeue reconciles the same name again; only an event changes it, such as the create of a new
// resource of the same name. A paused resource that stays deleted keeps its entry, one name each;
// the entry of one whose delete was sent is dropped.
//
// A delete seen during a watch interruption (DeleteStateUnknown) carries the last object the runner
// happened to see, which may predate an annotation added before the delete. Nothing else holds the
// annotation, the object being gone and the Control Plane keeping none, so such a delete is not sent
// (missingUnknown): the resource stays in the Control Plane, to be deleted there if it should go.
type pausedResources struct {
	mu    sync.Mutex
	names map[types.NamespacedName]observedResource
}

// observedResource is what the last event of a resource said.
type observedResource struct {
	paused  bool
	deleted bool
	// unknown is set for a delete whose final state is unknown (DeleteStateUnknown).
	unknown bool
}

func newPausedResources() *pausedResources {
	return &pausedResources{names: map[types.NamespacedName]observedResource{}}
}

// observe records obj as an event carries it, whether the event is its delete, and whether that
// delete's final state is unknown.
func (p *pausedResources) observe(obj client.Object, deleted, unknown bool) {
	if obj == nil {
		return
	}
	name := types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.GetName()}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.names[name] = observedResource{paused: syncPaused(obj), deleted: deleted, unknown: deleted && unknown}
}

// missingResource is what to do with a resource read missing.
type missingResource int

const (
	// missingUnseen: its delete event is not seen yet; look again later.
	missingUnseen missingResource = iota
	// missingPaused: deleted with testkube.io/no-gitops-sync; its delete is not sent.
	missingPaused
	// missingDeleted: deleted; its delete is sent.
	missingDeleted
	// missingGone: no entry, so its delete was sent already, or the runner never saw it.
	missingGone
	// missingUnknown: deleted while the runner's watch was interrupted, so whether it was paused
	// is unknown; its delete is not sent.
	missingUnknown
)

// missing says what to do with the named resource, read missing.
func (p *pausedResources) missing(name types.NamespacedName) missingResource {
	p.mu.Lock()
	defer p.mu.Unlock()
	observed, ok := p.names[name]
	switch {
	case !ok:
		return missingGone
	case !observed.deleted:
		return missingUnseen
	case observed.paused:
		return missingPaused
	case observed.unknown:
		return missingUnknown
	}
	return missingDeleted
}

// sent drops the entry of a resource whose delete was sent, unless an event changed it meanwhile,
// such as the create of a new resource of the same name.
func (p *pausedResources) sent(name types.NamespacedName) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if observed := p.names[name]; observed.deleted && !observed.paused {
		delete(p.names, name)
	}
}

// predicate observes every event and filters none.
func (p *pausedResources) predicate() predicate.Funcs {
	return predicate.Funcs{
		CreateFunc:  func(e event.CreateEvent) bool { p.observe(e.Object, false, false); return true },
		UpdateFunc:  func(e event.UpdateEvent) bool { p.observe(e.ObjectNew, false, false); return true },
		DeleteFunc:  func(e event.DeleteEvent) bool { p.observe(e.Object, true, e.DeleteStateUnknown); return true },
		GenericFunc: func(e event.GenericEvent) bool { p.observe(e.Object, false, false); return true },
	}
}

// SyncedResources counts the Control Plane resources a runner syncs, by resource (boards,
// aiagents, ...), for the telemetry heartbeat. A resource counts once the Control Plane took it,
// and stops counting once its custom resource is deleted, pauses its sync, turns invalid or is
// refused (such as one another runner owns). A failure that is retried leaves it as it was. Its
// zero value is not usable; a nil one counts nothing.
type SyncedResources struct {
	mu    sync.Mutex
	names map[string]map[types.NamespacedName]struct{}
}

// NewSyncedResources returns an empty count.
func NewSyncedResources() *SyncedResources {
	return &SyncedResources{names: map[string]map[types.NamespacedName]struct{}{}}
}

// set records whether the named resource of the kind is synced.
func (s *SyncedResources) set(resource string, name types.NamespacedName, synced bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !synced {
		delete(s.names[resource], name)
		return
	}
	if s.names[resource] == nil {
		s.names[resource] = map[types.NamespacedName]struct{}{}
	}
	s.names[resource][name] = struct{}{}
}

// Counts returns how many resources of each kind are synced, leaving out the kinds with none, or
// nil if there are none at all.
func (s *SyncedResources) Counts() map[string]int {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out map[string]int
	for resource, names := range s.names {
		if len(names) == 0 {
			continue
		}
		if out == nil {
			out = map[string]int{}
		}
		out[resource] = len(names)
	}
	return out
}

// NewControlPlaneResourceSyncController syncs the custom resources of one kind of the declarative
// registry to the Control Plane, each to the Environment resolveTarget gives its namespace,
// counting what it syncs in synced. The SKILL.md a resource reads with skillFrom is read straight
// from the API server, so the runner caches no ConfigMap; with watchConfigMaps, a change to one of
// those ConfigMaps (watched by metadata only) syncs the resources reading it again.
func NewControlPlaneResourceSyncController(mgr ctrl.Manager, store ControlPlaneResourceStore, kind declarative.Kind, watchConfigMaps bool, resolveTarget syncagent.TargetFunc, synced *SyncedResources) error {
	list, err := newList(mgr.GetScheme(), kind)
	if err != nil {
		return err
	}
	if err := indexByName(mgr, kind.New()); err != nil {
		return fmt.Errorf("index %s by name: %w", kind.Kind, err)
	}
	paused := newPausedResources()
	b := ctrl.NewControllerManagedBy(mgr).
		For(kind.New(), builder.WithPredicates(paused.predicate()))
	if watchConfigMaps {
		b = b.Watches(&corev1.ConfigMap{}, handler.EnqueueRequestsFromMapFunc(skillSourceReaders(mgr.GetClient(), list)), builder.OnlyMetadata)
	}
	sync := &controlPlaneResourceSync{
		reader:        mgr.GetClient(),
		configMaps:    mgr.GetAPIReader(),
		store:         store,
		kind:          kind,
		newList:       list,
		resolveTarget: resolveTarget,
		paused:        paused,
		synced:        synced,
	}
	if err := b.Complete(sync); err != nil {
		return fmt.Errorf("create new sync controller for %s: %w", kind.Kind, err)
	}
	return nil
}

// newList returns an empty list of kind's resources, as the scheme registers it.
func newList(scheme *runtime.Scheme, kind declarative.Kind) (func() client.ObjectList, error) {
	gvk := kind.GroupVersion.WithKind(kind.Kind + "List")
	if _, err := scheme.New(gvk); err != nil {
		return nil, fmt.Errorf("list type of %s: %w", kind.Kind, err)
	}
	return func() client.ObjectList {
		obj, _ := scheme.New(gvk)
		return obj.(client.ObjectList)
	}, nil
}

// skillSourceReaders maps a ConfigMap to the resources, in its namespace, whose skillFrom reads it.
func skillSourceReaders(reader client.Reader, newList func() client.ObjectList) handler.MapFunc {
	return func(ctx context.Context, configMap client.Object) []reconcile.Request {
		list := newList()
		if err := reader.List(ctx, list, client.InNamespace(configMap.GetNamespace())); err != nil {
			log.FromContext(ctx).Error(err, "list the resources that may read Skills from a ConfigMap", "configMap", configMap.GetName())
			return nil
		}
		items, err := meta.ExtractList(list)
		if err != nil {
			log.FromContext(ctx).Error(err, "read the resources that may read Skills from a ConfigMap", "configMap", configMap.GetName())
			return nil
		}
		var requests []reconcile.Request
		for _, item := range items {
			obj, ok := item.(declarative.Object)
			if ok && slices.Contains(declarative.SkillSourceConfigMaps(obj), configMap.GetName()) {
				requests = append(requests, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: obj.GetNamespace(), Name: obj.GetName()}})
			}
		}
		return requests
	}
}

// configMapKeyReader reads the SKILL.md a skillFrom selects from a ConfigMap in namespace.
func configMapKeyReader(ctx context.Context, reader client.Reader, namespace string) declarative.SkillSourceReader {
	return func(ref aiv1.ConfigMapKeyReference) (string, error) {
		var configMap corev1.ConfigMap
		if err := reader.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ref.Name}, &configMap); err != nil {
			return "", err
		}
		if value, ok := configMap.Data[ref.Key]; ok {
			return value, nil
		}
		return "", fmt.Errorf("ConfigMap %q has no key %q", ref.Name, ref.Key)
	}
}

// controlPlaneResourceSync syncs one kind, each resource to the Environment of its namespace. A
// resource carrying testkube.io/no-gitops-sync is sent, and the Control Plane skips it, but its
// delete is not sent at all: paused says whether the resource carried the annotation when the
// runner last saw it. The Control Plane keys a resource by its kind and name, so of the resources
// of one name in the watched namespaces that share a record (see collisionTarget) only the winner
// of checkNameCollision syncs, and the delete of the one that holds it hands the record to the next
// winner (see delete). synced counts what it syncs.
type controlPlaneResourceSync struct {
	// reader reads the resources of the kind from the manager cache.
	reader client.Reader
	// configMaps reads the SKILL.md files that skillFrom selects.
	configMaps    client.Reader
	store         ControlPlaneResourceStore
	kind          declarative.Kind
	newList       func() client.ObjectList
	resolveTarget syncagent.TargetFunc
	paused        *pausedResources
	synced        *SyncedResources
	// holders remembers which custom resource holds each Control Plane record. Its zero value is
	// usable.
	holders recordHolders
}

// recordHolders remembers which custom resource holds each Control Plane record the runner wrote:
// the one whose update the store last took, as such or as a handover. The creationTimestamp that
// decides the name collision check does not say this: a newer resource keeps the record it synced
// when an older one appears in a newly watched namespace, and a handover moves the record to a newer
// one. Pausing a resource leaves its record with it, as the Control Plane keeps it. The runner learns
// it as it syncs, so after a restart it is unknown until the next update.
type recordHolders struct {
	mu      sync.Mutex
	holders map[string]recordHolder
}

// recordHolder is the custom resource that holds a record. The Control Plane owns a record by the
// runner and the namespace it syncs from, so the namespace is what tells holders apart: a resource
// deleted and created again in the same namespace, under a new UID, holds the record of the one it
// replaced. The UID tells apart the resources of one namespace for forget.
type recordHolder struct {
	namespace string
	uid       types.UID
}

// get returns the holder of the record of key, and whether it is known.
func (h *recordHolders) get(key string) (recordHolder, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	holder, ok := h.holders[key]
	return holder, ok
}

// set records that obj holds the record of key.
func (h *recordHolders) set(key string, obj client.Object) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.holders == nil {
		h.holders = map[string]recordHolder{}
	}
	h.holders[key] = recordHolder{namespace: obj.GetNamespace(), uid: obj.GetUID()}
}

// forget drops what is known of the record of key: it is gone, or held by no resource the runner
// knows. With uid, only when the resource of uid holds it.
func (h *recordHolders) forget(key string, uid types.UID) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if current, ok := h.holders[key]; ok && (uid == "" || current.uid == uid) {
		delete(h.holders, key)
	}
}

// recordKey names the Control Plane record that the resource named name in namespace syncs to: one
// per name in each group of namespaces that share a record (collisionTarget).
func (s *controlPlaneResourceSync) recordKey(namespace, name string) string {
	return s.collisionTarget(namespace).EnvironmentID + "/" + name
}

func (s *controlPlaneResourceSync) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	target := s.resolveTarget(req.Namespace)
	obj := s.kind.New()
	err := s.reader.Get(ctx, req.NamespacedName, obj)
	switch {
	case apierrors.IsNotFound(err):
		s.synced.set(s.kind.Resource, req.NamespacedName, false)
		switch s.paused.missing(req.NamespacedName) {
		case missingUnseen:
			return ctrl.Result{RequeueAfter: deleteEventWait}, nil
		case missingPaused, missingGone:
			return ctrl.Result{}, nil
		case missingUnknown:
			log.FromContext(ctx).Info("not deleting a Control Plane resource: it was deleted while the runner's watch was interrupted, so whether it carried testkube.io/no-gitops-sync is unknown; delete it in the Control Plane if it should go",
				"kind", s.kind.Kind, "name", req.Name, "namespace", req.Namespace)
			return ctrl.Result{}, nil
		}
		if err := s.delete(ctx, req.Name, target); err != nil {
			return ctrl.Result{}, err
		}
		s.paused.sent(req.NamespacedName)
		return ctrl.Result{}, nil
	case err != nil:
		return ctrl.Result{}, fmt.Errorf("retrieve %s %q from Kubernetes: %w", s.kind.Kind, req.NamespacedName, err)
	}

	// Marked for deletion: there may be no event when it finally goes, so this is when the
	// Control Plane is told, unless the resource pauses its sync.
	if !obj.GetDeletionTimestamp().IsZero() {
		s.synced.set(s.kind.Resource, req.NamespacedName, false)
		if syncPaused(obj) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, s.delete(ctx, req.Name, target)
	}

	if err := checkNameCollision(ctx, s.reader, s.newList(), obj, s.collisionTarget(req.Namespace), s.collisionTarget); err != nil {
		s.synced.set(s.kind.Resource, req.NamespacedName, false)
		if s.kind.Scope == declarative.ScopeOrganization {
			err = fmt.Errorf("%w (a %s is shared by every Environment of the Organization)", err, s.kind.Kind)
		}
		return ctrl.Result{}, terminalOnRejection(fmt.Errorf("sync %s %q: %w", s.kind.Kind, req.NamespacedName, err))
	}
	if err := s.prepare(ctx, obj); err != nil {
		s.synced.set(s.kind.Resource, req.NamespacedName, false)
		return ctrl.Result{}, err
	}
	if err := s.store.UpdateOrCreateControlPlaneResource(ctx, target, obj); err != nil {
		if errors.Is(err, syncagent.ErrOwnershipConflict) {
			s.holders.forget(s.recordKey(req.Namespace, req.Name), obj.GetUID())
		}
		err = terminalOnRejection(fmt.Errorf("update %s %q in store: %w", s.kind.Kind, obj.GetName(), err))
		if errors.Is(err, reconcile.TerminalError(nil)) {
			s.synced.set(s.kind.Resource, req.NamespacedName, false)
		}
		return ctrl.Result{}, err
	}
	// The Control Plane skips a paused resource, so it is not counted as synced, and the record stays
	// with whichever resource held it.
	if !syncPaused(obj) {
		s.holders.set(s.recordKey(req.Namespace, req.Name), obj)
	}
	s.synced.set(s.kind.Resource, req.NamespacedName, !syncPaused(obj))
	return ctrl.Result{}, nil
}

// prepare makes obj what the Control Plane takes. A Skill read from a SKILL.md is sent as written
// inline: the Control Plane cannot read the ConfigMap, which is read in the namespace of obj. A
// missing ConfigMap or key is retried, as Git may bring it next; a SKILL.md that does not fit is
// fixed only by a change, which the ConfigMap watch picks up. obj is then checked with the rules the
// Control Plane applies, so an invalid resource is reported where it is declared and never sent. No
// retry fixes it; a change in Git does.
func (s *controlPlaneResourceSync) prepare(ctx context.Context, obj declarative.Object) error {
	// Reading it back may leave the type unset, which the shared rules read.
	obj.GetObjectKind().SetGroupVersionKind(s.kind.GroupVersionKind())
	if err := declarative.ResolveSkillSources(obj, configMapKeyReader(ctx, s.configMaps, obj.GetNamespace())); err != nil {
		err = fmt.Errorf("%s %q reads a Skill it cannot use, so it is not synced: %w", s.kind.Kind, obj.GetName(), err)
		if errors.Is(err, declarative.ErrInvalidSkillSource) {
			return reconcile.TerminalError(err)
		}
		return err
	}
	if err := declarative.Normalize(obj); err != nil {
		return reconcile.TerminalError(fmt.Errorf("%s %q is invalid, so it is not synced: %w", s.kind.Kind, obj.GetName(), err))
	}
	return nil
}

// collisionTarget groups the namespaces whose resources of one name share a Control Plane record,
// for checkNameCollision and the delete handover: those that sync into the same Environment, or,
// for a kind shared by every Environment of the Organization (a Board), every watched namespace,
// whatever Environment it syncs into. Its EnvironmentID only groups; the store always gets the
// Target of resolveTarget.
func (s *controlPlaneResourceSync) collisionTarget(namespace string) syncagent.Target {
	if s.kind.Scope == declarative.ScopeOrganization {
		return syncagent.Target{Namespace: namespace}
	}
	return s.resolveTarget(namespace)
}

// delete removes the resource named name in the namespace of target from the Environment of target,
// unless a custom resource of another namespace holds its Control Plane record:
//
//   - When the runner knows that a resource of another namespace holds the record (holders), nothing
//     is sent: the deleted one lost the name collision check, or handed the record over already, and
//     the holder keeps it, even one that pauses its sync with testkube.io/no-gitops-sync since. A
//     holder of the same namespace, such as the resource the deleted one replaced, does not stop it:
//     the record is that namespace's, and nothing else in it is left to hold it.
//   - Otherwise the deleted one holds the record, or the runner does not know (after a restart), and
//     the winner among the other watched namespaces that share the record (collisionTarget) is sent
//     instead, to its own Environment, as syncDelete does for the other kinds. One that pauses its
//     sync, is invalid or is rejected cannot take the record, which is then deleted. A winner refused
//     for ownership is sent again once the record is gone, so it can claim it: it is the older
//     resource that a newer one held the record against, such as one in a newly watched namespace.
//
// When the runner does not know the holder, the Control Plane decides: it refuses the delete of a
// record owned from another namespace or by another runner, as an ownership conflict.
func (s *controlPlaneResourceSync) delete(ctx context.Context, name string, target syncagent.Target) error {
	key := s.recordKey(target.Namespace, name)
	if holder, known := s.holders.get(key); known && holder.namespace != target.Namespace {
		log.FromContext(ctx).Info("not deleting a Control Plane resource: a custom resource of the same name in another namespace holds its record",
			"kind", s.kind.Kind, "name", name, "namespace", target.Namespace, "holder", holder.namespace)
		return nil
	}
	winner, err := remainingWinner(ctx, s.reader, s.newList(), name, s.collisionTarget(target.Namespace), s.collisionTarget)
	if err != nil {
		return err
	}
	next, _ := winner.(declarative.Object)
	if next != nil && !syncPaused(next) {
		err := s.handOver(ctx, key, next)
		switch {
		case err == nil:
			return nil
		case !errors.Is(err, reconcile.TerminalError(nil)) && !syncagent.IsRejection(err):
			return fmt.Errorf("update %s %q of namespace %q: %w", s.kind.Kind, name, next.GetNamespace(), err)
		case !errors.Is(err, syncagent.ErrOwnershipConflict):
			// Invalid or otherwise refused for what it is: it cannot take the record.
			next = nil
		}
	} else {
		next = nil
	}
	if err := s.store.DeleteControlPlaneResource(ctx, target, s.kind, name); err != nil {
		return terminalOnRejection(fmt.Errorf("delete %s %q from store: %w", s.kind.Kind, name, err))
	}
	s.holders.forget(key, "")
	if next == nil {
		return nil
	}
	// The winner was refused because the deleted resource owned the record; with the record gone it
	// may claim it. Another rejection leaves it for its next change.
	if err := s.handOver(ctx, key, next); err != nil && !errors.Is(err, reconcile.TerminalError(nil)) && !syncagent.IsRejection(err) {
		return fmt.Errorf("update %s %q of namespace %q: %w", s.kind.Kind, name, next.GetNamespace(), err)
	}
	return nil
}

// handOver sends next, prepared as an update would, to its own Environment, and records it as the
// holder of the record of key once the store takes it.
func (s *controlPlaneResourceSync) handOver(ctx context.Context, key string, next declarative.Object) error {
	if err := s.prepare(ctx, next); err != nil {
		return err
	}
	if err := s.store.UpdateOrCreateControlPlaneResource(ctx, s.resolveTarget(next.GetNamespace()), next); err != nil {
		return err
	}
	s.holders.set(key, next)
	s.synced.set(s.kind.Resource, types.NamespacedName{Namespace: next.GetNamespace(), Name: next.GetName()}, true)
	return nil
}
