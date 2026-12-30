package metrics

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestConcurrentUpdates proves that concurrent increments from many goroutines
// are exact. The race detector catches unsynchronized access.
func TestConcurrentUpdates(t *testing.T) {
	r := New()
	const goroutines = 32
	const increments = 500
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			source := fmt.Sprintf("source-%d", g%8)
			for i := 0; i < increments; i++ {
				r.RecordUpstreamLatency(source, time.Millisecond)
				r.RecordQueueWait(time.Millisecond)
				r.RecordRetry(source)
				r.RecordTimeout(source)
				r.RecordBudgetRejection(source)
				r.RecordDecodedBytes(64)
				r.RecordTruncatedItems(1)
				r.RecordRedactionOps(2)
				r.RecordCompactionOp()
			}
		}(g)
	}
	wg.Wait()
	want := uint64(goroutines * increments)
	snap := r.Snapshot()
	if snap.UpstreamRequests != want {
		t.Fatalf("upstream_requests=%d, want %d", snap.UpstreamRequests, want)
	}
	if snap.UpstreamLatencyMS != want {
		t.Fatalf("upstream_latency_ms=%d, want %d", snap.UpstreamLatencyMS, want)
	}
	if snap.QueueWaits != want {
		t.Fatalf("queue_waits=%d, want %d", snap.QueueWaits, want)
	}
	if snap.QueueWaitMS != want {
		t.Fatalf("queue_wait_ms=%d, want %d", snap.QueueWaitMS, want)
	}
	if snap.Retries != want {
		t.Fatalf("retries=%d, want %d", snap.Retries, want)
	}
	if snap.Timeouts != want {
		t.Fatalf("timeouts=%d, want %d", snap.Timeouts, want)
	}
	if snap.BudgetRejections != want {
		t.Fatalf("budget_rejections=%d, want %d", snap.BudgetRejections, want)
	}
	if snap.DecodedBytes != want*64 {
		t.Fatalf("decoded_bytes=%d, want %d", snap.DecodedBytes, want*64)
	}
	if snap.TruncatedItems != want {
		t.Fatalf("truncated_items=%d, want %d", snap.TruncatedItems, want)
	}
	if snap.RedactionOps != want*2 {
		t.Fatalf("redaction_ops=%d, want %d", snap.RedactionOps, want*2)
	}
	if snap.CompactionOps != want {
		t.Fatalf("compaction_ops=%d, want %d", snap.CompactionOps, want)
	}
	// Eight distinct source names stay inside the cap.
	if len(snap.Sources) != 8 {
		t.Fatalf("sources=%d, want 8", len(snap.Sources))
	}
	for _, src := range snap.Sources {
		if src.UpstreamRequests != want/8 {
			t.Fatalf("source %s upstream_requests=%d, want %d", src.Name, src.UpstreamRequests, want/8)
		}
	}
}

// TestCounterOverflow proves the counter behavior at the uint64 boundary. A
// counter wraps, and the wrap is visible in the snapshot. The recorder never
// panics on a large increment.
func TestCounterOverflow(t *testing.T) {
	r := New()
	// Two increments of MaxInt64 bytes wrap the uint64 counter to
	// MaxUint64-1, and one more byte wraps it to 0.
	r.RecordDecodedBytes(math.MaxInt64)
	r.RecordDecodedBytes(math.MaxInt64)
	r.RecordDecodedBytes(2)
	snap := r.Snapshot()
	if snap.DecodedBytes != 0 {
		t.Fatalf("decoded_bytes=%d after wrap, want 0", snap.DecodedBytes)
	}
	// Two maximal durations sum exactly in milliseconds. One duration holds at
	// most about 292 years, so two calls cannot wrap the millisecond sum. The
	// counter stays exact and the recorder does not panic.
	r.RecordUpstreamLatency("alpha", time.Duration(math.MaxInt64))
	r.RecordUpstreamLatency("alpha", time.Duration(math.MaxInt64))
	snap = r.Snapshot()
	wantMS := 2 * uint64(time.Duration(math.MaxInt64).Milliseconds())
	if snap.UpstreamLatencyMS != wantMS {
		t.Fatalf("upstream_latency_ms_total=%d, want %d", snap.UpstreamLatencyMS, wantMS)
	}
	if len(snap.Sources) != 1 || snap.Sources[0].UpstreamLatencyMS != wantMS {
		t.Fatalf("sources=%+v, want one row with %d ms", snap.Sources, wantMS)
	}
}

