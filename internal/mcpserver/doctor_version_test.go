package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

// This file holds the tests of the opt-in upstream version check of the
// doctor. The check sends no request unless the source sets version_route,
// and it cannot change the destination, the method, or the credential scope
// of the source.

const versionFixtureToken = "version-fixture-token"

// doctorVersionApp builds an app for the doctor version tests.
func doctorVersionApp(t *testing.T, configText string) *App {
	t.Helper()
	cfg, err := config.Parse([]byte(configText))
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	return app
}

// versionConfig gives one gatus source with one binding. The route line is
// empty when the test wants no version_route.
func versionConfig(baseURL, routeLine string) string {
	return `version: 1
limits:
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  gatus:
    kind: gatus
    base_url: ` + baseURL + `
` + routeLine + `services:
  - id: app
    sources:
      gatus: { source: gatus, endpoint_key: app }
`
}

// gatusStatusBody gives one healthy Gatus status list for endpoint key app.
func gatusStatusBody() string {
	return `[{"name":"app","key":"app","results":[{"success":true,"status":200,"timestamp":"` +
		time.Now().UTC().Format(time.RFC3339) + `"}]}]`
}

// versionProbe records the requests that reached a local fixture server.
type versionProbe struct {
	mu         sync.Mutex
	paths      []string
	methods    map[string]string
	authHeader map[string]string
}

func (p *versionProbe) record(r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.paths = append(p.paths, r.URL.Path)
	if p.methods == nil {
		p.methods = map[string]string{}
		p.authHeader = map[string]string{}
	}
	p.methods[r.URL.Path] = r.Method
	p.authHeader[r.URL.Path] = r.Header.Get("Authorization")
}

func (p *versionProbe) requested(path string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, candidate := range p.paths {
		if candidate == path {
			return true
		}
	}
	return false
}

// TestDoctorVersionDisabledByDefault proves that no version request occurs
// unless the operator sets version_route on the source.
func TestDoctorVersionDisabledByDefault(t *testing.T) {
	probe := &versionProbe{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probe.record(r)
		if r.URL.Path == "/version" {
			_, _ = w.Write([]byte(`{"version":"9.9.9"}`))
			return
		}
		_, _ = w.Write([]byte(gatusStatusBody()))
	}))
	defer server.Close()
	app := doctorVersionApp(t, versionConfig(server.URL, ""))
	report := app.Doctor(context.Background())
	if probe.requested("/version") {
		t.Fatal("the doctor sent a version request without version_route")
	}
	for _, source := range report.Sources {
		if source.UpstreamVersion != nil {
			t.Fatalf("source %s reports a version without version_route", source.Name)
		}
	}
}

// TestDoctorVersionReportsParsedVersion proves that an opted-in source
// reports the parsed version in the doctor report, in JSON shape too.
func TestDoctorVersionReportsParsedVersion(t *testing.T) {
	bodies := map[string]string{
		"json version field":     `{"version":"1.2.3"}`,
		"json capital field":     `{"Version":"27.0.3"}`,
		"json with extra fields": `{"version":"v2.45.0","revision":"abc123"}`,
		"plain text":             "v5.38.0\n",
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/version" {
					_, _ = w.Write([]byte(body))
					return
				}
				_, _ = w.Write([]byte(gatusStatusBody()))
			}))
			defer server.Close()
			app := doctorVersionApp(t, versionConfig(server.URL, "    version_route: /version\n"))
			report := app.Doctor(context.Background())
			if len(report.Sources) != 1 {
				t.Fatalf("sources=%d", len(report.Sources))
			}
			source := report.Sources[0]
			if source.UpstreamVersion == nil {
				t.Fatal("the source reports no version check")
			}
			got := source.UpstreamVersion
			if got.Status != "ok" || got.Reason != "" || got.Error != "" {
				t.Fatalf("version outcome %+v", got)
			}
			want := map[string]string{
				"json version field":     "1.2.3",
				"json capital field":     "27.0.3",
				"json with extra fields": "v2.45.0",
				"plain text":             "v5.38.0",
			}[name]
			if got.Version != want {
				t.Fatalf("version=%q, want %q", got.Version, want)
			}
			if source.Status != "ok" || !report.Complete {
				t.Fatalf("source status=%s complete=%v", source.Status, report.Complete)
			}
			raw, err := json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(raw), `"upstream_version"`) {
				t.Fatalf("the JSON report has no upstream_version field: %s", raw)
			}
		})
	}
}

