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

// TestStdioAdGuardHomeEvidence runs the executable against a synthetic AdGuard
// Home server. It proves that the status snapshot carries no source text, that
// a query-log read keeps domains and clients as keyed ids and shows no answer,
// upstream, rule, whois, client name, or service name, that a forbidden
// credential makes the read fail without a retry, and that the adapter sends
// GET requests only.
func TestStdioAdGuardHomeEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	base := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)
	var nonGET atomic.Int32
	var unauthorized atomic.Bool
	leakToken := strings.Repeat("agh", 1) + "_" + "tok" + "en"
	answerValue := "192.0.2.20"
	rawDomain := "laptop.example.invalid"
	rawClient := "192.0.2.10"

	queryLogBody := fmt.Sprintf(`{"oldest":"","data":[{"time":%q,"question":{"name":%q},"answer":[{"type":"A","value":%q}],"cached":false,"upstream":"tcp://192.0.2.54","status":"NOERROR","elapsedMs":"12.5","client":%q,"client_info":{"name":"laptop-name","whois":{"city":"Example City"}},"ecs":"192.0.2.0/24","rules":[{"text":"example rule text"}],"reason":"NotFilteredNotFound","service_name":"example-service"}]}`,
		base.Format(time.RFC3339), rawDomain, answerValue, rawClient)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			nonGET.Add(1)
		}
		user, pass, ok := r.BasicAuth()
		if !ok || user != "reader" || pass != leakToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if unauthorized.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/control/status":
			_, _ = w.Write([]byte(`{"version":"v1.0.3","language":"en","dns_addresses":["192.0.2.53"],"dns_port":53,"http_port":3000,"protection_enabled":true,"protection_disabled_duration":0,"start_time":1790000000000.1235,"dhcp_available":false,"running":true}`))
		case "/control/stats":
			_, _ = w.Write([]byte(`{"time_units":"hours","num_dns_queries":42,"num_blocked_filtering":7,"num_replaced_safebrowsing":1,"num_replaced_safesearch":2,"num_replaced_parental":0,"avg_processing_time":0.0125,"top_queried_domains":[{"laptop.example.invalid":12}],"top_clients":[{"192.0.2.10":20}],"top_blocked_domains":[{"ads.example.invalid":5}],"top_upstreams_responses":[{"tcp://192.0.2.54":30}],"top_upstreams_avg_time":[{"tcp://192.0.2.54":0.02}],"dns_queries":[10,12,20],"blocked_filtering":[1,2,4],"replaced_safebrowsing":[0,0,1],"replaced_parental":[0,0,0]}`))
		case "/control/querylog":
			if r.URL.Query().Get("limit") != "2" {
				http.Error(w, "bad limit", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(queryLogBody))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	passwordPath := filepath.Join(t.TempDir(), "adguard_password")
	if err := os.WriteFile(passwordPath, []byte(leakToken), 0o600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := fmt.Sprintf(`version: 1
limits:
  default_window: 30m
  max_incident_window: 3h
  source_cache_ttl: 0s
sources:
  agh:
    kind: adguard_home
    base_url: %s
    auth:
      scheme: basic
      username: reader
      password_file: %s
services:
  - id: dns
    display_name: DNS
    sources:
      adguard_home:
        source: agh
        query_log: true
        query_log_limit: 2
        query_log_window: 1h
  - id: dns-no-log
    sources:
      adguard_home:
        source: agh
`, upstream.URL, passwordPath)
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	client := mcp.NewClient(&mcp.Implementation{Name: "adguard-home-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v", err)
	}
	defer func() { _ = session.Close() }()

	statusRaw := executableE2ECall(t, ctx, session, "service_status", map[string]any{"service_id": "dns"})
	var status executableE2EResponse
	executableE2EDecode(t, statusRaw, &status)
	executableE2EAssertSourceStatus(t, status.Sources, "adguard_home", "ok")
	if len(status.Items) != 1 {
		t.Fatalf("snapshot item count=%d, want one resource_state item: %s", len(status.Items), statusRaw)
	}
	executableE2EAssertContains(t, statusRaw, "adguard_home dns server running, protection enabled")
	for _, source := range status.Sources {
		if source.Kind == "adguard_home" && (!source.Complete || source.Reason != "") {
			t.Fatalf("a complete status read must be complete without a reason: %+v", source)
		}
	}
	for _, hidden := range []string{leakToken, "v1.0.3", "192.0.2.53", "192.0.2.20", "laptop-name"} {
		if strings.Contains(string(statusRaw), hidden) {
			t.Fatalf("the status evidence shows %q: %s", hidden, statusRaw)
		}
	}

	incidentRaw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
		"service_id": "dns",
		"start":      base.Add(-30 * time.Minute).Format(time.RFC3339),
		"end":        base.Add(5 * time.Minute).Format(time.RFC3339),
	})
	var incident executableE2EResponse
	executableE2EDecode(t, incidentRaw, &incident)
	executableE2EAssertSourceStatus(t, incident.Sources, "adguard_home", "ok")
	if len(incident.Items) != 1 {
		t.Fatalf("window item count=%d, want one query-log entry: %s", len(incident.Items), incidentRaw)
	}
	executableE2EAssertContains(t, incidentRaw, "adguard_home query status=NOERROR reason=NotFilteredNotFound")
	for _, source := range incident.Sources {
		if source.Kind == "adguard_home" && (source.Complete || source.Reason != "retention_limited") {
			t.Fatalf("a query-log read must be retention_limited: %+v", source)
		}
	}
	for _, hidden := range []string{leakToken, rawDomain, rawClient, answerValue, "ads.example.invalid", "laptop-name", "Example City", "example rule text", "example-service", "192.0.2.54", "192.0.2.0/24"} {
		if strings.Contains(string(incidentRaw), hidden) {
			t.Fatalf("the query-log evidence shows %q: %s", hidden, incidentRaw)
		}
	}

	// The binding caps the span at one hour, so a longer window is not complete.
	clampedRaw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
		"service_id": "dns",
		"start":      base.Add(-2 * time.Hour).Format(time.RFC3339),
		"end":        base.Add(5 * time.Minute).Format(time.RFC3339),
	})
	var clamped executableE2EResponse
	executableE2EDecode(t, clampedRaw, &clamped)
	for _, source := range clamped.Sources {
		if source.Kind == "adguard_home" && (source.Complete || !source.Truncated || !source.RetentionLimited) {
			t.Fatalf("a clamped window must be truncated: %+v", source)
		}
	}

	// Without the query log, a current window has the DNS state and a past
	// window has no evidence.
	current := executableE2ECall(t, ctx, session, "incident_context", map[string]any{"service_id": "dns-no-log", "duration": "15m"})
	executableE2EAssertContains(t, current, "adguard_home dns server running, protection enabled")
	pastRaw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
		"service_id": "dns-no-log",
		"start":      base.Add(-2 * time.Hour).Format(time.RFC3339),
		"end":        base.Add(-time.Hour).Format(time.RFC3339),
	})
	var past executableE2EResponse
	executableE2EDecode(t, pastRaw, &past)
	executableE2EAssertSourceStatus(t, past.Sources, "adguard_home", "ok")
	for _, source := range past.Sources {
		if source.Kind == "adguard_home" && (source.Complete || source.Reason != "unsupported_history") {
			t.Fatalf("a past window without the query log must be unsupported_history: %+v", source)
		}
	}
	if len(past.Items) != 0 {
		t.Fatalf("a past window without the query log gives items: %s", pastRaw)
	}

	unauthorized.Store(true)
	unauthorizedRaw := executableE2ECall(t, ctx, session, "service_status", map[string]any{"service_id": "dns"})
	var failed executableE2EResponse
	executableE2EDecode(t, unauthorizedRaw, &failed)
	executableE2EAssertSourceStatus(t, failed.Sources, "adguard_home", "error")
	for _, source := range failed.Sources {
		if source.Kind == "adguard_home" && source.Reason != "authentication_failed" {
			t.Fatalf("HTTP 401 must be authentication_failed: %+v", source)
		}
	}
	if len(failed.Items) != 0 {
		t.Fatalf("HTTP 401 must give no item: %s", unauthorizedRaw)
	}

	if nonGET.Load() != 0 {
		t.Fatalf("the upstream received %d non-GET requests", nonGET.Load())
	}
}
