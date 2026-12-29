package config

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
)

// clientCertSourceYAML builds one source configuration with extra fields.
func clientCertSourceYAML(fields string) []byte {
	return []byte(`version: 1
sources:
  main:
    kind: gatus
    base_url: https://gatus.example.internal
` + fields + `services: []
`)
}

// TestParseClientCertFiles checks the parser rules of the mTLS file pair. The
// schema parity test gives the same cases to config.schema.json.
func TestParseClientCertFiles(t *testing.T) {
	cases := []struct {
		name              string
		fields            string
		wantErr           bool
		wantErrText       string
		wantCert, wantKey string
	}{
		{name: "absent", fields: ""},
		{
			name:     "both",
			fields:   "    client_cert_file: /etc/hem/client.pem\n    client_key_file: /etc/hem/client-key.pem\n",
			wantCert: "/etc/hem/client.pem", wantKey: "/etc/hem/client-key.pem",
		},
		{
			name:        "cert only",
			fields:      "    client_cert_file: /etc/hem/client.pem\n",
			wantErr:     true,
			wantErrText: "set both client_cert_file and client_key_file or neither",
		},
		{
			name:        "key only",
			fields:      "    client_key_file: /etc/hem/client-key.pem\n",
			wantErr:     true,
			wantErrText: "set both client_cert_file and client_key_file or neither",
		},
		{
			name:        "blank cert",
			fields:      "    client_cert_file: '  '\n    client_key_file: /etc/hem/client-key.pem\n",
			wantErr:     true,
			wantErrText: "must not be blank",
		},
		{
			name:        "blank key",
			fields:      "    client_cert_file: /etc/hem/client.pem\n    client_key_file: '  '\n",
			wantErr:     true,
			wantErrText: "must not be blank",
		},
		{
			name:        "control character in cert",
			fields:      "    client_cert_file: \"/etc/hem/client\\tpem\"\n    client_key_file: /etc/hem/client-key.pem\n",
			wantErr:     true,
			wantErrText: "must be a valid path of at most 4096 characters",
		},
		{
			name:        "control character in key",
			fields:      "    client_cert_file: /etc/hem/client.pem\n    client_key_file: \"/etc/hem/client-key\\tpem\"\n",
			wantErr:     true,
			wantErrText: "must be a valid path of at most 4096 characters",
		},
		{
			name:        "cert path too long",
			fields:      "    client_cert_file: /" + strings.Repeat("a", 4096) + "\n    client_key_file: /etc/hem/client-key.pem\n",
			wantErr:     true,
			wantErrText: "must be a valid path of at most 4096 characters",
		},
		{
			name:        "key path too long",
			fields:      "    client_cert_file: /etc/hem/client.pem\n    client_key_file: /" + strings.Repeat("a", 4096) + "\n",
			wantErr:     true,
			wantErrText: "must be a valid path of at most 4096 characters",
		},
		{
			name:     "longest accepted path",
			fields:   "    client_cert_file: /" + strings.Repeat("a", 4095) + "\n    client_key_file: /etc/hem/client-key.pem\n",
			wantCert: "/" + strings.Repeat("a", 4095), wantKey: "/etc/hem/client-key.pem",
		},
		{
			name:     "padded values are trimmed",
			fields:   "    client_cert_file: ' /etc/hem/client.pem '\n    client_key_file: ' /etc/hem/client-key.pem '\n",
			wantCert: "/etc/hem/client.pem", wantKey: "/etc/hem/client-key.pem",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse(clientCertSourceYAML(tc.fields))
			if tc.wantErr {
				if err == nil {
					t.Fatal("invalid client certificate fields were accepted")
				}
				if tc.wantErrText != "" && !strings.Contains(err.Error(), tc.wantErrText) {
					t.Fatalf("error %q does not contain %q", err.Error(), tc.wantErrText)
				}
				return
			}
			if err != nil {
				t.Fatalf("valid client certificate fields were rejected: %v", err)
			}
			src := cfg.Sources["main"]
			if src.ClientCertFile != tc.wantCert || src.ClientKeyFile != tc.wantKey {
				t.Fatalf("got cert=%q key=%q, want cert=%q key=%q",
					src.ClientCertFile, src.ClientKeyFile, tc.wantCert, tc.wantKey)
			}
		})
	}
}

// makeSelfSignedCertPEM makes a self-signed ECDSA certificate and its private
// key in PEM form. The pair is synthetic test material.
func makeSelfSignedCertPEM(t *testing.T, commonName string) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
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

