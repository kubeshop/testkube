package services

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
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
	largeBundle := strings.Builder{}
	for i := 0; largeBundle.Len() <= maxRootCAsSize; i++ {
		largeBundle.WriteString(testCertPEM(t, fmt.Sprintf("ca-%d", i)))
	}

	writeFile := func(t *testing.T, path, content string) string {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
		return path
	}
	join := func(dirs ...string) string { return strings.Join(dirs, string(os.PathListSeparator)) }
	// Root reads a path without permissions, and CI runs the tests as root, so a case that
	// needs an unreadable path cannot run there.
	lock := func(t *testing.T, path string) {
		require.NoError(t, os.Chmod(path, 0o000))
		t.Cleanup(func() { _ = os.Chmod(path, 0o755) })
		if f, err := os.Open(path); err == nil {
			f.Close()
			t.Skip("the user can read a path without permissions")
		}
	}

	tests := []struct {
		name        string
		setup       func(t *testing.T, dir string) (caFile, certDirs string)
		wantPinned  string
		wantRoots   string
		wantCAError string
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
				return "", join(filepath.Join(dir, "one"), filepath.Join(dir, "two"))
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
			name: "adds a certificate that is in two files only once",
			setup: func(t *testing.T, dir string) (string, string) {
				writeFile(t, filepath.Join(dir, "certs", "a.pem"), certA)
				writeFile(t, filepath.Join(dir, "certs", "copy.pem"), certA)
				return "", filepath.Join(dir, "certs")
			},
			wantRoots: certA,
		},
		{
			name: "skips a CA directory that does not exist",
			setup: func(t *testing.T, dir string) (string, string) {
				writeFile(t, filepath.Join(dir, "certs", "a.pem"), certA)
				return "", join(filepath.Join(dir, "missing"), filepath.Join(dir, "certs"))
			},
			wantRoots: certA,
		},
		{
			name: "skips a CA directory entry that is a file and keeps the other directories",
			setup: func(t *testing.T, dir string) (string, string) {
				writeFile(t, filepath.Join(dir, "certs", "a.pem"), certA)
				return "", join(writeFile(t, filepath.Join(dir, "ca.crt"), certB), filepath.Join(dir, "certs"))
			},
			wantRoots: certA,
		},
		{
			name: "skips a CA directory that cannot be read and keeps the other directories",
			setup: func(t *testing.T, dir string) (string, string) {
				locked := filepath.Join(dir, "locked")
				writeFile(t, filepath.Join(locked, "b.pem"), certB)
				lock(t, locked)
				writeFile(t, filepath.Join(dir, "certs", "a.pem"), certA)
				return "", join(locked, filepath.Join(dir, "certs"))
			},
			wantRoots: certA,
		},
		{
			name: "skips a file in a CA directory that cannot be read",
			setup: func(t *testing.T, dir string) (string, string) {
				writeFile(t, filepath.Join(dir, "certs", "a.pem"), certA)
				lock(t, writeFile(t, filepath.Join(dir, "certs", "b.pem"), certB))
				require.NoError(t, os.MkdirAll(filepath.Join(dir, "certs", "..data"), 0o755))
				return "", filepath.Join(dir, "certs")
			},
			wantRoots: certA,
		},
		{
			name: "sends no roots when the certificates of the CA directories are larger than the limit",
			setup: func(t *testing.T, dir string) (string, string) {
				writeFile(t, filepath.Join(dir, "certs", "bundle.pem"), largeBundle.String())
				return "", filepath.Join(dir, "certs")
			},
		},
		{
			name: "refuses the connection when the CA file does not exist",
			setup: func(t *testing.T, dir string) (string, string) {
				return filepath.Join(dir, "missing.crt"), ""
			},
			wantCAError: "read the CA file",
		},
		{
			name: "refuses the connection when the CA file has no certificate",
			setup: func(t *testing.T, dir string) (string, string) {
				return writeFile(t, filepath.Join(dir, "ca.crt"), keyPEM), ""
			},
			wantCAError: "has no PEM certificate",
		},
		{
			name: "refuses the connection when the certificates of the CA file are larger than the limit",
			setup: func(t *testing.T, dir string) (string, string) {
				return writeFile(t, filepath.Join(dir, "ca.crt"), largeBundle.String()), ""
			},
			wantCAError: "are larger than 32768 bytes",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			caFile, certDirs := tt.setup(t, t.TempDir())
			pinned, roots, caError := controlPlaneCAs(caFile, certDirs)
			assert.Equal(t, tt.wantPinned, pinned)
			assert.Equal(t, tt.wantRoots, roots)
			if tt.wantCAError == "" {
				assert.Empty(t, caError)
			} else {
				assert.Contains(t, caError, tt.wantCAError)
			}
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
