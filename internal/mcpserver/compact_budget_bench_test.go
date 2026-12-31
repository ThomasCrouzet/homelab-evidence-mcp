package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/correlation"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// This file benchmarks the byte-budget trimming of incident_context. The
// benchmarks cover the compact and the default selection, the service and the
// host scopes, and the cache-miss and cache-hit reads of the source cache.
// The fixture holds synthetic log lines. No benchmark input holds a credential
// or raw evidence, and a benchmark report holds timings and allocation counts
// only.
//
// The trim benchmarks run one row per entry of trimBenchLineSizes. The
// measured cost therefore covers the default and the maximum log line size,
// not only the fixture size.
//
// The configuration sets the tool and source budgets to their documented
// maximum of 1000 per minute. One iteration decodes and trims hundreds of
// items, so it takes more than one millisecond. The default one-second
// benchtime therefore stays below the budgets, and the make bench target
// fixes the iteration count with -benchtime=100x. No benchmark asserts a
// timing threshold.

// trimBenchLineCount is the number of synthetic log lines of the fixture. The
// configuration caps max_log_lines at 500.
const trimBenchLineCount = 500

// trimBenchBudget is the small response byte budget. It forces the trimming
// loop to drop most of the collected items.
const trimBenchBudget = 16 << 10

// trimBenchLineSizes lists the log line size of each trim benchmark row.
// The rows use the fixture size of 200 bytes, the default of
// limits.max_log_line_bytes at 2048 bytes, and its maximum at 16384 bytes.
var trimBenchLineSizes = []int{200, 2048, 16384}

// trimBenchBundle returns a benchmark bundle of count items. Every line
// attribute holds lineBytes bytes, so a trim row can sit at any log line size.
func trimBenchBundle(count, lineBytes int) evidence.Bundle {
	bundle := benchmarkBundle(count)
	line := strings.Repeat("x", lineBytes)
	for index := range bundle.Items {
		bundle.Items[index].Attributes["line"] = line
	}
	return bundle
}

// trimBenchMembers is the member count of the host scope benchmark.
const trimBenchMembers = 8

