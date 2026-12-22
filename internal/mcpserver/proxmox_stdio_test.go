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
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestStdioProxmoxEvidence drives the executable against a Proxmox VE API
// fixture. Fixtures are synthetic. The token header is checked on each request.
func TestStdioProxmoxEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	token := "pve" + "secret" + "value9"
	wantHeader := "PVEAPIToken=monitoring@pve!readonly=" + token
	fixture := func(name string) string {
		raw, err := os.ReadFile(filepath.Join("..", "adapters", "upstream", "testdata", "proxmox", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	// The executable uses the real clock, and the task retention has a limit.
	// Move the fixed task times to a recent window with the same intervals.
	const fixtureStart = 1797760200
	taskStart := time.Now().UTC().Truncate(time.Second).Add(-2 * time.Hour)
	tasks := regexp.MustCompile(`"(starttime|endtime)": (\d+)`).ReplaceAllStringFunc(
		fixture("task-list-9.x.json"), func(field string) string {
			name, value, _ := strings.Cut(field, ": ")
			seconds, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			return fmt.Sprintf("%s: %d", name, seconds-fixtureStart+taskStart.Unix())
		})
	bodies := map[string]string{
		"/cluster/resources":       fixture("cluster-resources-9.x.json"),
		"/nodes/example-a/status":  fixture("node-status-9.x.json"),
		"/nodes/example-a/storage": fixture("node-storage-9.x.json"),
		"/nodes/example-a/tasks":   tasks,
	}
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != wantHeader {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"data":null}`))
			return
		}
		body, ok := bodies[strings.TrimPrefix(r.URL.Path, "/api2/json")]
		ok = ok && strings.HasPrefix(r.URL.Path, "/api2/json/")
		if !ok {
			http.NotFound(w, r)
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
  pve:
    kind: "proxmox"
    base_url: ` + server.URL + `/api2/json
    auth:
      scheme: "pve_api_token"
      token_id: "monitoring@pve!readonly"
      secret_env: "HEM_PROXMOX_TOKEN"
services:
  - id: cluster
    sources:
      proxmox:
        source: pve
        nodes: [example-a]
        guests: [101, 102]
        storages: [local, coldstore]
  - id: absent
    sources:
      proxmox:
        source: pve
        nodes: [example-a]
        guests: [999]
`
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Env = append(os.Environ(), "HEM_PROXMOX_TOKEN="+token)
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "proxmox-fixture", Version: "1"}, nil)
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
		Name: "service_status", Arguments: map[string]any{"service_id": "cluster"},
	})
	if err != nil || result.IsError {
		t.Fatalf("service_status failed: %v\n%s", err, stderr.String())
	}
	states := map[string]string{}
	for _, entry := range decode(result.StructuredContent) {
		if entry.Source != "proxmox" || entry.Kind != "resource_state" {
			continue
		}
		state, _ := entry.Attributes["state"].(string)
		states[entry.SourceID] = state + ":" + entry.Severity
	}
	for _, want := range []string{"node/example-a", "guest/101", "guest/102", "storage/example-a/local", "storage/example-a/coldstore"} {
		if states[want] == "" {
			t.Fatalf("service_status misses %s: %s", want, mustJSON(t, result.StructuredContent))
		}
	}
	if states["node/example-a"] != "online:info" {
		t.Fatalf("node state %q", states["node/example-a"])
	}
	if states["guest/102"] != "stopped:info" {
		t.Fatalf("stopped guest must be info: %q", states["guest/102"])
	}
	if states["storage/example-a/coldstore"] != "inactive:warning" {
		t.Fatalf("inactive storage state %q", states["storage/example-a/coldstore"])
	}
	if strings.Contains(string(mustJSON(t, result.StructuredContent)), token) {
		t.Fatal("service_status shows the token")
	}

	// A named guest that the source does not list makes the read incomplete.
	absent, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "service_status", Arguments: map[string]any{"service_id": "absent"},
	})
	if err != nil || absent.IsError {
		t.Fatalf("service_status failed: %v\n%s", err, stderr.String())
	}
	var absentBody executableE2EResponse
	executableE2EDecode(t, mustJSON(t, absent.StructuredContent), &absentBody)
	for _, source := range absentBody.Sources {
		if source.Kind == "proxmox" && (source.Complete || source.Reason != "unmatched_binding") {
			t.Fatalf("an absent guest must make the read incomplete: %+v", source)
		}
	}

	incident, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "incident_context", Arguments: map[string]any{
			"service_id": "cluster",
			"start":      taskStart.Add(-50 * time.Minute).Format(time.RFC3339),
			"end":        taskStart.Add(15 * time.Minute).Format(time.RFC3339),
		},
	})
	if err != nil || incident.IsError {
		t.Fatalf("incident_context failed: %v\n%s", err, stderr.String())
	}
	taskItems := 0
	failed := false
	for _, entry := range decode(incident.StructuredContent) {
		if entry.Source != "proxmox" || entry.Kind != "event" {
			continue
		}
		taskItems++
		if entry.Attributes["state"] == "failed" && entry.Severity == "warning" {
			failed = true
		}
	}
	if taskItems != 3 || !failed {
		t.Fatalf("incident_context gave %d tasks, failed=%t: %s", taskItems, failed, mustJSON(t, incident.StructuredContent))
	}
	incidentJSON := mustJSON(t, incident.StructuredContent)
	for _, forbidden := range []string{token, "root@pam", "UPID:", "command failed"} {
		if strings.Contains(string(incidentJSON), forbidden) {
			t.Fatalf("incident_context shows %q", forbidden)
		}
	}

	mu.Lock()
	defer mu.Unlock()
	for _, request := range requests {
		if !strings.HasPrefix(request, "GET ") {
			t.Fatalf("a non-GET request reached the server: %s", request)
		}
	}
	if len(requests) == 0 {
		t.Fatal("the server saw no request")
	}
}
