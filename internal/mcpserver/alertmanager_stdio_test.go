package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestAlertmanagerEvidence runs the executable against a synthetic Alertmanager
// v2 server. It proves that a silenced alert stays active evidence, that the
// free text of the source never reaches the evidence, that a failed route is
// not a complete read, and that the adapter sends GET requests only.
func TestStdioAlertmanagerEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	base := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)
	var failSilences atomic.Bool
	var nonGET atomic.Int32

	// leakToken is a fake credential. It is built from parts, so a secret scan
	// does not read the test source as a leak.
	leakToken := strings.Repeat("lea", 1) + "k_" + "tok" + "en"

	statusBody := fmt.Sprintf(`{"cluster":{"status":"ready"},"config":{"original":"global:\n  resolve_timeout: 5m\n  smtp_auth_password: %s"}}`, leakToken)
	alertsBody := fmt.Sprintf(`[
	  {"labels":{"alertname":"ServiceDown","instance":"db1.example.internal"},
	   "annotations":{"summary":"db1 is down"},
	   "startsAt":%q,"endsAt":"0001-01-01T00:00:00Z","fingerprint":"aa11bb22cc33dd44",
	   "status":{"state":"active","silencedBy":[],"inhibitedBy":[]}},
	  {"labels":{"alertname":"Leak_%s","instance":"nas.example.internal"},
	   "annotations":{"summary":"maintenance"},
	   "startsAt":%q,"endsAt":"0001-01-01T00:00:00Z","fingerprint":"ee55ff66aa77bb88",
	   "status":{"state":"suppressed","silencedBy":["9a8b7c6d-5e4f-4a3b-2c1d-0e9f8a7b6c5d"],"inhibitedBy":[]}}
	]`, base.Format(time.RFC3339), leakToken, base.Add(time.Minute).Format(time.RFC3339))
	silencesBody := fmt.Sprintf(`[
	  {"id":"9a8b7c6d-5e4f-4a3b-2c1d-0e9f8a7b6c5d","status":{"state":"active"},
	   "createdBy":"am_operator","comment":"nightly window",
	   "startsAt":%q,"endsAt":%q,
	   "matchers":[{"name":"alertname","value":"Leak_%s","isRegex":false,"isEqual":true}]}
	]`, base.Add(-time.Minute).Format(time.RFC3339), base.Add(30*time.Minute).Format(time.RFC3339), leakToken)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			nonGET.Add(1)
		}
		switch r.URL.Path {
		case "/api/v2/status":
			_, _ = w.Write([]byte(statusBody))
		case "/api/v2/alerts":
			_, _ = w.Write([]byte(alertsBody))
		case "/api/v2/silences":
			if failSilences.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(silencesBody))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := fmt.Sprintf(`version: 1
limits:
  default_window: 15m
  max_incident_window: 1h
  source_cache_ttl: 0s
redact:
  - exact: %s
sources:
  am:
    kind: alertmanager
    base_url: %s
services:
  - id: media
    display_name: Media
    sources:
      alertmanager:
        source: am
        alert_filter: ['alertname=~".+"']
`, leakToken, upstream.URL)
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	client := mcp.NewClient(&mcp.Implementation{Name: "alertmanager-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v", err)
	}
	defer func() { _ = session.Close() }()

	statusRaw := executableE2ECall(t, ctx, session, "service_status", map[string]any{"service_id": "media"})
	var status executableE2EResponse
	executableE2EDecode(t, statusRaw, &status)
	executableE2EAssertSourceStatus(t, status.Sources, "alertmanager", "ok")
	if len(status.Items) != 3 {
		t.Fatalf("item count=%d, want two alerts and one silence: %s", len(status.Items), statusRaw)
	}
	executableE2EAssertContains(t, statusRaw, "alertmanager alert active", "alertmanager alert suppressed",
		"alertmanager silence active", "[REDACTED]")
	for _, secret := range []string{leakToken, "db1 is down", "db1.example.internal", "am_operator", "nightly window",
		"9a8b7c6d-5e4f-4a3b-2c1d-0e9f8a7b6c5d"} {
		if strings.Contains(string(statusRaw), secret) {
			t.Fatalf("the evidence shows %q: %s", secret, statusRaw)
		}
	}
	for _, source := range status.Sources {
		if source.Kind != "alertmanager" {
			continue
		}
		if !source.Complete || source.Reason != "" {
			t.Fatalf("a complete read must be complete without a reason: %+v", source)
		}
	}

	window := map[string]any{
		"service_id": "media",
		"start":      base.Add(-5 * time.Minute).Format(time.RFC3339),
		"end":        base.Add(5 * time.Minute).Format(time.RFC3339),
	}
	incidentRaw := executableE2ECall(t, ctx, session, "incident_context", window)
	var incident executableE2EResponse
	executableE2EDecode(t, incidentRaw, &incident)
	executableE2EAssertSourceStatus(t, incident.Sources, "alertmanager", "ok")
	if len(incident.Items) == 0 {
		t.Fatalf("the window holds no item: %s", incidentRaw)
	}
	for _, source := range incident.Sources {
		if source.Kind != "alertmanager" {
			continue
		}
		if source.Complete || source.Reason != "retention_limited" {
			t.Fatalf("a window cannot prove coverage: %+v", source)
		}
	}
	executableE2EAssertContains(t, incidentRaw, "alertname=ServiceDown")

	failSilences.Store(true)
	failedRaw := executableE2ECall(t, ctx, session, "service_status", map[string]any{"service_id": "media"})
	var failed executableE2EResponse
	executableE2EDecode(t, failedRaw, &failed)
	executableE2EAssertSourceStatus(t, failed.Sources, "alertmanager", "error")
	if len(failed.Items) != 0 {
		t.Fatalf("a read without the silences is not evidence: %s", failedRaw)
	}

	// A local item trim stays visible, and it is not source loss.
	failSilences.Store(false)
	smallConfig := filepath.Join(t.TempDir(), "config-small.yaml")
	smallText := strings.Replace(configText, "  source_cache_ttl: 0s",
		"  source_cache_ttl: 0s\n  max_evidence_items: 2", 1)
	if err := os.WriteFile(smallConfig, []byte(smallText), 0o600); err != nil {
		t.Fatal(err)
	}
	smallCommand := exec.CommandContext(ctx, binary, "--config", smallConfig)
	smallSession, err := client.Connect(ctx, &mcp.CommandTransport{Command: smallCommand, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v", err)
	}
	defer func() { _ = smallSession.Close() }()
	smallRaw := executableE2ECall(t, ctx, smallSession, "service_status", map[string]any{"service_id": "media"})
	var small executableE2EResponse
	executableE2EDecode(t, smallRaw, &small)
	if !small.Truncated || len(small.Items) != 2 {
		t.Fatalf("truncated=%t items=%d, want a truncated read of two items: %s", small.Truncated, len(small.Items), smallRaw)
	}
	for _, source := range small.Sources {
		if source.Kind != "alertmanager" {
			continue
		}
		if source.Complete || !source.Truncated || !source.LocalTruncated || source.UpstreamTruncated {
			t.Fatalf("an item cap is a local truncation, not a source failure: %+v", source)
		}
	}

	if nonGET.Load() != 0 {
		t.Fatalf("the upstream received %d non-GET requests", nonGET.Load())
	}
}
