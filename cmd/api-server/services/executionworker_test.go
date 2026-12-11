package services

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClusterDomainFromResolvConf(t *testing.T) {
	tests := []struct {
		name       string
		resolvConf string
		want       string
	}{
		{name: "reads the default domain", resolvConf: "search agent.svc.cluster.local svc.cluster.local cluster.local\noptions ndots:5\n", want: "cluster.local"},
		{name: "reads a custom domain", resolvConf: "nameserver 10.0.0.10\nsearch agent.svc.example.internal svc.example.internal\n", want: "example.internal"},
		{name: "ignores the search domain of another namespace", resolvConf: "search other.svc.example.internal\n", want: "cluster.local"},
		{name: "falls back without a search line", resolvConf: "nameserver 10.0.0.10\n", want: "cluster.local"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, clusterDomainFromResolvConf(strings.NewReader(tt.resolvConf), "agent"))
		})
	}
}

func TestControlPlaneCAs(t *testing.T) {
	certA := testCertPEM(t, "a")
	certB := testCertPEM(t, "b")
	keyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("key")}))

	writeFile := func(t *testing.T, path, content string) string {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		return path
	}

	tests := []struct {
		name       string
		setup      func(t *testing.T, dir string) (caFile, certDirs string)
		wantPinned string
		wantRoots  string
		wantErr    string
		wantErrIs  error
	}{
		{
			name:  "returns nothing without a CA file or a CA directory",
			setup: func(t *testing.T, dir string) (string, string) { return "", "" },
		},
		{
			name: "pins the certificates of the CA file",
			setup: func(t *testing.T, dir string) (string, string) {
				return writeFile(t, filepath.Join(dir, "ca.crt"), certA), ""
			},
			wantPinned: certA,
		},
		{
			name: "ignores the CA directories when a CA file is set",
			setup: func(t *testing.T, dir string) (string, string) {
				writeFile(t, filepath.Join(dir, "certs", "b.pem"), certB)
				return writeFile(t, filepath.Join(dir, "ca.crt"), certA), filepath.Join(dir, "certs")
			},
			wantPinned: certA,
		},
		{
			name: "adds the certificates of each file in each CA directory to the roots",
			setup: func(t *testing.T, dir string) (string, string) {
				writeFile(t, filepath.Join(dir, "one", "a.pem"), certA)
				writeFile(t, filepath.Join(dir, "two", "b.pem"), certB)
				return "", filepath.Join(dir, "one") + string(os.PathListSeparator) + filepath.Join(dir, "two")
			},
			wantRoots: certA + certB,
		},
		{
			name: "keeps only the certificates of a file",
			setup: func(t *testing.T, dir string) (string, string) {
				return writeFile(t, filepath.Join(dir, "ca.crt"), "text\n"+keyPEM+certA), ""
			},
			wantPinned: certA,
		},
		{
			name: "ignores a CA directory that does not exist",
			setup: func(t *testing.T, dir string) (string, string) {
				writeFile(t, filepath.Join(dir, "certs", "a.pem"), certA)
				return "", filepath.Join(dir, "missing") + string(os.PathListSeparator) + filepath.Join(dir, "certs")
			},
			wantRoots: certA,
		},
		{
			name: "fails for a CA file that does not exist",
			setup: func(t *testing.T, dir string) (string, string) {
				return filepath.Join(dir, "missing.crt"), ""
			},
			wantErrIs: os.ErrNotExist,
		},
		{
			name: "fails when the certificates are larger than the limit",
			setup: func(t *testing.T, dir string) (string, string) {
				writeFile(t, filepath.Join(dir, "certs", "a.pem"), strings.Repeat(certA, maxRootCAsSize/len(certA)+1))
				return "", filepath.Join(dir, "certs")
			},
			wantErr: "the CA certificates are larger than 32768 bytes",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			caFile, certDirs := tt.setup(t, t.TempDir())
			pinned, roots, err := controlPlaneCAs(caFile, certDirs)
			if tt.wantErrIs != nil {
				assert.ErrorIs(t, err, tt.wantErrIs)
				return
			}
			if tt.wantErr != "" {
				assert.EqualError(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantPinned, pinned)
			assert.Equal(t, tt.wantRoots, roots)
		})
	}
}

func testCertPEM(t *testing.T, name string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now(),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}
