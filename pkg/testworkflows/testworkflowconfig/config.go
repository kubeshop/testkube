package testworkflowconfig

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"time"

	"go.uber.org/zap"
	"golang.org/x/crypto/x509roots/fallback/bundle"
	"google.golang.org/grpc"

	corev1 "k8s.io/api/core/v1"

	testworkflowsv1 "github.com/kubeshop/testkube/api/testworkflows/v1"
	agentclient "github.com/kubeshop/testkube/pkg/agent/client"
	"github.com/kubeshop/testkube/pkg/api/v1/testkube"
)

const (
	FeatureFlagCloudStorage = "tw-storage"
)

type InternalConfig struct {
	Execution    ExecutionConfig    `json:"e,omitempty"`
	Workflow     WorkflowConfig     `json:"w,omitempty"`
	Resource     ResourceConfig     `json:"r,omitempty"`
	ControlPlane ControlPlaneConfig `json:"c,omitempty"`
	Worker       WorkerConfig       `json:"W,omitempty"`
}

type ExecutionConfig struct {
	Id               string                               `json:"i,omitempty"`
	GroupId          string                               `json:"g,omitempty"`
	Name             string                               `json:"n,omitempty"`
	Number           int32                                `json:"N,omitempty"`
	ScheduledAt      time.Time                            `json:"s,omitempty"`
	DisableWebhooks  bool                                 `json:"D,omitempty"`
	Tags             map[string]string                    `json:"t,omitempty"`
	Debug            bool                                 `json:"d,omitempty"`
	OrganizationId   string                               `json:"o,omitempty"`
	OrganizationSlug string                               `json:"O,omitempty"`
	EnvironmentId    string                               `json:"e,omitempty"`
	EnvironmentSlug  string                               `json:"E,omitempty"`
	ParentIds        string                               `json:"p,omitempty"`
	PvcNames         map[string]string                    `json:"c,omitempty"`
	GlobalEnv        []testworkflowsv1.EnvVar             `json:"G,omitempty"`
	SecretMountPaths map[string][]string                  `json:"S,omitempty"`
	RunningContext   *testkube.TestWorkflowRunningContext `json:"R,omitempty"`
	Lineage          *LineageConfig                       `json:"L,omitempty"`
}

// LineageConfig is the pod's copy of where this execution sits in its chain.
//
// Recorded on every execution, not only reruns: an original run carries its own
// id as RootId at Attempt 1 and an empty BaseId. It is what makes the reserved
// execution("rerun") reference resolve inside the pod, which an empty BaseId
// correctly refuses to do.
type LineageConfig struct {
	// BaseId is the execution this one is a rerun of; empty for an original run.
	BaseId string `json:"i,omitempty"`
	// RootId is the first execution in the chain; its own id for an original run.
	RootId string `json:"r,omitempty"`
	// Attempt is 1 for an original run, one more than the base for a rerun.
	Attempt int32 `json:"a,omitempty"`
}

type WorkflowConfig struct {
	Name   string            `json:"w,omitempty"`
	Labels map[string]string `json:"l,omitempty"`
}

type ControlPlaneConfig struct {
	DashboardUrl   string `json:"D,omitempty"` // TODO: Should be in different place?
	CDEventsTarget string `json:"c,omitempty"` // TODO: Should it be used by execution directly?
}

type ResourceConfig struct {
	Id       string `json:"i,omitempty"`
	RootId   string `json:"r,omitempty"`
	FsPrefix string `json:"f,omitempty"`
}

type SignatureConfig struct {
	Signature
	Children []Signature `json:"children,omitempty"`
}

type Signature struct {
	Ref      string `json:"ref,omitempty"`
	Name     string `json:"name,omitempty"`
	Category string `json:"category,omitempty"`
}

type ContainerResourceConfig struct {
	Requests ContainerResources `json:"r,omitempty"`
	Limits   ContainerResources `json:"l,omitempty"`
}

type ContainerResources struct {
	Memory string `json:"m,omitempty"`
	CPU    string `json:"c,omitempty"`
}

