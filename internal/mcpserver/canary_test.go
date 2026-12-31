package mcpserver

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/docscheck"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// This file injects unique synthetic canaries through every authentication
// scheme and representative adapter response of the fixture configuration.
// It searches the text content, the structured content, the audit records,
// and the log output of every tool for each canary. It also covers the mTLS
// key material, the transition journal, and the investigation prompts.
//
// Each canary sits in a secret position: an authentication token, a
// password field, a bearer credential, a ping URL key, a dropped label, or
// a private key body. A canary that reaches an output is a leak. The
// positive controls prove that each test ran its read, so a pass cannot hide
// a read that never happened. Two canaries sit in fields that no output
// carries by design: the Docker label that the allowlist drops, and the
// Healthchecks ping URL key that the client omits. Their controls prove that
// the adapter read the response that carries the field, not that it parsed
// the field.
//
// The values use low-entropy words, so the secret scan does not flag them.

// mtlsClientCAPool gives a certificate pool that trusts one client CA.
func mtlsClientCAPool(t *testing.T, caPEM []byte) *x509.CertPool {
	t.Helper()
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("client CA PEM did not parse")
	}
	return pool
}

// mtlsServerTLSConfig gives the server TLS config that requires a client
// certificate the pool signs.
func mtlsServerTLSConfig(pool *x509.CertPool) *tls.Config {
	return &tls.Config{
		ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs:  pool,
		MinVersion: tls.VersionTLS12,
	}
}

const (
	// canaryToken is the healthchecks authentication token. The configuration
	// resolves it from the environment, like an operator token.
	canaryToken = "canary-token-alpha-not-real"
	// canaryLogPassword sits in a password field of a Loki log line.
	canaryLogPassword = "canary-log-bravo-not-real"
	// canaryLogBearer sits in a bearer credential of a Loki log line.
	canaryLogBearer = "canary-log-charlie-not-real"
	// canaryGatusError sits in a password field of a Gatus error entry.
	canaryGatusError = "canary-gatus-delta-not-real"
	// canaryDockerStatus sits in a password field of the Docker status text.
	canaryDockerStatus = "canary-docker-echo-not-real"
	// canaryDockerLabel sits in a label that the allowlist drops.
	canaryDockerLabel = "canary-docker-foxtrot-not-real"
	// canaryPingKey is the unique key of a Healthchecks ping URL.
	canaryPingKey = "canary-ping-golf-not-real"
	// canaryPromptArg is a caller-supplied prompt argument.
	canaryPromptArg = "canary-prompt-hotel-not-real"
	// canaryMTLSToken is the bearer token of the mTLS source.
	canaryMTLSToken = "canary-mtls-india-not-real"
)

// canaryValues lists every canary of the fixture configuration.
func canaryValues() []string {
	return []string{
		canaryToken,
		canaryLogPassword,
		canaryLogBearer,
		canaryGatusError,
		canaryDockerStatus,
		canaryDockerLabel,
		canaryPingKey,
	}
}

// assertNoCanary fails when text contains one canary, in any letter case.
func assertNoCanary(t *testing.T, where, text string, canaries []string) {
	t.Helper()
	lower := strings.ToLower(text)
	for _, canary := range canaries {
		if strings.Contains(text, canary) || strings.Contains(lower, strings.ToLower(canary)) {
			t.Fatalf("%s contains the canary %q", where, canary)
		}
	}
}

// canaryFixtureServers starts the four fixture sources with a canary in each
// secret position. The Gatus errors entry, the Docker status text, and the
// Loki lines carry a password or bearer field. The Docker labels carry a
// value under a key that the allowlist drops. The Healthchecks check carries
// a ping URL with a unique key.
func canaryFixtureServers(t *testing.T) (gatusURL, dockerURL, lokiURL, hcURL string) {
	t.Helper()
	t0 := time.Date(2026, 7, 25, 2, 12, 0, 0, time.UTC)
	t2 := t0.Add(2 * time.Minute)

	gs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("gatus method %s", r.Method)
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"name": "app", "group": "media", "key": "media_app",
			"results": []map[string]any{
				{"success": false, "status": 503, "timestamp": t2.Format(time.RFC3339),
					"errors": []string{"timeout password=" + canaryGatusError}},
			},
		}})
	}))
	t.Cleanup(gs.Close)

	ds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("docker method %s", r.Method)
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"Id": "abc", "Names": []string{"/media"}, "State": "restarting",
			"Status": "Restarting (1) 10 seconds ago password=" + canaryDockerStatus,
			"Image":  "media:latest",
			"Labels": map[string]string{"com.example.drop": canaryDockerLabel},
		}})
	}))
	t.Cleanup(ds.Close)

	ls := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("loki method %s", r.Method)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": map[string]any{
				"result": []map[string]any{{
					"stream": map[string]string{"container": "media"},
					"values": [][]string{
						{nano(t0), "upstream timeout password=" + canaryLogPassword},
						{nano(t0.Add(time.Minute)), "Authorization: Bearer " + canaryLogBearer},
					},
				}},
			},
		})
	}))
	t.Cleanup(ls.Close)

	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("hc method %s", r.Method)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"checks": []map[string]any{{
				"name": "media-cron", "slug": "media-cron", "tags": "media", "status": "down",
				"grace": 300, "last_ping": t2.Add(time.Minute).Format(time.RFC3339),
				"ping_url": "https://hc.example/ping/" + canaryPingKey,
			}},
		})
	}))
	t.Cleanup(hs.Close)

	return gs.URL, ds.URL, ls.URL, hs.URL
}

