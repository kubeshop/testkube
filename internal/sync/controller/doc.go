// Package controller contains the reconcilers that sync Kubernetes resources to the Control Plane store.
//
// Each reconciler works out the syncagent.Target of a resource from the namespace of the request,
// with the syncagent.TargetFunc that main.go builds from GITOPS_NAMESPACES, and passes it to the
// store on every update and delete.
//
// Two watched namespaces that sync into the same Environment can hold a resource of the same kind
// and name, and the Control Plane keys a resource by its name. Before an update, checkNameCollision
// lists the resources of the same name from the cache, through the nameIndexField index that each
// sync controller registers, and refuses the resource with syncagent.ErrNameCollision when
// another one wins. A resource that is marked for deletion never wins. The resource with the
// earlier creationTimestamp wins, and on a tie the namespace that sorts first. The rule depends
// only on the objects, so every replica comes to the same answer. The refusal is terminal. A List error stays retryable.
//
// A delete must not remove the record of another namespace. When another watched namespace of the
// same Environment still holds a resource of the same name, syncDelete sends the winning one of
// them instead of the delete. The delete of a refused resource so keeps the winner, and the delete
// of the winner hands the record to the next one. The Control Plane refuses that update with an
// ownership conflict while the record belongs to the deleted resource, as it keys the owner by
// agent and namespace even with gitOpsOwnership off. On such a conflict syncDelete deletes the
// record and sends the next resource again, which then claims it. On any other rejection of that
// update, such as an invalid resource, syncDelete deletes the record, and the next resource syncs
// after its next change.
//
// The Control Plane resource kinds (controlPlaneResourceSync) apply the same rule per kind. A kind
// shared by every Environment of the Organization (declarative.ScopeOrganization, a Board) is one
// record whatever Environment its namespace syncs into, so for it the rule compares every watched
// namespace, not only those of one Environment; the winner of a handover still goes to the
// Environment of its own namespace. The creationTimestamp decides which resource syncs, but not
// which one holds the record: a newer resource keeps the record it synced when an older one appears
// in a newly watched namespace, and a handover moves the record to a newer one. So the runner
// remembers the resource whose update the store last took for each record, with its namespace and
// UID (recordHolders), and the delete of a resource sends nothing while a resource of another
// namespace holds its record, even one that paused its sync since. The delete of a resource whose
// namespace holds the record (the holder, or a resource that replaced it under a new UID), or whose
// holder the runner does not know (after a restart), prepares the next resource as an update would
// (its SKILL.md read, and normalized), and deletes the record instead when that resource pauses its
// sync with testkube.io/no-gitops-sync or is invalid, since it could not take the record either. A
// next resource refused for ownership is sent again once the record is deleted, so it claims it. A
// failure that a retry may clear, such as a missing ConfigMap, is retried. With the holder unknown,
// the Control Plane's ownership check keeps the delete from removing a record owned from another
// namespace.
//
// Some store rejections do not clear on retry: an ownership conflict, an invalid resource, a
// forbidden Environment or a name collision (see syncagent.IsRejection). terminalOnRejection wraps
// such an error in reconcile.TerminalError, so controller-runtime stops the requeue of the resource. The reconcilers return every other error
// unchanged, and controller-runtime retries it with backoff. The reconcilers do not log these errors,
// because controller-runtime logs the returned error with the kind and the name of the resource.
//
// skipRejectedResource in cmd/api-server/superagentmigration.go applies the same rule during the
// SuperAgent migration. Without it, the migration retries a rejected resource forever.
package controller
