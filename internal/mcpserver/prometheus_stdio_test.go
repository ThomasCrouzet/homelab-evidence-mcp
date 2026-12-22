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
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestStdioPrometheusSnapshot drives the executable against a Prometheus API
// that returns a down target and a firing alert. Fixtures are synthetic.
func TestStdioPrometheusSnapshot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	t0 := time.Now().UTC().Truncate(1e9)
	t0 = t0.Add(-time.Minute)
	older := t0.Add(-time.Minute)

	snapshot := fmt.Sprintf(
		`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"__name__":"up","job":"api"},"value":[%d,"0"]}]}}`,
		t0.Unix())
	window := fmt.Sprintf(
		`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"__name__":"up","job":"api"},"values":[[%d,"1"],[%d,"0"]]}]}}`,
		older.Unix(), t0.Unix())
	rules := `{"status":"success","data":{"groups":[{"rules":[{"name":"ApiDown","type":"alerting","health":"ok"}]}]}}`
	alerts := fmt.Sprintf(
		`{"status":"success","data":{"alerts":[{"labels":{"alertname":"ApiDown","severity":"critical"},"annotations":{"summary":"api is down"},"state":"firing","activeAt":%q,"value":"0"}]}}`,
		older.Format(time.RFC3339))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/api/v1/query":
			_, _ = w.Write([]byte(snapshot))
		case "/api/v1/query_range":
			_, _ = w.Write([]byte(window))
		case "/api/v1/rules":
			_, _ = w.Write([]byte(rules))
		case "/api/v1/alerts":
			_, _ = w.Write([]byte(alerts))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := `version: 1
limits:
  default_window: 30m
  max_incident_window: 2h
sources:
  prom:
    kind: "prometheus"
    base_url: ` + server.URL + `
services:
  - id: app
    sources:
      prometheus:
        source: prom
        queries:
          - name: api_up
            query: up{job="api"}
            warning_below: 1
        metrics: [up]
        labels: [job]
        rules: [ApiDown]
        step: 1m
        retention: 720h
        series_limit: 50
        sample_limit: 50
`
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "prometheus-fixture", Version: "1"}, nil)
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
	decode := func(name string, raw any) []item {
		var body struct {
			Items []item `json:"items"`
		}
		executableE2EDecode(t, mustJSON(t, raw), &body)
		return body.Items
	}

	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "service_status", Arguments: map[string]any{"service_id": "app"},
	})
	if err != nil || result.IsError {
		t.Fatalf("service_status failed: %v\n%s", err, stderr.String())
	}
	metric, alert := false, false
	for _, entry := range decode("service_status", result.StructuredContent) {
		if entry.Source != "prometheus" {
			continue
		}
		if entry.Kind == "metric_sample" && entry.SourceID == "api_up" {
			metric = entry.Severity == "warning"
		}
		if entry.Kind == "alert_state" && entry.SourceID == "alerts" {
			alert = entry.Attributes["state"] == "firing"
		}
	}
	if !metric || !alert {
		t.Fatalf("service_status missed the metric or the alert: %s", mustJSON(t, result.StructuredContent))
	}

	incident, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "incident_context", Arguments: map[string]any{
			"service_id": "app",
			"start":      older.Add(-time.Minute).Format(time.RFC3339),
			"end":        t0.Add(time.Minute).Format(time.RFC3339),
		},
	})
	if err != nil || incident.IsError {
		t.Fatalf("incident_context failed: %v\n%s", err, stderr.String())
	}
	samples := 0
	for _, entry := range decode("incident_context", incident.StructuredContent) {
		if entry.Source == "prometheus" && entry.Kind == "metric_sample" {
			samples++
		}
	}
	if samples < 2 {
		t.Fatalf("incident_context returned %d samples: %s", samples, mustJSON(t, incident.StructuredContent))
	}
}
