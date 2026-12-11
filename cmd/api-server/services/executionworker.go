package services

import (
	"bufio"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/kubeshop/testkube/cmd/api-server/commons"
	"github.com/kubeshop/testkube/internal/config"
	"github.com/kubeshop/testkube/pkg/log"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/controller"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/executionworkertypes"
	"github.com/kubeshop/testkube/pkg/testworkflows/executionworker/kubernetesworker"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowprocessor"
)

func CreateExecutionWorker(
	clientSet kubernetes.Interface,
	cfg *config.Config,
	clusterId string,
	runnerId string,
	serviceAccountNames map[string]string,
	processor testworkflowprocessor.Processor,
	featureFlags map[string]string,
	commonEnvVariables []corev1.EnvVar,
	logAbortedDetails bool,
	defaultNamespace string,
) executionworkertypes.Worker {
	namespacesConfig := map[string]kubernetesworker.NamespaceConfig{}
	for n, s := range serviceAccountNames {
		namespacesConfig[n] = kubernetesworker.NamespaceConfig{DefaultServiceAccountName: s}
	}
	insecureRegistries := commons.TrimAndFilterRegistries(cfg.InsecureRegistries)
	pinnedCAs, rootCAs := executionCAs(cfg)
	return executionworker.NewKubernetes(clientSet, processor, kubernetesworker.Config{
		Cluster: kubernetesworker.ClusterConfig{
			Id:                 clusterId,
			DefaultNamespace:   defaultNamespace,
			DefaultRegistry:    cfg.TestkubeRegistry,
			InsecureRegistries: insecureRegistries,
			Namespaces:         namespacesConfig,
		},
		ImageInspector: kubernetesworker.ImageInspectorConfig{
			CacheEnabled: cfg.EnableImageDataPersistentCache,
			CacheKey:     cfg.ImageDataPersistentCacheKey,
			CacheTTL:     cfg.TestkubeImageCredentialsCacheTTL,
		},
		Connection: testworkflowconfig.WorkerConnectionConfig{
			Url:         cfg.TestkubeProURL,
			AgentID:     cfg.TestkubeProAgentID,
			ApiKey:      cfg.TestkubeProAPIKey, // TODO: Build hash with the runner's API Key?
			SkipVerify:  cfg.TestkubeProSkipVerify,
			TlsInsecure: cfg.TestkubeProTLSInsecure,
			PinnedCAs:   pinnedCAs,
			RootCAs:     rootCAs,

			// TODO: Prepare ControlPlane interface for OSS, so we may unify the communication
			LocalApiUrl: fmt.Sprintf("http://%s:%d", cfg.APIServerFullname, cfg.APIServerPort),
		},
		FeatureFlags:                             featureFlags,
		RunnerId:                                 runnerId,
		CommonEnvVariables:                       commonEnvVariables,
		LogAbortedDetails:                        logAbortedDetails,
		AllowLowSecurityFields:                   cfg.AllowLowSecurityFields,
		WorkflowLogsInsecureSkipTLSVerifyBackend: cfg.WorkflowLogsInsecureSkipTLSVerifyBackend,
		TLSRetry: controller.TLSRetryConfig{
			MaxAttempts:  cfg.WorkflowLogsTLSRetryMaxAttempts,
			InitialDelay: cfg.WorkflowLogsTLSRetryInitialDelay,
			MaxDelay:     cfg.WorkflowLogsTLSRetryMaxDelay,
		},
		// Automatically disable resource metrics collection in standalone mode (no API key and no agent registration token configured),
		// as the gRPC control plane connection from execution pods may not be available.
		DisableResourceMetrics:   cfg.TestkubeProAPIKey == "" && cfg.TestkubeProAgentRegToken == "",
		EmptyDirSizeLimit:        cfg.TestkubeEmptyDirSizeLimit,
		DefaultImagePullPolicy:   cfg.TestkubeDefaultImagePullPolicy,
		ExecuteInSourceNamespace: cfg.GitOpsExecuteInSourceNamespace,
		AgentNamespace:           cfg.TestkubeNamespace,
		// An absolute name, so that no Service in the execution namespace can shadow the agent Service.
		CrossNamespaceLocalApiUrl: fmt.Sprintf("http://%s.%s.svc.%s.:%d", cfg.APIServerFullname, cfg.TestkubeNamespace, clusterDomain(cfg.TestkubeNamespace), cfg.APIServerPort),
		DefaultRunnerResources: testworkflowconfig.ContainerResourceConfig{
			Requests: testworkflowconfig.ContainerResources{
				CPU:    cfg.TestkubeDefaultRunnerCPURequest,
				Memory: cfg.TestkubeDefaultRunnerMemRequest,
			},
			Limits: testworkflowconfig.ContainerResources{
				CPU:    cfg.TestkubeDefaultRunnerCPULimit,
				Memory: cfg.TestkubeDefaultRunnerMemLimit,
			},
		},
	})
}

