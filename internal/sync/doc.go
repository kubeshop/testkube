// Package sync contains the implementation of a Sync (or GitOps) capability for a Testkube Agent:
// the agent side of syncing Kubernetes resources into the Control Plane.
//
// Reconcilers live in the controller package, one per syncable kind, and the Control Plane client
// lives in the grpc package. The syncable kinds are TestWorkflow, TestWorkflowTemplate,
// TestTrigger, WorkflowTrigger, Webhook and WebhookTemplate, each with its own reconciler and its
// own arm of the SyncService proto; adding one of these means changing the controller and grpc
// packages, the SyncService proto and the Control Plane together.
//
// The sync controllers are registered in cmd/api-server/main.go behind
// proContext.CloudStorageSupportedInControlPlane and GITOPS_KUBERNETES_TO_CLOUD_ENABLED (default
// false), so they only run for a GitOps-persona agent connected to a Control Plane that reports
// cloud storage support.
//
// # Control Plane resources
//
// Control Plane resources, the kinds that live only in the Control Plane and are declared in the
// registry of pkg/controlplane/declarative, share one reconciler and one
// SyncService arm (ControlPlaneResource, named by the kind's resource and the object's name). The
// reconciler (controller.NewControlPlaneResourceSyncControllers) checks each object with the shared
// Normalize before sending it, so an invalid one is a terminal error reported in the cluster and is
// never sent. It sends the object as declarative.ApplyPayload makes it for testkube apply: without
// status, and with its annotations, so testkube.io/gitops-owner and testkube.io/no-gitops-sync work
// as they do for the other kinds. A delete names the resource alone, and the Control Plane does not
// store these kinds' annotations, so testkube.io/no-gitops-sync pauses deletes here, in the runner:
// it remembers which custom resources carried the annotation when it last saw them
// (pausedResources) and does not send their delete. It sends a delete only once it has seen the
// resource's delete event, whose final state decides: a reconcile that reads the resource missing
// before that, as one queued earlier may, looks again shortly. A delete seen during a watch
// interruption carries a state that may predate the annotation, so its delete is not sent: the
// resource stays in the Control Plane, and the runner logs it. The reconciler also counts the
// resources it syncs, by kind, for the telemetry heartbeat (SyncedResources). Syncing another kind
// means adding it to syncedControlPlaneResources in the controller package, its group to
// services.NewControllerScheme (cmd/api-server/services), read access in the Helm charts, and its
// arm in the Control Plane's handler; the proto stays as it is.
//
// A runner syncs them only with GITOPS_CONTROLPLANE_RESOURCES_ENABLED (default false), set by the
// runner chart's gitops.controlPlaneResources.enabled and the testkube-api chart's
// next.gitops.syncControlPlaneResources, which also grant the read access below; without it they
// are not watched at all, and the runner needs neither their CRDs nor access to them.
//
// Each kind also needs the Control Plane to advertise its family's capability, so a Control Plane
// that does not serve the kind never gets it: controlplane-resources for Insights Boards,
// controlplane-resources-ai for MCP servers, LLM providers and AI Agents,
// controlplane-resources-skills for the Skills of an environment's library, and
// controlplane-resources-qualitygates for Quality Gates, which a Control Plane serves only on
// PostgreSQL with Quality Gates turned on (capabilities.CapabilityControlPlaneResources and the
// three beside it). The kinds are registered
// in the order they reference each other, MCP servers and Skills before the AI Agents that link
// them, so a first sync needs fewer retries. A resource naming one the Control Plane does not have
// yet is retried with backoff, not refused, as what it names may be synced next. A
// kind whose CRD is not installed, that the runner may not list and watch in every namespace it
// watches (cluster-wide with GITOPS_NAMESPACES=*), or
// whose access the runner may not check (a cluster that forbids SelfSubjectAccessReviews) is
// skipped with a warning: a controller whose cache cannot sync would stop the manager, and the
// runner with it. The Helm charts install the CRDs (testkube-crds) and grant the read access (the
// runner chart's watcher role when gitops.enabled and gitops.controlPlaneResources.enabled, and
// the testkube-api chart's controlplaneresources role when next.gitops.syncControlPlaneResources).
//
// A Skill, or an AI Agent's own Skill, may read its SKILL.md from a ConfigMap in its own namespace
// (skillFrom.configMapKeyRef). The runner reads it straight from the API server and sends
// the Skill as if written inline (declarative.ResolveSkillSources), since the Control Plane cannot
// read the cluster. A missing ConfigMap or key is retried; a SKILL.md that does not fit, such as
// one naming another Skill, is not, until it changes. When the runner may list and watch ConfigMaps
// (both charts grant it), it watches their metadata, and a changed ConfigMap syncs the resources
// reading it again; otherwise a changed SKILL.md is synced with its resource's next change.
//
// While a GitOps runner owns a Control Plane resource, it is read-only everywhere else in the
// Control Plane (the dashboard, the MCP tools, and testkube apply and delete), so it cannot drift
// from Git. For an AI Agent that includes its roles, resource groups and own Skills. A synced AI Agent is never private: the
// Control Plane refuses one that is. Deleting the custom resource deletes it in the Control Plane,
// unless another runner owns it: that delete is an ownership conflict, and the resource is left as
// it is.
//
// # Resource ownership contract
//
// A synced resource in the Control Plane is exclusively owned by one GitOps agent, so that agents
// syncing from different namespaces cannot silently overwrite each other's resources. The
// contract spans four layers, and a change to one usually needs a matching change in the others:
//
//  1. Schema: Syncable.gitOpsOwner in api/v1/testkube.yaml, a GitOpsOwner holding the
//     authoritative agentId, the namespace the agent synced the resource from, and a
//     display-only agentName that may be stale after a rename. The owner key is the pair
//     (agentId, namespace); the namespace is empty for resources synced before it was recorded.
//     Run `make generate-openapi` after editing.
//  2. Wire: the Control Plane rejects a sync from a non-owning agent with the gRPC status
//     codes.FailedPrecondition. That code is reserved for ownership conflicts on the sync API; do
//     not reuse it there for other validation failures, or agents will misreport the cause. A
//     request names its Environment with the environment-id header (see Namespaces and
//     Environments for when the agent sends it): without it the Control Plane uses the
//     Environment of the agent token, and an Environment the agent may not use is refused with
//     codes.PermissionDenied (ErrEnvironmentForbidden on the agent, see step 3).
//  3. Agent translation: translateError in grpc/errors.go maps FailedPrecondition onto the
//     ErrOwnershipConflict sentinel in errors.go, keeping the original status in the error chain
//     because its message names the current owner, and PermissionDenied onto
//     ErrEnvironmentForbidden. Callers match on the sentinel so that no layer above the client
//     depends on gRPC.
//  4. Reconciliation: terminalOnRejection in controller/errors.go wraps a rejection (an ownership
//     conflict, an invalid resource, a forbidden Environment or a name collision, see
//     syncagent.IsRejection) in reconcile.TerminalError so controller-runtime stops requeueing
//     something no retry can fix, while every other error stays retryable with backoff. Rejections
//     are deliberately not logged there: controller-runtime already logs whatever a reconciler
//     returns, along with the kind and name of the resource.
//
// skipRejectedResource in cmd/api-server/superagentmigration.go applies the same rule outside the
// reconcilers, during SuperAgent migration. That migration retries sync failures forever by
// design, so a rejection has to break the loop or a single unowned or invalid resource wedges the
// migration indefinitely.
//
// # Namespaces and Environments
//
// GITOPS_NAMESPACES lists the namespaces the controller manager watches, comma separated. An
// entry is ns, ns=<envId> (sync ns into that Environment) or * (every namespace); empty means
// TESTKUBE_NAMESPACE. config.ParseGitOpsNamespaces parses it. The testkube-runner chart renders it
// from gitops.namespaces (a list, or a map of namespace to Environment id) and
// gitops.watchAllNamespaces, and sets GITOPS_EXECUTE_IN_SOURCE_NAMESPACE=true with it.
//
// A namespace without an envId syncs into the Environment the Control Plane reports for the agent
// token (ProContext.TokenEnvID), whatever TESTKUBE_PRO_ENV_ID says. With GitOps sync on, the agent
// exits at startup when an envId is not an Environment of the agent. Without the
// sync-multi-namespace capability it also exits when a namespace maps to an Environment other than
// the one of the agent token, and for any namespace other than TESTKUBE_NAMESPACE, so for several
// namespaces or *: such a Control Plane reads neither the environment-id header nor the namespace
// of a request, and deletes in the agent namespace while an update takes the namespace of its
// payload, so its ownership check could refuse the delete of a resource synced from another
// namespace (config.ValidateGitOpsNamespaces). TESTKUBE_NAMESPACE alone in the token Environment
// passes without the capability.
//
// The sync API carries the namespace explicitly: each *Id message of DeleteRequest and the
// UpdateOrCreateRequest have an optional namespace field, and the sync controllers set it on every
// update and delete. When it is empty the Control Plane falls back to the agent's default
// namespace for a delete, and to the namespace inside the payload for an update. The Control Plane
// advertises that it reads these fields and the environment-id header with the
// sync-multi-namespace capability (capabilities.CapabilityMultiNamespaceSync), which the agent
// exposes as ProContext.MultiNamespaceSyncSupportedInControlPlane. Without it an agent syncs one
// namespace per Environment.
//
// The owner key is the pair (agentId, namespace), so one agent that watches several namespaces
// owns the resources of each namespace separately, and the Control Plane refuses the same agent
// from another namespace even with gitOpsOwnership off. An owner recorded before the namespace was
// (an empty namespace) matches any namespace of its agent, and its next sync records the
// namespace. A resource that a per-namespace agent synced keeps that agent as owner while
// gitOpsOwnership is on, until its testkube.io/gitops-owner annotation names the agent that now
// watches its namespace; with the setting off, that agent takes it over on its next sync.
//
// The manager runs with leader election unless LEADER_ELECTION_DISABLED is set, so one replica
// syncs; the lease is testkube-controllers-<APIServerFullname> in TESTKUBE_NAMESPACE.
// GITOPS_EXECUTE_IN_SOURCE_NAMESPACE makes a synced workflow run in its metadata.namespace when
// execution.additionalNamespaces (TESTKUBE_EXECUTION_NAMESPACES) allows it, see
// pkg/testworkflows/executionworker/kubernetesworker/doc.go.
//
// The six syncable kinds, the Control Plane resources (Boards, the AI kinds and Quality Gates)
// and the ConfigMaps Skills are read from are watched in every namespace of GITOPS_NAMESPACES.
// The manager caches TestWorkflowExecution objects only in TESTKUBE_NAMESPACE, and lists that
// kind only with
// ENABLE_K8S_CONTROLLERS, because it resolves the kind when it is created and a GitOps-only agent
// may lack its CRD.
//
// The agent needs get, list and watch on the six syncable kinds in every namespace it watches
// (testworkflows, testworkflowtemplates and workflowtriggers in testworkflows.testkube.io,
// testtriggers in tests.testkube.io, and webhooks and webhooktemplates in executor.testkube.io),
// and with * across the cluster, through a ClusterRole. Without it an informer cannot sync its
// cache, and the manager, and with it the agent, stops. Listing a namespace in
// additionalNamespaces of the testkube-api chart is not enough: the Role it renders there covers
// only the trigger watchers' built-in kinds. Add the six kinds with rbac.extraWatchedResources,
// which that Role includes, or grant them with a Role or ClusterRole of your own. A Control Plane
// resource kind, and the ConfigMap watch of the Skill sync, needs the same in every watched
// namespace too; the agent checks that at startup and skips the kind, or the watch, with a warning
// rather than stopping.
//
// A store call takes a Target (target.go): the namespace of the resource and the Environment that
// config.GitOpsNamespaces.EnvironmentID maps it to, empty for the Environment of the agent token
// (ProContext.TokenEnvID). The grpc client puts the namespace on every update and delete. With
// sync-multi-namespace it sends the environment-id header on every call, the token Environment
// included (Client.SendTokenEnvironment), because the Control Plane refuses a call without it from
// an agent of several Environments as ambiguous. Without the capability it sends the header only
// for another Environment, which the start-up check then refuses, because such a Control Plane
// refuses the header. It adds the label SourceNamespaceLabel (testkube.io/source-namespace) to a
// copy of each resource it sends, so the Kubernetes object in the cache stays unchanged. A name is
// unique within an Environment across every namespace that syncs into it: the Control Plane keys a
// resource by its name in an Environment, so
// the controller package refuses a second resource with the same name from another namespace of
// the same Environment (ErrNameCollision); the controller package documents the rule. Control
// Plane resources follow it per kind, as their ControlPlaneResource and ControlPlaneResourceId
// messages are keyed by kind and name, and carry the namespace like the other kinds. A Board
// belongs to the Organization, so Boards of one name collide across every watched namespace,
// whatever Environment each syncs into.
//
// The Control Plane side lives in testkube-cloud-api: it persists the owner on the six syncable
// tables and enforces it in internal/sync/ownership.go, on every Upsert and Delete path.
// Enforcement between agents is opt-in per organization (the gitOpsOwnership setting): with it
// off another agent takes a resource over, and only the same agent from another namespace sees a
// conflict. Ownership is transferred from Git by setting the testkube.io/gitops-owner annotation
// on the Kubernetes resource to the new owner's agent ID; it moves a resource between agents, not
// between namespaces of one agent. The agent sends the annotation with the resource, and the
// Control Plane reads it, so the agent needs no code for it. The agent name is display-only and
// never authorizes anything.
//
// The same rules are in testkube-cloud-api's internal/sync/doc.go, and a change to a rule here is
// a change there. It reads the namespace fields in its internal/sync/grpc, and the environment-id
// header, which the Control Plane checks against the Environments of the agent, in its gRPC
// authentication (internal/auth/grpc).
package sync
