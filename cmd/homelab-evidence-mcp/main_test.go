package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRun_Version(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"--version"}, nil, &out, &errb)
	if code != 0 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	if strings.TrimSpace(out.String()) == "" {
		t.Fatal("empty version")
	}
}

func TestRun_MissingConfig(t *testing.T) {
	var out, errb bytes.Buffer
	code := run(nil, nil, &out, &errb)
	if code != 2 {
		t.Fatalf("code=%d", code)
	}
	if !strings.Contains(errb.String(), "--config") {
		t.Fatal(errb.String())
	}
}

func TestRun_RejectsInvalidLogLevel(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"--config", "unused.yaml", "--log-level", "verbose"}, nil, &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), "--log-level") {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
}

func TestRun_RejectsPositionalArguments(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"unexpected"}, nil, &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), "positional") {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
}

func TestRun_ValidateOK(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "cfg.yaml")
	raw := `
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
services:
  - id: media
    sources:
      gatus:
        source: gatus
        endpoint_key: media_app
`
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := run([]string{"--config", p, "--validate"}, nil, &out, &errb)
	if code != 0 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	if !strings.Contains(out.String(), "config ok") {
		t.Fatal(out.String())
	}
}

// TestRun_EmptyOutputFlagCountsAsSet proves that the gates test the presence
// of --output, not its value. An empty --output refuses like a non-empty one,
// so a set flag cannot pass silently. The failure mode is a command that
// ignores a flag the operator set, which no End-to-End test asserts.
func TestRun_EmptyOutputFlagCountsAsSet(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "cfg.yaml")
	raw := `
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
services:
  - id: media
    sources:
      gatus:
        source: gatus
        endpoint_key: media_app
`
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{"", filepath.Join(dir, "out.yaml")} {
		var out, errb bytes.Buffer
		code := run([]string{"--config", p, "--validate", "--output", output}, nil, &out, &errb)
		if code != 2 {
			t.Fatalf("output=%q code=%d out=%s err=%s", output, code, out.String(), errb.String())
		}
		if errb.Len() == 0 {
			t.Fatalf("output=%q has no diagnostic", output)
		}
	}
}

func TestRun_ValidateDoesNotOpenAuditFile(t *testing.T) {
	dir := t.TempDir()
	auditPath := filepath.Join(dir, "audit.jsonl")
	p := filepath.Join(dir, "cfg.yaml")
	raw := fmt.Sprintf(`
version: 1
audit:
  file: %s
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
`, auditPath)
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := run([]string{"--config", p, "--validate"}, nil, &out, &errb)
	if code != 0 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	if _, err := os.Stat(auditPath); !os.IsNotExist(err) {
		t.Fatalf("validate opened audit file: %v", err)
	}
}

func TestRun_ValidateBad(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(p, []byte("version: 99\nsources: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := run([]string{"--config", p, "--validate"}, nil, &out, &errb)
	if code == 0 {
		t.Fatal("expected failure")
	}
}

func TestRun_JsonRequiresDoctor(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"--config", "unused.yaml", "--json"}, nil, &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), "--json") {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
}

func TestRun_RejectsDoctorWithValidate(t *testing.T) {
	var out, errb bytes.Buffer
	code := run([]string{"--config", "unused.yaml", "--doctor", "--validate"}, nil, &out, &errb)
	if code != 2 || !strings.Contains(errb.String(), "--doctor") {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
}

func TestRun_ValidateBadExitCode(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(p, []byte("version: 99\nsources: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"--config", p, "--validate"}, nil, &out, &errb); code != 2 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
}

func TestRun_DoctorConfigErrorIsExitTwoAndSanitized(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private-operator-path")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(p, []byte("version: 99\nsources: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"--config", p, "--doctor"}, nil, &out, &errb); code != 2 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	if strings.Contains(errb.String(), dir) || strings.Contains(out.String(), dir) {
		t.Fatalf("private path leaked: out=%q err=%q", out.String(), errb.String())
	}

	out.Reset()
	errb.Reset()
	if code := run([]string{"--config", p, "--doctor", "--json"}, nil, &out, &errb); code != 2 {
		t.Fatalf("json code=%d err=%s", code, errb.String())
	}
	var body map[string]string
	if err := json.Unmarshal(out.Bytes(), &body); err != nil {
		t.Fatalf("stdout is not JSON: %v %q", err, out.String())
	}
	if body["reason"] != "configuration_error" || body["error"] == "" {
		t.Fatalf("body=%v", body)
	}
	if strings.Contains(out.String(), dir) {
		t.Fatalf("private path leaked in JSON: %s", out.String())
	}
}

func TestRun_StartupPathIsSanitized(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private-operator-path")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(dir, "missing-token")
	p := filepath.Join(t.TempDir(), "cfg.yaml")
	raw := fmt.Sprintf(`version: 1
sources:
  hc:
    kind: healthchecks
    base_url: https://healthchecks.example.internal
    token_file: %s
services:
  - id: cron
    sources:
      healthchecks: { source: hc, check_name: backup }
`, tokenPath)
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"--config", p}, nil, &out, &errb); code != 1 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	if strings.Contains(errb.String(), dir) || strings.Contains(errb.String(), "missing-token") {
		t.Fatalf("private token path leaked: %s", errb.String())
	}
}

