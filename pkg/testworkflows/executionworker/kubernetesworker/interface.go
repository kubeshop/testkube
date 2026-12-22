package kubernetesworker

import (
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/controller"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
)

type NamespaceConfig struct {
	DefaultServiceAccountName string
	// AllowedServiceAccountNames lists the service accounts, besides DefaultServiceAccountName, that a workflow may
	// set in spec.pod.serviceAccountName in this namespace. "*" allows any.
	AllowedServiceAccountNames []string
}

type ClusterConfig struct {
	Id                 string
	DefaultNamespace   string
	DefaultRegistry    string
	InsecureRegistries []string
	Namespaces         map[string]NamespaceConfig
}

type ImageInspectorConfig struct {
	CacheEnabled bool
	CacheKey     string
	CacheTTL     time.Duration
}

type Config struct {
	Cluster                   ClusterConfig
	ImageInspector            ImageInspectorConfig
	Connection                testworkflowconfig.WorkerConnectionConfig
	FeatureFlags              map[string]string
	RunnerId                  string
	CommonEnvVariables        []corev1.EnvVar
	LogAbortedDetails         bool
	AllowLowSecurityFields    bool
	AllowPrivilegedContainers bool
	AllowHostPathVolumes      bool
	// AllowStepServiceAccountToken mounts the service account token in every pod, also when no step needs it.
	AllowStepServiceAccountToken bool
	// APIServerAudiences are the token audiences that the Kubernetes API server accepts. Empty means unknown.
	APIServerAudiences []string
	// AgentServiceAccountName is the service account of the agent, in AgentNamespace. "*" does not cover it.
	AgentServiceAccountName string
	// SkipSecretsCleanup leaves the Secrets alone when an execution is cleaned up. The toolkit sets it, because the
	// pods it starts get no Secrets and the execution service account may not delete Secrets.
	SkipSecretsCleanup                       bool
	WorkflowLogsInsecureSkipTLSVerifyBackend bool
	TLSRetry                                 controller.TLSRetryConfig
	DisableResourceMetrics                   bool
	EmptyDirSizeLimit                        string
	DefaultImagePullPolicy                   string
	DefaultRunnerResources                   testworkflowconfig.ContainerResourceConfig
	// ExecuteInSourceNamespace lets metadata.namespace of the workflow pick the execution namespace
	// when spec.job.namespace is unset and Cluster.Namespaces holds that namespace.
	ExecuteInSourceNamespace bool
	// AgentNamespace is the namespace of the agent API Service.
	AgentNamespace string
	// CrossNamespaceLocalApiUrl replaces Connection.LocalApiUrl for an execution outside AgentNamespace.
	// An execution in AgentNamespace keeps the short Service name, which an older toolkit can read.
	CrossNamespaceLocalApiUrl string
}
