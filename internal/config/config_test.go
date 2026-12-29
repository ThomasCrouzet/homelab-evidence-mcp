package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"gopkg.in/yaml.v3"
)

func TestParse_ValidMinimal(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
services:
  - id: media
    display_name: Media
    sources:
      gatus:
        source: gatus
        endpoint_key: media_app
`)
	cfg, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Limits.DefaultWindow != time.Hour {
		t.Fatalf("default window: %v", cfg.Limits.DefaultWindow)
	}
	if len(cfg.Services) != 1 || cfg.Services[0].ID != "media" {
		t.Fatalf("services: %+v", cfg.Services)
	}
}

func TestParse_DockerAPIVersion(t *testing.T) {
	base := `
version: 1
sources:
  docker:
    kind: docker
    base_url: %s
%s
services:
  - id: app
    sources:
      docker: { source: docker, container_name: app }
`
	cfg, err := Parse([]byte(fmt.Sprintf(base, "http://docker.example.internal", "    api_version: 1.56")))
	if err != nil {
		t.Fatalf("valid api_version: %v", err)
	}
	if cfg.Sources["docker"].APIVersion != "v1.56" {
		t.Fatalf("api_version=%q", cfg.Sources["docker"].APIVersion)
	}
	for name, tc := range map[string]struct {
		baseURL string
		extra   string
	}{
		"non docker": {baseURL: "http://docker.example.internal", extra: "    api_version: 1.56"},
		"bad value":  {baseURL: "http://docker.example.internal", extra: "    api_version: latest"},
		"duplicate":  {baseURL: "http://docker.example.internal/v1.56", extra: "    api_version: v1.56"},
	} {
		t.Run(name, func(t *testing.T) {
			raw := fmt.Sprintf(base, tc.baseURL, tc.extra)
			if name == "non docker" {
				raw = strings.Replace(raw, "kind: docker", "kind: gatus", 1)
			}
			if _, err := Parse([]byte(raw)); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestParse_RejectsTemplate(t *testing.T) {
	_, err := Parse([]byte("version: 1\nsources: {{ . }}"))
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestParse_RejectsBadServiceID(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
services:
  - id: "BAD ID"
    sources:
      gatus:
        source: gatus
        endpoint_key: x
`)
	_, err := Parse(raw)
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestParse_RejectsUnknownSourceRef(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
services:
  - id: media
    sources:
      gatus:
        source: missing
        endpoint_key: x
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "unknown source") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_RejectsUserinfo(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://user:pass@gatus.example.internal
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "userinfo") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_EvidenceCacheMaxZeroDisables(t *testing.T) {
	raw := []byte(`
version: 1
limits:
  evidence_cache_max: 0
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
`)
	cfg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Limits.EvidenceCacheMax != 0 {
		t.Fatalf("want 0 to deactivate cache, got %d", cfg.Limits.EvidenceCacheMax)
	}
}

