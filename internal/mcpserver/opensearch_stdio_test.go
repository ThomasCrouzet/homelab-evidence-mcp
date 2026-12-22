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

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// TestStdioOpensearchEvidence drives the executable against OpenSearch 3.10.1
// fixtures. The fixtures are synthetic. The server rejects each method except
// GET and each path that the adapter must not call.
func TestStdioOpensearchEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	token := "os" + "token" + "1234"
	fixture := func(name string) string {
		raw, err := os.ReadFile(filepath.Join("..", "adapters", "upstream", "testdata", "opensearch", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	bodies := map[string]string{
		"/":                 fixture("root-3.10.1.json"),
		"/_cluster/health":  fixture("health-green-3.10.1.json"),
		"/app-logs/_search": fixture("search-hits-3.10.1.json"),
	}
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body, ok := bodies[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()

	esBodies := map[string]string{
		"/":                 fixture("elasticsearch-root-9.6.0.json"),
		"/_cluster/health":  fixture("elasticsearch-health-8.15.0.json"),
		"/app-logs/_search": fixture("elasticsearch-search-8.15.0.json"),
	}
	esServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body, ok := esBodies[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer esServer.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := `version: 1
limits:
  default_window: 1h
  max_incident_window: 24h
sources:
  os:
    kind: "opensearch"
    base_url: ` + server.URL + `
    auth:
      scheme: "bearer"
      token_env: "HEM_OPENSEARCH_TOKEN"
  es:
    kind: "opensearch"
    base_url: ` + esServer.URL + `
    auth:
      scheme: "basic"
      username: "elastic"
      password_env: "HEM_ES_PASSWORD"
services:
  - id: logs
    sources:
      opensearch:
        source: os
        indices: [app-logs]
        query: "level:ERROR AND service:api"
        time_field: "@timestamp"
        message_field: message
        fields: ["@timestamp", message, level, service]
        size: 10
  - id: severity
    sources:
      opensearch:
        source: os
        indices: [app-logs]
        query: "level:ERROR AND service:api"
        time_field: "@timestamp"
        message_field: message
        severity_field: service
        fields: ["@timestamp", message, service]
        size: 10
  - id: els
    sources:
      opensearch:
        source: es
        product: elasticsearch
        indices: [app-logs]
        query: "level:ERROR AND service:api"
        time_field: "@timestamp"
        message_field: message
        fields: ["@timestamp", message, level, service]
        size: 10
  - id: cluster
    sources:
      opensearch:
        source: os
`
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	var stderr lockedBuffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Env = append(os.Environ(), "HEM_OPENSEARCH_TOKEN="+token, "HEM_ES_PASSWORD="+"es"+"pass"+"1234")
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "opensearch-fixture", Version: "1"}, nil)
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

	status, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "service_status", Arguments: map[string]any{"service_id": "cluster"},
	})
	if err != nil || status.IsError {
		t.Fatalf("service_status failed: %v\n%s", err, stderr.String())
	}
	items := decode(status.StructuredContent)
	if len(items) != 1 || items[0].Kind != evidence.KindResourceState || items[0].Severity != evidence.SeverityInfo {
		t.Fatalf("health items: %s", mustJSON(t, items))
	}

	incident, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "incident_context", Arguments: map[string]any{
			"service_id": "logs",
			"start":      "2026-12-21T10:00:00Z",
			"end":        "2026-12-21T10:08:00Z",
		},
	})
	if err != nil || incident.IsError {
		t.Fatalf("incident_context failed: %v\n%s", err, stderr.String())
	}
	var logs []evidence.Item
	for _, item := range decode(incident.StructuredContent) {
		if item.Source == "opensearch" {
			logs = append(logs, item)
		}
	}
	if len(logs) != 2 || logs[0].Kind != evidence.KindLogLine {
		t.Fatalf("search items: %s", mustJSON(t, logs))
	}
	for _, item := range logs {
		if strings.Contains(item.SourceID, "app-logs") || strings.Contains(item.SourceID, "doc-") {
			t.Fatalf("source id leaks identity: %s", item.SourceID)
		}
	}

	severityRead, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "incident_context", Arguments: map[string]any{
			"service_id": "severity",
			"start":      "2026-12-21T10:00:00Z",
			"end":        "2026-12-21T10:08:00Z",
		},
	})
	if err != nil || severityRead.IsError {
		t.Fatalf("configured severity field read failed: %v\n%s", err, stderr.String())
	}
	sawSeverity := 0
	for _, item := range decode(severityRead.StructuredContent) {
		if item.Source != "opensearch" || item.Kind != evidence.KindLogLine {
			continue
		}
		sawSeverity++
		if item.Severity != evidence.SeverityUnknown || item.Attributes["severity_source"] != "field" ||
			item.Attributes["severity_field"] != "service" {
			t.Fatalf("configured severity field did not reach the evidence: %s", mustJSON(t, item))
		}
	}
	if sawSeverity != 2 {
		t.Fatalf("configured severity field gave %d log_line items, want 2", sawSeverity)
	}
	elsRead, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "incident_context", Arguments: map[string]any{
			"service_id": "els",
			"start":      "2026-12-21T10:00:00Z",
			"end":        "2026-12-21T10:08:00Z",
		},
	})
	if err != nil || elsRead.IsError {
		t.Fatalf("elasticsearch product read failed: %v\n%s", err, stderr.String())
	}
	sawEls, sawWarning := 0, 0
	for _, item := range decode(elsRead.StructuredContent) {
		if item.Source != "opensearch" || item.Kind != evidence.KindLogLine {
			continue
		}
		sawEls++
		if item.Severity == evidence.SeverityWarning {
			sawWarning++
		}
	}
	if sawEls != 2 || sawWarning != 1 {
		t.Fatalf("elasticsearch product read gave %d items and %d warnings, want 2 and 1", sawEls, sawWarning)
	}
	mu.Lock()
	before := len(requests)
	snapshot := append([]string(nil), requests...)
	mu.Unlock()
	history, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "incident_context", Arguments: map[string]any{
			"service_id": "cluster",
			"start":      "2026-12-20T09:00:00Z",
			"end":        "2026-12-20T10:05:00Z",
		},
	})
	if err != nil || history.IsError {
		t.Fatalf("history incident_context failed: %v\n%s", err, stderr.String())
	}
	mu.Lock()
	after := len(requests)
	mu.Unlock()
	if after != before {
		t.Fatalf("health-only past window sent %d requests", after-before)
	}
	var response executableE2EResponse
	executableE2EDecode(t, mustJSON(t, history.StructuredContent), &response)
	sawHistory := false
	for _, source := range response.Sources {
		if source.Kind == "opensearch" {
			sawHistory = true
			if source.Status != "ok" || source.Reason != "unsupported_history" || source.Complete {
				t.Fatalf("past window outcome %+v", source)
			}
		}
	}
	if !sawHistory {
		t.Fatalf("incident_context has no opensearch outcome: %s", mustJSON(t, history.StructuredContent))
	}

	for _, request := range snapshot {
		fields := strings.SplitN(request, " ", 2)
		if len(fields) != 2 || fields[0] != http.MethodGet {
			t.Fatalf("non-GET request: %s", request)
		}
		path, query, _ := strings.Cut(fields[1], "?")
		switch path {
		case "/", "/_cluster/health":
		case "/app-logs/_search":
			if !strings.Contains(query, "q=%28level%3AERROR+AND+service%3Aapi%29+AND+%40timestamp") {
				t.Fatalf("search query is not fixed: %s", fields[1])
			}
		default:
			t.Fatalf("unexpected path: %s", fields[1])
		}
	}
	if strings.Contains(stderr.String(), token) {
		t.Fatal("stderr shows the credential")
	}
}
