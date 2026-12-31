package mcpserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestStdioMtlsClientCert runs the real executable against a local mTLS server.
// It proves a permitted read, a rejected read without a certificate, and that
// no private key material reaches stdout, stderr, the audit file, or an error.
func TestStdioMtlsClientCert(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	ca, caKey, caPEM := mtlsCA(t, "mtls-stdio-ca")
	server := mtlsGatusFixture(t, caPEM)
	serverCA := mtlsWriteServerCA(t, server)
	certPEM, keyPEM := mtlsClientPEM(t, ca, caKey, "mtls-stdio-client")
	certPath, keyPath := mtlsWriteClientPair(t, certPEM, keyPEM, 0o600)

	dir := t.TempDir()
	auditPath := filepath.Join(dir, "audit.jsonl")
	configPath := filepath.Join(dir, "config.yaml")
	configText := fmt.Sprintf(`version: 1
limits:
  per_source_timeout: 30s
  total_timeout: 60s
  source_cache_ttl: 0s
audit:
  file: %s
sources:
  mtls:
    kind: gatus
    base_url: %s
    ca_file: %s
    client_cert_file: %s
    client_key_file: %s
  plain:
    kind: gatus
    base_url: %s
    ca_file: %s
services:
  - id: mtls-service
    sources:
      gatus: { source: mtls, endpoint_key: api }
  - id: plain-service
    sources:
      gatus: { source: plain, endpoint_key: api }
`, auditPath, server.URL, serverCA, certPath, keyPath, server.URL, serverCA)
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	// searched holds every output that the leak search reads.
	var searched bytes.Buffer
	assertNoKeyMaterial := func(what string, raw []byte) {
		t.Helper()
		if bytes.Contains(raw, []byte("PRIVATE KEY")) {
			t.Fatalf("%s discloses a PEM header", what)
		}
		if bytes.Contains(raw, keyPEM) {
			t.Fatalf("%s discloses the whole private key", what)
		}
		for _, line := range mtlsKeyBodyLines(keyPEM) {
			if bytes.Contains(raw, []byte(line)) {
				t.Fatalf("%s discloses key material line %q", what, line)
			}
		}
		searched.Write(raw)
	}

	binary := stdioTestBinary(t, ctx)
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "mtls-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v\nstderr:\n%s", err, stderr.String())
	}

	call := func(serviceID string) outcomeBody {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "service_status", Arguments: map[string]any{"service_id": serviceID},
		})
		if err != nil {
			t.Fatalf("service_status %s: %v", serviceID, err)
		}
		raw := mustJSON(t, result.StructuredContent)
		assertNoKeyMaterial("tool result "+serviceID, raw)
		var body outcomeBody
		executableE2EDecode(t, raw, &body)
		return body
	}
	findGatus := func(body outcomeBody) outcomeSource {
		t.Helper()
		for _, source := range body.Sources {
			if source.Kind == "gatus" {
				return source
			}
		}
		t.Fatalf("no gatus source in %+v", body.Sources)
		return outcomeSource{}
	}

	permitted := call("mtls-service")
	if !permitted.Complete || findGatus(permitted).Status != "ok" {
		t.Fatalf("the mTLS source did not read with its client certificate: %+v", permitted)
	}
	rejected := call("plain-service")
	if rejected.Complete || findGatus(rejected).Status == "ok" {
		t.Fatalf("the plain source read the mTLS server without a certificate: %+v", rejected)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	assertNoKeyMaterial("stderr", stderr.Bytes())

	auditRaw, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(auditRaw) == 0 {
		t.Fatal("the audit file is empty")
	}
	assertNoKeyMaterial("audit file", auditRaw)

	// The validate mode prints to stdout and sanitizes startup errors. A good
	// configuration passes, and an unsafe key file fails with exit code 2.
	runValidate := func(configPath string) (stdout, stderrText string, exitCode int) {
		t.Helper()
		cmd := exec.CommandContext(ctx, binary, "--validate", "--config", configPath)
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		err := cmd.Run()
		code := 0
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else if err != nil {
			t.Fatalf("validate run: %v", err)
		}
		return outBuf.String(), errBuf.String(), code
	}

	stdout, stderrText, code := runValidate(configPath)
	if code != 0 || !strings.Contains(stdout, "config ok") {
		t.Fatalf("validate of a good mTLS config: code=%d stdout=%q stderr=%q", code, stdout, stderrText)
	}
	assertNoKeyMaterial("validate stdout", []byte(stdout))
	assertNoKeyMaterial("validate stderr", []byte(stderrText))

	t.Run("unsafe key permissions", func(t *testing.T) {
		badDir := t.TempDir()
		badCert := filepath.Join(badDir, "client.pem")
		badKey := filepath.Join(badDir, "client-key.pem")
		if err := os.WriteFile(badCert, certPEM, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(badKey, keyPEM, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(badKey, 0o644); err != nil {
			t.Fatal(err)
		}
		badConfig := filepath.Join(badDir, "config.yaml")
		badText := fmt.Sprintf(`version: 1
sources:
  mtls:
    kind: gatus
    base_url: %s
    ca_file: %s
    client_cert_file: %s
    client_key_file: %s
services: []
`, server.URL, serverCA, badCert, badKey)
		if err := os.WriteFile(badConfig, []byte(badText), 0o600); err != nil {
			t.Fatal(err)
		}
		stdout, stderrText, code := runValidate(badConfig)
		if code != 2 {
			t.Fatalf("validate accepted an unsafe key file: code=%d stdout=%q stderr=%q", code, stdout, stderrText)
		}
		if !strings.Contains(stderrText, "group or world accessible") {
			t.Fatalf("validate error does not name the problem: %q", stderrText)
		}
		assertNoKeyMaterial("validate error stdout", []byte(stdout))
		assertNoKeyMaterial("validate error stderr", []byte(stderrText))
	})

	t.Run("missing key file", func(t *testing.T) {
		badDir := t.TempDir()
		badConfig := filepath.Join(badDir, "config.yaml")
		missingKey := filepath.Join(badDir, "missing-key.pem")
		badText := fmt.Sprintf(`version: 1
sources:
  mtls:
    kind: gatus
    base_url: %s
    ca_file: %s
    client_cert_file: %s
    client_key_file: %s
services: []
`, server.URL, serverCA, certPath, missingKey)
		if err := os.WriteFile(badConfig, []byte(badText), 0o600); err != nil {
			t.Fatal(err)
		}
		stdout, stderrText, code := runValidate(badConfig)
		if code != 2 {
			t.Fatalf("validate accepted a missing key file: code=%d stdout=%q stderr=%q", code, stdout, stderrText)
		}
		if !strings.Contains(stderrText, "client_key_file") {
			t.Fatalf("validate error does not name the field: %q", stderrText)
		}
		// The startup sanitizer replaces local paths, so the error names no
		// file system location.
		if strings.Contains(stderrText, badDir) {
			t.Fatalf("validate error discloses a local path: %q", stderrText)
		}
		assertNoKeyMaterial("validate missing stdout", []byte(stdout))
		assertNoKeyMaterial("validate missing stderr", []byte(stderrText))
	})

	if searched.Len() == 0 {
		t.Fatal("the leak search read no output")
	}
}
