package mcpserver

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestStdioUptimeKumaEvidence drives the executable against the documented
// Uptime Kuma status-page fixtures through the proxied header-auth mode. The
// server rejects every route except the two fixed GET routes, checks the proxy
// header, and checks that no upstream text or credential leaks into the result.
func TestStdioUptimeKumaEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	token := "kuma" + "proxy" + "key" + "value"
	pageFixture, err := os.ReadFile(filepath.Join("..", "adapters", "upstream", "testdata", "uptimekuma", "status-page-2.5.13.json"))
	if err != nil {
		t.Fatal(err)
	}
	heartFixture, err := os.ReadFile(filepath.Join("..", "adapters", "upstream", "testdata", "uptimekuma", "heartbeat-2.5.13.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var requests []string
	var failHeartbeat atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		if r.Method != http.MethodGet || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-Proxy-Key") != token {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized ` + token + `"}`))
			return
		}
		switch r.URL.Path {
		case "/api/status-page/public-status":
			_, _ = w.Write(pageFixture)
		case "/api/status-page/heartbeat/public-status":
			if failHeartbeat.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":"upstream failure ` + token + `"}`))
				return
			}
			_, _ = w.Write(heartFixture)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := `version: 1
limits:
  default_window: 1h
  max_incident_window: 24h
sources:
  kuma:
    kind: uptime_kuma
    base_url: ` + server.URL + `
    auth:
      scheme: header
      header: X-Proxy-Key
      token_env: HEM_KUMA_PROXY_KEY
services:
  - id: app
    sources:
      uptime_kuma:
        source: kuma
        slug: public-status
        monitors: [api]
  - id: quiet
    sources:
      uptime_kuma:
        source: kuma
        slug: public-status
        monitors: [quiet]
  - id: absent
    sources:
      uptime_kuma:
        source: kuma
        slug: public-status
        monitors: [missing]
  - id: partial
    sources:
      uptime_kuma:
        source: kuma
        slug: public-status
        monitors: [api]
`
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Env = append(os.Environ(), "HEM_KUMA_PROXY_KEY="+token)
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "uptime-kuma-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v\nstderr:\n%s", err, stderr.String())
	}
	defer func() { _ = session.Close() }()

	callStatus := func(serviceID string) (executableE2EResponse, string) {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "service_status", Arguments: map[string]any{"service_id": serviceID},
		})
		if err != nil || result.IsError {
			t.Fatalf("service_status %s failed: %v\n%s", serviceID, err, stderr.String())
		}
		var body executableE2EResponse
		raw := mustJSON(t, result.StructuredContent)
		executableE2EDecode(t, raw, &body)
		return body, string(raw)
	}

	app, raw := callStatus("app")
	if len(app.Items) != 1 || app.Items[0].Source != "uptime_kuma" || app.Items[0].Kind != "endpoint_check" {
		t.Fatalf("app items: %s", raw)
	}
	if app.Items[0].Attributes["state"] != "up" || app.Items[0].Severity != "info" {
		t.Fatalf("app item: %+v", app.Items[0])
	}
	for _, forbidden := range []string{token, "example.invalid", "Synthetic incident", "private-tag"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("service_status shows %q", forbidden)
		}
	}

	quiet, quietRaw := callStatus("quiet")
	if len(quiet.Items) != 1 || quiet.Items[0].Attributes["state"] != "no_heartbeat" || quiet.Items[0].Severity != "unknown" {
		t.Fatalf("quiet items: %s", quietRaw)
	}
	foundQuiet := false
	for _, source := range quiet.Sources {
		if source.Kind == "uptime_kuma" {
			foundQuiet = true
			if source.Reason != "empty_result" || !source.Complete {
				t.Fatalf("empty heartbeat list must be empty_result with complete coverage: %+v", source)
			}
		}
	}
	if !foundQuiet {
		t.Fatalf("quiet result has no uptime_kuma source: %s", quietRaw)
	}

	absent, absentRaw := callStatus("absent")
	if len(absent.Items) != 1 || absent.Items[0].Attributes["found"] != false || absent.Items[0].Freshness != "missing" {
		t.Fatalf("absent items: %s", absentRaw)
	}
	foundAbsent := false
	for _, source := range absent.Sources {
		if source.Kind == "uptime_kuma" {
			foundAbsent = true
			if source.Complete || source.Reason != "unmatched_binding" {
				t.Fatalf("absent monitor must be unmatched_binding and incomplete: %+v", source)
			}
		}
	}
	if !foundAbsent {
		t.Fatalf("absent result has no uptime_kuma source: %s", absentRaw)
	}

	history, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "incident_context", Arguments: map[string]any{
			"service_id": "app",
			"start":      "2026-10-20T08:05:00Z",
			"end":        "2026-10-20T11:05:00Z",
		},
	})
	if err != nil || history.IsError {
		t.Fatalf("incident_context failed: %v\n%s", err, stderr.String())
	}
	var historyBody executableE2EResponse
	executableE2EDecode(t, mustJSON(t, history.StructuredContent), &historyBody)
	if len(historyBody.Items) != 3 {
		t.Fatalf("window items: %s", mustJSON(t, history.StructuredContent))
	}
	for _, source := range historyBody.Sources {
		if source.Kind == "uptime_kuma" && (!source.Complete || source.RetentionLimited) {
			t.Fatalf("window is fully covered by the fixture: %+v", source)
		}
	}

	failHeartbeat.Store(true)
	partial, partialRaw := callStatus("partial")
	if len(partial.Items) != 1 || partial.Items[0].Severity != "unknown" {
		t.Fatalf("partial items: %s", partialRaw)
	}
	if strings.Contains(partialRaw, token) {
		t.Fatalf("partial result shows the credential")
	}
	foundPartial := false
	for _, source := range partial.Sources {
		if source.Kind == "uptime_kuma" {
			foundPartial = true
			if source.Status != "ok" || source.Reason != "partial_fetch" || source.Complete {
				t.Fatalf("failed heartbeat route must be partial_fetch: %+v", source)
			}
		}
	}
	if !foundPartial {
		t.Fatalf("partial result has no uptime_kuma source: %s", partialRaw)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, request := range requests {
		if !strings.HasPrefix(request, "GET ") {
			t.Fatalf("unexpected non-GET request: %s", request)
		}
		path := strings.TrimPrefix(request, "GET ")
		if path != "/api/status-page/public-status" && path != "/api/status-page/heartbeat/public-status" {
			t.Fatalf("unexpected request: %s", request)
		}
	}
	if len(requests) < 8 {
		t.Fatalf("the server saw %d requests", len(requests))
	}
}