// maxRootCAsSize limits the CA certificates that the runner sends to the execution pods.
// They go in a pod annotation, and Kubernetes limits the size of all annotations together.
const maxRootCAsSize = 32 * 1024

// executionCAs returns the custom CA certificates that the runner trusts for the control plane,
// so that the execution pod can verify the same certificate.
func executionCAs(cfg *config.Config) (pinned, roots string) {
	if cfg.TestkubeProTLSInsecure || cfg.TestkubeProSkipVerify {
		return "", ""
	}
	pinned, roots, err := controlPlaneCAs(cfg.TestkubeProCAFile, os.Getenv("SSL_CERT_DIR")) //nolint:staticcheck // the runner still reads the deprecated CA file
	if err != nil {
		log.DefaultLogger.Warnw("execution pods do not get the custom CA certificates of the runner", "error", err)
		return "", ""
	}
	return pinned, roots
}

// controlPlaneCAs reads the CA certificates that the runner uses for the control plane.
// With a caFile, the runner trusts only that file, so its certificates are pinned and the
// directories are not read. Otherwise the runner adds the files in certDirs to the system roots.
// The certDirs list has the format of SSL_CERT_DIR.
func controlPlaneCAs(caFile, certDirs string) (pinned, roots string, err error) {
	if caFile != "" {
		pinned, err = readPEMCertificates([]string{caFile})
		return pinned, "", err
	}
	var files []string
	for _, dir := range filepath.SplitList(certDirs) {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", "", fmt.Errorf("read CA directory %s: %w", dir, err)
		}
		for _, entry := range entries {
			files = append(files, filepath.Join(dir, entry.Name()))
		}
	}
	roots, err = readPEMCertificates(files)
	return "", roots, err
}

// readPEMCertificates returns the PEM certificates of the files and ignores other PEM blocks.
func readPEMCertificates(files []string) (string, error) {
	var out []byte
	for _, file := range files {
		info, err := os.Stat(file)
		if err != nil {
			return "", fmt.Errorf("read CA file %s: %w", file, err)
		}
		// A Secret volume has a directory of the data next to the files.
		if info.IsDir() {
			continue
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("read CA file %s: %w", file, err)
		}
		for block, rest := pem.Decode(data); block != nil; block, rest = pem.Decode(rest) {
			if block.Type == "CERTIFICATE" {
				out = append(out, pem.EncodeToMemory(block)...)
			}
		}
		if len(out) > maxRootCAsSize {
			return "", fmt.Errorf("the CA certificates are larger than %d bytes", maxRootCAsSize)
		}
	}
	return string(out), nil
}

const (
	resolvConfPath       = "/etc/resolv.conf"
	defaultClusterDomain = "cluster.local"
)

// clusterDomain reads the cluster domain from the DNS search list of the agent pod.
func clusterDomain(namespace string) string {
	f, err := os.Open(resolvConfPath)
	if err != nil {
		return defaultClusterDomain
	}
	defer f.Close()
	return clusterDomainFromResolvConf(f, namespace)
}

// clusterDomainFromResolvConf finds the search domain <namespace>.svc.<domain> and returns <domain>.
func clusterDomainFromResolvConf(r io.Reader, namespace string) string {
	prefix := namespace + ".svc."
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 || fields[0] != "search" {
			continue
		}
		for _, domain := range fields[1:] {
			if rest, ok := strings.CutPrefix(strings.TrimSuffix(domain, "."), prefix); ok && rest != "" {
				return rest
			}
		}
	}
	return defaultClusterDomain
}
