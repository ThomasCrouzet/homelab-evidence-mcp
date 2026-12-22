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
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// TestStdioOpnsenseEvidence drives the executable against OPNsense 26.7.11
// fixtures. Fixtures are synthetic. The server rejects each method except GET
// and each path that the adapter must not call.
func TestStdioOpnsenseEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	apiKey := "opn" + "key" + "1234"
	secret := "opn" + "secret" + "5678"
	fixture := func(name string) string {
		raw, err := os.ReadFile(filepath.Join("..", "adapters", "upstream", "testdata", "opnsense", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	bodies := map[string]string{
		"/api/core/firmware/status":               fixture("firmware-status-26.7.11.json"),
		"/api/routes/gateway/status":              fixture("gateway-status-26.7.11.json"),
		"/api/interfaces/overview/interfacesInfo": fixture("interfaces-info-26.7.11.json"),
		"/api/core/service/search":                fixture("service-search-26.7.11.json"),
	}
	var mu sync.Mutex
	var requests []string
	failMode := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		failing := failMode
		mu.Unlock()
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body, ok := bodies[r.URL.Path]
		if !ok || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		if failing {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprintf(w, `{"error":"upstream failure %s %s"}`, apiKey, secret)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := `version: 1
limits:
  default_window: 1h
  max_incident_window: 24h
sources:
  opn:
    kind: "opnsense"
    base_url: ` + server.URL + `
    auth:
      scheme: "basic"
      username: "` + apiKey + `"
      password_env: "HEM_OPNSENSE_SECRET"
services:
  - id: edge
    sources:
      opnsense:
        source: opn
        gateways: [WAN_GW]
        interfaces: [wan]
        services: [openssh, unbound]
  - id: edge-two
    sources:
      opnsense:
        source: opn
        gateways: [WAN_GW]
        interfaces: [wan]
        services: [openssh, unbound]
  - id: edge-err
    sources:
      opnsense:
        source: opn
        gateways: [WAN_GW]
        interfaces: [wan]
        services: [openssh, unbound]
`
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	var stderr lockedBuffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Env = append(os.Environ(), "HEM_OPNSENSE_SECRET="+secret)
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "opnsense-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v\nstderr:\n%s", err, stderr.String())
	}
	defer func() { _ = session.Close() }()

	decode := func(raw any) []evidence.Item {
		var body struct {
			Items []evidence.Item `json:"items"`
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
	byObject := map[string]evidence.Item{}
	for _, item := range decode(result.StructuredContent) {
		if item.Source != "opnsense" {
			continue
		}
		if item.Kind != "resource_state" {
			t.Fatalf("item kind %q", item.Kind)
		}
		object, _ := item.Attributes["object"].(string)
		byObject[object] = item
	}
	for _, want := range []string{"firmware", "WAN_GW", "wan", "openssh", "unbound"} {
		if _, ok := byObject[want]; !ok {
			t.Fatalf("service_status misses %s: %s", want, mustJSON(t, result.StructuredContent))
		}
	}
	if state := byObject["firmware"].Attributes["state"]; state != "none" || byObject["firmware"].Severity != "info" {
		t.Fatalf("firmware state %v severity %q", state, byObject["firmware"].Severity)
	}
	if byObject["firmware"].Attributes["version"] != "26.7.11" {
		t.Fatalf("firmware version %v", byObject["firmware"].Attributes["version"])
	}
	if state := byObject["WAN_GW"].Attributes["state"]; state != "none" || byObject["WAN_GW"].Severity != "info" {
		t.Fatalf("gateway state %v severity %q", state, byObject["WAN_GW"].Severity)
	}
	if _, leaked := byObject["WAN_GW"].Attributes["address"]; leaked {
		t.Fatal("gateway item shows the address")
	}
	if state := byObject["wan"].Attributes["state"]; state != "up" || byObject["wan"].Severity != "info" {
		t.Fatalf("interface state %v severity %q", state, byObject["wan"].Severity)
	}
	if _, leaked := byObject["wan"].Attributes["description"]; leaked {
		t.Fatal("interface item shows the description")
	}
	if byObject["openssh"].Severity != "info" {
		t.Fatalf("running service severity %q", byObject["openssh"].Severity)
	}
	if byObject["unbound"].Severity != "unknown" || byObject["unbound"].Attributes["reported_running"] != false {
		t.Fatalf("not running service %+v", byObject["unbound"])
	}
	firstJSON := string(mustJSON(t, result.StructuredContent))
	for _, forbidden := range []string{"203.0.113", "00:11:22", "WAN uplink", "Secure Shell", "product_mirror", apiKey, secret} {
		if strings.Contains(firstJSON, forbidden) {
			t.Fatalf("service_status shows %q", forbidden)
		}
	}

	before := len(requests)
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "service_status", Arguments: map[string]any{"service_id": "edge-two"},
	}); err != nil {
		t.Fatalf("second service_status failed: %v\n%s", err, stderr.String())
	}
	mu.Lock()
	secondRead := len(requests) - before
	mu.Unlock()
	if secondRead != 4 {
		t.Fatalf("a second source read sends %d requests, want 4 with no stored response", secondRead)
	}

	mu.Lock()
	failMode = true
	mu.Unlock()
	failed, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "service_status", Arguments: map[string]any{"service_id": "edge-err"},
	})
	if err != nil {
		t.Fatalf("failed service_status transport error: %v", err)
	}
	var failedBody executableE2EResponse
	executableE2EDecode(t, mustJSON(t, failed.StructuredContent), &failedBody)
	foundError := false
	for _, source := range failedBody.Sources {
		if source.Kind != "opnsense" {
			continue
		}
		foundError = true
		if source.Status != "error" || source.Complete {
			t.Fatalf("failed source %+v", source)
		}
		for _, forbidden := range []string{apiKey, secret, "upstream failure"} {
			if strings.Contains(source.Error, forbidden) {
				t.Fatalf("outcome error shows %q: %s", forbidden, source.Error)
			}
		}
	}
	if !foundError {
		t.Fatalf("failed read has no opnsense outcome: %s", mustJSON(t, failed.StructuredContent))
	}
	if got := string(mustJSON(t, failed.StructuredContent)); strings.Contains(got, apiKey) || strings.Contains(got, secret) {
		t.Fatal("failed read shows a credential")
	}

	mu.Lock()
	failMode = false
	requestCount := len(requests)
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
		if source.Kind == "opnsense" {
			sawHistory = true
			if source.Status != "ok" || source.Reason != "unsupported_history" || source.Complete {
				t.Fatalf("past window outcome %+v", source)
			}
		}
	}
	if !sawHistory {
		t.Fatalf("incident_context has no opnsense outcome: %s", mustJSON(t, incident.StructuredContent))
	}
	for _, item := range decode(incident.StructuredContent) {
		if item.Source == "opnsense" {
			t.Fatal("a past window gives an opnsense item")
		}
	}
	mu.Lock()
	afterIncident := len(requests)
	mu.Unlock()
	if afterIncident != requestCount {
		t.Fatalf("a past window sends %d requests", afterIncident-requestCount)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, request := range requests {
		method, uri, _ := strings.Cut(request, " ")
		if method != http.MethodGet {
			t.Fatalf("a non-GET request reached the server: %s", request)
		}
		if _, ok := bodies[uri]; !ok {
			t.Fatalf("the adapter called a route outside the allowlist: %s", request)
		}
	}
	if len(requests) == 0 {
		t.Fatal("the server saw no request")
	}
	if logs := stderr.String(); strings.Contains(logs, apiKey) || strings.Contains(logs, secret) {
		t.Fatalf("stderr shows a credential:\n%s", logs)
	}
}
