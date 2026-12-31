package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// slowGatusServer answers every request with one valid gatus endpoint after
// the given delay, so a read that waits for a worker measures a real wait.
func slowGatusServer(t *testing.T, delay time.Duration) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(delay)
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"name": "api", "key": "api",
			"results": []map[string]any{{"success": true, "status": 200, "timestamp": time.Now().UTC().Format(time.RFC3339)}},
		}})
	}))
	t.Cleanup(server.Close)
	return server
}

// TestDoctorMeasuresServiceQueueWait proves that the doctor records the time a
// service waited for a worker. One slot serializes two slow reads, so the
// second service waits about one read duration for the only worker.
func TestDoctorMeasuresServiceQueueWait(t *testing.T) {
	server := slowGatusServer(t, 150*time.Millisecond)
	app := limitsApp(t, `version: 1
limits:
  max_concurrent_sources: 1
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  alpha:
    kind: gatus
    base_url: `+server.URL+`
  beta:
    kind: gatus
    base_url: `+server.URL+`
services:
  - id: svc-a
    sources:
      gatus: { source: alpha, endpoint_key: api }
  - id: svc-b
    sources:
      gatus: { source: beta, endpoint_key: api }
`)
	start := time.Now()
	report := app.Doctor(context.Background())
	elapsed := time.Since(start)
	if elapsed < 250*time.Millisecond {
		t.Fatalf("elapsed=%s, want the two reads serialized (2 x 150ms)", elapsed)
	}
	if !report.Complete {
		t.Fatalf("report incomplete: %+v", report.Sources)
	}
	snap := app.Metrics.Snapshot()
	if snap.QueueWaits != 2 {
		t.Fatalf("queue_waits=%d, want 2 (one wait per service)", snap.QueueWaits)
	}
	if snap.QueueWaitMS < 100 {
		t.Fatalf("queue_wait_ms_total=%d, want at least 100 (the second service waited about 150ms)", snap.QueueWaitMS)
	}
}

// TestDoctorRecommendsRaiseWhenServicesExceedSlots proves that one source with
// more services than slots produces the raise_max_concurrent_sources
// recommendation with its measured input. The source cache is off, so every
// read goes upstream and the single worker serializes the three reads.
func TestDoctorRecommendsRaiseWhenServicesExceedSlots(t *testing.T) {
	server := slowGatusServer(t, 120*time.Millisecond)
	app := limitsApp(t, `version: 1
limits:
  max_concurrent_sources: 1
  per_source_timeout: 30s
  total_timeout: 60s
  source_cache_ttl: 0s
sources:
  alpha:
    kind: gatus
    base_url: `+server.URL+`
services:
  - id: svc-1
    sources:
      gatus: { source: alpha, endpoint_key: api }
  - id: svc-2
    sources:
      gatus: { source: alpha, endpoint_key: api }
  - id: svc-3
    sources:
      gatus: { source: alpha, endpoint_key: api }
`)
	report := app.Doctor(context.Background())
	var found *DoctorRecommendation
	for index := range report.Recommendations {
		if report.Recommendations[index].Code == "raise_max_concurrent_sources" {
			found = &report.Recommendations[index]
		}
	}
	if found == nil {
		t.Fatalf("no raise_max_concurrent_sources recommendation: %+v", report.Recommendations)
	}
	if !strings.Contains(found.Measured, "queue_waits=3") {
		t.Fatalf("measured=%q, want queue_waits=3", found.Measured)
	}
	if !strings.Contains(found.Measured, "services=3") {
		t.Fatalf("measured=%q, want services=3", found.Measured)
	}
	snap := app.Metrics.Snapshot()
	if snap.QueueWaitMS < 200 {
		t.Fatalf("queue_wait_ms_total=%d, want at least 200 (waits of about 0, 120, 240ms)", snap.QueueWaitMS)
	}
}

// TestScopeReadsSkipAbortedQueueWait proves that a scope read whose wait for a
// slot ends with the call context records no queue wait. The counter measures
// the waits that the concurrency bound causes, not the aborted ones.
func TestScopeReadsSkipAbortedQueueWait(t *testing.T) {
	hold := newHoldServer(t)
	app := limitsApp(t, `version: 1
limits:
  max_concurrent_sources: 1
  per_source_timeout: 30s
  total_timeout: 60s
  source_cache_ttl: 0s
sources:
  alpha:
    kind: gatus
    base_url: `+hold.server.URL+`
services:
  - id: svc-a
    sources:
      gatus: { source: alpha, endpoint_key: a }
  - id: svc-b
    sources:
      gatus: { source: alpha, endpoint_key: b }
hosts:
  - id: host-main
    members: [svc-a, svc-b]
`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _ = app.toolScopedIncidentContext(ctx, nil, scopedIncidentIn{HostID: "host-main"})
	}()
	// One read holds the only slot. The second read waits for it.
	hold.waitForActive(t, 1)
	cancel()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the scoped call did not return")
	}
	// Only the read that acquired its slot records a wait. The aborted wait
	// of the second read must not count.
	if waits := app.Metrics.Snapshot().QueueWaits; waits != 1 {
		t.Fatalf("queue_waits=%d, want 1 (the aborted wait must not count)", waits)
	}
}

// wideServiceConfig builds the many-kind service configuration with a
// non-default max_concurrent_sources value.
func wideServiceConfig(baseURL string, maxConcurrent int) string {
	var builder strings.Builder
	builder.WriteString("version: 1\nlimits:\n  per_source_timeout: 30s\n  total_timeout: 60s\n")
	fmt.Fprintf(&builder, "  max_concurrent_sources: %d\n", maxConcurrent)
	builder.WriteString("sources:\n")
	for _, entry := range manyKindSources {
		fmt.Fprintf(&builder, "  %s:\n    kind: %s\n    base_url: %s\n", entry.source, entry.kind, baseURL)
	}
	builder.WriteString("services:\n  - id: wide\n    sources:\n")
	for _, entry := range manyKindSources {
		fmt.Fprintf(&builder, "      %s\n", entry.binding)
	}
	return builder.String()
}

// TestServiceStatusHonorsConfiguredMaxConcurrentSources proves that a
// non-default max_concurrent_sources bounds a real collection. The tests that
// use the default value cannot detect a regression that ignores the
// configured value.
func TestServiceStatusHonorsConfiguredMaxConcurrentSources(t *testing.T) {
	hold := newHoldServer(t)
	app := limitsApp(t, wideServiceConfig(hold.server.URL, 3))
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _ = app.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "wide"})
	}()
	hold.waitForActive(t, 3)
	// Give every unbounded goroutine the time to start its read.
	time.Sleep(200 * time.Millisecond)
	peak := hold.peak.Load()
	hold.releaseAll()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the tool call did not return")
	}
	if peak > int32(3) {
		t.Fatalf("service_status started %d concurrent source reads, want at most 3", peak)
	}
}