// canaryWriteConfig writes the fixture configuration. The Healthchecks
// source resolves its token from the environment, so the token canary sits
// in an authentication scheme. The second service holds no binding, so
// startup logs a warning and every log search of this file searches a
// non-empty channel.
func canaryWriteConfig(t *testing.T, gatusURL, dockerURL, lokiURL, hcURL string) string {
	t.Helper()
	t.Setenv("CANARY_HC_TOKEN", canaryToken)
	raw := `
version: 1
limits:
  default_window: 1h
  max_incident_window: 24h
  max_cron_window: 168h
  max_log_lines: 50
  max_evidence_items: 100
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  gatus:
    kind: gatus
    base_url: ` + gatusURL + `
  docker-main:
    kind: docker
    base_url: ` + dockerURL + `
  loki:
    kind: loki
    base_url: ` + lokiURL + `
  healthchecks:
    kind: healthchecks
    base_url: ` + hcURL + `
    token_env: CANARY_HC_TOKEN
services:
  - id: media
    display_name: Media
    sources:
      gatus:
        source: gatus
        endpoint_key: media_app
      docker:
        source: docker-main
        container_name: media
      loki:
        source: loki
        selector: '{container="media"}'
        retention: 24h
      healthchecks:
        source: healthchecks
        check_tags: [media]
  - id: zz-empty
    display_name: Canary Empty
`
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// newCanaryApp builds the fixture app. The audit records and the log output
// go to buffers, so the test can search them. The startup warning of the
// empty service fills the log buffer, so the log search can fail.
func newCanaryApp(t *testing.T) (app *App, auditBuf, logBuf *bytes.Buffer) {
	t.Helper()
	g, d, l, h := canaryFixtureServers(t)
	p := canaryWriteConfig(t, g, d, l, h)
	cfg, err := config.LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	auditBuf = &bytes.Buffer{}
	logBuf = &bytes.Buffer{}
	app, err = NewApp(cfg, slog.New(slog.NewTextHandler(logBuf, nil)), audit.New(auditBuf))
	if err != nil {
		t.Fatal(err)
	}
	if logBuf.Len() == 0 {
		t.Fatal("the log buffer is empty after startup, so the log search proves nothing")
	}
	return app, auditBuf, logBuf
}

// canarySearch asserts that one tool call leaks no canary. It searches the
// text content, the structured content, the audit records, and the log
// output.
func canarySearch(t *testing.T, where string, res *mcp.CallToolResult, out any, auditBuf, logBuf *bytes.Buffer) {
	t.Helper()
	canarySearchValues(t, where, res, out, auditBuf, logBuf, canaryValues())
}

// canarySearchValues asserts that one tool call leaks none of the given
// values. It searches the text content, the structured content, the audit
// records, and the log output.
func canarySearchValues(t *testing.T, where string, res *mcp.CallToolResult, out any, auditBuf, logBuf *bytes.Buffer, values []string) {
	t.Helper()
	content, err := json.Marshal(res.Content)
	if err != nil {
		t.Fatal(err)
	}
	assertNoCanary(t, where+" text content", string(content), values)
	structured, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	assertNoCanary(t, where+" structured content", string(structured), values)
	assertNoCanary(t, where+" audit records", auditBuf.String(), values)
	assertNoCanary(t, where+" log output", logBuf.String(), values)
}

// TestCanaryNoLeakAcrossToolOutputs calls every tool of the fixture
// configuration and searches each output path for every canary. The positive
// controls prove that each canary reached its adapter: the Loki lines arrive
// redacted with redactions_applied above zero, the Docker container and the
// Gatus endpoint arrive with their secret fields removed, and the
// Healthchecks check arrives without its ping URL.
func TestCanaryNoLeakAcrossToolOutputs(t *testing.T) {
	app, auditBuf, logBuf := newCanaryApp(t)
	ctx := context.Background()

	// list_services and evidence_capabilities read no upstream source.
	res, out, err := app.toolListServices(ctx, nil, listServicesIn{})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("list_services error: %+v", res.Content)
	}
	canarySearch(t, "list_services", res, out, auditBuf, logBuf)

	res, out, err = app.toolCapabilities(ctx, nil, emptyIn{})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("evidence_capabilities error: %+v", res.Content)
	}
	canarySearch(t, "evidence_capabilities", res, out, auditBuf, logBuf)

	// service_status reads every fixture source.
	res, out, err = app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media"})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("service_status error: %+v", res.Content)
	}
	canarySearch(t, "service_status", res, out, auditBuf, logBuf)
	statusOut := out.(ServiceStatusOut)

	// Positive controls: the Docker and the Gatus items arrive, and their
	// secret fields were removed, not the items.
	var dockerSeen, gatusSeen bool
	for _, item := range statusOut.Items {
		switch item.Source {
		case evidence.SourceDocker:
			dockerSeen = true
			if item.RedactionsApplied == 0 {
				t.Fatalf("docker item %s shows no redaction for its status canary", item.ID)
			}
		case evidence.SourceGatus:
			gatusSeen = true
			if item.RedactionsApplied == 0 {
				t.Fatalf("gatus item %s shows no redaction for its error canary", item.ID)
			}
		}
		assertNoCanary(t, "service_status item "+item.ID, item.Summary, canaryValues())
		attributes, err := json.Marshal(item.Attributes)
		if err != nil {
			t.Fatal(err)
		}
		assertNoCanary(t, "service_status attributes of "+item.ID, string(attributes), canaryValues())
	}
	if !dockerSeen || !gatusSeen {
		t.Fatalf("service_status items miss a source: docker=%t gatus=%t", dockerSeen, gatusSeen)
	}

	// incident_context reads every fixture source inside one window.
	res, out, err = app.toolIncidentContext(ctx, nil, incidentIn{
		ServiceID: "media",
		Start:     "2026-07-25T02:00:00Z",
		End:       "2026-07-25T03:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("incident_context error: %+v", res.Content)
	}
	canarySearch(t, "incident_context", res, out, auditBuf, logBuf)
	incidentOut := out.(IncidentContextOut)
	// Positive control: the call returns items, and one item keeps the
	// untrusted marker with a redaction count above zero, so the canary
	// reached the adapter through a redacted path.
	if len(incidentOut.Items) == 0 {
		t.Fatal("incident_context holds no item, so the canary never reached the adapter")
	}
	redactedUntrusted := false
	for _, item := range incidentOut.Items {
		if item.Untrusted && item.RedactionsApplied > 0 {
			redactedUntrusted = true
		}
	}
	if !redactedUntrusted {
		t.Fatal("incident_context holds no untrusted item with a redaction, so the check proves nothing")
	}

	// search_logs reads the Loki lines with both canaries.
	res, out, err = app.toolSearchLogs(ctx, nil, searchLogsIn{
		ServiceID: "media",
		Start:     "2026-07-25T02:00:00Z",
		End:       "2026-07-25T03:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("search_logs error: %+v", res.Content)
	}
	canarySearch(t, "search_logs", res, out, auditBuf, logBuf)
	logsOut := out.(SearchLogsOut)
	// Positive control: both Loki lines arrive, redacted, with a redaction
	// count above zero. A pass cannot hide a read that dropped the lines.
	if len(logsOut.Items) != 2 {
		t.Fatalf("search_logs items=%d, want 2", len(logsOut.Items))
	}
	for _, item := range logsOut.Items {
		if item.RedactionsApplied == 0 {
			t.Fatalf("log item %s shows no redaction for its canary", item.ID)
		}
		if !strings.Contains(item.Summary, "[REDACTED]") {
			t.Fatalf("log item %s summary %q shows no redaction marker", item.ID, item.Summary)
		}
	}

	// failed_crons reads the Healthchecks check with the ping URL canary.
	res, out, err = app.toolFailedCrons(ctx, nil, failedCronsIn{ServiceID: "media", Duration: "24h"})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("failed_crons error: %+v", res.Content)
	}
	canarySearch(t, "failed_crons", res, out, auditBuf, logBuf)
	cronsOut := out.(FailedCronsOut)
	// Positive control: the check arrives without its ping URL.
	if len(cronsOut.Items) == 0 {
		t.Fatal("failed_crons holds no item, so the ping URL canary never reached the adapter")
	}

	// get_evidence reads the evidence cache. The item id comes from the
	// service_status response.
	if len(statusOut.Items) == 0 {
		t.Fatal("service_status holds no item for get_evidence")
	}
	res, out, err = app.toolGetEvidence(ctx, nil, getEvidenceIn{ID: statusOut.Items[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("get_evidence error: %+v", res.Content)
	}
	canarySearch(t, "get_evidence", res, out, auditBuf, logBuf)
}

// TestCanaryNoLeakInErrorPaths checks the error outputs for canaries. A
// failing source answers with a body that carries a canary. The unknown
// service, the forged cursor, and the missing evidence id errors must not
// echo a canary either.
func TestCanaryNoLeakInErrorPaths(t *testing.T) {
	ctx := context.Background()

	// A failing Gatus source answers with a canary in its error body.
	_, d, l, h := canaryFixtureServers(t)
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"password=`+canaryGatusError+`"}`)
	}))
	t.Cleanup(failing.Close)
	p := canaryWriteConfig(t, failing.URL, d, l, h)
	cfg, err := config.LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var auditBuf, logBuf bytes.Buffer
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(&logBuf, nil)), audit.New(&auditBuf))
	if err != nil {
		t.Fatal(err)
	}
	if logBuf.Len() == 0 {
		t.Fatal("the log buffer is empty after startup, so the log search proves nothing")
	}

	// The failing source surfaces an error outcome. Its text must not carry
	// the canary of the response body.
	res, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media"})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("service_status error: %+v", res.Content)
	}
	canarySearch(t, "service_status with a failing source", res, out, &auditBuf, &logBuf)
	statusOut := out.(ServiceStatusOut)
	failed := false
	for _, source := range statusOut.Sources {
		if source.Kind == evidence.SourceGatus && source.Status == "error" {
			failed = true
		}
		assertNoCanary(t, "source outcome "+source.SourceName, source.Error+source.Reason, canaryValues())
	}
	if !failed {
		t.Fatal("the failing Gatus source shows no error outcome, so the check proves nothing")
	}

	// An unknown service id errors without a canary in the result or the
	// audit record. The id holds canaryToken, which is also a configured
	// secret, so the redaction rule removes it from the audit record. The
	// plain-argument case below states what the audit record holds when no
	// rule matches the argument.
	res, _, err = app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "nope-" + canaryToken})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("unknown service accepted")
	}
	canarySearch(t, "unknown service error", res, nil, &auditBuf, &logBuf)

	// A caller argument that no redaction rule matches reaches the audit
	// record verbatim. That is the documented intent of the audit event: it
	// records the caller argument after redaction. The error result stays
	// static and does not echo the argument.
	const plainArg = "nope-plain-arg-zulu-not-real"
	res, _, err = app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: plainArg})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("unknown service accepted")
	}
	canarySearch(t, "unknown service with a plain argument", res, nil, &auditBuf, &logBuf)
	plainContent, err := json.Marshal(res.Content)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plainContent), plainArg) {
		t.Fatalf("the error result echoes the caller argument %q", plainArg)
	}
	if !strings.Contains(auditBuf.String(), plainArg) {
		t.Fatalf("the audit record omits the plain caller argument %q", plainArg)
	}

	// A forged cursor errors without a canary in the result or the audit
	// record. The invalid-cursor error is static, and the audit event of the
	// error records the service id and the error message only, so the cursor
	// argument reaches no output. The plain-value control below proves that
	// absence: a value that no redaction rule matches stays out of every
	// output too, so the pass above cannot hide an echo that redaction removed.
	res, _, err = app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: "forged-" + canaryToken})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("forged cursor accepted")
	}
	canarySearch(t, "forged cursor error", res, nil, &auditBuf, &logBuf)

	// A forged cursor that holds a value no redaction rule matches reaches no
	// output either. The error result, the audit record, and the log output
	// never echo the cursor argument.
	const plainCursor = "forged-plain-cursor-yankee-not-real"
	res, _, err = app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: plainCursor})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("forged cursor accepted")
	}
	plainCursorContent, err := json.Marshal(res.Content)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plainCursorContent), plainCursor) {
		t.Fatalf("the error result echoes the cursor argument %q", plainCursor)
	}
	if strings.Contains(auditBuf.String(), plainCursor) {
		t.Fatalf("the audit record echoes the cursor argument %q", plainCursor)
	}
	if strings.Contains(logBuf.String(), plainCursor) {
		t.Fatalf("the log output echoes the cursor argument %q", plainCursor)
	}

	// A missing evidence id errors without a canary in the result or the
	// audit record. The not-found error is static, and its audit event records
	// no service id, so the id argument reaches no output. The plain-value
	// control below proves that absence, like the cursor control above.
	res, _, err = app.toolGetEvidence(ctx, nil, getEvidenceIn{ID: "missing-" + canaryToken})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("missing evidence id accepted")
	}
	canarySearch(t, "missing evidence error", res, nil, &auditBuf, &logBuf)

	// A missing evidence id that holds a value no redaction rule matches
	// reaches no output either.
	const plainID = "missing-plain-id-xray-not-real"
	res, _, err = app.toolGetEvidence(ctx, nil, getEvidenceIn{ID: plainID})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("missing evidence id accepted")
	}
	plainIDContent, err := json.Marshal(res.Content)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plainIDContent), plainID) {
		t.Fatalf("the error result echoes the evidence id %q", plainID)
	}
	if strings.Contains(auditBuf.String(), plainID) {
		t.Fatalf("the audit record echoes the evidence id %q", plainID)
	}
	if strings.Contains(logBuf.String(), plainID) {
		t.Fatalf("the log output echoes the evidence id %q", plainID)
	}
}

// TestCanaryExpiredCursorNoLeak expires a real cursor and searches the error
// outputs for every canary and for the cursor value. The expired path must
// not echo the cursor argument and must not leak the stored page. The clock
// of the app advances by hand, so the test waits for no real time.
func TestCanaryExpiredCursorNoLeak(t *testing.T) {
	g, d, l, h := canaryFixtureServers(t)
	p := canaryWriteConfig(t, g, d, l, h)
	cfg, err := config.LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	// The clock starts after every fixture timestamp, so no item lies in the
	// future of the collection time.
	now := time.Date(2026, 7, 25, 3, 0, 0, 0, time.UTC)
	clock := now
	var auditBuf, logBuf bytes.Buffer
	app, err := newAppWithClock(builtinCatalog(), cfg, slog.New(slog.NewTextHandler(&logBuf, nil)), audit.New(&auditBuf), func() time.Time { return clock })
	if err != nil {
		t.Fatal(err)
	}
	if logBuf.Len() == 0 {
		t.Fatal("the log buffer is empty after startup, so the log search proves nothing")
	}
	ctx := context.Background()

	// The first call truncates the result, so it issues a cursor and stores
	// the omitted items of the fixture sources.
	app.Cfg.Limits.MaxEvidenceItems = 1
	res, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media"})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("service_status error: %+v", res.Content)
	}
	firstOut := out.(ServiceStatusOut)
	if firstOut.NextCursor == "" {
		t.Fatal("the first call issues no cursor, so the expired path is not in play")
	}
	if firstOut.OmittedItems == 0 {
		t.Fatal("the first call omits no item, so the page store holds nothing")
	}
	cursor := firstOut.NextCursor

	// Advance the clock beyond the cursor TTL, so the cursor expires.
	clock = now.Add(cursorTTL + time.Second)
	res, _, err = app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: cursor})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("expired cursor accepted")
	}
	// Positive control: the error names the expired cursor, so the expired
	// path ran and not the forged path.
	expiredContent, err := json.Marshal(res.Content)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(expiredContent), reasonCursorExpired) {
		t.Fatalf("the error does not name the expired cursor: %s", expiredContent)
	}

	// No output echoes the cursor value or holds a canary.
	canarySearchValues(t, "expired cursor error", res, nil, &auditBuf, &logBuf, append(canaryValues(), cursor))
}

// TestCanaryMTLSKeyMaterialNoLeak reads through a source that presents a
// client certificate. The source carries a bearer token canary, and the
// fixture requires that token and echoes the first private key body line in
// a response header. No output path copies a response header value into the
// evidence, so the echo proves that the key was loaded, not that the key
// material stays out of a data path. The test searches the tool output, the
// audit records, the log output, and the error of a failed handshake for
// every key body line and the token. The rejecting configuration carries the
// same auth block, so the token is in play on the error path too.
func TestCanaryMTLSKeyMaterialNoLeak(t *testing.T) {
	ca, caKey, caPEM := mtlsCA(t, "canary-mtls-ca")
	certPEM, keyPEM := mtlsClientPEM(t, ca, caKey, "canary-mtls-client")
	keyLines := mtlsKeyBodyLines(keyPEM)
	if len(keyLines) == 0 {
		t.Fatal("the client key has no body lines")
	}

	// The fixture requires a client certificate and the bearer token, and it
	// echoes the first key body line in a response header. No output path
	// copies a response header value into the evidence, so the echo proves
	// that the key was loaded. The search below covers every key body line. A
	// read without the credential fails, and the error body carries the token
	// canary, so an error path cannot hide a leak.
	pool := mtlsClientCAPool(t, caPEM)
	var mtlsMu sync.Mutex
	sawToken := false
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+canaryMTLSToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"rejected `+canaryMTLSToken+`"}`)
			return
		}
		mtlsMu.Lock()
		sawToken = true
		mtlsMu.Unlock()
		w.Header().Set("X-Key-Echo", keyLines[0])
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"name": "api", "key": "api",
			"results": []map[string]any{{
				"success": true, "status": 200, "timestamp": time.Now().UTC().Format(time.RFC3339),
			}},
		}})
	}))
	server.TLS = mtlsServerTLSConfig(pool)
	server.StartTLS()
	t.Cleanup(server.Close)
	serverCA := mtlsWriteServerCA(t, server)
	certPath, keyPath := mtlsWriteClientPair(t, certPEM, keyPEM, 0o600)

	t.Setenv("CANARY_MTLS_TOKEN", canaryMTLSToken)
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
    auth:
      scheme: bearer
      token_env: CANARY_MTLS_TOKEN
