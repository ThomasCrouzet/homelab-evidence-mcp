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
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestStdioTailscaleEvidence drives the executable against the documented
// Tailscale device-list fixture. The fixture is synthetic and the server
// checks the bearer header on each request.
func TestStdioTailscaleEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	token := "ts" + "fixture" + "token" + "value"
	wantHeader := "Bearer " + token
	fixture, err := os.ReadFile(filepath.Join("..", "adapters", "upstream", "testdata", "tailscale", "devices-client-v2.13.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != wantHeader {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"unauthorized"}`))
			return
		}
		if r.URL.Path != "/api/v2/tailnet/-/devices" || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(fixture)
	}))
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := `version: 1
limits:
  default_window: 1h
  max_incident_window: 24h
sources:
  ts:
    kind: "tailscale"
    base_url: ` + server.URL + `/api/v2
    auth:
      scheme: "bearer"
      token_env: "HEM_TAILSCALE_TOKEN"
services:
  - id: media
    sources:
      tailscale:
        source: ts
        devices: [nmedia0001CNTRL]
  - id: absent
    sources:
      tailscale:
        source: ts
        devices: [nabsent0004CNTRL]
`
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Env = append(os.Environ(), "HEM_TAILSCALE_TOKEN="+token)
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "tailscale-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v\nstderr:\n%s", err, stderr.String())
	}
	defer func() { _ = session.Close() }()

	type item struct {
		Source     string         `json:"source"`
		SourceID   string         `json:"source_id"`
		Kind       string         `json:"kind"`
		Severity   string         `json:"severity"`
		Attributes map[string]any `json:"attributes"`
	}
	decode := func(raw any) []item {
		var body struct {
			Items []item `json:"items"`
		}
		executableE2EDecode(t, mustJSON(t, raw), &body)
		return body.Items
	}

	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "service_status", Arguments: map[string]any{"service_id": "media"},
	})
	if err != nil || result.IsError {
		t.Fatalf("service_status failed: %v\n%s", err, stderr.String())
	}
	items := decode(result.StructuredContent)
	if len(items) != 1 || items[0].Source != "tailscale" || items[0].Kind != "resource_state" {
		t.Fatalf("service_status items: %s", mustJSON(t, result.StructuredContent))
	}
	if items[0].Attributes["state"] != "control_connected" || items[0].Attributes["key_expiry"] != "future" {
		t.Fatalf("device attributes: %+v", items[0].Attributes)
	}
	rawResult := string(mustJSON(t, result.StructuredContent))
	for _, forbidden := range []string{token, "media.tail.example.ts.net", "owner@example.com", "mkey:", "nodekey:", "tag:server", "198.51.100.11"} {
		if strings.Contains(rawResult, forbidden) {
			t.Fatalf("service_status shows %q", forbidden)
		}
	}

	absent, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "service_status", Arguments: map[string]any{"service_id": "absent"},
	})
	if err != nil || absent.IsError {
		t.Fatalf("service_status failed: %v\n%s", err, stderr.String())
	}
	var absentBody executableE2EResponse
	executableE2EDecode(t, mustJSON(t, absent.StructuredContent), &absentBody)
	for _, source := range absentBody.Sources {
		if source.Kind == "tailscale" && (source.Complete || source.Reason != "unmatched_binding") {
			t.Fatalf("an absent device must make the read incomplete: %+v", source)
		}
	}

	history, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "incident_context", Arguments: map[string]any{
			"service_id": "media",
			"start":      "2026-12-01T00:00:00Z",
			"end":        "2026-12-01T01:00:00Z",
		},
	})
	if err != nil || history.IsError {
		t.Fatalf("incident_context failed: %v\n%s", err, stderr.String())
	}
	var historyBody executableE2EResponse
	executableE2EDecode(t, mustJSON(t, history.StructuredContent), &historyBody)
	foundHistory := false
	for _, source := range historyBody.Sources {
		if source.Kind == "tailscale" && source.Reason == "unsupported_history" && !source.Complete {
			foundHistory = true
		}
	}
	if !foundHistory {
		t.Fatalf("a past window must report unsupported_history: %s", mustJSON(t, history.StructuredContent))
	}

	mu.Lock()
	defer mu.Unlock()
	for _, request := range requests {
		if !strings.HasPrefix(request, "GET ") || !strings.Contains(request, "/api/v2/tailnet/-/devices") {
			t.Fatalf("unexpected request: %s", request)
		}
		if strings.Contains(request, "fields=") {
			t.Fatalf("request asks for an explicit fields value: %s", request)
		}
	}
	if len(requests) < 2 {
		t.Fatalf("the server saw %d requests", len(requests))
	}
}