// keyMaterialLines gives the base64 body lines of a PEM private key. A leak
// search uses them, because a partial echo would not match the whole block.
func keyMaterialLines(keyPEM []byte) []string {
	var lines []string
	for _, line := range strings.Split(string(keyPEM), "\n") {
		if line == "" || strings.HasPrefix(line, "-----") {
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

// assertNoKeyMaterial fails when text contains any part of the private key.
func assertNoKeyMaterial(t *testing.T, text string, keyPEM []byte) {
	t.Helper()
	if strings.Contains(text, "PRIVATE KEY") {
		t.Fatalf("text discloses a PEM header: %q", text)
	}
	for _, line := range keyMaterialLines(keyPEM) {
		if strings.Contains(text, line) {
			t.Fatalf("text discloses key material: %q", text)
		}
	}
}

// writePairFiles writes a certificate and a key file in one temporary directory.
func writePairFiles(t *testing.T, certPEM, keyPEM []byte, keyMode os.FileMode) (certPath, keyPath string) {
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

func TestLoadClientCertificate_ValidPair(t *testing.T) {
	certPEM, keyPEM := makeSelfSignedCertPEM(t, "mtls-test-client")
	certPath, keyPath := writePairFiles(t, certPEM, keyPEM, 0o600)
	pair, err := LoadClientCertificate(certPath, keyPath)
	if err != nil {
		t.Fatalf("valid pair was rejected: %v", err)
	}
	if len(pair.Certificate) == 0 || pair.PrivateKey == nil {
		t.Fatal("loaded pair is empty")
	}
}

func TestLoadClientCertificate_KeyPermissions(t *testing.T) {
	certPEM, keyPEM := makeSelfSignedCertPEM(t, "mtls-test-client")
	certPath, keyPath := writePairFiles(t, certPEM, keyPEM, 0o644)
	_, err := LoadClientCertificate(certPath, keyPath)
	if err == nil || !strings.Contains(err.Error(), "group or world accessible") {
		t.Fatalf("expected a permission error, got %v", err)
	}
	assertNoKeyMaterial(t, err.Error(), keyPEM)
}

func TestLoadClientCertificate_KeySymlink(t *testing.T) {
	certPEM, keyPEM := makeSelfSignedCertPEM(t, "mtls-test-client")
	certPath, keyPath := writePairFiles(t, certPEM, keyPEM, 0o600)
	dir := filepath.Dir(keyPath)
	realPath := filepath.Join(dir, "real-key.pem")
	if err := os.Rename(keyPath, realPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realPath, keyPath); err != nil {
		t.Fatal(err)
	}
	_, err := LoadClientCertificate(certPath, keyPath)
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected a symlink error, got %v", err)
	}
	assertNoKeyMaterial(t, err.Error(), keyPEM)
}

func TestLoadClientCertificate_CertSymlink(t *testing.T) {
	certPEM, keyPEM := makeSelfSignedCertPEM(t, "mtls-test-client")
	certPath, keyPath := writePairFiles(t, certPEM, keyPEM, 0o600)
	dir := filepath.Dir(certPath)
	realPath := filepath.Join(dir, "real-cert.pem")
	if err := os.Rename(certPath, realPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realPath, certPath); err != nil {
		t.Fatal(err)
	}
	_, err := LoadClientCertificate(certPath, keyPath)
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected a symlink error, got %v", err)
	}
	assertNoKeyMaterial(t, err.Error(), keyPEM)
}

func TestLoadClientCertificate_KeyNotRegular(t *testing.T) {
	certPEM, keyPEM := makeSelfSignedCertPEM(t, "mtls-test-client")
	certPath, _ := writePairFiles(t, certPEM, keyPEM, 0o600)
	_, err := LoadClientCertificate(certPath, t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("expected a regular file error, got %v", err)
	}
	assertNoKeyMaterial(t, err.Error(), keyPEM)
}

func TestLoadClientCertificate_KeyTooLarge(t *testing.T) {
	certPEM, keyPEM := makeSelfSignedCertPEM(t, "mtls-test-client")
	certPath, keyPath := writePairFiles(t, certPEM, keyPEM, 0o600)
	big := append(keyPEM, make([]byte, 64<<10)...)
	if err := os.WriteFile(keyPath, big, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadClientCertificate(certPath, keyPath)
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected a size error, got %v", err)
	}
	assertNoKeyMaterial(t, err.Error(), keyPEM)
}

func TestLoadClientCertificate_CertTooLarge(t *testing.T) {
	certPEM, keyPEM := makeSelfSignedCertPEM(t, "mtls-test-client")
	certPath, keyPath := writePairFiles(t, certPEM, keyPEM, 0o600)
	big := append(certPEM, make([]byte, 1<<20)...)
	if err := os.WriteFile(certPath, big, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadClientCertificate(certPath, keyPath)
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected a size error, got %v", err)
	}
	assertNoKeyMaterial(t, err.Error(), keyPEM)
}

func TestLoadClientCertificate_MismatchedPair(t *testing.T) {
	certPEM, _ := makeSelfSignedCertPEM(t, "mtls-test-client-a")
	_, keyPEM := makeSelfSignedCertPEM(t, "mtls-test-client-b")
	certPath, keyPath := writePairFiles(t, certPEM, keyPEM, 0o600)
	_, err := LoadClientCertificate(certPath, keyPath)
	if err == nil {
		t.Fatal("a mismatched pair was accepted")
	}
	if !strings.Contains(err.Error(), "client_cert_file") || !strings.Contains(err.Error(), "client_key_file") {
		t.Fatalf("error does not name the fields: %v", err)
	}
	assertNoKeyMaterial(t, err.Error(), keyPEM)
}

func TestLoadClientCertificate_GarbagePEM(t *testing.T) {
	certPEM, keyPEM := makeSelfSignedCertPEM(t, "mtls-test-client")
	certPath, keyPath := writePairFiles(t, certPEM, keyPEM, 0o600)
	if err := os.WriteFile(certPath, []byte("not a pem certificate\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadClientCertificate(certPath, keyPath)
	if err == nil || !strings.Contains(err.Error(), "client_cert_file") {
		t.Fatalf("expected a certificate parse error, got %v", err)
	}
	assertNoKeyMaterial(t, err.Error(), keyPEM)

	certPath, keyPath = writePairFiles(t, certPEM, keyPEM, 0o600)
	if err := os.WriteFile(keyPath, []byte("not a pem key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = LoadClientCertificate(certPath, keyPath)
	if err == nil || !strings.Contains(err.Error(), "client_key_file") {
		t.Fatalf("expected a key parse error, got %v", err)
	}
	assertNoKeyMaterial(t, err.Error(), keyPEM)
}

func TestLoadClientCertificate_MissingFiles(t *testing.T) {
	dir := t.TempDir()
	_, err := LoadClientCertificate(filepath.Join(dir, "missing.pem"), filepath.Join(dir, "missing-key.pem"))
	if err == nil {
		t.Fatal("missing files were accepted")
	}
	if !strings.Contains(err.Error(), "client_cert_file") {
		t.Fatalf("error does not name the field: %v", err)
	}
}

// TestClientCert_SchemaRuntimeParity gives the same mTLS cases to the runtime
// parser and to config.schema.json. A difference is a documented gap: the
// runtime reads a null value as an absent key, like the other source-level
// file fields, and the schema rejects the null type, so the schema is stricter
// for that case only.
func TestClientCert_SchemaRuntimeParity(t *testing.T) {
	resolved := resolveAuthSchema(t)
	cases := []struct {
		name          string
		fields        string
		wantRuntimeOK bool
		wantSchemaOK  bool
	}{
		{name: "absent", fields: "", wantRuntimeOK: true, wantSchemaOK: true},
		{
			name:          "both",
			fields:        "    client_cert_file: /etc/hem/client.pem\n    client_key_file: /etc/hem/client-key.pem\n",
			wantRuntimeOK: true, wantSchemaOK: true,
		},
		{
			name:          "cert only",
			fields:        "    client_cert_file: /etc/hem/client.pem\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "key only",
			fields:        "    client_key_file: /etc/hem/client-key.pem\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "blank cert",
			fields:        "    client_cert_file: '  '\n    client_key_file: /etc/hem/client-key.pem\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "blank key",
			fields:        "    client_cert_file: /etc/hem/client.pem\n    client_key_file: '  '\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "control character in cert",
			fields:        "    client_cert_file: \"/etc/hem/client\\tpem\"\n    client_key_file: /etc/hem/client-key.pem\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "control character in key",
			fields:        "    client_cert_file: /etc/hem/client.pem\n    client_key_file: \"/etc/hem/client-key\\tpem\"\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "cert path too long",
			fields:        "    client_cert_file: /" + strings.Repeat("a", 4096) + "\n    client_key_file: /etc/hem/client-key.pem\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "key path too long",
			fields:        "    client_cert_file: /etc/hem/client.pem\n    client_key_file: /" + strings.Repeat("a", 4096) + "\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "null cert with key",
			fields:        "    client_cert_file:\n    client_key_file: /etc/hem/client-key.pem\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			// Documented gap: the runtime reads the null value as an absent
			// key, and the schema rejects the null type.
			name:          "null cert alone",
			fields:        "    client_cert_file:\n",
			wantRuntimeOK: true, wantSchemaOK: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := clientCertSourceYAML(tc.fields)
			if _, err := Parse(raw); (err == nil) != tc.wantRuntimeOK {
				t.Errorf("runtime error=%v, want accepted=%v", err, tc.wantRuntimeOK)
			}
			if err := validateSchema(resolved, raw); (err == nil) != tc.wantSchemaOK {
				t.Errorf("schema error=%v, want accepted=%v", err, tc.wantSchemaOK)
			}
		})
	}
}