services:
  - id: mtls-service
    sources:
      gatus: { source: mtls, endpoint_key: api }
  - id: zz-empty
    display_name: Canary Empty
`, serverCA, server.URL, certPath, keyPath)
	cfg, err := config.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	var auditBuf, logBuf bytes.Buffer
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(&logBuf, nil)), audit.New(&auditBuf))
	if err != nil {
		t.Fatal(err)
	}
	if logBuf.Len() == 0 {
		t.Fatal("the log buffer is empty after startup, so the log search proves nothing")
	}

	// The read succeeds, so the key material was in play.
	res, out, err := app.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "mtls-service"})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("service_status error: %+v", res.Content)
	}
	statusOut := out.(ServiceStatusOut)
	// Positive control: the fixture saw the bearer token, so the canary
	// traveled through the authentication scheme of the source.
	mtlsMu.Lock()
	sawCredential := sawToken
	mtlsMu.Unlock()
	if !sawCredential {
		t.Fatal("the mTLS fixture saw no bearer token, so the check proves nothing")
	}
	if len(statusOut.Items) == 0 {
		t.Fatal("the mTLS read gives no item, so the check proves nothing")
	}

	// Search every output path for the key body lines and the token canary.
	secrets := append([]string{canaryMTLSToken}, keyLines...)
	content, err := json.Marshal(res.Content)
	if err != nil {
		t.Fatal(err)
	}
	assertNoCanary(t, "mTLS text content", string(content), secrets)
	structured, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	assertNoCanary(t, "mTLS structured content", string(structured), secrets)
	assertNoCanary(t, "mTLS audit records", auditBuf.String(), secrets)
	assertNoCanary(t, "mTLS log output", logBuf.String(), secrets)

	// A failed handshake must not leak key material or the token either. The
	// rejecting configuration carries the same auth block, so the token is in
	// play on the error path. The fixture trusts another CA, so the client
	// certificate is rejected.
	_, _, otherCAPEM := mtlsCA(t, "canary-other-ca")
	rejectPool := mtlsClientCAPool(t, otherCAPEM)
	rejecting := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{})
	}))
	rejecting.TLS = mtlsServerTLSConfig(rejectPool)
	rejecting.StartTLS()
	t.Cleanup(rejecting.Close)
	rejectCA := mtlsWriteServerCA(t, rejecting)

	rawReject := fmt.Sprintf(`version: 1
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
    auth:
      scheme: bearer
      token_env: CANARY_MTLS_TOKEN
