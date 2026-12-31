package mcpserver

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

// mtlsCA makes a self-signed CA certificate for the local mTLS fixtures.
func mtlsCA(t *testing.T, commonName string) (cert *x509.Certificate, key *ecdsa.PrivateKey, certPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err = x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert, key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// mtlsClientPEM makes a client certificate and key that the given CA signs.
func mtlsClientPEM(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, commonName string) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
}

// mtlsGatusFixture starts a local Gatus server that requires a client
// certificate that the given CA signs.
func mtlsGatusFixture(t *testing.T, clientCAPEM []byte) *httptest.Server {
	t.Helper()
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(clientCAPEM) {
		t.Fatal("client CA PEM did not parse")
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/endpoints/statuses" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"name": "api", "key": "api",
			"results": []map[string]any{{
				"success": true, "status": 200, "timestamp": time.Now().UTC().Format(time.RFC3339),
			}},
		}})
	}))
	server.TLS = &tls.Config{
		ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs:  pool,
		MinVersion: tls.VersionTLS12,
	}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

// mtlsWriteServerCA writes the certificate of a test server as a CA file.
func mtlsWriteServerCA(t *testing.T, server *httptest.Server) string {
	t.Helper()
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	path := filepath.Join(t.TempDir(), "server-ca.pem")
	if err := os.WriteFile(path, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// mtlsWriteClientPair writes a client certificate and key file. The key file
// gets the owner-only mode that the startup checks require.
func mtlsWriteClientPair(t *testing.T, certPEM, keyPEM []byte, keyMode os.FileMode) (certPath, keyPath string) {
	t.Helper()
	dir := t.TempDir()
	certPath = filepath.Join(dir, "client.pem")
	keyPath = filepath.Join(dir, "client-key.pem")
	if err := os.WriteFile(certPath, certPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, keyPEM, keyMode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(keyPath, keyMode); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath
}

// mtlsKeyBodyLines gives the base64 body lines of a PEM private key for leak
// searches.
func mtlsKeyBodyLines(keyPEM []byte) []string {
	var lines []string
	for _, line := range strings.Split(string(keyPEM), "\n") {
		if line == "" || strings.HasPrefix(line, "-----") {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

// TestPerSourceClientCertIsScoped proves that a source client certificate gives
// a permitted read to its own source only. The trust comes from the global
// tls.ca_file, so the plain source reads the same server through the shared
// client. A certificate that leaked into the shared client would make its read
// succeed, and a dedicated client for the plain source would take it off the
// shared client, so the test counts the dedicated clients.
func TestPerSourceClientCertIsScoped(t *testing.T) {
	ca, caKey, caPEM := mtlsCA(t, "mtls-test-ca")
	server := mtlsGatusFixture(t, caPEM)
	serverCA := mtlsWriteServerCA(t, server)
	certPEM, keyPEM := mtlsClientPEM(t, ca, caKey, "mtls-test-client")
	certPath, keyPath := mtlsWriteClientPair(t, certPEM, keyPEM, 0o600)
	raw := fmt.Sprintf(`version: 1
limits:
  per_source_timeout: 30s
  total_timeout: 60s
tls:
  ca_file: %s
sources:
  mtls:
    kind: gatus
    base_url: %s
    client_cert_file: %s
    client_key_file: %s
  plain:
    kind: gatus
    base_url: %s
services:
  - id: mtls-service
    sources:
      gatus: { source: mtls, endpoint_key: api }
  - id: plain-service
    sources:
      gatus: { source: plain, endpoint_key: api }
`, serverCA, server.URL, certPath, keyPath, server.URL)
	cfg, err := config.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	// Only the mTLS source gets a dedicated client. The plain source stays on
	// the shared client, so the pair cannot reach its requests.
	if len(app.SourceClients) != 1 {
		t.Fatalf("dedicated source clients=%d, want 1: the plain source must stay on the shared client", len(app.SourceClients))
	}
	okOutcome, _ := collectGatusStatus(context.Background(), app, "mtls-service", cfg.Services[0].Sources.Binding("gatus").(config.GatusRef))
	if okOutcome.Status != "ok" {
		t.Fatalf("the mTLS source did not read with its client certificate and the global trust: %+v", okOutcome)
	}
	badOutcome, _ := collectGatusStatus(context.Background(), app, "plain-service", cfg.Services[1].Sources.Binding("gatus").(config.GatusRef))
	if badOutcome.Status == "ok" {
		t.Fatalf("the plain source read the mTLS server without a certificate: %+v", badOutcome)
	}
}

// TestClientCertStartupFailuresSanitized proves that an unsafe key file stops
// startup and that the error never contains key material.
func TestClientCertStartupFailuresSanitized(t *testing.T) {
	ca, caKey, caPEM := mtlsCA(t, "mtls-test-ca")
	server := mtlsGatusFixture(t, caPEM)
	serverCA := mtlsWriteServerCA(t, server)
	certPEM, keyPEM := mtlsClientPEM(t, ca, caKey, "mtls-test-client")

	startup := func(certPath, keyPath string) error {
		t.Helper()
		raw := fmt.Sprintf(`version: 1
sources:
  mtls:
    kind: gatus
    base_url: %s
    ca_file: %s
    client_cert_file: %s
    client_key_file: %s
services: []
`, server.URL, serverCA, certPath, keyPath)
		cfg, err := config.Parse([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		_, err = NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
		return err
	}
	assertSanitized := func(t *testing.T, err error, wantText string) {
		t.Helper()
		if err == nil {
			t.Fatal("startup accepted an unsafe client key file")
		}
		if !strings.Contains(err.Error(), wantText) {
			t.Fatalf("error %q does not contain %q", err.Error(), wantText)
		}
		if strings.Contains(err.Error(), "PRIVATE KEY") {
			t.Fatalf("error discloses a PEM header: %q", err.Error())
		}
		for _, line := range mtlsKeyBodyLines(keyPEM) {
			if strings.Contains(err.Error(), line) {
				t.Fatalf("error discloses key material: %q", err.Error())
			}
		}
	}

	t.Run("group-readable key", func(t *testing.T) {
		certPath, keyPath := mtlsWriteClientPair(t, certPEM, keyPEM, 0o644)
		assertSanitized(t, startup(certPath, keyPath), "group or world accessible")
	})
	t.Run("symlinked key", func(t *testing.T) {
		certPath, keyPath := mtlsWriteClientPair(t, certPEM, keyPEM, 0o600)
		realPath := filepath.Join(filepath.Dir(keyPath), "real-key.pem")
		if err := os.Rename(keyPath, realPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realPath, keyPath); err != nil {
			t.Fatal(err)
		}
		assertSanitized(t, startup(certPath, keyPath), "symlink")
	})
	t.Run("mismatched pair", func(t *testing.T) {
		_, otherKeyPEM := mtlsClientPEM(t, ca, caKey, "mtls-other-client")
		certPath, keyPath := mtlsWriteClientPair(t, certPEM, otherKeyPEM, 0o600)
		assertSanitized(t, startup(certPath, keyPath), "client_key_file")
	})
}
