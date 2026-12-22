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

// TestStdioScrutinyEvidence drives the executable against the documented
// Scrutiny summary fixture. The test server rejects every path that the real
// server does not have.
func TestStdioScrutinyEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	summary, err := os.ReadFile(filepath.Join("..", "adapters", "upstream", "testdata", "scrutiny", "summary-v0.11.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	// The executable uses the real clock, so the collection dates must be recent.
	summary = bytes.ReplaceAll(summary, []byte("2026-12-21T10:00:00Z"),
		[]byte(time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)))
	health, err := os.ReadFile(filepath.Join("..", "adapters", "upstream", "testdata", "scrutiny", "health-ok-v0.11.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		if r.Method != http.MethodGet || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/api/summary":
			_, _ = w.Write(summary)
		case "/api/health":
			_, _ = w.Write(health)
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
  scr:
    kind: "scrutiny"
    base_url: ` + server.URL + `
services:
  - id: nas
    sources:
      scrutiny:
        source: scr
        stale_after: 720h
        disks:
          - scrutiny_uuid: "00000000-0000-4000-8000-000000000001"
            label: "pool-a"
  - id: absent
    sources:
      scrutiny:
        source: scr
        stale_after: 720h
        disks:
          - scrutiny_uuid: "00000000-0000-4000-8000-000000000003"
            label: "pool-c"
`
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "scrutiny-fixture", Version: "1"}, nil)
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
		Name: "service_status", Arguments: map[string]any{"service_id": "nas"},
	})
	if err != nil || result.IsError {
		t.Fatalf("service_status failed: %v\n%s", err, stderr.String())
	}
	items := decode(result.StructuredContent)
	if len(items) != 1 || items[0].Source != "scrutiny" || items[0].Kind != "resource_state" {
		t.Fatalf("service_status items: %s", mustJSON(t, result.StructuredContent))
	}
	if items[0].SourceID != "pool-a" || items[0].Attributes["state"] != "healthy" {
		t.Fatalf("disk attributes: %+v", items[0])
	}
	if items[0].Attributes["temperature_c"] != float64(34) || items[0].Attributes["power_on_hours"] != float64(1200) {
		t.Fatalf("measurements: %+v", items[0].Attributes)
	}
	rawResult := string(mustJSON(t, result.StructuredContent))
	for _, forbidden := range []string{
		"EXAMPLE-SERIAL", "/dev/sd", "example-host", "5000000000000", "example-device-uuid",
		"Example Disk", "example-label-", "00000000-0000-4000-8000-000000000",
	} {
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
		if source.Kind == "scrutiny" && (source.Complete || source.Reason != "unmatched_binding") {
			t.Fatalf("a missing disk must make the read incomplete: %+v", source)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) != 4 {
		t.Fatalf("requests: %v", requests)
	}
	for _, request := range requests {
		if request != "GET /api/summary" && request != "GET /api/health" {
			t.Fatalf("unexpected request: %s", request)
		}
	}
}
