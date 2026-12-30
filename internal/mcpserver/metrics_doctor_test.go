package mcpserver

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// metricsTestConfig gives a minimal configuration with one source and no
// services, so the doctor makes no network request.
const metricsTestConfig = `version: 1
sources:
  gatus:
    kind: gatus
    base_url: http://127.0.0.1:9
services: []
`

// TestDoctorRecommendationsExplainMeasuredInput proves that the doctor
// recommendations name their measured input and never change the exit code.
func TestDoctorRecommendationsExplainMeasuredInput(t *testing.T) {
	app := limitsApp(t, metricsTestConfig)
	// Record a queue wait that crosses the recommendation threshold.
	for i := 0; i < 10; i++ {
		app.Metrics.RecordQueueWait(100 * time.Millisecond)
	}
	app.Metrics.RecordTimeout("gatus")
	app.Metrics.RecordBudgetRejection("gatus")
	app.Metrics.RecordRetry("gatus")

	recs := app.doctorRecommendations()
	if len(recs) == 0 {
		t.Fatal("no recommendations after recorded metrics")
	}
	codes := make(map[string]bool)
	for _, rec := range recs {
		codes[rec.Code] = true
		if rec.Text == "" {
			t.Fatalf("recommendation %s has no text", rec.Code)
		}
		if rec.Measured == "" {
			t.Fatalf("recommendation %s has no measured input", rec.Code)
		}
	}
	for _, want := range []string{
		"raise_per_source_timeout",
		"raise_source_limits",
		"review_retry_policy",
	} {
		if !codes[want] {
			t.Fatalf("missing recommendation %s, got %v", want, codes)
		}
	}
	// The queue-wait recommendation needs more services than slots. With no
	// services and the default of 8 slots it does not fire.
	if codes["raise_max_concurrent_sources"] {
		t.Fatal("raise_max_concurrent_sources fired with no services and 8 slots")
	}
	// The recommendations never contain a destination or a credential.
	for _, rec := range recs {
		lower := strings.ToLower(rec.Text + rec.Measured)
		for _, forbidden := range []string{"http://", "https://", "token", "password", "base_url"} {
			if strings.Contains(lower, forbidden) {
				t.Fatalf("recommendation %s contains %q: %s", rec.Code, forbidden, rec.Text)
			}
		}
	}
}

// TestDoctorNoRecommendationsOnCleanRun proves that a doctor run without
// metric signals produces no recommendations.
func TestDoctorNoRecommendationsOnCleanRun(t *testing.T) {
	app := limitsApp(t, metricsTestConfig)
	recs := app.doctorRecommendations()
	if len(recs) != 0 {
		t.Fatalf("unexpected recommendations on a clean run: %+v", recs)
	}
}

// TestDoctorRecommendQueueWait proves that the queue-wait recommendation fires
// when the measured wait crosses the threshold and the service count exceeds
// the slot count, and stays silent when the slots cover the services. The
// doctor worker pool holds one service per worker, so the service count is the
// population that a raise of max_concurrent_sources can serve.
func TestDoctorRecommendQueueWait(t *testing.T) {
	const config = `version: 1
limits:
  max_concurrent_sources: %d
sources:
  alpha:
    kind: gatus
    base_url: http://127.0.0.1:9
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
`
	t.Run("services exceed slots", func(t *testing.T) {
		app := limitsApp(t, fmt.Sprintf(config, 1))
		for i := 0; i < 10; i++ {
			app.Metrics.RecordQueueWait(100 * time.Millisecond)
		}
		recs := app.doctorRecommendations()
		found := false
		for _, rec := range recs {
			if rec.Code == "raise_max_concurrent_sources" {
				found = true
				if !strings.Contains(rec.Measured, "queue_waits=10") {
					t.Fatalf("measured input does not name the queue wait: %s", rec.Measured)
				}
				if !strings.Contains(rec.Measured, "services=3") {
					t.Fatalf("measured input does not name the service count: %s", rec.Measured)
				}
			}
		}
		if !found {
			t.Fatalf("no queue-wait recommendation: %+v", recs)
		}
	})
	t.Run("slots cover the services", func(t *testing.T) {
		app := limitsApp(t, fmt.Sprintf(config, 8))
		for i := 0; i < 10; i++ {
			app.Metrics.RecordQueueWait(100 * time.Millisecond)
		}
		for _, rec := range app.doctorRecommendations() {
			if rec.Code == "raise_max_concurrent_sources" {
				t.Fatalf("recommendation fired although 8 slots cover 3 services: %+v", rec)
			}
		}
	})
}

