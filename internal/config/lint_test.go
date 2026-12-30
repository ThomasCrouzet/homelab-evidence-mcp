package config

import (
	"strings"
	"testing"
)

// lintConfig parses one YAML configuration for the lint tests.
func lintConfig(t *testing.T, raw string) *Config {
	t.Helper()
	cfg, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return cfg
}

// findingCodes gives the codes of the findings, in report order.
func findingCodes(findings []Finding) []string {
	codes := make([]string, 0, len(findings))
	for _, f := range findings {
		codes = append(codes, f.Code)
	}
	return codes
}

const lintBoundGatus = `version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
services:
  - id: media
    sources:
      gatus: { source: gatus, endpoint_key: media_app }
`

// TestLintCleanConfigProvesNoWarnings proves that a plain valid configuration
// produces no finding, so the default values stay quiet.
func TestLintCleanConfigProvesNoWarnings(t *testing.T) {
	findings := Lint(lintConfig(t, lintBoundGatus))
	if len(findings) != 0 {
		t.Fatalf("findings=%v", findings)
	}
}

// TestLintBroadCIDR proves the broad_cidr warning on the unspecified networks
// and no warning on a narrow entry. Each /0 entry covers one address family
// only, because Contains compares the address length with the network length,
// so the note names the family it permits and the family it rejects. The
// failure mode is a note that states a false effect and sends the operator
// away from the cause, which no End-to-End test can see.
func TestLintBroadCIDR(t *testing.T) {
	raw := `version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    allowed_cidrs: ["0.0.0.0/0", "::/0", "10.0.0.0/24"]
services:
  - id: media
    sources:
      gatus: { source: gatus, endpoint_key: media_app }
`
	findings := Lint(lintConfig(t, raw))
	codes := findingCodes(findings)
	if len(codes) != 2 || codes[0] != "broad_cidr" || codes[1] != "broad_cidr" {
		t.Fatalf("codes=%v", codes)
	}
	if findings[0].Path != "sources.gatus.allowed_cidrs[00]" ||
		findings[1].Path != "sources.gatus.allowed_cidrs[01]" {
		t.Fatalf("paths=%q %q", findings[0].Path, findings[1].Path)
	}
	wantIPv4 := "the entry is the unspecified IPv4 network; it permits every IPv4 address and rejects every IPv6 address, so keep one entry per family"
	wantIPv6 := "the entry is the unspecified IPv6 network; it permits every IPv6 address and rejects every IPv4 address, so keep one entry per family"
	if findings[0].Note != wantIPv4 {
		t.Fatalf("note[0]=%q", findings[0].Note)
	}
	if findings[1].Note != wantIPv6 {
		t.Fatalf("note[1]=%q", findings[1].Note)
	}
	// The note names no address value, so a mistaken entry stays private.
	for _, f := range findings {
		if strings.Contains(f.Note, "0.0.0.0") || strings.Contains(f.Note, "::") {
			t.Fatalf("note exposes the entry value: %q", f.Note)
		}
	}
}

// TestLintCacheTTLs proves the two cache TTL warnings and that the defaults
// stay quiet.
func TestLintCacheTTLs(t *testing.T) {
	raw := `version: 1
limits:
  default_window: 30m
  evidence_cache_ttl: 1h
  source_cache_ttl: 5m
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
services:
  - id: media
    sources:
      gatus: { source: gatus, endpoint_key: media_app }
`
	findings := Lint(lintConfig(t, raw))
	codes := findingCodes(findings)
	if len(codes) != 2 {
		t.Fatalf("codes=%v", codes)
	}
	got := map[string]string{}
	for _, f := range findings {
		got[f.Code] = f.Path
	}
	if got["long_evidence_cache_ttl"] != "limits.evidence_cache_ttl" {
		t.Fatalf("got=%v", got)
	}
	if got["long_source_cache_ttl"] != "limits.source_cache_ttl" {
		t.Fatalf("got=%v", got)
	}
}

// TestLintUnboundSource proves the unbound_source warning. The failure mode
// is a configured source that no evidence tool can read, which the stdio
// End-to-End suite does not assert.
func TestLintUnboundSource(t *testing.T) {
	raw := `version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
  loki:
    kind: loki
    base_url: https://loki.example.internal
services:
  - id: media
    sources:
      gatus: { source: gatus, endpoint_key: media_app }
`
	findings := Lint(lintConfig(t, raw))
	codes := findingCodes(findings)
	if len(codes) != 1 || codes[0] != "unbound_source" {
		t.Fatalf("codes=%v", codes)
	}
	if findings[0].Path != "sources.loki" {
		t.Fatalf("path=%q", findings[0].Path)
	}
}

