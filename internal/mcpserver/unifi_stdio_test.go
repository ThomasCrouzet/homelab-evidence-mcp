package mcpserver

import (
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

// TestStdioUnifiEvidence drives the executable against the documented UniFi
// Network integration API fixture. The fixture is synthetic and the server
// checks the X-API-KEY header on each request.
func TestStdioUnifiEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	token := "ui" + "fixture" + "key" + "value"
	read := func(name string) string {
		body, err := os.ReadFile(filepath.Join("..", "adapters", "upstream", "testdata", "unifi", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	info := read("info-11.1.61.json")
	sites := read("sites-11.1.61.json")
	page1 := read("devices-page1-11.1.61.json")
	page2 := read("devices-page2-11.1.61.json")
	stats := read("stats-11.1.61.json")
	clients := read("clients-11.1.61.json")
	const siteID = "11111111-1111-4111-8111-111111111111"
	const deviceID = "22222222-2222-4222-8222-222222222222"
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
		if r.Header.Get("X-API-KEY") != token {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"statusCode":401,"statusName":"UNAUTHORIZED","message":"Missing credentials"}`))
			return
		}
		switch {
		case r.URL.Path == "/v1/info" && r.URL.RawQuery == "":
			_, _ = w.Write([]byte(info))
		case r.URL.Path == "/v1/sites" && r.URL.RawQuery == "limit=200&offset=0":
			_, _ = w.Write([]byte(sites))
		case r.URL.Path == "/v1/sites/"+siteID+"/devices" && r.URL.RawQuery == "limit=200&offset=0":
			_, _ = w.Write([]byte(page1))
		case r.URL.Path == "/v1/sites/"+siteID+"/devices" && r.URL.RawQuery == "limit=200&offset=1":
			_, _ = w.Write([]byte(page2))
		case r.URL.Path == "/v1/sites/"+siteID+"/devices/"+deviceID+"/statistics/latest" && r.URL.RawQuery == "":
			_, _ = w.Write([]byte(stats))
		case r.URL.Path == "/v1/sites/"+siteID+"/clients" && r.URL.RawQuery == "limit=0&offset=0":
			_, _ = w.Write([]byte(clients))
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
  ui:
    kind: "unifi"
    base_url: ` + server.URL + `
    auth:
      scheme: "header"
      header: "X-API-KEY"
      token_env: "HEM_UNIFI_TOKEN"
services:
  - id: edge
    sources:
      unifi:
        source: ui
        site: example.internal
        devices: [ap.example.invalid]
        client_count: true
  - id: absent
    sources:
      unifi:
        source: ui
        site: example.internal
        devices: [absent.example.invalid]
`
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}
	binary := stdioTestBinary(t, ctx)
	var stderr lockedBuffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Env = append(os.Environ(), "HEM_UNIFI_TOKEN="+token)
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "unifi-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v\nstderr:\n%s", err, stderr.String())
	}
	defer func() { _ = session.Close() }()

	type item struct {
		Source     string         `json:"source"`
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
		Name: "service_status", Arguments: map[string]any{"service_id": "edge"},
	})
	if err != nil || result.IsError {
		t.Fatalf("service_status failed: %v\n%s", err, stderr.String())
	}
	items := decode(result.StructuredContent)
	if len(items) != 2 {
		t.Fatalf("edge items %s", mustJSON(t, result.StructuredContent))
	}
	var device, count *item
	for index := range items {
		if items[index].Kind != "resource_state" || items[index].Source != "unifi" {
			t.Fatalf("item kind %+v", items[index])
		}
		if items[index].Attributes["state"] == "count" {
			count = &items[index]
		} else {
			device = &items[index]
		}
	}
	if device == nil || count == nil {
		t.Fatalf("edge items %s", mustJSON(t, result.StructuredContent))
	}
	if device.Attributes["state"] != "online" || count.Attributes["client_count"] != float64(7) {
		t.Fatalf("edge attributes device=%+v count=%+v", device.Attributes, count.Attributes)
	}
	rawResult := string(mustJSON(t, result.StructuredContent))
	for _, forbidden := range []string{token, "ap.example.invalid", "switch.example.invalid", "example.internal", siteID, deviceID, "02:00:00:00:00:02", "192.0.2.12", "U6-LR"} {
		if strings.Contains(rawResult, forbidden) {
			t.Fatalf("service_status shows %q", forbidden)
		}
	}

	absent, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "service_status", Arguments: map[string]any{"service_id": "absent"},
	})
	if err != nil || absent.IsError {
		t.Fatalf("absent service_status failed: %v\n%s", err, stderr.String())
	}
	absentItems := decode(absent.StructuredContent)
	if len(absentItems) != 1 || absentItems[0].Attributes["found"] != false || absentItems[0].Severity != "unknown" {
		t.Fatalf("absent items %s", mustJSON(t, absent.StructuredContent))
	}

	mu.Lock()
	beforeIncident := len(requests)
	mu.Unlock()
	incident, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "incident_context", Arguments: map[string]any{
			"service_id": "edge",
			"start":      "2026-12-20T09:00:00Z",
			"end":        "2026-12-20T10:05:00Z",
		},
	})
	if err != nil || incident.IsError {
		t.Fatalf("incident_context failed: %v\n%s", err, stderr.String())
	}
	var incidentBody executableE2EResponse
	executableE2EDecode(t, mustJSON(t, incident.StructuredContent), &incidentBody)
	sawHistory := false
	for _, source := range incidentBody.Sources {
		if source.Kind == "unifi" {
			sawHistory = true
			if source.Status != "ok" || source.Reason != "unsupported_history" || source.Complete {
				t.Fatalf("past window outcome %+v", source)
			}
		}
	}
	if !sawHistory {
		t.Fatalf("incident_context has no unifi outcome: %s", mustJSON(t, incident.StructuredContent))
	}
	mu.Lock()
	if len(requests) != beforeIncident {
		mu.Unlock()
		t.Fatalf("a past window sends requests")
	}
	for _, request := range requests {
		method, uri, _ := strings.Cut(request, " ")
		if method != http.MethodGet {
			mu.Unlock()
			t.Fatalf("non-GET request %s", request)
		}
		if strings.Contains(uri, "/clients") && !strings.Contains(uri, "limit=0&offset=0") {
			mu.Unlock()
			t.Fatalf("client read query %s", uri)
		}
	}
	mu.Unlock()
	if strings.Contains(stderr.String(), token) {
		t.Fatal("stderr shows the credential")
	}
}