func TestParse_RejectsSecretInURL(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  hc:
    kind: healthchecks
    base_url: https://hc.example.internal?token=supersecretvalue
    token_env: HC_TOKEN
services: []
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "query strings are not allowed") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_RejectsUnsafeBasePath(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal/api/%2e%2e/admin
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "dot segment") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_RejectsAuthHeaderLiteral(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    headers:
      Authorization: Bearer abcdefghijklmnopqrstuvwxyz
services: []
`)
	_, err := Parse(raw)
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestParse_RejectsUnknownField(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    base_urll: https://typo.example.internal
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "unknown key in sources.gatus") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_DoesNotLeakInvalidScalarInError(t *testing.T) {
	const secret = "not-a-real-secret-value"
	raw := []byte(`
version: 1
limits:
  max_log_lines: ` + secret + `
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
`)
	_, err := Parse(raw)
	if err == nil {
		t.Fatal("expected a type error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("value leaked: %v", err)
	}
}

func TestParse_RejectsMultipleDocuments(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
---
version: 1
sources:
  other:
    kind: gatus
    base_url: https://other.example.internal
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "multiple YAML documents") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_RejectsSensitiveStaticHeader(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    headers:
      X-Auth-Token: short
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "authentication headers") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_RejectsReservedHeader(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    headers:
      Connection: keep-alive
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "reserved header name") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_RejectsCaseInsensitiveDuplicateHeaders(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    headers:
      X-Scope: first
      x-scope: second
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "duplicate header name") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_RejectsInvalidTokenEnv(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    token_env: "BAD NAME"
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "environment variable name") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_TokenHeaderRequiresTokenSource(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    token_header: X-Custom-Auth
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "requires token_env or token_file") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_LokiSelector(t *testing.T) {
	good := []byte(`
version: 1
sources:
  loki:
    kind: loki
    base_url: https://loki.example.internal
services:
  - id: app
    sources:
      loki:
        source: loki
        selector: '{app="x",host="y"} |= "error"'
        retention: 24h
`)
	if _, err := Parse(good); err != nil {
		t.Fatalf("good selector: %v", err)
	}
	bad := []byte(`
version: 1
sources:
  loki:
    kind: loki
    base_url: https://loki.example.internal
services:
  - id: app
    sources:
      loki:
        source: loki
        selector: '{app="x"} | json | line_format "{{.msg}}"'
`)
	if _, err := Parse(bad); err == nil {
		t.Fatal("expected bad selector rejection")
	}
	withControl := strings.ReplaceAll(string(good), `{app="x",host="y"} |= "error"`, "{app=\"x\u007fy\"}")
	if _, err := Parse([]byte(withControl)); err == nil {
		t.Fatal("control character must not be accepted")
	}
}

func TestParse_HealthchecksRequiresToken(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  hc:
    kind: healthchecks
    base_url: https://hc.example.internal
services: []
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "token") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_RejectsBlankTokenFile(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  hc:
    kind: healthchecks
    base_url: https://hc.example.internal
    token_file: "   "
services: []
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "token_file") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_RejectsBlankHealthchecksBinding(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  hc:
    kind: healthchecks
    base_url: https://hc.example.internal
    token_env: HC_TOKEN
services:
  - id: backup
    sources:
      healthchecks:
        source: hc
        check_name: "   "
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "check_name, check_uuid, check_unique_key, or check_tags required") {
		t.Fatalf("got %v", err)
	}
}

func healthchecksConfig(binding string) []byte {
	return []byte(`
version: 1
sources:
  hc:
    kind: healthchecks
    base_url: https://hc.example.internal
    token_env: HC_TOKEN
services:
  - id: backup
    sources:
      healthchecks:
        source: hc
` + binding)
}

func TestParse_AcceptsReadOnlyUniqueKey(t *testing.T) {
	cfg, err := Parse(healthchecksConfig("        check_unique_key: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Services[0].Sources.Binding("healthchecks").(HealthchecksRef).CheckUniqueKey; got != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("unique key=%q", got)
	}
}

func TestParse_RejectsConflictingHealthchecksIdentities(t *testing.T) {
	_, err := Parse(healthchecksConfig(`        check_uuid: 11111111-1111-1111-1111-111111111111
        check_unique_key: aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
`))
	if err == nil || !strings.Contains(err.Error(), "set only one of check_uuid or check_unique_key") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_RejectsUnsafeUniqueKey(t *testing.T) {
	_, err := Parse(healthchecksConfig("        check_unique_key: \"../other\"\n"))
	if err == nil || !strings.Contains(err.Error(), "check_unique_key") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_EvidenceCacheByteBudget(t *testing.T) {
	base := func(value string) []byte {
		return []byte(`
version: 1
limits:
` + value + `
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
services: []
`)
	}
	cfg, err := Parse(base("  evidence_cache_ttl: 5m"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Limits.EvidenceCacheMaxBytes != 8<<20 {
		t.Fatalf("default=%d", cfg.Limits.EvidenceCacheMaxBytes)
	}
	cfg, err = Parse(base("  evidence_cache_max_bytes: 4096"))
	if err != nil || cfg.Limits.EvidenceCacheMaxBytes != 4096 {
		t.Fatalf("value=%d err=%v", cfg.Limits.EvidenceCacheMaxBytes, err)
	}
	for _, value := range []string{"  evidence_cache_max_bytes: 4095", "  evidence_cache_max_bytes: 67108865"} {
		if _, err := Parse(base(value)); err == nil {
			t.Fatalf("%s was accepted", value)
		}
	}
}

func TestParse_RejectsOversizedPublicFields(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
services:
  - id: app
    display_name: "` + strings.Repeat("x", 257) + `"
    sources:
      gatus:
        source: gatus
        endpoint_key: "` + strings.Repeat("y", 257) + `"
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "display_name") || !strings.Contains(err.Error(), "endpoint_key") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_RejectsOversizedSourceReferenceAndRedaction(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
redact:
  - regex: "` + strings.Repeat("x", 4097) + `"
services:
  - id: app
    sources:
      gatus:
        source: ` + strings.Repeat("g", 257) + `
        endpoint_key: app
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "invalid source reference") ||
		!strings.Contains(err.Error(), "4096") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_RejectsExcessiveCardinality(t *testing.T) {
	var raw strings.Builder
	raw.WriteString("version: 1\nsources:\n")
	for i := 0; i < maxSources+1; i++ {
		fmt.Fprintf(&raw, "  source%d:\n    kind: gatus\n    base_url: https://source%d.example.internal\n", i, i)
		if i == 0 {
			raw.WriteString("    headers:\n")
			for j := 0; j < maxHeadersPerSource+1; j++ {
				fmt.Fprintf(&raw, "      X-Test-%d: value\n", j)
			}
		}
	}
	raw.WriteString("services:\n")
	for i := 0; i < maxServices+1; i++ {
		fmt.Fprintf(&raw, "  - id: service-%d\n", i)
	}
	raw.WriteString("redact:\n")
	for i := 0; i < maxRedactRules+1; i++ {
		fmt.Fprintf(&raw, "  - exact: value-%d\n", i)
	}
	_, err := Parse([]byte(raw.String()))
	if err == nil ||
		!strings.Contains(err.Error(), "at most 64 sources") ||
		!strings.Contains(err.Error(), "at most 64 headers") ||
		!strings.Contains(err.Error(), "at most 1000 services") ||
		!strings.Contains(err.Error(), "at most 128 rules") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_DuplicateServiceID(t *testing.T) {
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
services:
  - id: a
  - id: a
`)
	_, err := Parse(raw)
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("got %v", err)
	}
}

