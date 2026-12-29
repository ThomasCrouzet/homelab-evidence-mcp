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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/metrics"
)

// TestStdioMetricProfiles proves that the executable reads the ZFS storage
// and NUT UPS profile fixtures through the documented configuration. The
// fixtures pass config parsing, destination registration, the attribute
// schema, and the tool response, not only a hand-built client.
func TestStdioMetricProfiles(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	profiles := []struct {
		name         string
		sourceName   string
		serviceID    string
		fixture      string
		families     []string
		labels       []string
		wantFamilies []string
	}{
		{
			name:       "zfs",
			sourceName: "zfs",
			serviceID:  "storage",
			fixture:    "zfs/zfs-pools-healthy-v0.1.2.txt",
			families:   metrics.ZFSProfileFamilies,
			labels:     metrics.ZFSProfileLabels,
			wantFamilies: []string{
				"zfs_up",
				"zfs_pool_state",
				"zfs_pool_size_bytes",
				"zfs_vdev_state",
			},
		},
		{
			name:       "nut",
			sourceName: "nut",
			serviceID:  "ups",
			fixture:    "nut/nut-ups-normal-v3.3.0.txt",
			families:   metrics.NUTProfileFamilies,
			labels:     metrics.NUTProfileLabels,
			wantFamilies: []string{
				"network_ups_tools_ups_status",
				"network_ups_tools_battery_charge",
				"network_ups_tools_battery_runtime",
				"network_ups_tools_ups_load",
			},
		},
	}

	for _, profile := range profiles {
		t.Run(profile.name, func(t *testing.T) {
			body, err := os.ReadFile("../adapters/upstream/testdata/metrics/" + profile.fixture)
			if err != nil {
				t.Fatal(err)
			}
			var requests atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/metrics" {
					http.NotFound(w, r)
					return
				}
				requests.Add(1)
				w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
				_, _ = w.Write(body)
			}))
			t.Cleanup(server.Close)

			familiesYAML := strings.Join(profile.families, ", ")
			labelsYAML := strings.Join(profile.labels, ", ")
			configPath := filepath.Join(t.TempDir(), "config.yaml")
			configText := fmt.Sprintf(`version: 1
sources:
  %s:
    kind: metrics
    base_url: %s
services:
  - id: %s
    sources:
      metrics:
        source: %s
        families: [%s]
        labels: [%s]
`, profile.sourceName, server.URL, profile.serviceID, profile.sourceName, familiesYAML, labelsYAML)
			if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
				t.Fatal(err)
			}

			binary := stdioTestBinary(t, ctx)
			var stderr bytes.Buffer
			command := exec.CommandContext(ctx, binary, "--config", configPath)
			command.Stderr = &stderr
			client := mcp.NewClient(&mcp.Implementation{Name: "metric-profiles-fixture", Version: "1"}, nil)
			session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
			if err != nil {
				t.Fatalf("connect to executable: %v\nstderr:\n%s", err, stderr.String())
			}
			defer func() { _ = session.Close() }()

			status, err := session.CallTool(ctx, &mcp.CallToolParams{
				Name: "service_status", Arguments: map[string]any{"service_id": profile.serviceID},
			})
			if err != nil || status.IsError {
				t.Fatalf("service_status failed: %v\nstderr:\n%s", err, stderr.String())
			}
			var statusBody struct {
				Items []struct {
					Source     string         `json:"source"`
					SourceID   string         `json:"source_id"`
					Attributes map[string]any `json:"attributes"`
				} `json:"items"`
				Sources []struct {
					Kind     string `json:"kind"`
					Source   string `json:"source_name"`
					Status   string `json:"status"`
					Complete bool   `json:"complete"`
				} `json:"sources"`
			}
			executableE2EDecode(t, mustJSON(t, status.StructuredContent), &statusBody)
			if len(statusBody.Items) == 0 {
				t.Fatalf("the %s profile read gave no item: %s", profile.name, mustJSON(t, status.StructuredContent))
			}
			families := make(map[string]bool, len(statusBody.Items))
			for _, item := range statusBody.Items {
				if item.Source != "metrics" {
					t.Fatalf("item source %q, want metrics", item.Source)
				}
				family, _ := item.Attributes["family"].(string)
				families[family] = true
				if known, _ := item.Attributes["source_time_known"].(bool); known {
					t.Fatalf("the item %s claims a source time", item.SourceID)
				}
			}
			for _, want := range profile.wantFamilies {
				if !families[want] {
					t.Fatalf("the %s profile evidence misses the family %q: %v", profile.name, want, families)
				}
			}
			allowed := make(map[string]bool, len(profile.families))
			for _, family := range profile.families {
				allowed[family] = true
			}
			for family := range families {
				if !allowed[family] {
					t.Fatalf("the %s profile evidence carries the family %q outside the allowlist", profile.name, family)
				}
			}
			var outcome *struct {
				Kind     string `json:"kind"`
				Source   string `json:"source_name"`
				Status   string `json:"status"`
				Complete bool   `json:"complete"`
			}
			for index := range statusBody.Sources {
				if statusBody.Sources[index].Kind == "metrics" {
					outcome = &statusBody.Sources[index]
				}
			}
			if outcome == nil || outcome.Source != profile.sourceName || outcome.Status != "ok" || !outcome.Complete {
				t.Fatalf("the %s profile source outcome: %+v", profile.name, statusBody.Sources)
			}
			if got := requests.Load(); got != 1 {
				t.Fatalf("the %s profile sent %d requests, want 1", profile.name, got)
			}
		})
	}
}
