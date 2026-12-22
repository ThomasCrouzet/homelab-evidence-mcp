package mcpserver

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestStdioMetricsScrape proves that the executable reads one fixed metrics
// URL, keeps the configured families and labels, drops every other family, and
// reports a past window as unsupported history.
func TestStdioMetricsScrape(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	scrape := "# HELP node_load1 One minute load average.\n" +
		"# TYPE node_load1 gauge\n" +
		"node_load1{instance=\"host1\"} 1.42\n" +
		"# TYPE node_memory_MemAvailable_bytes gauge\n" +
		"node_memory_MemAvailable_bytes{instance=\"host1\"} 2147483648\n" +
		"# TYPE node_hwmon_temp_celsius gauge\n" +
		"node_hwmon_temp_celsius{instance=\"host1\"} NaN\n" +
		"# TYPE app_internal_secret gauge\n" +
		"app_internal_secret 42\n"
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/metrics" {
			http.NotFound(w, r)
			return
		}
		requests.Add(1)
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = fmt.Fprint(w, scrape)
	}))
	t.Cleanup(server.Close)

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := fmt.Sprintf(`version: 1
limits:
  default_window: 15m
  max_incident_window: 1h
sources:
  prom:
    kind: metrics
    base_url: %s
services:
  - id: app
    sources:
      metrics:
        source: prom
        families: [node_load1, node_memory_MemAvailable_bytes, node_hwmon_temp_celsius]
        labels: [instance]
`, server.URL)
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "metrics-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v\nstderr:\n%s", err, stderr.String())
	}
	defer func() { _ = session.Close() }()

	type sample struct {
		Source     string         `json:"source"`
		SourceID   string         `json:"source_id"`
		Summary    string         `json:"summary"`
		Severity   string         `json:"severity"`
		Truncated  bool           `json:"truncated"`
		Attributes map[string]any `json:"attributes"`
	}
	type outcome struct {
		Kind     string `json:"kind"`
		Source   string `json:"source_name"`
		Status   string `json:"status"`
		Reason   string `json:"reason"`
		Complete bool   `json:"complete"`
	}
	status, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "service_status", Arguments: map[string]any{"service_id": "app"},
	})
	if err != nil || status.IsError {
		t.Fatalf("service_status failed: %v\nstderr:\n%s", err, stderr.String())
	}
	var statusBody struct {
		Items   []sample  `json:"items"`
		Sources []outcome `json:"sources"`
	}
	executableE2EDecode(t, mustJSON(t, status.StructuredContent), &statusBody)
	if len(statusBody.Items) != 3 {
		t.Fatalf("items = %d, want 3: %s", len(statusBody.Items), mustJSON(t, status.StructuredContent))
	}
	families := map[string]bool{}
	for _, item := range statusBody.Items {
		if item.Source != "metrics" {
			t.Fatalf("item source %q", item.Source)
		}
		family, _ := item.Attributes["family"].(string)
		// JSON has no NaN, so the text and the state carry the value.
		if state := item.Attributes["value_state"]; (family == "node_hwmon_temp_celsius") != (state == "nan") {
			t.Fatalf("family %s has the value state %v", family, state)
		}
		families[family] = true
		if item.Summary == "" || item.Severity != "info" || item.Truncated {
			t.Fatalf("item %+v", item)
		}
		labels, _ := item.Attributes["labels"].(map[string]any)
		if labels["instance"] != "host1" {
			t.Fatalf("labels %v", item.Attributes["labels"])
		}
	}
	if !families["node_load1"] || !families["node_memory_MemAvailable_bytes"] {
		t.Fatalf("the allowed families are missing: %v", families)
	}
	if families["app_internal_secret"] {
		t.Fatalf("a family outside the allowlist reached the evidence: %v", families)
	}
	var statusOutcome *outcome
	for index := range statusBody.Sources {
		if statusBody.Sources[index].Kind == "metrics" {
			statusOutcome = &statusBody.Sources[index]
		}
	}
	if statusOutcome == nil || statusOutcome.Source != "prom" || statusOutcome.Status != "ok" || !statusOutcome.Complete {
		t.Fatalf("sources %+v", statusBody.Sources)
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("%d requests for one read", got)
	}

	// The second read comes from the source cache and must stay readable.
	again, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "service_status", Arguments: map[string]any{"service_id": "app"},
	})
	if err != nil || again.IsError {
		t.Fatalf("the second service_status failed: %v", err)
	}
	statusBody.Items = nil
	executableE2EDecode(t, mustJSON(t, again.StructuredContent), &statusBody)
	if len(statusBody.Items) != 3 {
		t.Fatalf("the cached read gave %d items: %s", len(statusBody.Items), mustJSON(t, again.StructuredContent))
	}

	past := time.Now().UTC().Add(-6 * time.Hour).Format(time.RFC3339)
	history, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "incident_context",
		Arguments: map[string]any{"service_id": "app", "end": past, "duration": "15m"},
	})
	if err != nil || history.IsError {
		t.Fatalf("incident_context failed: %v\nstderr:\n%s", err, stderr.String())
	}
	var historyBody struct {
		Items   []sample  `json:"items"`
		Sources []outcome `json:"sources"`
	}
	executableE2EDecode(t, mustJSON(t, history.StructuredContent), &historyBody)
	if len(historyBody.Items) != 0 {
		t.Fatalf("a past window gave %d items", len(historyBody.Items))
	}
	var historyOutcome *outcome
	for index := range historyBody.Sources {
		if historyBody.Sources[index].Kind == "metrics" {
			historyOutcome = &historyBody.Sources[index]
		}
	}
	if historyOutcome == nil || historyOutcome.Reason != "unsupported_history" {
		t.Fatalf("sources %+v raw %s", historyBody.Sources, mustJSON(t, history.StructuredContent))
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("the past window sent a request: %d", got)
	}
}