// trimBenchFixture builds the response body of the Loki fixture. The lines
// sit inside both benchmark windows: the fixed window of the cache-hit
// benchmarks and the sliding window of the cache-miss benchmarks.
func trimBenchFixture(b *testing.B, anchor time.Time) []byte {
	b.Helper()
	values := make([][]string, 0, trimBenchLineCount)
	for index := 0; index < trimBenchLineCount; index++ {
		values = append(values, []string{
			strconv.FormatInt(anchor.Add(-30*time.Minute+time.Duration(index)*time.Second).UnixNano(), 10),
			fmt.Sprintf("line-%04d %s", index, strings.Repeat("x", 200)),
		})
	}
	body, err := json.Marshal(map[string]any{
		"status": "success",
		"data": map[string]any{
			"resultType": "streams",
			"result": []map[string]any{{
				"stream": map[string]string{"container": "app"},
				"values": values,
			}},
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	return body
}

// trimBenchServer starts a Loki fixture that answers every query with the same
// synthetic lines. The returned counter counts the HTTP requests that reached
// the fixture, so a benchmark can prove its cache path.
func trimBenchServer(b *testing.B, body []byte) (*httptest.Server, *int64) {
	b.Helper()
	var requests int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/loki/api/v1/query_range" {
			http.NotFound(w, r)
			return
		}
		atomic.AddInt64(&requests, 1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	b.Cleanup(server.Close)
	return server, &requests
}

// trimBenchLimits is the shared limits block of the benchmark configurations.
// The rate budgets sit at their documented maximum.
const trimBenchLimits = `limits:
  default_window: 1h
  max_incident_window: 2h
  max_log_lines: 500
  max_evidence_items: 1000
  max_incident_response_bytes: 16384
  max_tool_calls_per_minute: 1000
  max_source_requests_per_minute: 1000
  source_cache_ttl: 5m
  per_source_timeout: 30s
  total_timeout: 60s
`

// trimBenchServiceConfig is the benchmark configuration of one service with
// one Loki source.
func trimBenchServiceConfig(baseURL string) string {
	return `version: 1
` + trimBenchLimits + `sources:
  loki:
    kind: loki
    base_url: ` + baseURL + `
services:
  - id: logs
    sources:
      loki: { source: loki, selector: '{container="app"}' }
`
}

// trimBenchHostConfig is the benchmark configuration of one host. Every member
// shares one Loki binding, so one source read serves the whole scope.
func trimBenchHostConfig(baseURL string) string {
	var sb strings.Builder
	sb.WriteString(`version: 1
` + trimBenchLimits + `sources:
  loki:
    kind: loki
    base_url: ` + baseURL + `
services:
`)
	members := make([]string, 0, trimBenchMembers)
	for index := 0; index < trimBenchMembers; index++ {
		id := fmt.Sprintf("svc-%d", index)
		members = append(members, id)
		fmt.Fprintf(&sb, "  - id: %s\n    sources:\n      loki: { source: loki, selector: '{container=\"app\"}' }\n", id)
	}
	fmt.Fprintf(&sb, "hosts:\n  - id: host-bench\n    members: [%s]\n", strings.Join(members, ", "))
	return sb.String()
}

// trimBenchApp builds an App for a benchmark configuration.
func trimBenchApp(b *testing.B, raw string) *App {
	b.Helper()
	cfg, err := config.Parse([]byte(raw))
	if err != nil {
		b.Fatalf("parse config: %v", err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		b.Fatalf("new app: %v", err)
	}
	return app
}

// trimBenchServiceCall runs one service-scoped incident_context call and fails
// the benchmark on a tool error.
func trimBenchServiceCall(b *testing.B, app *App, in incidentIn) {
	b.Helper()
	res, _, err := app.toolIncidentContext(context.Background(), nil, in)
	if err != nil {
		b.Fatal(err)
	}
	if res == nil || res.IsError {
		b.Fatalf("incident_context returned an error: %+v", res)
	}
}

// trimBenchScopeCall runs one host-scoped incident_context call and fails the
// benchmark on a tool error.
func trimBenchScopeCall(b *testing.B, app *App, in scopedIncidentIn) {
	b.Helper()
	res, _, err := app.toolScopedIncidentContext(context.Background(), nil, in)
	if err != nil {
		b.Fatal(err)
	}
	if res == nil || res.IsError {
		b.Fatalf("incident_context scope returned an error: %+v", res)
	}
}

// BenchmarkCompactTrimLargeSmallBudget measures the compact selection with
// 1000 items and a small byte budget. The trimming loop serializes the whole
// response after each drop pass. One row runs per log line size.
func BenchmarkCompactTrimLargeSmallBudget(b *testing.B) {
	for _, lineBytes := range trimBenchLineSizes {
		b.Run(fmt.Sprintf("line_bytes=%d", lineBytes), func(b *testing.B) {
			bundle := trimBenchBundle(1000, lineBytes)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := compactIncident(builtinCatalog(), bundle, 1000, trimBenchBudget); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkDefaultTrimLargeSmallBudget measures the default selection with the
// same input. It runs the steps of the tool handler: it annotates the item and
// outcome times, rebuilds the timeline, and enforces the byte budget. One row
// runs per log line size.
func BenchmarkDefaultTrimLargeSmallBudget(b *testing.B) {
	for _, lineBytes := range trimBenchLineSizes {
		b.Run(fmt.Sprintf("line_bytes=%d", lineBytes), func(b *testing.B) {
			input := trimBenchBundle(1000, lineBytes)
			start := input.Items[0].ObservedAt
			end := input.Items[len(input.Items)-1].ObservedAt.Add(time.Second)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				evidence.AnnotateItemTimes(input.Items)
				evidence.AnnotateOutcomeTimes(input.Sources, input.Items)
				bundle := correlation.BuildTimeline(builtinCatalog(), "svc", start, end, input.Items, input.Sources, 1000)
				bundle.ByteBudget = trimBenchBudget
				if err := finalizeIncidentResponse(builtinCatalog(), &bundle, 1000); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkIncidentContextServiceCacheMiss measures a service call with a
// sliding window. Each call gets a new source cache key, so every call reads
// the fixture over HTTP. The fixture counter proves the miss path.
func BenchmarkIncidentContextServiceCacheMiss(b *testing.B) {
	anchor := time.Now().UTC()
	server, requests := trimBenchServer(b, trimBenchFixture(b, anchor))
	raw := trimBenchServiceConfig(server.URL)
	for _, compact := range []bool{false, true} {
		b.Run(fmt.Sprintf("compact=%v", compact), func(b *testing.B) {
			app := trimBenchApp(b, raw)
			before := atomic.LoadInt64(requests)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				trimBenchServiceCall(b, app, incidentIn{
					ServiceID: "logs", Duration: "1h", MaxItems: 1000, Compact: compact,
				})
			}
			b.StopTimer()
			if got := atomic.LoadInt64(requests) - before; got != int64(b.N) {
				b.Fatalf("fixture requests=%d during %d calls, want one per call", got, b.N)
			}
		})
	}
}

// BenchmarkIncidentContextServiceCacheHit measures a service call with a fixed
// window. The warm-up call fills the source cache, and every measured call
// reads the cached response. The fixture counter proves the hit path.
func BenchmarkIncidentContextServiceCacheHit(b *testing.B) {
	anchor := time.Now().UTC()
	server, requests := trimBenchServer(b, trimBenchFixture(b, anchor))
	raw := trimBenchServiceConfig(server.URL)
	start := anchor.Add(-time.Hour).Format(time.RFC3339)
	end := anchor.Format(time.RFC3339)
	for _, compact := range []bool{false, true} {
		b.Run(fmt.Sprintf("compact=%v", compact), func(b *testing.B) {
			app := trimBenchApp(b, raw)
			in := incidentIn{ServiceID: "logs", Start: start, End: end, MaxItems: 1000, Compact: compact}
			trimBenchServiceCall(b, app, in)
			before := atomic.LoadInt64(requests)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				trimBenchServiceCall(b, app, in)
			}
			b.StopTimer()
			if got := atomic.LoadInt64(requests) - before; got != 0 {
				b.Fatalf("fixture requests=%d during %d cached calls, want 0", got, b.N)
			}
		})
	}
}

// BenchmarkIncidentContextHostCacheMiss measures a host scope call with a
// sliding window. One coalesced source read serves every member, and each call
// reads the fixture over HTTP.
func BenchmarkIncidentContextHostCacheMiss(b *testing.B) {
	anchor := time.Now().UTC()
	server, requests := trimBenchServer(b, trimBenchFixture(b, anchor))
	raw := trimBenchHostConfig(server.URL)
	for _, compact := range []bool{false, true} {
		b.Run(fmt.Sprintf("compact=%v", compact), func(b *testing.B) {
			app := trimBenchApp(b, raw)
			before := atomic.LoadInt64(requests)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				trimBenchScopeCall(b, app, scopedIncidentIn{
					HostID: "host-bench", Duration: "1h", MaxItems: 1000, Compact: compact,
				})
			}
			b.StopTimer()
			if got := atomic.LoadInt64(requests) - before; got != int64(b.N) {
				b.Fatalf("fixture requests=%d during %d calls, want one per call", got, b.N)
			}
		})
	}
}

// BenchmarkIncidentContextHostCacheHit measures a host scope call with a fixed
// window. The warm-up call fills the source cache, and every measured call
// reads the cached response for all members.
func BenchmarkIncidentContextHostCacheHit(b *testing.B) {
	anchor := time.Now().UTC()
	server, requests := trimBenchServer(b, trimBenchFixture(b, anchor))
	raw := trimBenchHostConfig(server.URL)
	start := anchor.Add(-time.Hour).Format(time.RFC3339)
	end := anchor.Format(time.RFC3339)
	for _, compact := range []bool{false, true} {
		b.Run(fmt.Sprintf("compact=%v", compact), func(b *testing.B) {
			app := trimBenchApp(b, raw)
			in := scopedIncidentIn{HostID: "host-bench", Start: start, End: end, MaxItems: 1000, Compact: compact}
			trimBenchScopeCall(b, app, in)
			before := atomic.LoadInt64(requests)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				trimBenchScopeCall(b, app, in)
			}
			b.StopTimer()
			if got := atomic.LoadInt64(requests) - before; got != 0 {
				b.Fatalf("fixture requests=%d during %d cached calls, want 0", got, b.N)
			}
		})
	}
}
