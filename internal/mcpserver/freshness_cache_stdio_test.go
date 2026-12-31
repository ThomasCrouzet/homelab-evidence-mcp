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

// This test detects a freshness profile that the server applies on the first
// read but not on a source cache hit, and a per-source cache TTL that changes
// no observable behavior. The fast profile bounds live at 30s and recent at
// 2m. A fixture observation 40s old is recent under fast and live under the
// normal profile that the adapter computes with. Both reads must report
// recent, and the second read must keep the first observed_at. A source with
// cache_ttl 0s must send one upstream request per read, while a source with a
// positive cache_ttl sends one request for two reads.
func TestStdioFreshnessProfileAndPerSourceCacheTTL(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	newFixture := func(calls *atomic.Int32) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/api/v1/endpoints/statuses" {
				http.NotFound(w, r)
				return
			}
			calls.Add(1)
			observed := time.Now().UTC().Truncate(time.Second).Add(-40 * time.Second)
			_, _ = fmt.Fprintf(w, `[{"name":"api","key":"api","results":[{"success":true,"status":200,"timestamp":%q}]}]`,
				observed.Format(time.RFC3339))
		}))
	}

	var fastCalls atomic.Int32
	fastUpstream := newFixture(&fastCalls)
	defer fastUpstream.Close()

	var noCacheCalls atomic.Int32
	noCacheUpstream := newFixture(&noCacheCalls)
	defer noCacheUpstream.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := fmt.Sprintf(`version: 1
limits:
  source_cache_ttl: 15s
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  gatus-fast:
    kind: gatus
    base_url: %s
    freshness_profile: fast
    cache_ttl: 30s
  gatus-nocache:
    kind: gatus
    base_url: %s
    cache_ttl: 0s
services:
  - id: fast
    sources:
      gatus: { source: gatus-fast, endpoint_key: api }
  - id: nocache
    sources:
      gatus: { source: gatus-nocache, endpoint_key: api }
`, fastUpstream.URL, noCacheUpstream.URL)
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "freshness-cache-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v\nstderr:\n%s", err, stderr.String())
	}
	defer func() { _ = session.Close() }()

	type item struct {
		ObservedAt time.Time `json:"observed_at"`
		Freshness  string    `json:"freshness"`
	}
	call := func(serviceID string) item {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "service_status", Arguments: map[string]any{"service_id": serviceID},
		})
		if err != nil || result.IsError {
			t.Fatalf("service_status %s failed: %v", serviceID, err)
		}
		var body struct {
			Items []item `json:"items"`
		}
		executableE2EDecode(t, mustJSON(t, result.StructuredContent), &body)
		if len(body.Items) != 1 {
			t.Fatalf("service %s items=%d: %s", serviceID, len(body.Items), mustJSON(t, result.StructuredContent))
		}
		return body.Items[0]
	}

	// The fast profile bounds live at 30s. The fixture observation is 40s old,
	// so both reads must report recent. The adapter computes live with the
	// normal profile. Without the recompute in RunSource, both reads would
	// report live.
	first := call("fast")
	if first.Freshness != "recent" {
		t.Fatalf("first read freshness=%q, want recent under fast profile", first.Freshness)
	}
	second := call("fast")
	if second.Freshness != "recent" {
		t.Fatalf("cache hit freshness=%q, want recent under fast profile", second.Freshness)
	}
	if !second.ObservedAt.Equal(first.ObservedAt) {
		t.Fatalf("cache hit moved observed_at: %s != %s", second.ObservedAt, first.ObservedAt)
	}
	if fastCalls.Load() != 1 {
		t.Fatalf("fast source upstream calls=%d, want 1 for two reads", fastCalls.Load())
	}

	// A source with cache_ttl 0s sends one upstream request per read.
	call("nocache")
	call("nocache")
	if noCacheCalls.Load() != 2 {
		t.Fatalf("nocache source upstream calls=%d, want 2 for two reads", noCacheCalls.Load())
	}
}