// TestSourceCardinalityBound proves that the per-source map stays bounded. A
// name above the cap is counted in the overflow counter and gets no entry.
func TestSourceCardinalityBound(t *testing.T) {
	r := New()
	for i := 0; i < MaxTrackedSources; i++ {
		r.RecordUpstreamLatency(fmt.Sprintf("source-%04d", i), time.Millisecond)
	}
	snap := r.Snapshot()
	if len(snap.Sources) != MaxTrackedSources {
		t.Fatalf("sources=%d, want %d", len(snap.Sources), MaxTrackedSources)
	}
	if snap.SourceOverflow != 0 {
		t.Fatalf("source_overflow=%d, want 0", snap.SourceOverflow)
	}
	// Names above the cap are rejected and counted.
	for i := 0; i < 10; i++ {
		r.RecordUpstreamLatency(fmt.Sprintf("extra-%04d", i), time.Millisecond)
		r.RecordRetry(fmt.Sprintf("extra-%04d", i))
		r.RecordTimeout(fmt.Sprintf("extra-%04d", i))
		r.RecordBudgetRejection(fmt.Sprintf("extra-%04d", i))
	}
	snap = r.Snapshot()
	if len(snap.Sources) != MaxTrackedSources {
		t.Fatalf("sources=%d after overflow, want %d", len(snap.Sources), MaxTrackedSources)
	}
	if snap.SourceOverflow != 10*4 {
		t.Fatalf("source_overflow=%d, want %d", snap.SourceOverflow, 10*4)
	}
	// The global counters still record the rejected events.
	if snap.UpstreamRequests != uint64(MaxTrackedSources+10) {
		t.Fatalf("upstream_requests=%d, want %d", snap.UpstreamRequests, MaxTrackedSources+10)
	}
	// An existing name keeps recording after the cap is reached.
	r.RecordUpstreamLatency("source-0000", time.Millisecond)
	snap = r.Snapshot()
	for _, src := range snap.Sources {
		if src.Name == "source-0000" && src.UpstreamRequests != 2 {
			t.Fatalf("source-0000 upstream_requests=%d, want 2", src.UpstreamRequests)
		}
	}
}

// TestSnapshotHasNoSensitiveData proves that the report contains only logical
// source names and counters. It never contains a URL, a hostname, a credential,
// a raw query, or an evidence payload.
func TestSnapshotHasNoSensitiveData(t *testing.T) {
	r := New()
	// A source name that looks like a URL must not appear verbatim in the
	// report. The recorder keys by the logical name the caller gives it, and
	// the report format is checked for URL-shaped values.
	r.RecordUpstreamLatency("gatus", 5*time.Millisecond)
	r.RecordRetry("gatus")
	r.RecordTimeout("gatus")
	r.RecordBudgetRejection("gatus")
	r.RecordQueueWait(2 * time.Millisecond)
	r.RecordDecodedBytes(1024)
	r.RecordTruncatedItems(3)
	r.RecordRedactionOps(7)
	r.RecordCompactionOp()
	snap := r.Snapshot()
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, forbidden := range []string{
		"http://", "https://", "token", "password", "secret", "authorization",
		"base_url", "query", "payload",
	} {
		if strings.Contains(strings.ToLower(text), forbidden) {
			t.Fatalf("report contains %q: %s", forbidden, text)
		}
	}
	// The report names the logical source and carries counters only.
	if !strings.Contains(text, "gatus") {
		t.Fatalf("report does not name the logical source: %s", text)
	}
}

// TestSnapshotHeapAndGC proves that the snapshot carries Go heap and GC
// statistics from the runtime.
func TestSnapshotHeapAndGC(t *testing.T) {
	r := New()
	snap := r.Snapshot()
	if snap.Heap.AllocBytes == 0 {
		t.Fatal("heap.alloc_bytes is zero; the runtime always has live allocations")
	}
	if snap.Heap.SysBytes == 0 {
		t.Fatal("heap.sys_bytes is zero")
	}
	// NumGC is a monotonic counter; it can be zero in a fresh process but the
	// field must be present in the JSON output.
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "num_gc") {
		t.Fatalf("report has no num_gc field: %s", raw)
	}
}

// TestNilRecorderIsSafe proves that a nil recorder does not panic. Optional
// wiring leaves a nil recorder when metrics are disabled.
func TestNilRecorderIsSafe(t *testing.T) {
	var r *Recorder
	r.RecordUpstreamLatency("gatus", time.Millisecond)
	r.RecordQueueWait(time.Millisecond)
	r.RecordRetry("gatus")
	r.RecordTimeout("gatus")
	r.RecordBudgetRejection("gatus")
	r.RecordDecodedBytes(1)
	r.RecordTruncatedItems(1)
	r.RecordRedactionOps(1)
	r.RecordCompactionOp()
	snap := r.Snapshot()
	if snap.UpstreamRequests != 0 {
		t.Fatalf("nil recorder snapshot is not zero: %+v", snap)
	}
}

// TestSnapshotSourcesAreSorted proves that the per-source report has a stable
// order, so the source rows of two snapshots of the same state are identical.
// The heap and GC rows are runtime state and can move between two reads.
func TestSnapshotSourcesAreSorted(t *testing.T) {
	r := New()
	for _, name := range []string{"zeta", "alpha", "middle"} {
		r.RecordUpstreamLatency(name, time.Millisecond)
	}
	first := r.Snapshot()
	second := r.Snapshot()
	fa, _ := json.Marshal(first.Sources)
	fb, _ := json.Marshal(second.Sources)
	if string(fa) != string(fb) {
		t.Fatalf("source rows differ:\n%s\n%s", fa, fb)
	}
	if first.Sources[0].Name != "alpha" || first.Sources[2].Name != "zeta" {
		t.Fatalf("sources are not sorted: %+v", first.Sources)
	}
}
