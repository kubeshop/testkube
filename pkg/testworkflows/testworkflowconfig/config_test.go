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
	"golang.org/x/crypto/x509roots/fallback/bundle"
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

	// A step that sets SSL_CERT_FILE to a custom CA has system roots with only that CA.
	stepRoots := x509.NewCertPool()
	stepRoots.AppendCertsFromPEM([]byte(otherCAPEM))
	publicRoot := fallbackRoot(t)

	tests := map[string]struct {
		conn              WorkerConnectionConfig
		systemRoots       *x509.CertPool
		wantNoTLS         bool
		wantConfigErr     string
		wantUnknownCAErr  bool
		wantFallbackRoots bool
	}{
		"uses no TLS when the runner uses no TLS":                                          {conn: WorkerConnectionConfig{TlsInsecure: true, SkipVerify: true}, systemRoots: x509.NewCertPool(), wantNoTLS: true},
		"accepts an unknown certificate when the runner skips the verification":            {conn: WorkerConnectionConfig{SkipVerify: true}, systemRoots: x509.NewCertPool()},
		"rejects a certificate that no root trusts":                                        {conn: WorkerConnectionConfig{}, systemRoots: x509.NewCertPool(), wantUnknownCAErr: true, wantFallbackRoots: true},
		"accepts a certificate that the system roots trust":                                {conn: WorkerConnectionConfig{}, systemRoots: trustedRoots, wantFallbackRoots: true},
		"accepts a certificate that a CA added by the runner trusts":                       {conn: WorkerConnectionConfig{RootCAs: toPEM(server.Certificate())}, systemRoots: x509.NewCertPool(), wantFallbackRoots: true},
		"trusts the public roots when the system roots of the step have only a custom CA":  {conn: WorkerConnectionConfig{}, systemRoots: stepRoots, wantUnknownCAErr: true, wantFallbackRoots: true},
		"trusts the public roots when the system roots are not available":                  {conn: WorkerConnectionConfig{RootCAs: toPEM(server.Certificate())}, systemRoots: nil, wantFallbackRoots: true},
		"accepts a certificate that the pinned CA trusts":                                  {conn: WorkerConnectionConfig{PinnedCAs: toPEM(server.Certificate())}, systemRoots: x509.NewCertPool()},
		"rejects a certificate that only the system roots trust when the runner pins a CA": {conn: WorkerConnectionConfig{PinnedCAs: otherCAPEM}, systemRoots: trustedRoots, wantUnknownCAErr: true},
		"fails when the CA certificates of the runner have no PEM certificate":             {conn: WorkerConnectionConfig{RootCAs: "not a certificate"}, systemRoots: x509.NewCertPool(), wantConfigErr: "the CA certificates of the runner contain no valid PEM certificate"},
		"fails when the pinned CA certificates of the runner have no PEM certificate":      {conn: WorkerConnectionConfig{PinnedCAs: "not a certificate"}, systemRoots: trustedRoots, wantConfigErr: "the pinned CA certificates of the runner contain no valid PEM certificate"},
		"fails when the runner cannot send its pinned CA certificates":                     {conn: WorkerConnectionConfig{CAError: "too large"}, systemRoots: trustedRoots, wantConfigErr: "the runner cannot send its pinned CA certificates: too large"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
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
			if !tlsConfig.InsecureSkipVerify {
				_, err := publicRoot.Verify(x509.VerifyOptions{Roots: tlsConfig.RootCAs})
				assert.Equal(t, tt.wantFallbackRoots, err == nil, "the roots contain the public fallback roots")
			}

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

func fallbackRoot(t *testing.T) *x509.Certificate {
	t.Helper()
	for root := range bundle.Roots() {
		if root.Constraint == nil {
			cert, err := x509.ParseCertificate(root.Certificate)
			require.NoError(t, err)
			return cert
		}
	}
	t.Fatal("the fallback bundle has no root without a constraint")
	return nil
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