type WorkerConfig struct {
	Namespace             string   `json:"n,omitempty"`
	DefaultRegistry       string   `json:"R,omitempty"` // TODO: think if that shouldn't be Control Plane setup
	InsecureRegistries    []string `json:"x,omitempty"`
	DefaultServiceAccount string   `json:"s,omitempty"`
	ClusterID             string   `json:"c,omitempty"`
	RunnerID              string   `json:"r,omitempty"`

	InitImage                         string        `json:"i,omitempty"`
	ToolkitImage                      string        `json:"t,omitempty"`
	ImageInspectorPersistenceEnabled  bool          `json:"p,omitempty"`
	ImageInspectorPersistenceCacheKey string        `json:"P,omitempty"`
	ImageInspectorPersistenceCacheTTL time.Duration `json:"T,omitempty"`

	Connection             WorkerConnectionConfig `json:"C,omitempty"`
	FeatureFlags           map[string]string      `json:"f,omitempty"`
	CommonEnvVariables     []corev1.EnvVar        `json:"e,omitempty"`
	AllowLowSecurityFields bool                   `json:"a,omitempty"`
	DisableResourceMetrics bool                   `json:"m,omitempty"`
	EmptyDirSizeLimit      string                 `json:"z,omitempty"`

	DefaultImagePullPolicy string                  `json:"Y,omitempty"`
	DefaultRunnerResources ContainerResourceConfig `json:"D,omitempty"`

	// Zero values keep the built-in TLS log retry defaults of the execution worker controller.
	LogsTLSRetryMaxAttempts  int           `json:"l,omitempty"`
	LogsTLSRetryInitialDelay time.Duration `json:"L,omitempty"`
	LogsTLSRetryMaxDelay     time.Duration `json:"M,omitempty"`
}

type WorkerConnectionConfig struct {
	Url         string `json:"C,omitempty"`
	ApiKey      string `json:"a,omitempty"`
	AgentID     string `json:"I,omitempty"`
	SkipVerify  bool   `json:"v,omitempty"`
	TlsInsecure bool   `json:"i,omitempty"`
	// The execution pod does not mount the CA files of the runner, so the runner sends their PEM content.
	// PinnedCAs are the only CAs that the runner trusts for the control plane.
	// RootCAs are CAs that the runner trusts in addition to the system roots.
	PinnedCAs string `json:"cp,omitempty"`
	RootCAs   string `json:"ca,omitempty"`
	// The runner sets CAError when it pins a CA file that it cannot send. The pod then refuses to
	// connect, because without the pin it trusts more CAs than the runner.
	CAError string `json:"ce,omitempty"`

	LocalApiUrl string `json:"A,omitempty"` // TODO: Avoid using internal API with Control Plane
}

// Dial connects to the control plane with the TLS settings of TLSConfig and the system roots of
// the pod.
func (c WorkerConnectionConfig) Dial(ctx context.Context, logger *zap.SugaredLogger) (*grpc.ClientConn, error) {
	systemRoots, err := x509.SystemCertPool()
	if err != nil {
		return nil, fmt.Errorf("failed to load the system CA certificates: %w", err)
	}
	tlsConfig, err := c.TLSConfig(systemRoots)
	if err != nil {
		return nil, err
	}
	return agentclient.NewGRPCConnectionWithTLSConfig(ctx, tlsConfig, c.Url, logger)
}

// TLSConfig returns the TLS settings for the connection from an execution pod to the control plane.
// They are the same settings that the runner uses, so the pod verifies the certificate
// unless the runner skips the verification. A nil result means a connection without TLS.
func (c WorkerConnectionConfig) TLSConfig(systemRoots *x509.CertPool) (*tls.Config, error) {
	if c.CAError != "" {
		return nil, fmt.Errorf("the runner cannot send its pinned CA certificates: %s", c.CAError)
	}
	if c.TlsInsecure {
		return nil, nil
	}
	if c.SkipVerify {
		return &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}, nil //nolint:gosec // only when the runner skips the verification
	}
	if c.PinnedCAs != "" {
		// The runner trusts only its CA file, so the system roots must not widen that trust.
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM([]byte(c.PinnedCAs)) {
			return nil, errors.New("the pinned CA certificates of the runner contain no valid PEM certificate")
		}
		return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}, nil
	}
	roots := x509.NewCertPool()
	if systemRoots != nil {
		roots = systemRoots.Clone()
	}
	// The pod runs in the image of a step, so its system roots can be a different set from the roots of
	// the runner, for example when the step sets SSL_CERT_FILE. The fallback roots are the public roots
	// that the runner image has, so a public certificate verifies in every step image.
	addFallbackRoots(roots)
	if c.RootCAs != "" && !roots.AppendCertsFromPEM([]byte(c.RootCAs)) {
		return nil, errors.New("the CA certificates of the runner contain no valid PEM certificate")
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}, nil
}

func addFallbackRoots(pool *x509.CertPool) {
	for root := range bundle.Roots() {
		cert, err := x509.ParseCertificate(root.Certificate)
		if err != nil {
			continue
		}
		if root.Constraint == nil {
			pool.AddCert(cert)
		} else {
			pool.AddCertWithConstraint(cert, root.Constraint)
		}
	}
}