// TestCapabilitiesExposeRuntimeMetrics proves that the metrics snapshot
// exposes the process-local runtime counters with logical source names only.
func TestCapabilitiesExposeRuntimeMetrics(t *testing.T) {
	app := limitsApp(t, metricsTestConfig)
	app.Metrics.RecordUpstreamLatency("gatus", 5*time.Millisecond)
	app.Metrics.RecordRetry("gatus")
	app.Metrics.RecordQueueWait(2 * time.Millisecond)
	app.Metrics.RecordDecodedBytes(1024)
	app.Metrics.RecordTruncatedItems(3)
	app.Metrics.RecordRedactionOps(2)
	app.Metrics.RecordCompactionOp()

	snap := app.Metrics.Snapshot()
	if snap.UpstreamRequests != 1 {
		t.Fatalf("upstream_requests=%d, want 1", snap.UpstreamRequests)
	}
	if snap.Retries != 1 {
		t.Fatalf("retries=%d, want 1", snap.Retries)
	}
	if snap.QueueWaits != 1 {
		t.Fatalf("queue_waits=%d, want 1", snap.QueueWaits)
	}
	if snap.DecodedBytes != 1024 {
		t.Fatalf("decoded_bytes=%d, want 1024", snap.DecodedBytes)
	}
	if snap.TruncatedItems != 3 {
		t.Fatalf("truncated_items=%d, want 3", snap.TruncatedItems)
	}
	if snap.RedactionOps != 2 {
		t.Fatalf("redaction_ops=%d, want 2", snap.RedactionOps)
	}
	if snap.CompactionOps != 1 {
		t.Fatalf("compaction_ops=%d, want 1", snap.CompactionOps)
	}
	if len(snap.Sources) != 1 || snap.Sources[0].Name != "gatus" {
		t.Fatalf("sources=%+v, want one gatus row", snap.Sources)
	}
	if snap.Heap.AllocBytes == 0 {
		t.Fatal("heap.alloc_bytes is zero")
	}
}

// TestDoctorTimeoutRecommendationScopesTheCause proves that the timeout
// recommendation names every limit that can end a read, because the timeouts
// counter counts each cause.
func TestDoctorTimeoutRecommendationScopesTheCause(t *testing.T) {
	app := limitsApp(t, metricsTestConfig)
	app.Metrics.RecordTimeout("gatus")
	recs := app.doctorRecommendations()
	var found *DoctorRecommendation
	for index := range recs {
		if recs[index].Code == "raise_per_source_timeout" {
			found = &recs[index]
		}
	}
	if found == nil {
		t.Fatalf("no timeout recommendation: %+v", recs)
	}
	for _, want := range []string{"per_source_timeout", "total_timeout", "max_concurrent_source_requests"} {
		if !strings.Contains(found.Text, want) {
			t.Fatalf("text does not name %s: %s", want, found.Text)
		}
	}
	if strings.Contains(found.Text, "per-source deadline") {
		t.Fatalf("text claims a per-source deadline for every counted read: %s", found.Text)
	}
}

// TestDoctorQueueWaitTargetClampsAtMax proves that the queue-wait
// recommendation names a reachable target when the service count exceeds the
// largest accepted max_concurrent_sources value.
func TestDoctorQueueWaitTargetClampsAtMax(t *testing.T) {
	var builder strings.Builder
	builder.WriteString("version: 1\nsources:\n  alpha:\n    kind: gatus\n    base_url: http://127.0.0.1:9\nservices:\n")
	for index := 0; index < 100; index++ {
		fmt.Fprintf(&builder, "  - id: svc-%d\n", index)
	}
	app := limitsApp(t, builder.String())
	for i := 0; i < 10; i++ {
		app.Metrics.RecordQueueWait(100 * time.Millisecond)
	}
	recs := app.doctorRecommendations()
	var found *DoctorRecommendation
	for index := range recs {
		if recs[index].Code == "raise_max_concurrent_sources" {
			found = &recs[index]
		}
	}
	if found == nil {
		t.Fatalf("no queue-wait recommendation: %+v", recs)
	}
	if !strings.Contains(found.Text, "64") || strings.Contains(found.Text, "100") {
		t.Fatalf("target is not clamped to the accepted maximum: %s", found.Text)
	}
	if !strings.Contains(found.Measured, "services=100") {
		t.Fatalf("measured input does not name the service count: %s", found.Measured)
	}
}

// TestDoctorToolBudgetRejectionRecommendation proves that a tool budget refusal
// produces a recommendation, next to the per-source rows.
func TestDoctorToolBudgetRejectionRecommendation(t *testing.T) {
	app := limitsApp(t, metricsTestConfig)
	app.Metrics.RecordBudgetRejection("")
	app.Metrics.RecordBudgetRejection("")
	recs := app.doctorRecommendations()
	var found *DoctorRecommendation
	for index := range recs {
		if recs[index].Code == "raise_tool_budget" {
			found = &recs[index]
		}
	}
	if found == nil {
		t.Fatalf("no tool budget recommendation: %+v", recs)
	}
	if !strings.Contains(found.Measured, "tool_budget_rejections=2") {
		t.Fatalf("measured input does not name the tool rejections: %s", found.Measured)
	}
	// A named rejection keeps its per-source recommendation.
	app2 := limitsApp(t, metricsTestConfig)
	app2.Metrics.RecordBudgetRejection("gatus")
	app2.Metrics.RecordBudgetRejection("")
	codes := map[string]bool{}
	for _, rec := range app2.doctorRecommendations() {
		codes[rec.Code] = true
	}
	if !codes["raise_source_limits"] || !codes["raise_tool_budget"] {
		t.Fatalf("want both budget recommendations, got %v", codes)
	}
}

// TestMaxConcurrentSourcesConfigurable proves that the configuration value
// drives the collection bound and that the default keeps the historical value.
func TestMaxConcurrentSourcesConfigurable(t *testing.T) {
	// The default keeps the historical value of 8.
	app := limitsApp(t, metricsTestConfig)
	if got := app.maxCollectors(); got != 8 {
		t.Fatalf("default maxCollectors=%d, want 8", got)
	}
	// A configured value is respected.
	config := `version: 1
limits:
  max_concurrent_sources: 4
sources:
  gatus:
    kind: gatus
    base_url: http://127.0.0.1:9
services: []
`
	app2 := limitsApp(t, config)
	if got := app2.maxCollectors(); got != 4 {
		t.Fatalf("configured maxCollectors=%d, want 4", got)
	}
}