services:
  - id: mtls-service
    sources:
      gatus: { source: mtls, endpoint_key: api }
  - id: zz-empty
    display_name: Canary Empty
`, rejectCA, rejecting.URL, certPath, keyPath)
	cfgReject, err := config.Parse([]byte(rawReject))
	if err != nil {
		t.Fatal(err)
	}
	// Positive control: the rejecting configuration resolves the same bearer
	// token, so the token is in play on the error path.
	rejectHeaders, _, err := config.SourceAuth(cfgReject.Sources["mtls"])
	if err != nil {
		t.Fatal(err)
	}
	if rejectHeaders["Authorization"] != "Bearer "+canaryMTLSToken {
		t.Fatal("the rejecting configuration resolves no bearer token, so the token is not in play on the error path")
	}
	var rejectAudit, rejectLog bytes.Buffer
	appReject, err := NewApp(cfgReject, slog.New(slog.NewTextHandler(&rejectLog, nil)), audit.New(&rejectAudit))
	if err != nil {
		t.Fatal(err)
	}
	if rejectLog.Len() == 0 {
		t.Fatal("the reject log buffer is empty after startup, so the log search proves nothing")
	}
	resReject, outReject, err := appReject.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "mtls-service"})
	if err != nil {
		t.Fatal(err)
	}
	if resReject.IsError {
		t.Fatalf("service_status error: %+v", resReject.Content)
	}
	// Positive control: the read fails, so the handshake error was in play.
	rejected := outReject.(ServiceStatusOut)
	failedSource := false
	for _, source := range rejected.Sources {
		if source.Status == "error" {
			failedSource = true
		}
	}
	if !failedSource {
		t.Fatal("the rejecting fixture gives no error outcome, so the check proves nothing")
	}
	rejectContent, err := json.Marshal(resReject.Content)
	if err != nil {
		t.Fatal(err)
	}
	assertNoCanary(t, "handshake failure text content", string(rejectContent), secrets)
	rejectStructured, err := json.Marshal(outReject)
	if err != nil {
		t.Fatal(err)
	}
	assertNoCanary(t, "handshake failure structured content", string(rejectStructured), secrets)
	assertNoCanary(t, "handshake failure audit records", rejectAudit.String(), secrets)
	assertNoCanary(t, "handshake failure log output", rejectLog.String(), secrets)
}

// TestCanaryJournalEntriesNoLeak enables the transition journal and records
// a Docker observation whose status text carries a canary. The journal
// section of the service_status response must not contain the canary, and
// each entry keeps its untrusted marker and its redaction count.
func TestCanaryJournalEntriesNoLeak(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/containers/json" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"Names": []string{"/app"}, "Image": "example/app:1",
			"State": "restarting", "Status": "Restarting (1) password=" + canaryDockerStatus,
		}})
	}))
	t.Cleanup(upstream.Close)

	raw := fmt.Sprintf(`version: 1
