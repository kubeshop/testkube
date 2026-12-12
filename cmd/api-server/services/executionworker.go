package services

import (
	"bufio"
	"encoding/pem"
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
	pinnedCAs, rootCAs, caError := executionCAs(cfg)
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
			CAError:     caError,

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
func executionCAs(cfg *config.Config) (pinned, roots, caError string) {
	if cfg.TestkubeProTLSInsecure || cfg.TestkubeProSkipVerify {
		return "", "", ""
	}
	return controlPlaneCAs(cfg.TestkubeProCAFile, os.Getenv("SSL_CERT_DIR")) //nolint:staticcheck // the runner still reads the deprecated CA file
}

// controlPlaneCAs reads the CA certificates that the runner uses for the control plane.
// With a caFile, the runner trusts only that file, so its certificates are pinned and the
// directories are not read. Otherwise the runner adds the files in certDirs to the system roots.
// The certDirs list has the format of SSL_CERT_DIR.
// A caError tells the execution pod to refuse the connection, because the runner cannot send its pin.
func controlPlaneCAs(caFile, certDirs string) (pinned, roots, caError string) {
	if caFile != "" {
		pin, err := pinnedCAs(caFile)
		if err != nil {
			// Without the pin the pod trusts more CAs than the runner, so it must not connect.
			log.DefaultLogger.Errorw("execution pods cannot connect to the control plane without the pinned CA certificates of the runner", "error", err)
			return "", "", err.Error()
		}
		return pin, "", ""
	}
	dirRoots, err := directoryCAs(certDirs)
	if err != nil {
		// Without these CAs the pod trusts fewer CAs than the runner, so it can still connect safely.
		log.DefaultLogger.Warnw("execution pods do not get the custom CA certificates of the runner", "error", err)
		return "", "", ""
	}
	return "", dirRoots, ""
}

// pinnedCAs returns the certificates of the CA file.
func pinnedCAs(caFile string) (string, error) {
	data, err := os.ReadFile(caFile)
	if err != nil {
		return "", fmt.Errorf("read the CA file %s: %w", caFile, err)
	}
	certs := pemCertificates{}
	certs.add(data)
	if len(certs.out) == 0 {
		return "", fmt.Errorf("the CA file %s has no PEM certificate", caFile)
	}
	if len(certs.out) > maxRootCAsSize {
		return "", fmt.Errorf("the certificates of the CA file %s are larger than %d bytes", caFile, maxRootCAsSize)
	}
	return string(certs.out), nil
}

// directoryCAs returns the certificates of the files in certDirs.
// It skips a directory or a file that it cannot read, as Go does when it loads SSL_CERT_DIR.
func directoryCAs(certDirs string) (string, error) {
	certs := pemCertificates{}
	for _, dir := range filepath.SplitList(certDirs) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			// A Secret volume has directories next to the files, and ReadFile fails for them.
			data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				continue
			}
			certs.add(data)
		}
	}
	if len(certs.out) > maxRootCAsSize {
		return "", fmt.Errorf("the CA certificates are larger than %d bytes", maxRootCAsSize)
	}
	return string(certs.out), nil
}

// pemCertificates collects the PEM certificates of files once each and ignores other PEM blocks.
type pemCertificates struct {
	seen map[string]struct{}
	out  []byte
}

func (c *pemCertificates) add(data []byte) {
	for block, rest := pem.Decode(data); block != nil; block, rest = pem.Decode(rest) {
		if block.Type != "CERTIFICATE" {
			continue
		}
		if _, ok := c.seen[string(block.Bytes)]; ok {
			continue
		}
		if c.seen == nil {
			c.seen = map[string]struct{}{}
		}
		c.seen[string(block.Bytes)] = struct{}{}
		c.out = append(c.out, pem.EncodeToMemory(block)...)
	}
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