// TestLintDuplicateDestination proves the duplicate_destination warning. The
// note names source identifiers only, never the shared URL, because a URL can
// hold an operator-private host name.
func TestLintDuplicateDestination(t *testing.T) {
	raw := `version: 1
sources:
  alpha:
    kind: gatus
    base_url: https://gatus.example.internal/EXAMPLE-LINT-CANARY
  beta:
    kind: gatus
    base_url: https://gatus.example.internal/EXAMPLE-LINT-CANARY
services:
  - id: media
    sources:
      gatus: { source: alpha, endpoint_key: media_app }
  - id: other
    sources:
      gatus: { source: beta, endpoint_key: other_app }
`
	findings := Lint(lintConfig(t, raw))
	var dup *Finding
	for i := range findings {
		if findings[i].Code == "duplicate_destination" {
			dup = &findings[i]
		}
	}
	if dup == nil {
		t.Fatalf("findings=%v", findings)
	}
	if dup.Path != "sources.beta" {
		t.Fatalf("path=%q", dup.Path)
	}
	if !strings.Contains(dup.Note, "alpha") {
		t.Fatalf("note %q does not name the first source", dup.Note)
	}
	if strings.Contains(dup.Note, "EXAMPLE-LINT-CANARY") ||
		strings.Contains(dup.Note, "gatus.example.internal") {
		t.Fatalf("note exposes the URL: %q", dup.Note)
	}
}

// TestLintRetentionMismatch proves the retention_below_max_window warning on
// a Loki binding whose stated retention is shorter than the largest incident
// window, and no warning when the retention covers the window or is unstated.
func TestLintRetentionMismatch(t *testing.T) {
	short := `version: 1
sources:
  loki:
    kind: loki
    base_url: https://loki.example.internal
services:
  - id: svc
    sources:
      loki: { source: loki, selector: '{container="app"}', retention: 1h }
`
	findings := Lint(lintConfig(t, short))
	codes := findingCodes(findings)
	if len(codes) != 1 || codes[0] != "retention_below_max_window" {
		t.Fatalf("codes=%v", codes)
	}
	if findings[0].Path != "services.svc.sources.loki.retention" {
		t.Fatalf("path=%q", findings[0].Path)
	}

	long := strings.Replace(short, "retention: 1h", "retention: 720h", 1)
	if findings := Lint(lintConfig(t, long)); len(findings) != 0 {
		t.Fatalf("findings=%v", findings)
	}
	unstated := `version: 1
sources:
  loki:
    kind: loki
    base_url: https://loki.example.internal
services:
  - id: svc
    sources:
      loki: { source: loki, selector: '{container="app"}' }
`
	if findings := Lint(lintConfig(t, unstated)); len(findings) != 0 {
		t.Fatalf("findings=%v", findings)
	}
}

