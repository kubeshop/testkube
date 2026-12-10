package env

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kubeshop/testkube/pkg/testworkflows/testworkflowconfig"
)

func TestProxyTarget(t *testing.T) {
	tests := []struct {
		name          string
		host          string
		wantService   string
		wantNamespace string
	}{
		{name: "keeps the execution namespace for a short name", host: "testkube-api-server", wantService: "testkube-api-server", wantNamespace: "exec"},
		{name: "reads the namespace of a name with a namespace", host: "testkube-api-server.agent", wantService: "testkube-api-server", wantNamespace: "agent"},
		{name: "reads the namespace of an absolute name", host: "testkube-api-server.agent.svc.cluster.local.", wantService: "testkube-api-server", wantNamespace: "agent"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service, namespace := proxyTarget(tt.host, "exec")
			assert.Equal(t, tt.wantService, service)
			assert.Equal(t, tt.wantNamespace, namespace)
		})
	}
}

func TestControlPlaneTLSConfig(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	t.Cleanup(server.Close)
	serverCAPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	trustedRoots := x509.NewCertPool()
	trustedRoots.AddCert(server.Certificate())

	tests := []struct {
		name             string
		conn             testworkflowconfig.WorkerConnectionConfig
		systemRoots      *x509.CertPool
		wantNoTLS        bool
		wantConfigErr    string
		wantUnknownCAErr bool
	}{
		{name: "uses no TLS when the runner uses no TLS", conn: testworkflowconfig.WorkerConnectionConfig{TlsInsecure: true, SkipVerify: true}, systemRoots: x509.NewCertPool(), wantNoTLS: true},
		{name: "accepts an unknown certificate when the runner skips the verification", conn: testworkflowconfig.WorkerConnectionConfig{SkipVerify: true}, systemRoots: x509.NewCertPool()},
		{name: "rejects a certificate that no root trusts", conn: testworkflowconfig.WorkerConnectionConfig{}, systemRoots: x509.NewCertPool(), wantUnknownCAErr: true},
		{name: "accepts a certificate that the system roots trust", conn: testworkflowconfig.WorkerConnectionConfig{}, systemRoots: trustedRoots},
		{name: "accepts a certificate that a CA of the runner trusts", conn: testworkflowconfig.WorkerConnectionConfig{RootCAs: serverCAPEM}, systemRoots: x509.NewCertPool()},
		{name: "fails when the CA certificates of the runner have no PEM certificate", conn: testworkflowconfig.WorkerConnectionConfig{RootCAs: "not a certificate"}, systemRoots: x509.NewCertPool(), wantConfigErr: "the CA certificates of the runner contain no valid PEM certificate"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tlsConfig, err := controlPlaneTLSConfig(tt.conn, tt.systemRoots)
			if tt.wantConfigErr != "" {
				require.EqualError(t, err, tt.wantConfigErr)
				return
			}
			require.NoError(t, err)
			if tt.wantNoTLS {
				assert.Nil(t, tlsConfig)
				return
			}
			require.NotNil(t, tlsConfig)

			dialer := &tls.Dialer{Config: tlsConfig}
			conn, err := dialer.DialContext(context.Background(), "tcp", strings.TrimPrefix(server.URL, "https://"))
			if tt.wantUnknownCAErr {
				var unknownCA x509.UnknownAuthorityError
				assert.ErrorAs(t, err, &unknownCA)
				return
			}
			require.NoError(t, err)
			_ = conn.Close()
		})
	}
}