// TestDoctorVersionMissingRoute proves that a route the upstream does not
// serve reports an error with the existing outcome vocabulary, and that the
// failure stays informational for the source diagnostic.
func TestDoctorVersionMissingRoute(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(gatusStatusBody()))
	}))
	defer server.Close()
	app := doctorVersionApp(t, versionConfig(server.URL, "    version_route: /version\n"))
	report := app.Doctor(context.Background())
	source := report.Sources[0]
	if source.UpstreamVersion == nil {
		t.Fatal("the source reports no version check")
	}
	got := source.UpstreamVersion
	if got.Status != "error" || got.Reason != "upstream_error" {
		t.Fatalf("version outcome %+v", got)
	}
	if got.Version != "" {
		t.Fatalf("a failed check reports version %q", got.Version)
	}
	if got.Error == "" {
		t.Fatal("a failed check reports no error text")
	}
	// The exact message pins the sanitized text. A substring check for a
	// lowercase scheme misses the uppercase HTTP of the status line.
	if got.Error != "version route returned HTTP 404" {
		t.Fatalf("error=%q, want the sanitized status line without the destination", got.Error)
	}
	// The version check is additional information. It does not change the
	// source diagnostic or the report completeness.
	if source.Status != "ok" || !report.Complete {
		t.Fatalf("source status=%s complete=%v", source.Status, report.Complete)
	}
}

// TestDoctorVersionMalformed proves that a body without a parseable version
// reports an error and never reports the raw body.
func TestDoctorVersionMalformed(t *testing.T) {
	bodies := map[string]string{
		"invalid JSON":       `{not-json`,
		"version with space": `{"version":"not a version"}`,
		"empty version":      `{"version":""}`,
		"numeric version":    `{"version":123}`,
		"missing field":      `{"other":"1.2.3"}`,
		"markup body":        `<html>1.2.3</html>`,
		"empty body":         ``,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/version" {
					_, _ = w.Write([]byte(body))
					return
				}
				_, _ = w.Write([]byte(gatusStatusBody()))
			}))
			defer server.Close()
			app := doctorVersionApp(t, versionConfig(server.URL, "    version_route: /version\n"))
			report := app.Doctor(context.Background())
			got := report.Sources[0].UpstreamVersion
			if got == nil {
				t.Fatal("the source reports no version check")
			}
			if got.Status != "error" || got.Reason != "upstream_error" {
				t.Fatalf("version outcome %+v", got)
			}
			if got.Version != "" {
				t.Fatalf("a malformed body reports version %q", got.Version)
			}
			raw, err := json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			// Decode the report before the comparison. json.Marshal escapes
			// < and >, so a raw comparison cannot see an echo of a markup
			// body.
			var decoded DoctorReport
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatal(err)
			}
			field := decoded.Sources[0].UpstreamVersion
			if field == nil {
				t.Fatal("the JSON report has no upstream_version field")
			}
			if body != "" && (strings.Contains(field.Error, body) || strings.Contains(field.Version, body)) {
				t.Fatalf("the report echoes the raw body %q", body)
			}
		})
	}
}

// TestDoctorVersionTimeout proves that a version route that exceeds the
// per-source timeout reports the timeout outcome of the source vocabulary.
func TestDoctorVersionTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(gatusStatusBody()))
	}))
	defer server.Close()
	configText := strings.Replace(versionConfig(server.URL, "    version_route: /version\n"),
		"per_source_timeout: 30s", "per_source_timeout: 500ms", 1)
	app := doctorVersionApp(t, configText)
	report := app.Doctor(context.Background())
	got := report.Sources[0].UpstreamVersion
	if got == nil {
		t.Fatal("the source reports no version check")
	}
	if got.Status != "timeout" || got.Reason != "timeout" {
		t.Fatalf("version outcome %+v", got)
	}
	if got.Version != "" {
		t.Fatalf("a timed-out check reports version %q", got.Version)
	}
}

// TestDoctorVersionUnavailableSource proves that an unreachable source
// reports a sanitized error with the existing outcome vocabulary.
func TestDoctorVersionUnavailableSource(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(gatusStatusBody()))
	}))
	url := server.URL
	server.Close()
	app := doctorVersionApp(t, versionConfig(url, "    version_route: /version\n"))
	report := app.Doctor(context.Background())
	got := report.Sources[0].UpstreamVersion
	if got == nil {
		t.Fatal("the source reports no version check")
	}
	if got.Status != "error" || got.Reason != "upstream_error" {
		t.Fatalf("version outcome %+v", got)
	}
	if got.Error == "" {
		t.Fatal("an unavailable source reports no error text")
	}
	if strings.Contains(got.Error, url) || strings.Contains(got.Error, "127.0.0.1") {
		t.Fatalf("the error text leaks the destination: %q", got.Error)
	}
}

// TestDoctorVersionUnboundSource proves that the opt-in version check runs
// for a source without a service binding, because the operator enabled it on
// the source itself.
func TestDoctorVersionUnboundSource(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":"1.2.3"}`))
	}))
	defer server.Close()
	configText := `version: 1
sources:
  gatus:
    kind: gatus
    base_url: ` + server.URL + `
    version_route: /version
`
	app := doctorVersionApp(t, configText)
	report := app.Doctor(context.Background())
	if len(report.Sources) != 1 {
		t.Fatalf("sources=%d", len(report.Sources))
	}
	got := report.Sources[0].UpstreamVersion
	if got == nil || got.Status != "ok" || got.Version != "1.2.3" {
		t.Fatalf("version outcome %+v", got)
	}
}

