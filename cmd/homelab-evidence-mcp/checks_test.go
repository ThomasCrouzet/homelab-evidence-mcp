package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// writeCheckConfig writes one configuration file with mode 0600 for the
// offline check tests.
func writeCheckConfig(t *testing.T, dir, name, raw string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const lintCleanConfig = `version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
services:
  - id: media
    sources:
      gatus: { source: gatus, endpoint_key: media_app }
`

const lintWarningConfig = `version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    allowed_cidrs: ["0.0.0.0/0"]
services:
  - id: media
    sources:
      gatus: { source: gatus, endpoint_key: media_app }
`

// TestRun_LintClean proves the success exit code and the quiet report.
func TestRun_LintClean(t *testing.T) {
	path := writeCheckConfig(t, t.TempDir(), "config.yaml", lintCleanConfig)
	var out, errb bytes.Buffer
	code := run([]string{"--config", path, "--lint"}, nil, &out, &errb)
	if code != 0 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	if !strings.Contains(out.String(), "lint: no warnings") {
		t.Fatalf("out=%s", out.String())
	}
}

// TestRun_LintWarnings proves the warning exit code and the stable code in the
// human report.
func TestRun_LintWarnings(t *testing.T) {
	path := writeCheckConfig(t, t.TempDir(), "config.yaml", lintWarningConfig)
	var out, errb bytes.Buffer
	code := run([]string{"--config", path, "--lint"}, nil, &out, &errb)
	if code != 1 {
		t.Fatalf("code=%d out=%s err=%s", code, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), "[broad_cidr]") {
		t.Fatalf("out=%s", out.String())
	}
	if !strings.Contains(out.String(), "lint: 1 warning") {
		t.Fatalf("out=%s", out.String())
	}
}

// TestRun_LintJSON proves the optional JSON output and its shape.
func TestRun_LintJSON(t *testing.T) {
	path := writeCheckConfig(t, t.TempDir(), "config.yaml", lintWarningConfig)
	var out, errb bytes.Buffer
	code := run([]string{"--config", path, "--lint", "--json"}, nil, &out, &errb)
	if code != 1 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	var report struct {
		Findings []struct {
			Code string `json:"code"`
			Path string `json:"path"`
			Note string `json:"note"`
		} `json:"findings"`
		WarningCount int `json:"warning_count"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("stdout is not JSON: %v %q", err, out.String())
	}
	if report.WarningCount != 1 || len(report.Findings) != 1 {
		t.Fatalf("report=%+v", report)
	}
	if report.Findings[0].Code != "broad_cidr" || report.Findings[0].Path == "" || report.Findings[0].Note == "" {
		t.Fatalf("finding=%+v", report.Findings[0])
	}
}

// TestRun_LintJSONClean proves that a clean JSON report holds an empty array,
// not null.
func TestRun_LintJSONClean(t *testing.T) {
	path := writeCheckConfig(t, t.TempDir(), "config.yaml", lintCleanConfig)
	var out, errb bytes.Buffer
	code := run([]string{"--config", path, "--lint", "--json"}, nil, &out, &errb)
	if code != 0 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	if !strings.Contains(out.String(), `"findings": []`) {
		t.Fatalf("out=%s", out.String())
	}
	if !strings.Contains(out.String(), `"warning_count": 0`) {
		t.Fatalf("out=%s", out.String())
	}
}

// TestRun_LintInvalidConfig proves the error exit code on an invalid
// configuration.
func TestRun_LintInvalidConfig(t *testing.T) {
	path := writeCheckConfig(t, t.TempDir(), "bad.yaml", "version: 99\nsources: {}\n")
	var out, errb bytes.Buffer
	if code := run([]string{"--config", path, "--lint"}, nil, &out, &errb); code != 2 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
}

// TestRun_LintConflicts proves the usage errors of the lint mode.
func TestRun_LintConflicts(t *testing.T) {
	path := writeCheckConfig(t, t.TempDir(), "config.yaml", lintCleanConfig)
	tests := [][]string{
		{"--config", path, "--lint", "--validate"},
		{"--config", path, "--lint", "--doctor"},
		{"--config", path, "--lint", "--migrate"},
		{"--config", path, "--lint", "--output", filepath.Join(t.TempDir(), "out.yaml")},
		{"--config", path, "--lint", "--output", ""},
		{"--config", path, "--lint", "--force"},
		{"--config", path, "--lint", "--redact-test"},
		{"--lint"},
	}
	for _, args := range tests {
		var out, errb bytes.Buffer
		if code := run(args, nil, &out, &errb); code != 2 {
			t.Fatalf("args=%v code=%d err=%s", args, code, errb.String())
		}
		if errb.Len() == 0 {
			t.Fatalf("args=%v has no diagnostic", args)
		}
	}
}

// TestRun_LintDoesNotResolveCredentials proves that the lint command reads no
// credential. With the token environment variable unset, --validate fails
// while --lint succeeds. With the variable set to a canary, the canary value
// reaches neither stream. The failure mode is a secret resolution or an
// upstream request inside an offline command, which no End-to-End test can
// see.
func TestRun_LintDoesNotResolveCredentials(t *testing.T) {
	_ = os.Unsetenv("EXAMPLE_LINT_SURELY_UNSET_ENV")
	raw := `version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    token_env: EXAMPLE_LINT_SURELY_UNSET_ENV
services:
  - id: media
    sources:
      gatus: { source: gatus, endpoint_key: media_app }
`
	path := writeCheckConfig(t, t.TempDir(), "config.yaml", raw)
	var out, errb bytes.Buffer
	if code := run([]string{"--config", path, "--validate"}, nil, &out, &errb); code == 0 {
		t.Fatal("validate succeeded with an unset token environment variable")
	}
	out.Reset()
	errb.Reset()
	if code := run([]string{"--config", path, "--lint"}, nil, &out, &errb); code != 0 {
		t.Fatalf("lint code=%d err=%s", code, errb.String())
	}

	t.Setenv("EXAMPLE_LINT_SURELY_UNSET_ENV", "EXAMPLE-LINT-CANARY-VALUE")
	out.Reset()
	errb.Reset()
	if code := run([]string{"--config", path, "--lint"}, nil, &out, &errb); code != 0 {
		t.Fatalf("lint code=%d err=%s", code, errb.String())
	}
	if strings.Contains(out.String(), "EXAMPLE-LINT-CANARY-VALUE") ||
		strings.Contains(errb.String(), "EXAMPLE-LINT-CANARY-VALUE") {
		t.Fatalf("the canary value leaked: out=%q err=%q", out.String(), errb.String())
	}
}

const migrateConfig = `version: 1
sources:
  docker:
    kind: docker
    base_url: https://docker.example.internal
    api_version: 1.56
services:
  - id: media
    sources:
      docker: { source: docker, container_name: app }
`

// TestRun_MigrateDryRun proves the dry-run output and that the input file
// stays byte for byte unchanged.
func TestRun_MigrateDryRun(t *testing.T) {
	path := writeCheckConfig(t, t.TempDir(), "config.yaml", migrateConfig)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := run([]string{"--config", path, "--migrate"}, nil, &out, &errb)
	if code != 0 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	for _, want := range []string{
		"migration dry-run", "[api_version_normalized]", "api_version: v1.56",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("out does not contain %q:\n%s", want, out.String())
		}
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("the dry-run changed the input file")
	}
}

// TestRun_MigrateNoChanges proves the report when the configuration already
// matches the current schema form.
func TestRun_MigrateNoChanges(t *testing.T) {
	path := writeCheckConfig(t, t.TempDir(), "config.yaml", lintCleanConfig)
	var out, errb bytes.Buffer
	code := run([]string{"--config", path, "--migrate"}, nil, &out, &errb)
	if code != 0 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	if !strings.Contains(out.String(), "no changes") {
		t.Fatalf("out=%s", out.String())
	}
}

// TestRun_MigrateNoteOnlyProvesNoChanges proves that a migration with only
// note entries still prints the no-changes summary. A note explains an older
// form that the migration keeps and edits no value, so the report must state
// that no value changed. The failure mode is a report that never says it,
// which no End-to-End test asserts.
func TestRun_MigrateNoteOnlyProvesNoChanges(t *testing.T) {
	_ = os.Unsetenv("EXAMPLE_MIGRATE_NOTE_ENV")
	raw := `version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    token_env: EXAMPLE_MIGRATE_NOTE_ENV
services:
  - id: media
    sources:
      gatus: { source: gatus, endpoint_key: media_app }
`
	path := writeCheckConfig(t, t.TempDir(), "config.yaml", raw)
	var out, errb bytes.Buffer
	code := run([]string{"--config", path, "--migrate"}, nil, &out, &errb)
	if code != 0 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	if !strings.Contains(out.String(), "[legacy_token_fields]") {
		t.Fatalf("out=%s", out.String())
	}
	if strings.Contains(out.String(), "change [") {
		t.Fatalf("out claims a change:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "no changes") {
		t.Fatalf("out does not state that no value changed:\n%s", out.String())
	}
}

// TestRun_MigrateWritesOutput proves the write path: a new owner-only file
// with the migrated content, and an unchanged input file.
func TestRun_MigrateWritesOutput(t *testing.T) {
	dir := t.TempDir()
	path := writeCheckConfig(t, dir, "config.yaml", migrateConfig)
	output := filepath.Join(dir, "migrated.yaml")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := run([]string{"--config", path, "--migrate", "--output", output}, nil, &out, &errb)
	if code != 0 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	if !strings.Contains(out.String(), "Wrote "+output) {
		t.Fatalf("out=%s", out.String())
	}
	info, err := os.Lstat(output)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode=%v", info.Mode())
	}
	raw, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "api_version: v1.56") {
		t.Fatalf("output=%s", raw)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("the write changed the input file")
	}
}

// TestRun_MigrateRefusesExistingOutput proves the force rule and that the
// existing file stays unchanged.
func TestRun_MigrateRefusesExistingOutput(t *testing.T) {
	dir := t.TempDir()
	path := writeCheckConfig(t, dir, "config.yaml", migrateConfig)
	output := writeCheckConfig(t, dir, "migrated.yaml", "old content\n")
	var out, errb bytes.Buffer
	code := run([]string{"--config", path, "--migrate", "--output", output}, nil, &out, &errb)
	if code != 2 {
		t.Fatalf("code=%d out=%s err=%s", code, out.String(), errb.String())
	}
	raw, err := os.ReadFile(output)
	if err != nil || string(raw) != "old content\n" {
		t.Fatalf("existing output changed: %q %v", raw, err)
	}

	out.Reset()
	errb.Reset()
	code = run([]string{"--config", path, "--migrate", "--output", output, "--force"}, nil, &out, &errb)
	if code != 0 {
		t.Fatalf("force code=%d err=%s", code, errb.String())
	}
	raw, err = os.ReadFile(output)
	if err != nil || !strings.Contains(string(raw), "api_version: v1.56") {
		t.Fatalf("forced output: %q %v", raw, err)
	}
}

// TestRun_MigrateInvalidConfig proves the error exit code.
func TestRun_MigrateInvalidConfig(t *testing.T) {
	path := writeCheckConfig(t, t.TempDir(), "bad.yaml", "version: 99\nsources: {}\n")
	var out, errb bytes.Buffer
	if code := run([]string{"--config", path, "--migrate"}, nil, &out, &errb); code != 2 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
}

// TestRun_MigratePreservesReferences proves that the command output keeps the
// _env and _file references and never resolves them, also when the
// environment variable is unset. The failure mode is a secret value in the
// migrated document or on the terminal.
func TestRun_MigratePreservesReferences(t *testing.T) {
	_ = os.Unsetenv("EXAMPLE_MIGRATE_SURELY_UNSET_ENV")
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte("EXAMPLE-MIGRATE-CANARY-FILE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	raw := `version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    token_env: EXAMPLE_MIGRATE_SURELY_UNSET_ENV
  loki:
    kind: loki
    base_url: https://loki.example.internal
    auth:
      scheme: basic
      username: operator
      password_file: ` + tokenFile + `
services:
  - id: media
    sources:
      gatus: { source: gatus, endpoint_key: media_app }
  - id: logs
    sources:
      loki: { source: loki, selector: '{container="app"}' }
`
	path := writeCheckConfig(t, dir, "config.yaml", raw)
	var out, errb bytes.Buffer
	code := run([]string{"--config", path, "--migrate"}, nil, &out, &errb)
	if code != 0 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	for _, want := range []string{
		"token_env: EXAMPLE_MIGRATE_SURELY_UNSET_ENV",
		"password_file: " + tokenFile,
		"[legacy_token_fields]",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("out does not contain %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "EXAMPLE-MIGRATE-CANARY-FILE") {
		t.Fatalf("the file content leaked: %s", out.String())
	}

	t.Setenv("EXAMPLE_MIGRATE_SURELY_UNSET_ENV", "EXAMPLE-MIGRATE-CANARY-ENV-VALUE")
	out.Reset()
	errb.Reset()
	if code := run([]string{"--config", path, "--migrate"}, nil, &out, &errb); code != 0 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	if strings.Contains(out.String(), "EXAMPLE-MIGRATE-CANARY-ENV-VALUE") ||
		strings.Contains(errb.String(), "EXAMPLE-MIGRATE-CANARY-ENV-VALUE") {
		t.Fatalf("the environment value leaked: out=%q err=%q", out.String(), errb.String())
	}
}

// TestRun_MigrateInterruptedWrite proves that a failed write keeps the old
// output file and leaves no temporary file. The failure mode is a partial
// migrated file at the output path.
func TestRun_MigrateInterruptedWrite(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := writeCheckConfig(t, t.TempDir(), "config.yaml", migrateConfig)
	output := filepath.Join(dir, "migrated.yaml")
	if err := os.WriteFile(output, []byte("old content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	var out, errb bytes.Buffer
	code := run([]string{"--config", path, "--migrate", "--output", output, "--force"}, nil, &out, &errb)
	if code != 1 {
		t.Fatalf("code=%d out=%s err=%s", code, out.String(), errb.String())
	}
	raw, err := os.ReadFile(output)
	if err != nil || string(raw) != "old content\n" {
		t.Fatalf("old file changed: %q %v", raw, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "migrated.yaml" {
		t.Fatalf("temporary file left behind: %v", entries)
	}
}

// TestRun_MigrateRefusesAControlCharacter proves that the migrate command
// refuses a control character in the output path with the same rule as
// --init. A control character could forge the report lines or write a file
// whose name splits a log line. The failure mode is a written file with a
// control character in its name and a report that reads as two lines.
func TestRun_MigrateRefusesAControlCharacter(t *testing.T) {
	dir := t.TempDir()
	path := writeCheckConfig(t, t.TempDir(), "config.yaml", migrateConfig)
	for _, name := range []string{"a\nb.yaml", "a\x1b[31m.yaml", "a\u009bb.yaml"} {
		var out, errb bytes.Buffer
		code := run([]string{"--config", path, "--migrate", "--output", filepath.Join(dir, name)}, nil, &out, &errb)
		if code != 2 || out.Len() != 0 || !strings.Contains(errb.String(), "control character") || strings.Contains(errb.String(), name) {
			t.Errorf("name=%q code=%d out=%q err=%q", name, code, out.String(), errb.String())
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("entries=%v error=%v", entries, err)
	}
}

// TestRun_MigratePaddedAPIVersion proves that a padded api_version is a
// reported change and not a no-changes report. The parser stores the trimmed
// v-prefixed form, so the command must not claim that the file already
// matches the current schema form.
func TestRun_MigratePaddedAPIVersion(t *testing.T) {
	raw := `version: 1
sources:
  docker:
    kind: docker
    base_url: https://docker.example.internal
    api_version: " v1.56 "
services:
  - id: media
    sources:
      docker: { source: docker, container_name: app }
`
	path := writeCheckConfig(t, t.TempDir(), "config.yaml", raw)
	var out, errb bytes.Buffer
	code := run([]string{"--config", path, "--migrate"}, nil, &out, &errb)
	if code != 0 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	if !strings.Contains(out.String(), "[api_version_normalized]") {
		t.Fatalf("out=%s", out.String())
	}
	if strings.Contains(out.String(), "no changes") {
		t.Fatalf("out claims no changes: %s", out.String())
	}
	if !strings.Contains(out.String(), "api_version: v1.56") {
		t.Fatalf("out=%s", out.String())
	}
}

// TestRun_MigrateConflicts proves the usage errors of the migrate mode.
func TestRun_MigrateConflicts(t *testing.T) {
	path := writeCheckConfig(t, t.TempDir(), "config.yaml", migrateConfig)
	tests := [][]string{
		{"--config", path, "--migrate", "--validate"},
		{"--config", path, "--migrate", "--doctor"},
		{"--config", path, "--migrate", "--lint"},
		{"--config", path, "--migrate", "--json"},
		{"--config", path, "--migrate", "--redact-test"},
		{"--config", path, "--migrate", "--force"},
		{"--config", path, "--migrate", "--init", "containers"},
		{"--config", path, "--migrate", "--output", filepath.Join(t.TempDir(), "dest\nname.yaml")},
		{"--config", path, "--migrate", "--output", ""},
		{"--migrate"},
	}
	for _, args := range tests {
		var out, errb bytes.Buffer
		if code := run(args, nil, &out, &errb); code != 2 {
			t.Fatalf("args=%v code=%d err=%s", args, code, errb.String())
		}
		if errb.Len() == 0 {
			t.Fatalf("args=%v has no diagnostic", args)
		}
	}
}

// TestRun_MigrateEmptyOutputRefused proves that an explicitly empty --output
// refuses like the same flag on --lint and --init, instead of silently
// running as a dry run. The failure mode is a command that ignores a flag the
// operator set, which no End-to-End test asserts.
func TestRun_MigrateEmptyOutputRefused(t *testing.T) {
	path := writeCheckConfig(t, t.TempDir(), "config.yaml", migrateConfig)
	var out, errb bytes.Buffer
	code := run([]string{"--config", path, "--migrate", "--output", ""}, nil, &out, &errb)
	if code != 2 {
		t.Fatalf("code=%d out=%s err=%s", code, out.String(), errb.String())
	}
	if !strings.Contains(errb.String(), "--output") {
		t.Fatalf("err=%s", errb.String())
	}
	if strings.Contains(out.String(), "dry-run") {
		t.Fatalf("out claims a dry run: %s", out.String())
	}
}

// failWriter always fails a write, to prove the exit code of an output fault.
type failWriter struct{}

func (failWriter) Write(p []byte) (int, error) { return 0, errors.New("write failed") }

// TestRun_LintJSONOutputFaultExitsOne proves that a JSON report write fault
// exits 1, the same code as --doctor and --migrate for an output fault, and
// not 2, which the documentation reserves for a usage error or an invalid
// configuration. The failure mode is an exit code that tells the operator to
// fix the command line when the command line is correct.
func TestRun_LintJSONOutputFaultExitsOne(t *testing.T) {
	path := writeCheckConfig(t, t.TempDir(), "config.yaml", lintCleanConfig)
	var errb bytes.Buffer
	code := run([]string{"--config", path, "--lint", "--json"}, nil, failWriter{}, &errb)
	if code != 1 {
		t.Fatalf("code=%d err=%s", code, errb.String())
	}
	if !strings.Contains(errb.String(), "lint output failed") {
		t.Fatalf("err=%s", errb.String())
	}
}

// TestRun_LintAndMigrateSendNoRequest proves that neither offline command
// sends an upstream request. A fixture server counts every request, and the
// configuration points each source at it. The failure mode is a network call
// inside a command that the documentation states is offline, which no
// End-to-End test can see because the stdio suite uses local fixtures.
func TestRun_LintAndMigrateSendNoRequest(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	raw := `version: 1
sources:
  gatus:
    kind: gatus
    base_url: ` + server.URL + `
services:
  - id: media
    sources:
      gatus: { source: gatus, endpoint_key: media_app }
`
	path := writeCheckConfig(t, t.TempDir(), "config.yaml", raw)

	for _, args := range [][]string{
		{"--config", path, "--lint"},
		{"--config", path, "--lint", "--json"},
		{"--config", path, "--migrate"},
		{"--config", path, "--migrate", "--output", filepath.Join(t.TempDir(), "out.yaml")},
	} {
		var out, errb bytes.Buffer
		code := run(args, nil, &out, &errb)
		if code != 0 {
			t.Fatalf("args=%v code=%d err=%s", args, code, errb.String())
		}
	}
	if n := requests.Load(); n != 0 {
		t.Fatalf("the offline commands sent %d request(s)", n)
	}
}