// TestRedactTestRunsTheSanitizedSuite runs the offline redaction command
// through the real flag set. The command needs no configuration file.
func TestRedactTestRunsTheSanitizedSuite(t *testing.T) {
	suite := filepath.Join("..", "..", "internal", "redactcheck", "testdata", "redaction-suite.json")
	rules := filepath.Join("..", "..", "internal", "redactcheck", "testdata", "redaction-rules.json")
	var out, errb bytes.Buffer
	code := run([]string{"--redact-test", "--redact-cases", suite, "--redact-rules", rules}, nil, &out, &errb)
	if code != 0 {
		t.Fatalf("code=%d out=%s err=%s", code, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), "case custom-session-id: ok") {
		t.Fatalf("out=%s", out.String())
	}
	if errb.Len() != 0 {
		t.Fatalf("err=%s", errb.String())
	}
}

// TestRedactTestReadsCasesFromStdin runs the offline redaction command through
// the flag defaults and standard input.
func TestRedactTestReadsCasesFromStdin(t *testing.T) {
	var out, errb bytes.Buffer
	suite := `{"version":1,"cases":[{"id":"stdin","input":"password=EXAMPLE-STDIN-VALUE","removed":["EXAMPLE-STDIN-VALUE"]}]}`
	code := run([]string{"--redact-test"}, strings.NewReader(suite), &out, &errb)
	if code != 0 {
		t.Fatalf("code=%d out=%s err=%s", code, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), "case stdin: ok") {
		t.Fatalf("out=%s", out.String())
	}
}

// TestRedactTestReportsFailureWithExitOne proves the documented exit code and
// that the report holds no matched value.
func TestRedactTestReportsFailureWithExitOne(t *testing.T) {
	var out, errb bytes.Buffer
	suite := `{"version":1,"cases":[{"id":"leak","input":"plain EXAMPLE-LEAK-VALUE","removed":["EXAMPLE-LEAK-VALUE"]}]}`
	code := run([]string{"--redact-test"}, strings.NewReader(suite), &out, &errb)
	if code != 1 {
		t.Fatalf("code=%d out=%s", code, out.String())
	}
	if strings.Contains(out.String(), "EXAMPLE-LEAK-VALUE") {
		t.Fatalf("the report reveals the value: %s", out.String())
	}
	if !strings.Contains(out.String(), "case leak: FAIL") {
		t.Fatalf("out=%s", out.String())
	}
}

// TestRedactTestRejectsConflictingFlags proves that the command rejects a mode
// that would need a configuration file or a network read.
func TestRedactTestRejectsConflictingFlags(t *testing.T) {
	tests := [][]string{
		{"--redact-test", "--config", "cfg.yaml"},
		{"--redact-test", "--doctor"},
		{"--redact-test", "--validate"},
		{"--redact-test", "--json"},
		{"--redact-cases", "cases.json"},
		{"--redact-rules", "rules.json"},
	}
	for _, args := range tests {
		var out, errb bytes.Buffer
		if code := run(args, strings.NewReader(""), &out, &errb); code != 2 {
			t.Fatalf("args=%v code=%d err=%s", args, code, errb.String())
		}
		if errb.Len() == 0 {
			t.Fatalf("args=%v has no diagnostic", args)
		}
	}
}

// TestRun_DoctorPrintsRecommendations proves that the CLI prints the doctor
// recommendations in the human line and in the JSON report. The fixture server
// answers slowly, and one collection slot serializes three services, so the
// queue-wait recommendation fires.
func TestRun_DoctorPrintsRecommendations(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(120 * time.Millisecond)
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"name": "api", "key": "api",
			"results": []map[string]any{{"success": true, "status": 200, "timestamp": time.Now().UTC().Format(time.RFC3339)}},
		}})
	}))
	defer server.Close()
	p := filepath.Join(t.TempDir(), "config.yaml")
	config := fmt.Sprintf(`version: 1
limits:
  max_concurrent_sources: 1
  per_source_timeout: 5s
  total_timeout: 30s
  source_cache_ttl: 0s
sources:
  alpha:
    kind: gatus
    base_url: %s
services:
  - id: svc-1
    sources:
      gatus: { source: alpha, endpoint_key: api }
  - id: svc-2
    sources:
      gatus: { source: alpha, endpoint_key: api }
  - id: svc-3
    sources:
      gatus: { source: alpha, endpoint_key: api }
`, server.URL)
	if err := os.WriteFile(p, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := run([]string{"--config", p, "--doctor"}, nil, &out, &errb); code != 0 {
		t.Fatalf("code=%d err=%s out=%s", code, errb.String(), out.String())
	}
	if !strings.Contains(out.String(), "recommendation raise_max_concurrent_sources: ") {
		t.Fatalf("human output has no recommendation line: %s", out.String())
	}
	if !strings.Contains(out.String(), "(measured: queue_waits=") {
		t.Fatalf("human output has no measured input: %s", out.String())
	}
	out.Reset()
	errb.Reset()
	if code := run([]string{"--config", p, "--doctor", "--json"}, nil, &out, &errb); code != 0 {
		t.Fatalf("json code=%d err=%s", code, errb.String())
	}
	var report struct {
		Recommendations []struct {
			Code     string `json:"code"`
			Text     string `json:"text"`
			Measured string `json:"measured"`
		} `json:"recommendations"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("stdout is not JSON: %v", err)
	}
	if len(report.Recommendations) == 0 {
		t.Fatalf("JSON report has no recommendations: %s", out.String())
	}
	for _, rec := range report.Recommendations {
		if rec.Code == "" || rec.Text == "" || rec.Measured == "" {
			t.Fatalf("incomplete recommendation: %+v", rec)
		}
	}
}