func TestParse_WindowBounds(t *testing.T) {
	raw := []byte(`
version: 1
limits:
  default_window: 48h
  max_incident_window: 24h
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
services: []
`)
	_, err := Parse(raw)
	if err == nil {
		t.Fatal("expected default > max error")
	}
}

func TestLoadFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "c.yaml")
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: http://127.0.0.1:9
services: []
`)
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Version != 1 {
		t.Fatal(cfg.Version)
	}
}

func TestExampleConfigParses(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(raw); err != nil {
		t.Fatalf("config.example.yaml: %v", err)
	}
}

func TestConfigSchemaIsValidJSON(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var schema any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("config.schema.json: %v", err)
	}
}

func TestLoadFile_RejectsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.yaml")
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: http://127.0.0.1:9
`)
	if err := os.WriteFile(target, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.yaml")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	_, err := LoadFile(link)
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink rejection, got %v", err)
	}
}

func TestLoadFile_RejectsGroupOrWorldAccessible(t *testing.T) {
	dir := t.TempDir()
	raw := []byte(`
version: 1
sources:
  gatus:
    kind: gatus
    base_url: http://127.0.0.1:9
services: []
`)
	// Make sure that LoadFile gives an error for mode 0644.
	loose := filepath.Join(dir, "loose.yaml")
	if err := os.WriteFile(loose, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(loose, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadFile(loose)
	if err == nil || !strings.Contains(err.Error(), "group or world accessible") {
		t.Fatalf("expected permission error, got %v", err)
	}

	// Make sure that LoadFile can read mode 0600.
	tight := filepath.Join(dir, "tight.yaml")
	if err := os.WriteFile(tight, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tight, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(tight)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Version != 1 {
		t.Fatal(cfg.Version)
	}
}

func TestResolveToken_Env(t *testing.T) {
	t.Setenv("HC_TEST_TOKEN", "tok-value-xyz")
	tok, err := ResolveToken(Source{TokenEnv: "HC_TEST_TOKEN"})
	if err != nil || tok != "tok-value-xyz" {
		t.Fatalf("%q %v", tok, err)
	}
}

func TestResolveToken_RejectsBlankEnv(t *testing.T) {
	t.Setenv("HC_TEST_TOKEN", "   ")
	if _, err := ResolveToken(Source{TokenEnv: "HC_TEST_TOKEN"}); err == nil {
		t.Fatal("expected blank environment variable rejection")
	}
}

func TestResolveToken_FilePerms(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "tok")
	if err := os.WriteFile(p, []byte("secret-token\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := ResolveToken(Source{TokenFile: p})
	if err == nil || !strings.Contains(err.Error(), "group or world") {
		t.Fatalf("got %v", err)
	}
	if err := os.Chmod(p, 0o600); err != nil {
		t.Fatal(err)
	}
	tok, err := ResolveToken(Source{TokenFile: p})
	if err != nil || tok != "secret-token" {
		t.Fatalf("%q %v", tok, err)
	}
}

func TestResolveToken_RejectsEmptyFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "tok")
	if err := os.WriteFile(p, []byte(" \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveToken(Source{TokenFile: p}); err == nil {
		t.Fatal("expected empty token file rejection")
	}
}

func TestResolveToken_RejectsFileURLHost(t *testing.T) {
	if _, err := ResolveToken(Source{TokenFile: "file://remote.example/secret"}); err == nil {
		t.Fatal("expected token file URL host rejection")
	}
}

func FuzzParse(f *testing.F) {
	f.Add([]byte("version: 1\nsources: {}\nservices: []\n"))
	f.Add([]byte("version: 1\nsources:\n  a:\n    kind: gatus\n    base_url: https://x\n"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		_, _ = Parse(raw)
	})
}

func TestParse_IncidentResponseByteBudget(t *testing.T) {
	base := func(value string) []byte {
		return []byte(`
version: 1
limits:
` + value + `
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
services: []
`)
	}
	cfg, err := Parse(base("  default_window: 1h"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Limits.MaxIncidentBytes != 256<<10 {
		t.Fatalf("default=%d", cfg.Limits.MaxIncidentBytes)
	}
	cfg, err = Parse(base("  max_incident_response_bytes: 8192"))
	if err != nil || cfg.Limits.MaxIncidentBytes != 8192 {
		t.Fatalf("value=%d err=%v", cfg.Limits.MaxIncidentBytes, err)
	}
	for _, value := range []string{"  max_incident_response_bytes: 8191", "  max_incident_response_bytes: 4194305"} {
		if _, err := Parse(base(value)); err == nil {
			t.Fatalf("%s was accepted", value)
		}
	}
}

func TestParse_HealthchecksHistoryMode(t *testing.T) {
	cfg, err := Parse(healthchecksConfig("        check_name: backup\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Services[0].Sources.Binding("healthchecks").(HealthchecksRef).HistoryMode; got != "snapshot" {
		t.Fatalf("default history mode=%q", got)
	}
	cfg, err = Parse(healthchecksConfig("        check_name: backup\n        history_mode: transitions\n"))
	if err != nil || cfg.Services[0].Sources.Binding("healthchecks").(HealthchecksRef).HistoryMode != "transitions" {
		t.Fatalf("history mode=%q err=%v", cfg.Services[0].Sources.Binding("healthchecks").(HealthchecksRef).HistoryMode, err)
	}
	if _, err := Parse(healthchecksConfig("        check_name: backup\n        history_mode: full\n")); err == nil {
		t.Fatal("invalid history mode was accepted")
	}
}

func TestParse_RejectsLokiCategorizedEncoding(t *testing.T) {
	raw := `
version: 1
sources:
  loki:
    kind: loki
    base_url: https://loki.example.internal
    headers:
      X-Loki-Response-Encoding-Flags: categorize-labels
services: []
`
	if _, err := Parse([]byte(raw)); err == nil {
		t.Fatal("unsupported Loki categorized encoding was accepted")
	}
}

func TestParse_AllowsInertMarkersInCommentsAndStrings(t *testing.T) {
	raw := []byte(`
# include: an example source here in documentation
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
services:
  - id: api
    display_name: "literal ${VAR} and {{ template }} and include: text"
    sources:
      gatus: { source: gatus, endpoint_key: api }
`)
	if _, err := Parse(raw); err != nil {
		t.Fatalf("inert markers were rejected: %v", err)
	}
}

func TestParse_RejectsUnsafeYAMLTags(t *testing.T) {
	for _, raw := range []string{
		"version: 1\nsources: !!python/object:os.system {}\n",
		"version: 1\nsources: !include other.yaml\n",
	} {
		if _, err := Parse([]byte(raw)); err == nil {
			t.Fatalf("unsafe tag was accepted: %q", raw)
		}
	}
}

func TestConfigExample_SchemaAndRuntimeParity(t *testing.T) {
	schemaRaw, err := os.ReadFile("../../config.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(schemaRaw, &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatalf("schema does not resolve: %v", err)
	}
	example, err := os.ReadFile("../../config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(example); err != nil {
		t.Fatalf("runtime rejected the shipped example: %v", err)
	}
	var doc any
	if err := yaml.Unmarshal(example, &doc); err != nil {
		t.Fatal(err)
	}
	asJSON, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var value any
	if err := json.Unmarshal(asJSON, &value); err != nil {
		t.Fatal(err)
	}
	if err := resolved.Validate(value); err != nil {
		t.Fatalf("schema rejected the shipped example: %v", err)
	}

	// An unknown root key fails both layers.
	unknown := []byte("version: 1\nunknown_key: true\nsources: {}\n")
	if _, err := Parse(unknown); err == nil {
		t.Fatal("runtime accepted an unknown key")
	}
	doc = nil
	if err := yaml.Unmarshal(unknown, &doc); err != nil {
		t.Fatal(err)
	}
	asJSON, _ = json.Marshal(doc)
	_ = json.Unmarshal(asJSON, &value)
	if err := resolved.Validate(value); err == nil {
		t.Fatal("schema accepted an unknown key")
	}
}

func TestParse_AllowedCIDRs(t *testing.T) {
	base := `
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
%s
services: []
`
	raw := fmt.Sprintf(base, "    allowed_cidrs: [\"192.0.2.0/24\", \"2001:db8::/32\"]")
	cfg, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("valid CIDRs rejected: %v", err)
	}
	if len(cfg.Sources["gatus"].AllowedCIDRs) != 2 {
		t.Fatalf("cidrs=%v", cfg.Sources["gatus"].AllowedCIDRs)
	}
	for _, bad := range []string{"not-a-cidr", "192.0.2.1"} {
		raw := fmt.Sprintf(base, fmt.Sprintf("    allowed_cidrs: [%q]", bad))
		if _, err := Parse([]byte(raw)); err == nil {
			t.Fatalf("invalid CIDR %q was accepted", bad)
		}
	}
}

func TestParse_RejectsRequestOverrideHeaders(t *testing.T) {
	base := `
version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
%s
services: []
`
	for _, header := range []string{
		"X-HTTP-Method-Override", "X-HTTP-Method", "X-Method-Override",
		"X-Original-URL", "X-Rewrite-URL", "X-Forwarded-Method",
		"Accept-Encoding", "Range", "If-None-Match", "If-Modified-Since",
	} {
		t.Run(header, func(t *testing.T) {
			raw := fmt.Sprintf(base, fmt.Sprintf("    headers:\n      %s: value", header))
			if _, err := Parse([]byte(raw)); err == nil {
				t.Fatalf("%s was accepted", header)
			}
		})
	}
	// A tenant header that does not change the method or target remains valid.
	raw := fmt.Sprintf(base, "    headers:\n      X-Scope-OrgID: tenant-a")
	if _, err := Parse([]byte(raw)); err != nil {
		t.Fatalf("benign tenant header rejected: %v", err)
	}
	// token_header uses the same policy.
	raw = fmt.Sprintf(base, "    token_env: TEST_TOKEN\n    token_header: X-HTTP-Method-Override")
	if _, err := Parse([]byte(raw)); err == nil {
		t.Fatal("token_header override was accepted")
	}
}

// TestResolveToken_RejectsControlCharacter detects a legacy token that can
// never go into a request header. The error must not repeat the value.
func TestResolveToken_RejectsControlCharacter(t *testing.T) {
	value := "abc" + "\n" + "defghijk"
	t.Setenv("HC_TEST_TOKEN", value)
	_, err := ResolveToken(Source{TokenEnv: "HC_TEST_TOKEN"})
	if err == nil || !strings.Contains(err.Error(), "control characters") {
		t.Fatalf("env token with a newline: %v", err)
	}
	if strings.Contains(err.Error(), "defghijk") {
		t.Fatalf("the error repeats the value: %v", err)
	}
	p := filepath.Join(t.TempDir(), "tok")
	if err := os.WriteFile(p, []byte(value+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = ResolveToken(Source{TokenFile: p})
	if err == nil || !strings.Contains(err.Error(), "control characters") {
		t.Fatalf("file token with a newline: %v", err)
	}
	if strings.Contains(err.Error(), "defghijk") {
		t.Fatalf("the error repeats the value: %v", err)
	}
	// A short token keeps working. Existing configurations stay valid.
	t.Setenv("HC_TEST_TOKEN", "abc")
	if tok, err := ResolveToken(Source{TokenEnv: "HC_TEST_TOKEN"}); err != nil || tok != "abc" {
		t.Fatalf("short token: %q %v", tok, err)
	}
}

// TestParse_AcceptsTenantHeaderValue detects a routing header that looks like
// a credential to the length rule only.
func TestParse_AcceptsTenantHeaderValue(t *testing.T) {
	headerConfig := func(value string) []byte {
		return []byte(`
version: 1
sources:
  loki:
    kind: loki
    base_url: https://loki.example.internal
    headers:
      X-Scope-OrgID: ` + value + `
`)
	}
	if _, err := Parse(headerConfig("homelab-monitoring-prod")); err != nil {
		t.Fatalf("tenant header refused: %v", err)
	}
	for name, value := range map[string]string{
		"hex":                "9f8e7d6c5b4a39281706f5e4d3c2b1a0",
		"base64":             "c2VjcmV0dmFsdWUxMjM0NTY3ODkw",
		"uuid":               "11111111-2222-3333-4444-555555555555",
		"mixed case":         "Homelab-Monitoring-Prod",
		"one long segment":   "homelabmonitoringproduction",
		"digit in a segment": "homelab-monitor1ng-prod",
		"long digit group":   "homelab-service-12345-prod",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(headerConfig(value))
			if err == nil || !strings.Contains(err.Error(), "looks like a literal secret") {
				t.Fatalf("value %q: %v", value, err)
			}
		})
	}
}

// TestParse_ReportsUnknownAuthKeyWithNonScalarValue detects a value type error
// that hides an unknown key.
func TestParse_ReportsUnknownAuthKeyWithNonScalarValue(t *testing.T) {
	for name, block := range map[string]string{
		"list": "      scheme: bearer\n      hijack: [EXAMPLEVALUE]\n",
		"map":  "      scheme: bearer\n      hijack: { a: EXAMPLEVALUE }\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(authSourceYAML("main", block))
			if err == nil || !strings.Contains(err.Error(), "unknown key") {
				t.Fatalf("got %v", err)
			}
			if strings.Contains(err.Error(), "EXAMPLEVALUE") {
				t.Fatalf("the error repeats a value: %v", err)
			}
		})
	}
	// A known key with a list value keeps its own message.
	_, err := Parse(authSourceYAML("main", "      scheme: bearer\n      token_env: [EXAMPLEVALUE]\n"))
	if err == nil || !strings.Contains(err.Error(), "must be a string") {
		t.Fatalf("known key with a list value: %v", err)
	}
}

// TestParse_TenantExceptionOnlyForScopeOrgID detects a routing-header
// exception that accepts a secret-like value under another header name.
func TestParse_TenantExceptionOnlyForScopeOrgID(t *testing.T) {
	cfg := func(header, value string) []byte {
		return []byte(`
version: 1
sources:
  loki:
    kind: loki
    base_url: https://loki.example.internal
    headers:
      ` + header + `: ` + value + `
`)
	}
	for _, header := range []string{"X-Scope-OrgID", "x-scope-orgid"} {
		if _, err := Parse(cfg(header, "homelab-monitoring-prod")); err != nil {
			t.Fatalf("%s tenant refused: %v", header, err)
		}
	}
	for _, value := range []string{
		"homelab-monitoring-prod",
		"correct-horse-battery-staple",
		"deadbeef-cafebabe-deadbeef",
	} {
		for _, header := range []string{"X-Custom-Header", "X-Tenant-ID"} {
			_, err := Parse(cfg(header, value))
			if err == nil || !strings.Contains(err.Error(), "looks like a literal secret") {
				t.Fatalf("%s with %q: %v", header, value, err)
			}
		}
	}
}

// TestResolveToken_AcceptsHTABInLegacyToken detects a tab that v0.3.0
// accepted. Every other control character stays refused.
func TestResolveToken_AcceptsHTABInLegacyToken(t *testing.T) {
	const value = "abc	defghijk"
	t.Setenv("HC_TEST_TOKEN", value)
	if tok, err := ResolveToken(Source{TokenEnv: "HC_TEST_TOKEN"}); err != nil || tok != value {
		t.Fatalf("env token with a tab: %q %v", tok, err)
	}
	p := filepath.Join(t.TempDir(), "tok")
	if err := os.WriteFile(p, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
	if tok, err := ResolveToken(Source{TokenFile: p}); err != nil || tok != value {
		t.Fatalf("file token with a tab: %q %v", tok, err)
	}
	t.Setenv("HC_TEST_TOKEN", value+"\n")
	if tok, err := ResolveToken(Source{TokenEnv: "HC_TEST_TOKEN"}); err != nil || tok != value {
		t.Fatalf("env token with a trailing newline: %q %v", tok, err)
	}
	for name, bad := range map[string]string{
		"internal newline": "abc\ndefghijk",
		"internal return":  "abc\rdefghijk",
		"internal bell":    "abc\adefghijk",
		"internal esc":     "abc\x1bdefghijk",
		"internal del":     "abc\x7fdefghijk",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("HC_TEST_TOKEN", bad)
			_, err := ResolveToken(Source{TokenEnv: "HC_TEST_TOKEN"})
			if err == nil || !strings.Contains(err.Error(), "control characters") {
				t.Fatalf("%s: %v", name, err)
			}
			if strings.Contains(err.Error(), "defghijk") {
				t.Fatalf("the error repeats the value: %v", err)
			}
		})
	}
}
