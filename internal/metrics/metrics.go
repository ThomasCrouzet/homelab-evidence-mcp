// Package metrics records process-local runtime counters for the server.
// The counters use logical source names only. They never hold a destination,
// a credential, a raw query, or an evidence payload. Nothing leaves the
// process: the snapshot is served by the runtime_metrics field of
// evidence_capabilities and by --doctor.
package metrics

import (
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// MaxTrackedSources bounds the distinct logical source names that the
// per-source counters hold. A name above the cap is counted in the overflow
// counter and gets no entry, so the map cardinality stays bounded.
const MaxTrackedSources = 256

// sourceCounters holds the per-source counters of one logical source name.
type sourceCounters struct {
	upstreamRequests  atomic.Uint64
	upstreamLatencyMS atomic.Uint64
	retries           atomic.Uint64
	timeouts          atomic.Uint64
	budgetRejections  atomic.Uint64
}

// Recorder holds process-local runtime counters. Every counter is atomic and
// safe for concurrent use. The counter set is fixed, and the per-source map is
// bounded by MaxTrackedSources, so the cardinality is bounded. The lifetime is
// the process: no counter is persisted or sent to an external destination.
type Recorder struct {
	upstreamRequests  atomic.Uint64
	upstreamLatencyMS atomic.Uint64
	queueWaitMS       atomic.Uint64
	queueWaits        atomic.Uint64
	retries           atomic.Uint64
	timeouts          atomic.Uint64
	budgetRejections  atomic.Uint64
	decodedBytes      atomic.Uint64
	truncatedItems    atomic.Uint64
	redactionOps      atomic.Uint64
	compactionOps     atomic.Uint64

	mu             sync.Mutex
	sources        map[string]*sourceCounters
	sourceOverflow atomic.Uint64
}

// New makes a recorder with empty counters.
func New() *Recorder {
	return &Recorder{sources: make(map[string]*sourceCounters)}
}

// sourceFor returns the counters of one logical source name. It returns nil
// when the name is above the cardinality cap; the caller then counts the
// overflow. The global counters still record the event.
func (r *Recorder) sourceFor(name string) *sourceCounters {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if sc, ok := r.sources[name]; ok {
		return sc
	}
	if len(r.sources) >= MaxTrackedSources {
		r.sourceOverflow.Add(1)
		return nil
	}
	sc := &sourceCounters{}
	r.sources[name] = sc
	return sc
}

// RecordUpstreamLatency records one completed source read and its duration.
// The name is the logical source name from the configuration.
func (r *Recorder) RecordUpstreamLatency(name string, d time.Duration) {
	if r == nil {
		return
	}
	ms := uint64(d.Milliseconds())
	r.upstreamRequests.Add(1)
	r.upstreamLatencyMS.Add(ms)
	if sc := r.sourceFor(name); sc != nil {
		sc.upstreamRequests.Add(1)
		sc.upstreamLatencyMS.Add(ms)
	}
}

// RecordQueueWait records one wait for a collection slot and its duration.
func (r *Recorder) RecordQueueWait(d time.Duration) {
	if r == nil {
		return
	}
	r.queueWaits.Add(1)
	r.queueWaitMS.Add(uint64(d.Milliseconds()))
}

// RecordRetry records one repeated upstream attempt of a source read.
func (r *Recorder) RecordRetry(name string) {
	if r == nil {
		return
	}
	r.retries.Add(1)
	if sc := r.sourceFor(name); sc != nil {
		sc.retries.Add(1)
	}
}

// RecordTimeout records one source read that reached its deadline.
func (r *Recorder) RecordTimeout(name string) {
	if r == nil {
		return
	}
	r.timeouts.Add(1)
	if sc := r.sourceFor(name); sc != nil {
		sc.timeouts.Add(1)
	}
}

// RecordBudgetRejection records one refused request: a tool budget refusal or
// a source rate or concurrency limit.
func (r *Recorder) RecordBudgetRejection(name string) {
	if r == nil {
		return
	}
	r.budgetRejections.Add(1)
	if name != "" {
		if sc := r.sourceFor(name); sc != nil {
			sc.budgetRejections.Add(1)
		}
	}
}

// RecordDecodedBytes records response body bytes after decompression.
func (r *Recorder) RecordDecodedBytes(n int64) {
	if r == nil || n <= 0 {
		return
	}
	r.decodedBytes.Add(uint64(n))
}

// RecordTruncatedItems records evidence items removed by a response limit.
func (r *Recorder) RecordTruncatedItems(n int) {
	if r == nil || n <= 0 {
		return
	}
	r.truncatedItems.Add(uint64(n))
}

// RecordRedactionOps records redaction engine work: one call records the
// number of values the engine masked.
func (r *Recorder) RecordRedactionOps(n int) {
	if r == nil || n <= 0 {
		return
	}
	r.redactionOps.Add(uint64(n))
}

// RecordCompactionOp records one compaction of an incident response.
func (r *Recorder) RecordCompactionOp() {
	if r == nil {
		return
	}
	r.compactionOps.Add(1)
}

// SourceReport gives the counters of one logical source name.
type SourceReport struct {
	Name              string `json:"name"`
	UpstreamRequests  uint64 `json:"upstream_requests"`
	UpstreamLatencyMS uint64 `json:"upstream_latency_ms_total"`
	Retries           uint64 `json:"retries"`
	Timeouts          uint64 `json:"timeouts"`
	BudgetRejections  uint64 `json:"budget_rejections"`
}

// HeapReport gives the Go heap statistics at the snapshot time.
type HeapReport struct {
	AllocBytes     uint64 `json:"alloc_bytes"`
	SysBytes       uint64 `json:"sys_bytes"`
	HeapObjects    uint64 `json:"heap_objects"`
	HeapAllocBytes uint64 `json:"heap_alloc_bytes"`
	HeapSysBytes   uint64 `json:"heap_sys_bytes"`
	HeapInuseBytes uint64 `json:"heap_inuse_bytes"`
}

// GCReport gives the Go garbage collector statistics at the snapshot time.
type GCReport struct {
	NumGC         uint64  `json:"num_gc"`
	PauseTotalMS  uint64  `json:"pause_total_ms"`
	LastPauseMS   uint64  `json:"last_pause_ms"`
	NumForcedGC   uint32  `json:"num_forced_gc"`
	GCCPUFraction float64 `json:"gc_cpu_fraction"`
}

// Report is the JSON-serializable snapshot of every counter. It holds logical
// source names and numbers only.
type Report struct {
	UpstreamRequests  uint64         `json:"upstream_requests"`
	UpstreamLatencyMS uint64         `json:"upstream_latency_ms_total"`
	QueueWaits        uint64         `json:"queue_waits"`
	QueueWaitMS       uint64         `json:"queue_wait_ms_total"`
	Retries           uint64         `json:"retries"`
	Timeouts          uint64         `json:"timeouts"`
	BudgetRejections  uint64         `json:"budget_rejections"`
	DecodedBytes      uint64         `json:"decoded_bytes"`
	TruncatedItems    uint64         `json:"truncated_items"`
	RedactionOps      uint64         `json:"redaction_ops"`
	CompactionOps     uint64         `json:"compaction_ops"`
	Sources           []SourceReport `json:"sources,omitempty"`
	SourceOverflow    uint64         `json:"source_overflow,omitempty"`
	Heap              HeapReport     `json:"heap"`
	GC                GCReport       `json:"gc"`
}

// Snapshot reads every counter and the Go runtime statistics. The per-source
// rows are sorted by name, so two snapshots of the same state are identical.
func (r *Recorder) Snapshot() Report {
	if r == nil {
		return Report{Heap: heapReport(), GC: gcReport()}
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	rep := Report{
		UpstreamRequests:  r.upstreamRequests.Load(),
		UpstreamLatencyMS: r.upstreamLatencyMS.Load(),
		QueueWaits:        r.queueWaits.Load(),
		QueueWaitMS:       r.queueWaitMS.Load(),
		Retries:           r.retries.Load(),
		Timeouts:          r.timeouts.Load(),
		BudgetRejections:  r.budgetRejections.Load(),
		DecodedBytes:      r.decodedBytes.Load(),
		TruncatedItems:    r.truncatedItems.Load(),
		RedactionOps:      r.redactionOps.Load(),
		CompactionOps:     r.compactionOps.Load(),
		SourceOverflow:    r.sourceOverflow.Load(),
		Heap: HeapReport{
			AllocBytes:     mem.Alloc,
			SysBytes:       mem.Sys,
			HeapObjects:    mem.HeapObjects,
			HeapAllocBytes: mem.HeapAlloc,
			HeapSysBytes:   mem.HeapSys,
			HeapInuseBytes: mem.HeapInuse,
		},
		GC: GCReport{
			NumGC:         uint64(mem.NumGC),
			PauseTotalMS:  uint64(mem.PauseTotalNs / 1e6),
			LastPauseMS:   uint64(mem.PauseNs[(mem.NumGC+255)%256] / 1e6),
			NumForcedGC:   mem.NumForcedGC,
			GCCPUFraction: mem.GCCPUFraction,
		},
	}
	r.mu.Lock()
	names := make([]string, 0, len(r.sources))
	for name := range r.sources {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		sc := r.sources[name]
		rep.Sources = append(rep.Sources, SourceReport{
			Name:              name,
			UpstreamRequests:  sc.upstreamRequests.Load(),
			UpstreamLatencyMS: sc.upstreamLatencyMS.Load(),
			Retries:           sc.retries.Load(),
			Timeouts:          sc.timeouts.Load(),
			BudgetRejections:  sc.budgetRejections.Load(),
		})
	}
	r.mu.Unlock()
	return rep
}

// heapReport reads the heap statistics for a nil recorder snapshot.
func heapReport() HeapReport {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	return HeapReport{
		AllocBytes:     mem.Alloc,
		SysBytes:       mem.Sys,
		HeapObjects:    mem.HeapObjects,
		HeapAllocBytes: mem.HeapAlloc,
		HeapSysBytes:   mem.HeapSys,
		HeapInuseBytes: mem.HeapInuse,
	}
}

// gcReport reads the GC statistics for a nil recorder snapshot.
func gcReport() GCReport {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	return GCReport{
		NumGC:         uint64(mem.NumGC),
		PauseTotalMS:  uint64(mem.PauseTotalNs / 1e6),
		LastPauseMS:   uint64(mem.PauseNs[(mem.NumGC+255)%256] / 1e6),
		NumForcedGC:   mem.NumForcedGC,
		GCCPUFraction: mem.GCCPUFraction,
	}
}