// TestLintRetentionMismatchKinds proves the retention_below_max_window warning
// on the Prometheus, Kubernetes, Gotify, and Home Assistant bindings. Their
// windowed reads report retention_limited when the window start predates the
// stated retention. For home_assistant the bound is the smaller of the
// effective max_window and limits.max_incident_window, because that adapter
// clamps the read to its own max_window before the comparison. The failure
// mode is a stated retention that a windowed read can outlive without a
// warning, which no End-to-End test asserts.
func TestLintRetentionMismatchKinds(t *testing.T) {
	prometheus := `version: 1
sources:
  prom:
    kind: prometheus
    base_url: https://prom.example.internal
services:
  - id: svc
    sources:
      prometheus:
        source: prom
        queries:
          - name: up
            query: up
        metrics: [up]
        labels: [job]
        step: 1m
        retention: 6h
`
	findings := Lint(lintConfig(t, prometheus))
	codes := findingCodes(findings)
	if len(codes) != 1 || codes[0] != "retention_below_max_window" {
		t.Fatalf("codes=%v", codes)
	}
	if findings[0].Path != "services.svc.sources.prometheus.retention" {
		t.Fatalf("path=%q", findings[0].Path)
	}

	long := strings.Replace(prometheus, "retention: 6h", "retention: 48h", 1)
	if findings := Lint(lintConfig(t, long)); len(findings) != 0 {
		t.Fatalf("findings=%v", findings)
	}

	kubernetes := `version: 1
sources:
  kube:
    kind: kubernetes
    base_url: https://kube.example.internal
services:
  - id: svc
    sources:
      kubernetes:
        source: kube
        namespaces: [default]
        event_retention: 6h
`
	findings = Lint(lintConfig(t, kubernetes))
	codes = findingCodes(findings)
	if len(codes) != 1 || codes[0] != "retention_below_max_window" {
		t.Fatalf("codes=%v", codes)
	}
	if findings[0].Path != "services.svc.sources.kubernetes.event_retention" {
		t.Fatalf("path=%q", findings[0].Path)
	}

	// The gotify evidence read sets retention_limited from the stated
	// retention, the same as loki. Only its doctor diagnostic clears the
	// verdict, so a short stated retention warns here too.
	gotify := `version: 1
sources:
  gotify:
    kind: gotify
    base_url: https://gotify.example.internal
services:
  - id: svc
    sources:
      gotify:
        source: gotify
        application_id: 7
        retention: 6h
`
	findings = Lint(lintConfig(t, gotify))
	codes = findingCodes(findings)
	if len(codes) != 1 || codes[0] != "retention_below_max_window" {
		t.Fatalf("codes=%v", codes)
	}
	if findings[0].Path != "services.svc.sources.gotify.retention" {
		t.Fatalf("path=%q", findings[0].Path)
	}

	gotifyLong := strings.Replace(gotify, "retention: 6h", "retention: 48h", 1)
	if findings := Lint(lintConfig(t, gotifyLong)); len(findings) != 0 {
		t.Fatalf("findings=%v", findings)
	}

	// The home_assistant adapter clamps the read to its own max_window before
	// the comparison, so the bound is the smaller of the effective max_window
	// and limits.max_incident_window. With no stated max_window the adapter
	// default of 24h applies.
	homeAssistant := `version: 1
sources:
  ha:
    kind: home_assistant
    base_url: https://ha.example.internal
services:
  - id: svc
    sources:
      home_assistant:
        source: ha
        entities: [sensor.cpu_temperature]
        history: true
        history_retention: 6h
`
	findings = Lint(lintConfig(t, homeAssistant))
	codes = findingCodes(findings)
	if len(codes) != 1 || codes[0] != "retention_below_max_window" {
		t.Fatalf("codes=%v", codes)
	}
	if findings[0].Path != "services.svc.sources.home_assistant.history_retention" {
		t.Fatalf("path=%q", findings[0].Path)
	}

	// A stated max_window below the retention bounds the read first, so the
	// retention covers every window that the adapter can request and no
	// warning fires.
	haNarrowWindow := strings.Replace(homeAssistant, "history_retention: 6h",
		"history_retention: 6h\n        max_window: 1h", 1)
	if findings := Lint(lintConfig(t, haNarrowWindow)); len(findings) != 0 {
		t.Fatalf("findings=%v", findings)
	}

	// A stated max_window above limits.max_incident_window does not raise the
	// bound, because the server rejects a larger window before the adapter
	// sees it.
	haWideWindow := strings.Replace(homeAssistant, "history_retention: 6h",
		"history_retention: 6h\n        max_window: 48h", 1)
	findings = Lint(lintConfig(t, haWideWindow))
	codes = findingCodes(findings)
	if len(codes) != 1 || codes[0] != "retention_below_max_window" {
		t.Fatalf("codes=%v", codes)
	}

	// A retention at or above the bound stays quiet.
	haLong := strings.Replace(homeAssistant, "history_retention: 6h", "history_retention: 48h", 1)
	if findings := Lint(lintConfig(t, haLong)); len(findings) != 0 {
		t.Fatalf("findings=%v", findings)
	}
}

// TestLintRetryBudget proves the retry_budget_exceeds_source_timeout warning.
// The failure mode is a retry budget that the per-source timeout always cuts
// short, which no End-to-End test asserts.
func TestLintRetryBudget(t *testing.T) {
	raw := `version: 1
limits:
  per_source_timeout: 3s
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    retry:
      max_attempts: 3
      total_timeout: 30s
services:
  - id: media
    sources:
      gatus: { source: gatus, endpoint_key: media_app }
`
	findings := Lint(lintConfig(t, raw))
	codes := findingCodes(findings)
	if len(codes) != 1 || codes[0] != "retry_budget_exceeds_source_timeout" {
		t.Fatalf("codes=%v", codes)
	}
	if findings[0].Path != "sources.gatus.retry.total_timeout" {
		t.Fatalf("path=%q", findings[0].Path)
	}

	ok := strings.Replace(raw, "total_timeout: 30s", "total_timeout: 2s", 1)
	if findings := Lint(lintConfig(t, ok)); len(findings) != 0 {
		t.Fatalf("findings=%v", findings)
	}
}

