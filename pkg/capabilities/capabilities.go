package capabilities

import "github.com/kubeshop/testkube/pkg/cloud"

type Capability string

const CapabilityJUnitReports Capability = "junit-reports"

// Deprecated: NewArchitecture is always enabled since November 2025.
// This is kept for backwards compatibility with older agents.
// Feel free to permanently delete this after 2026Q1.
const CapabilityNewArchitecture Capability = "exec"
const CapabilityCloudStorage Capability = "tw-storage"

// CapabilityArtifactRead is whether the control plane can grant read access to the
// artifacts of another execution, which is what read_artifact() and the `fetch`
// instruction of the `execute` step rely on.
const CapabilityArtifactRead Capability = "tw-artifact-read"

// CapabilityDependencyCache is whether the control plane can store and serve the
// dependency cache a step's `cache` block asks for.
//
// A control plane without it makes every restore a miss and every save a no-op, rather
// than failing the step: a cache is an optimization, so a workflow that ran before the
// capability existed has to keep running after.
const CapabilityDependencyCache Capability = "tw-cache"

// CapabilityDependencyCacheZstd is whether the control plane can store and serve a
// dependency cache that is compressed with zstd. Without it, the agent stores gzip.
const CapabilityDependencyCacheZstd Capability = "tw-cache-zstd"

// CapabilityAgentStep is whether the control plane can run a turn of an AI Agent for the
// `agent` step of a Test Workflow.
const CapabilityAgentStep Capability = "tw-agent-step"

// CapabilityAgentStepOutputs is whether the control plane gives the AI Agent of an `agent` step
// a tool that takes the outputs that the step declares. Without it the step asks for the outputs
// as a block in the answer.
const CapabilityAgentStepOutputs Capability = "tw-agent-step-outputs"

// CapabilityAgentStepSettings is whether the control plane applies the model, the reasoning
// effort and the tool approvals that an `agent` step sets. Without it the step refuses these
// settings, because the turn would run with the settings of the AI Agent and give no error.
const CapabilityAgentStepSettings Capability = "tw-agent-step-settings"

// CapabilitySourceOfTruth is whether the control plane is ready to act as source of truth.
// When this capability is present, newer versions of the agent MUST migrate which entails
// pushing data to the control plane and handing over control to let the control plane be the new source of truth.
const CapabilitySourceOfTruth Capability = "source-of-truth"

// CapabilityControlPlaneResources is whether the control plane accepts Control Plane resources,
// such as Insights boards, through the SyncService (its control_plane_resource arm). A GitOps
// runner syncs those custom resources only when the control plane advertises it, so an older
// control plane never receives an arm it cannot handle.
const CapabilityControlPlaneResources Capability = "controlplane-resources"

// CapabilityControlPlaneResourcesAI is whether the control plane takes the AI kinds (AI Agents,
// MCP servers and LLM providers) through the control_plane_resource arm. It is advertised apart
// from CapabilityControlPlaneResources because a control plane serves those kinds only with AI
// features on PostgreSQL, and one that predates their sync refuses them.
const CapabilityControlPlaneResourcesAI Capability = "controlplane-resources-ai"

// CapabilityControlPlaneResourcesSkills is whether the control plane takes the Skills of an
// environment's library (the Skill kind) through the control_plane_resource arm. It is advertised
// apart from CapabilityControlPlaneResourcesAI because a control plane that takes the other AI
// kinds may predate the Skill kind, and would refuse it.
const CapabilityControlPlaneResourcesSkills Capability = "controlplane-resources-skills"

// CapabilityControlPlaneResourcesQualityGates is whether the control plane takes Quality Gates
// (the QualityGate kind) through the control_plane_resource arm. A control plane serves Quality
// Gates only on PostgreSQL with them turned on, and one that predates their sync refuses them.
const CapabilityControlPlaneResourcesQualityGates Capability = "controlplane-resources-qualitygates"

// CapabilityMultiNamespaceSync is whether the control plane reads the namespace fields of the
// sync API and the environment-id header, and keys GitOps ownership by (agentId, namespace).
// Without it an agent must sync one namespace per Environment.
const CapabilityMultiNamespaceSync Capability = "sync-multi-namespace"

func Enabled(capabilities []*cloud.Capability, capability Capability) bool {
	for _, c := range capabilities {
		if c == nil {
			continue
		}
		if c.Name == string(capability) {
			return c.Enabled
		}
	}
	return false
}