limits:
  journal_max_entries: 64
  source_cache_ttl: 0s
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  docker:
    kind: docker
    base_url: %s
services:
  - id: svc
    sources:
      docker: { source: docker, container_name: app }
  - id: zz-empty
    display_name: Canary Empty
`, upstream.URL)
	cfg, err := config.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	var auditBuf, logBuf bytes.Buffer
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(&logBuf, nil)), audit.New(&auditBuf))
	if err != nil {
		t.Fatal(err)
	}
	if logBuf.Len() == 0 {
		t.Fatal("the log buffer is empty after startup, so the log search proves nothing")
	}
	if app.Journal == nil {
		t.Fatal("journal is nil with journal_max_entries set")
	}

	call := journalSessionCall(t, app)
	raw1 := call("service_status", map[string]any{"service_id": "svc"})
	assertNoCanary(t, "journal service_status text", string(raw1), canaryValues())
	assertNoCanary(t, "journal audit records", auditBuf.String(), canaryValues())
	assertNoCanary(t, "journal log output", logBuf.String(), canaryValues())

	// Positive controls: the journal recorded the observation, the entry
	// keeps its trust markers, and the redaction removed the canary.
	journal := serviceStatusJournal(t, raw1)
	if journal == nil {
		t.Fatal("the response carries no journal section")
	}
	if len(journal.Entries) == 0 {
		t.Fatal("the journal holds no entry, so the check proves nothing")
	}
	for _, entry := range journal.Entries {
		assertNoCanary(t, "journal entry summary", entry.Summary, canaryValues())
		state, err := json.Marshal(entry.State)
		if err != nil {
			t.Fatal(err)
		}
		assertNoCanary(t, "journal entry state", string(state), canaryValues())
		if !entry.Untrusted {
			t.Fatal("a journal entry lost its untrusted marker")
		}
		if entry.RedactionsApplied == 0 {
			t.Fatalf("journal entry %q shows no redaction for its canary", entry.Summary)
		}
		// The restarting summary carries the status text, so the redacted
		// canary reaches the entry summary. The marker proves the path.
		if !strings.Contains(entry.Summary, "[REDACTED]") {
			t.Fatalf("journal entry %q shows no redaction marker for its canary", entry.Summary)
		}
	}

	// A second read records no new transition for the same state: a repeated
	// state extends the open entry, so the entry count stays equal. The
	// entries keep their markers.
	raw2 := call("service_status", map[string]any{"service_id": "svc"})
	assertNoCanary(t, "second journal service_status text", string(raw2), canaryValues())
	journal2 := serviceStatusJournal(t, raw2)
	if journal2 == nil || len(journal2.Entries) == 0 {
		t.Fatal("the second response lost the journal entries")
	}
	if len(journal2.Entries) != len(journal.Entries) {
		t.Fatalf("the second read recorded a new transition: entries=%d, want %d", len(journal2.Entries), len(journal.Entries))
	}
	for _, entry := range journal2.Entries {
		if !entry.Untrusted {
			t.Fatal("a journal entry lost its untrusted marker on the second read")
		}
	}
}

// TestCanaryPromptsDoNotInterpolateArguments requests every investigation
// prompt with a canary as the service_id argument. The prompt text is static,
// so no output may contain the canary. The test searches the prompt messages,
// the list descriptions, the argument descriptions, and the result
// descriptions, because a host displays all of them. It also refuses a prompt
// text or description that claims guaranteed prompt-injection prevention.
func TestCanaryPromptsDoNotInterpolateArguments(t *testing.T) {
	app := newTestApp(t, false)
	server := app.Server()

	t1, t2 := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := server.Connect(ctx, t1, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	defer func() { _ = ss.Close() }()
	client := mcp.NewClient(&mcp.Implementation{Name: "canary-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer func() { _ = session.Close() }()

	list, err := session.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatalf("list prompts: %v", err)
	}
	if len(list.Prompts) == 0 {
		t.Fatal("the server lists no prompt")
	}
	for _, p := range list.Prompts {
		// The list description and the argument descriptions are text the host
		// displays, so they pass the same checks as the messages.
		promptSecrets := []string{canaryPromptArg, canaryToken}
		assertNoCanary(t, "prompt list description "+p.Name, p.Description, promptSecrets)
		if problems := docscheck.PromptClaimProblems("prompt list description "+p.Name, p.Description); len(problems) != 0 {
			t.Fatalf("prompt %s list description claims guaranteed prevention: %v", p.Name, problems)
		}
		args := map[string]string{}
		for _, arg := range p.Arguments {
			args[arg.Name] = canaryPromptArg
			assertNoCanary(t, "prompt argument description "+p.Name+"/"+arg.Name, arg.Description, promptSecrets)
			if problems := docscheck.PromptClaimProblems("prompt argument description "+p.Name+"/"+arg.Name, arg.Description); len(problems) != 0 {
				t.Fatalf("prompt %s argument %s description claims guaranteed prevention: %v", p.Name, arg.Name, problems)
			}
		}
		res, err := session.GetPrompt(ctx, &mcp.GetPromptParams{Name: p.Name, Arguments: args})
		if err != nil {
			t.Fatalf("get prompt %s: %v", p.Name, err)
		}
		assertNoCanary(t, "prompt result description "+p.Name, res.Description, promptSecrets)
		if problems := docscheck.PromptClaimProblems("prompt result description "+p.Name, res.Description); len(problems) != 0 {
			t.Fatalf("prompt %s result description claims guaranteed prevention: %v", p.Name, problems)
		}
		for _, msg := range res.Messages {
			text, ok := msg.Content.(*mcp.TextContent)
			if !ok {
				t.Fatalf("prompt %s content type %T", p.Name, msg.Content)
			}
			assertNoCanary(t, "prompt "+p.Name, text.Text, []string{canaryPromptArg, canaryToken})
			// The prompt text refuses a claim of guaranteed prompt-injection
			// prevention under the same rule that scans the documentation
			// pages, so a correct disclaimer with an explicit negative form
			// stays valid.
			if problems := docscheck.PromptClaimProblems("prompt "+p.Name, text.Text); len(problems) != 0 {
				t.Fatalf("prompt %s claims guaranteed prevention: %v", p.Name, problems)
			}
		}
	}
}
