package testworkflowconfig

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkerConnectionConfig_TLSConfig(t *testing.T) {
	server := httptest.NewTLSServer(nil)
	t.Cleanup(server.Close)
	toPEM := func(cert *x509.Certificate) string {
		return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}))
	}
	// Every httptest server has the same certificate, so the other CA is a new certificate.
	otherCAPEM := testCAPEM(t)
	trustedRoots := x509.NewCertPool()
	trustedRoots.AddCert(server.Certificate())

	tests := []struct {
		name             string
		conn             WorkerConnectionConfig
		systemRoots      *x509.CertPool
		wantNoTLS        bool
		wantConfigErr    string
		wantUnknownCAErr bool
	}{
		{name: "uses no TLS when the runner uses no TLS", conn: WorkerConnectionConfig{TlsInsecure: true, SkipVerify: true}, systemRoots: x509.NewCertPool(), wantNoTLS: true},
		{name: "accepts an unknown certificate when the runner skips the verification", conn: WorkerConnectionConfig{SkipVerify: true}, systemRoots: x509.NewCertPool()},
		{name: "rejects a certificate that no root trusts", conn: WorkerConnectionConfig{}, systemRoots: x509.NewCertPool(), wantUnknownCAErr: true},
		{name: "accepts a certificate that the system roots trust", conn: WorkerConnectionConfig{}, systemRoots: trustedRoots},
		{name: "accepts a certificate that a CA added by the runner trusts", conn: WorkerConnectionConfig{RootCAs: toPEM(server.Certificate())}, systemRoots: x509.NewCertPool()},
		{name: "accepts a certificate that the pinned CA trusts", conn: WorkerConnectionConfig{PinnedCAs: toPEM(server.Certificate())}, systemRoots: x509.NewCertPool()},
		{name: "rejects a certificate that only the system roots trust when the runner pins a CA", conn: WorkerConnectionConfig{PinnedCAs: otherCAPEM}, systemRoots: trustedRoots, wantUnknownCAErr: true},
		{name: "fails when the CA certificates of the runner have no PEM certificate", conn: WorkerConnectionConfig{RootCAs: "not a certificate"}, systemRoots: x509.NewCertPool(), wantConfigErr: "the CA certificates of the runner contain no valid PEM certificate"},
		{name: "fails when the pinned CA certificates of the runner have no PEM certificate", conn: WorkerConnectionConfig{PinnedCAs: "not a certificate"}, systemRoots: trustedRoots, wantConfigErr: "the pinned CA certificates of the runner contain no valid PEM certificate"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tlsConfig, err := tt.conn.TLSConfig(tt.systemRoots)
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

func testCAPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "other"},
		NotBefore:             time.Now(),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}