// TestLintFindingsAreSortedAndStable proves a deterministic report order, so
// two runs of the command give the same output.
func TestLintFindingsAreSortedAndStable(t *testing.T) {
	raw := `version: 1
limits:
  default_window: 30m
  evidence_cache_ttl: 1h
  source_cache_ttl: 5m
sources:
  zeta:
    kind: gatus
    base_url: https://z.example.internal
    allowed_cidrs: ["0.0.0.0/0"]
  alpha:
    kind: gatus
    base_url: https://z.example.internal
services:
  - id: media
    sources:
      gatus: { source: zeta, endpoint_key: media_app }
`
	cfg := lintConfig(t, raw)
	first := Lint(cfg)
	second := Lint(cfg)
	if len(first) == 0 {
		t.Fatal("no findings")
	}
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("run %d differs: %v vs %v", i, first[i], second[i])
		}
		if i > 0 {
			prev, cur := first[i-1], first[i]
			if prev.Path > cur.Path || (prev.Path == cur.Path && prev.Code > cur.Code) {
				t.Fatalf("findings not sorted at %d: %v then %v", i, prev, cur)
			}
		}
	}
}

// TestLintNeverPrintsValues proves that no finding text carries a configured
// value. The failure mode is a secret or a private host name that reaches a
// terminal or a ticket through a lint report, which End-to-End cannot see.
func TestLintNeverPrintsValues(t *testing.T) {
	raw := `version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://EXAMPLE-LINT-CANARY.example.internal
    allowed_cidrs: ["0.0.0.0/0"]
    headers:
      X-Probe: EXAMPLE canary header value
services:
  - id: media
    sources:
      gatus: { source: gatus, endpoint_key: media_app }
  - id: unused
    sources:
      gatus: { source: gatus, endpoint_key: other_app }
`
	cfg := lintConfig(t, raw)
	findings := Lint(cfg)
	if len(findings) == 0 {
		t.Fatal("no findings")
	}
	for _, f := range findings {
		text := f.Code + " " + f.Path + " " + f.Note
		for _, canary := range []string{
			"EXAMPLE-LINT-CANARY", "canary header value", "0.0.0.0",
		} {
			if strings.Contains(text, canary) {
				t.Fatalf("finding %q exposes %q", text, canary)
			}
		}
	}
}

// TestLintPerSourceCacheTTL proves the long_source_cache_ttl warning on an
// explicit per-source cache_ttl above 1m. The freshness profiles change made
// the global limits.source_cache_ttl a default, not a cap, so a per-source
// override can set the effective TTL above the warning threshold while the
// global value stays low. The failure mode is a long effective cache TTL
// that no warning reports. An inherited TTL adds no per-source finding,
// because the global check already reports it.
func TestLintPerSourceCacheTTL(t *testing.T) {
	raw := `version: 1
limits:
  source_cache_ttl: 15s
sources:
  alpha:
    kind: gatus
    base_url: https://alpha.example.internal
    cache_ttl: 5m
  beta:
    kind: gatus
    base_url: https://beta.example.internal
    cache_ttl: 30s
  gamma:
    kind: gatus
    base_url: https://gamma.example.internal
services:
  - id: media
    sources:
      gatus: { source: alpha, endpoint_key: media_app }
  - id: second
    sources:
      gatus: { source: beta, endpoint_key: media_app }
  - id: third
    sources:
      gatus: { source: gamma, endpoint_key: media_app }
`
	findings := Lint(lintConfig(t, raw))
	codes := findingCodes(findings)
	if len(codes) != 1 || codes[0] != "long_source_cache_ttl" {
		t.Fatalf("codes=%v", codes)
	}
	if findings[0].Path != "sources.alpha.cache_ttl" {
		t.Fatalf("path=%q", findings[0].Path)
	}
	// The note names the threshold, never the configured value.
	if strings.Contains(findings[0].Note, "5m") {
		t.Fatalf("note exposes the value: %q", findings[0].Note)
	}

	// A global TTL above 1m keeps its own warning. The source that inherits
	// it adds no per-source finding, and the explicit 30s override adds none.
	raised := strings.Replace(raw, "source_cache_ttl: 15s", "source_cache_ttl: 5m", 1)
	findings = Lint(lintConfig(t, raised))
	codes = findingCodes(findings)
	if len(codes) != 2 || codes[0] != "long_source_cache_ttl" || codes[1] != "long_source_cache_ttl" {
		t.Fatalf("codes=%v", codes)
	}
	if findings[0].Path != "limits.source_cache_ttl" || findings[1].Path != "sources.alpha.cache_ttl" {
		t.Fatalf("paths=%q %q", findings[0].Path, findings[1].Path)
	}
}