// TestDoctorVersionRequestScope proves that the version request keeps the
// method, the destination, and the credential scope of the source: one GET to
// the registered destination with the same authentication header as the
// binding reads.
func TestDoctorVersionRequestScope(t *testing.T) {
	t.Setenv("VERSION_FIXTURE_TOKEN", versionFixtureToken)
	probe := &versionProbe{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probe.record(r)
		if r.URL.Path == "/version" {
			_, _ = w.Write([]byte(`{"version":"1.2.3"}`))
			return
		}
		_, _ = w.Write([]byte(gatusStatusBody()))
	}))
	defer server.Close()
	configText := strings.Replace(versionConfig(server.URL, "    version_route: /version\n"),
		"    base_url: "+server.URL+"\n",
		"    base_url: "+server.URL+"\n    token_env: VERSION_FIXTURE_TOKEN\n", 1)
	app := doctorVersionApp(t, configText)
	report := app.Doctor(context.Background())
	if got := report.Sources[0].UpstreamVersion; got == nil || got.Status != "ok" {
		t.Fatalf("version outcome %+v", got)
	}
	probe.mu.Lock()
	defer probe.mu.Unlock()
	if probe.methods["/version"] != http.MethodGet {
		t.Fatalf("version method=%q", probe.methods["/version"])
	}
	wantAuth := "Bearer " + versionFixtureToken
	if probe.authHeader["/version"] != wantAuth {
		t.Fatalf("version auth header=%q", probe.authHeader["/version"])
	}
	// The binding read of the same source carries the same credential.
	if probe.authHeader["/api/v1/endpoints/statuses"] != wantAuth {
		t.Fatalf("binding auth header=%q", probe.authHeader["/api/v1/endpoints/statuses"])
	}
}

// TestDoctorVersionRedactsSecret proves that a version string that echoes a
// configured credential is redacted before it reaches the report.
func TestDoctorVersionRedactsSecret(t *testing.T) {
	t.Setenv("VERSION_FIXTURE_TOKEN", versionFixtureToken)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			_, _ = w.Write([]byte(`{"version":"` + versionFixtureToken + `"}`))
			return
		}
		_, _ = w.Write([]byte(gatusStatusBody()))
	}))
	defer server.Close()
	configText := strings.Replace(versionConfig(server.URL, "    version_route: /version\n"),
		"    base_url: "+server.URL+"\n",
		"    base_url: "+server.URL+"\n    token_env: VERSION_FIXTURE_TOKEN\n", 1)
	app := doctorVersionApp(t, configText)
	report := app.Doctor(context.Background())
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), versionFixtureToken) {
		t.Fatalf("the report leaks the credential: %s", raw)
	}
}

// TestDoctorVersionRetryPolicy proves that the version read applies the
// source retry policy. One doctor run sends up to retry.max_attempts
// requests to the route, and each attempt spends the source limits.
func TestDoctorVersionRetryPolicy(t *testing.T) {
	probe := &versionProbe{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		probe.record(r)
		if r.URL.Path == "/version" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(gatusStatusBody()))
	}))
	defer server.Close()
	configText := strings.Replace(versionConfig(server.URL, "    version_route: /version\n"),
		"    base_url: "+server.URL+"\n",
		"    base_url: "+server.URL+"\n    retry: { max_attempts: 3, base_delay: 10ms, max_delay: 10ms }\n", 1)
	app := doctorVersionApp(t, configText)
	report := app.Doctor(context.Background())
	got := report.Sources[0].UpstreamVersion
	if got == nil || got.Status != "error" || got.Reason != "retry_exhausted" {
		t.Fatalf("version outcome %+v", got)
	}
	probe.mu.Lock()
	defer probe.mu.Unlock()
	count := 0
	for _, path := range probe.paths {
		if path == "/version" {
			count++
		}
	}
	if count != 3 {
		t.Fatalf("version route received %d requests, want retry.max_attempts = 3", count)
	}
}

// TestDoctorVersionReadsLive proves that each doctor run reads the version
// route again. The source cache must not serve an earlier version, because
// the report has no freshness field for the version check.
func TestDoctorVersionReadsLive(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" {
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			if n == 1 {
				_, _ = w.Write([]byte(`{"version":"1.0.0"}`))
				return
			}
			_, _ = w.Write([]byte(`{"version":"2.0.0"}`))
			return
		}
		_, _ = w.Write([]byte(gatusStatusBody()))
	}))
	defer server.Close()
	app := doctorVersionApp(t, versionConfig(server.URL, "    version_route: /version\n"))
	first := app.Doctor(context.Background())
	second := app.Doctor(context.Background())
	if got := first.Sources[0].UpstreamVersion; got == nil || got.Status != "ok" || got.Version != "1.0.0" {
		t.Fatalf("first version outcome %+v", got)
	}
	if got := second.Sources[0].UpstreamVersion; got == nil || got.Status != "ok" || got.Version != "2.0.0" {
		t.Fatalf("second version outcome %+v, want a fresh read of 2.0.0", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 2 {
		t.Fatalf("version route received %d requests, want 2", calls)
	}
}
