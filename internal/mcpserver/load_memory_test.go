package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/version"
)

// loadReportDirEnv selects the external directory that receives the load
// reports. When it is unset, the load tests run their checks and write no
// report. The directory must stay outside the repository.
const loadReportDirEnv = "HEM_LOAD_REPORT_DIR"

// Report values of the rss_source field. "none" says that the platform has
// no RSS read method. "failed" says that the platform method exists but its
// read failed. A successful read names the method itself, rssSourceName.
const (
	loadRSSSourceNone   = "none"
	loadRSSSourceFailed = "failed"
)

// loadLineMarker is the synthetic content of every fixture line. The report
// check proves that no raw evidence reaches the report file.
const loadLineMarker = "hemloadline"

// loadHeapSampleIntervalMS is the sample interval of the heap and the
// goroutine count. loadRSSSampleIntervalMS is the sample interval of the RSS.
// The RSS read can exec a process on some platforms, so it runs less often.
const (
	loadHeapSampleIntervalMS = 10
	loadRSSSampleIntervalMS  = 100
)

// loadSample holds the peak memory and runtime activity of the whole test
// process during one load scenario window, together with the baseline that
// the sampler read before the window started. The peaks include memory that
// earlier scenarios and earlier tests of the same binary retain, so only the
// delta from the baseline is attributable to the scenario.
type loadSample struct {
	baselineHeapAllocBytes uint64
	baselineHeapSysBytes   uint64
	baselineRSSBytes       uint64
	baselineRSSAvailable   bool
	baselineGoroutines     int
	peakHeapAllocBytes     uint64
	peakHeapSysBytes       uint64
	peakRSSBytes           uint64
	rssAvailable           bool
	peakGoroutines         int
	numGCStart             uint32
	numGCEnd               uint32
	pauseStartNS           uint64
	pauseEndNS             uint64
	gcCPUFraction          float64
}

// loadSampler samples the process memory while a load scenario runs. It
// records peaks only. It asserts no threshold, because memory peaks depend on
// the host and must not make a test flaky.
type loadSampler struct {
	stop     chan struct{}
	finished chan struct{}
	once     sync.Once
	mu       sync.Mutex
	sample   loadSample
}

// startLoadSampler reads the baseline memory of the process, then starts the
// sampling goroutine of one load scenario. The baseline read happens before
// the goroutine starts, so the GC start counters cannot land after the
// workload began. The peaks cover the whole test process during the scenario
// window; only the delta from the baseline is attributable to the scenario.
func startLoadSampler() *loadSampler {
	s := &loadSampler{stop: make(chan struct{}), finished: make(chan struct{})}
	var baseline runtime.MemStats
	runtime.ReadMemStats(&baseline)
	baselineHeapAlloc := baseline.HeapAlloc
	baselineHeapSys := baseline.HeapSys
	baselineGoroutines := runtime.NumGoroutine()
	numGCStart := baseline.NumGC
	pauseStartNS := baseline.PauseTotalNs
	baselineRSS, baselineRSSAvailable := processRSSBytes()
	go func() {
		defer close(s.finished)
		var sample loadSample
		sample.baselineHeapAllocBytes = baselineHeapAlloc
		sample.baselineHeapSysBytes = baselineHeapSys
		sample.baselineGoroutines = baselineGoroutines
		sample.baselineRSSBytes = baselineRSS
		sample.baselineRSSAvailable = baselineRSSAvailable
		sample.numGCStart = numGCStart
		sample.pauseStartNS = pauseStartNS
		// Start the peaks at the baseline, so a peak covers the whole
		// window including its first instant and a delta stays
		// non-negative.
		sample.peakHeapAllocBytes = baselineHeapAlloc
		sample.peakHeapSysBytes = baselineHeapSys
		sample.peakGoroutines = baselineGoroutines
		if baselineRSSAvailable {
			sample.peakRSSBytes = baselineRSS
			sample.rssAvailable = true
		}
		var mem runtime.MemStats
		rssTick := 0
		rssEvery := loadRSSSampleIntervalMS / loadHeapSampleIntervalMS
		ticker := time.NewTicker(loadHeapSampleIntervalMS * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-s.stop:
				runtime.ReadMemStats(&mem)
				sample.numGCEnd = mem.NumGC
				sample.pauseEndNS = mem.PauseTotalNs
				sample.gcCPUFraction = mem.GCCPUFraction
				sample.observe(&mem)
				s.mu.Lock()
				s.sample = sample
				s.mu.Unlock()
				return
			case <-ticker.C:
				runtime.ReadMemStats(&mem)
				sample.observe(&mem)
				// The RSS read can exec a process on some platforms, so it
				// runs once per RSS interval instead of once per tick.
				rssTick++
				if rssTick >= rssEvery {
					rssTick = 0
					if rss, ok := processRSSBytes(); ok {
						sample.rssAvailable = true
						if rss > sample.peakRSSBytes {
							sample.peakRSSBytes = rss
						}
					}
				}
			}
		}
	}()
	return s
}

// observe folds one memory reading into the peaks of the sample. It runs on
// the sampler goroutine, so the goroutine count minus one excludes the
// sampler itself. The baseline read happens before the sampler goroutine
// starts, so it excludes the sampler too. The goroutine delta therefore
// attributes the count to the scenario.
func (s *loadSample) observe(mem *runtime.MemStats) {
	if mem.HeapAlloc > s.peakHeapAllocBytes {
		s.peakHeapAllocBytes = mem.HeapAlloc
	}
	if mem.HeapSys > s.peakHeapSysBytes {
		s.peakHeapSysBytes = mem.HeapSys
	}
	if n := runtime.NumGoroutine() - 1; n > s.peakGoroutines {
		s.peakGoroutines = n
	}
}

// stopAndCollect ends the sampling and returns the peaks of the scenario. It
// is idempotent, so a test cleanup can call it after a failure.
func (s *loadSampler) stopAndCollect() loadSample {
	s.once.Do(func() { close(s.stop) })
	<-s.finished
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sample
}

// loadFixture is one local HTTP fixture with a request counter.
type loadFixture struct {
	server   *httptest.Server
	requests *atomic.Int64
}

// loadLabelMatcher extracts the first equality matcher of a Loki query. The
// fixture echoes it as the stream labels, so the adapter accepts the records.
var loadLabelMatcher = regexp.MustCompile(`([a-zA-Z_][a-zA-Z0-9_]*)="([^"]*)"`)

// newLoadLokiFixture returns a local Loki fixture. It serves synthetic lines
// with timestamps inside the given window. It contacts no real service.
func newLoadLokiFixture(t *testing.T, lines, lineBytes int, windowStart time.Time) *loadFixture {
	t.Helper()
	var requests atomic.Int64
	base := windowStart.Add(time.Minute)
	padding := strings.Repeat("x", lineBytes)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		stream := map[string]string{"app": "load"}
		if match := loadLabelMatcher.FindStringSubmatch(r.URL.Query().Get("query")); match != nil {
			stream = map[string]string{match[1]: match[2]}
		}
		values := make([][]string, 0, lines)
		for index := 0; index < lines; index++ {
			values = append(values, []string{
				strconv.FormatInt(base.Add(time.Duration(index)*time.Second).UnixNano(), 10),
				loadLineMarker + "-" + strconv.Itoa(index) + " " + padding,
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "streams",
				"result": []map[string]any{{
					"stream": stream,
					"values": values,
				}},
			},
		})
	}))
	t.Cleanup(server.Close)
	return &loadFixture{server: server, requests: &requests}
}

// loadScopeConfig builds a configuration with many loki source instances and
// a host scope at the configured member limit. Each member binds one source
// with its own selector, so one scope call reads every binding once.
func loadScopeConfig(urls []string, members int, cacheTTL string) string {
	var b strings.Builder
	b.WriteString("version: 1\nlimits:\n")
	b.WriteString("  default_window: 1h\n")
	b.WriteString("  max_scope_members: 64\n")
	b.WriteString("  max_evidence_items: 1000\n")
	b.WriteString("  max_log_lines: 500\n")
	b.WriteString("  max_log_line_bytes: 16384\n")
	b.WriteString("  max_body_bytes: 8388608\n")
	b.WriteString("  max_incident_response_bytes: 4194304\n")
	b.WriteString("  max_concurrent_sources: 64\n")
	b.WriteString("  per_source_timeout: 30s\n")
	b.WriteString("  total_timeout: 60s\n")
	fmt.Fprintf(&b, "  source_cache_ttl: %s\n", cacheTTL)
	b.WriteString("  source_cache_max_bytes: 67108864\n")
	b.WriteString("  evidence_cache_max: 1000\n")
	b.WriteString("  evidence_cache_max_bytes: 67108864\n")
	b.WriteString("sources:\n")
	for index, url := range urls {
		fmt.Fprintf(&b, "  loki-%02d:\n    kind: loki\n    base_url: %s\n", index, url)
	}
	b.WriteString("services:\n")
	for index := 0; index < members; index++ {
		fmt.Fprintf(&b, "  - id: svc-%03d\n    sources:\n      loki: { source: loki-%02d, selector: '{app=\"svc-%03d\"}', retention: 24h }\n",
			index, index%len(urls), index)
	}
	b.WriteString("hosts:\n  - id: host-load\n    members: [")
	for index := 0; index < members; index++ {
		if index > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "svc-%03d", index)
	}
	b.WriteString("]\n")
	return b.String()
}

// fixtureRequests sums the upstream requests that the fixtures received.
func fixtureRequests(fixtures []*loadFixture) int64 {
	var total int64
	for _, f := range fixtures {
		total += f.requests.Load()
	}
	return total
}

// lokiOutcomes gives the loki source outcomes of a bundle. Other kinds can
// add skipped rows that carry no cache state.
func lokiOutcomes(bundle evidence.Bundle) []evidence.SourceOutcome {
	var outcomes []evidence.SourceOutcome
	for _, source := range bundle.Sources {
		if source.Kind == evidence.SourceLoki {
			outcomes = append(outcomes, source)
		}
	}
	return outcomes
}

// TestLoadScopeAtMemberLimit runs a host scope at the configured member limit
// against many local source instances with large synthetic responses. It
// proves the cache-enabled and the cache-disabled path with deterministic
// checks. It asserts no memory threshold.
func TestLoadScopeAtMemberLimit(t *testing.T) {
	const sourceCount = 16
	const memberCount = 64
	const linesPerSource = 64
	const lineBytes = 512
	for _, tc := range []struct {
		name           string
		cacheTTL       string
		wantCacheState string
	}{
		{name: "cache-enabled", cacheTTL: "5m", wantCacheState: "hit"},
		{name: "cache-disabled", cacheTTL: "0s", wantCacheState: "disabled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A fixed window keeps the query string of every read equal across
			// the two calls, so the source cache can serve the second call.
			windowEnd := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
			windowStart := windowEnd.Add(-time.Hour)
			fixtures := make([]*loadFixture, 0, sourceCount)
			urls := make([]string, 0, sourceCount)
			for index := 0; index < sourceCount; index++ {
				fixture := newLoadLokiFixture(t, linesPerSource, lineBytes, windowStart)
				fixtures = append(fixtures, fixture)
				urls = append(urls, fixture.server.URL)
			}
			app := limitsApp(t, loadScopeConfig(urls, memberCount, tc.cacheTTL))
			sampler := startLoadSampler()
			t.Cleanup(func() { sampler.stopAndCollect() })

			call := func() evidence.Bundle {
				in := scopedIncidentIn{
					HostID: "host-load",
					Start:  windowStart.Format(time.RFC3339),
					End:    windowEnd.Format(time.RFC3339),
				}
				res, out, err := app.toolScopedIncidentContext(context.Background(), nil, in)
				if err != nil {
					t.Fatal(err)
				}
				if res.IsError {
					t.Fatalf("scope call failed: %+v", res)
				}
				bundle, ok := out.(IncidentContextOut)
				if !ok {
					t.Fatalf("output type %T", out)
				}
				return evidence.Bundle(bundle)
			}

			first := call()
			if first.Scope == nil {
				t.Fatal("scope summary is missing")
			}
			if len(first.Scope.ConfiguredMembers) != memberCount || len(first.Scope.Members) != memberCount {
				t.Fatalf("configured=%d rows=%d, want %d", len(first.Scope.ConfiguredMembers), len(first.Scope.Members), memberCount)
			}
			if len(first.Scope.OmittedMembers) != 0 {
				t.Fatalf("members at the limit must not be omitted: %v", first.Scope.OmittedMembers)
			}
			if first.Scope.MemberLimit != config.MaxMaxScopeMembers {
				t.Fatalf("member_limit=%d, want %d", first.Scope.MemberLimit, config.MaxMaxScopeMembers)
			}
			outcomes := lokiOutcomes(first)
			if len(outcomes) != memberCount {
				t.Fatalf("loki outcomes=%d, want %d", len(outcomes), memberCount)
			}
			for _, source := range outcomes {
				if source.Status != "ok" {
					t.Fatalf("source %s status=%s reason=%s", source.SourceName, source.Status, source.Reason)
				}
			}
			if len(first.Items) != 1000 {
				t.Fatalf("items=%d, want the max_evidence_items selection of 1000", len(first.Items))
			}
			if !first.SelectionTruncated {
				t.Fatal("the selection must truncate the collected items")
			}
			if first.ByteSize > first.ByteBudget || first.ByteBudgetTruncated {
				t.Fatalf("size=%d budget=%d truncated=%v", first.ByteSize, first.ByteBudget, first.ByteBudgetTruncated)
			}
			coldRequests := fixtureRequests(fixtures)
			if coldRequests != memberCount {
				t.Fatalf("fixture requests=%d, want one read per member (%d)", coldRequests, memberCount)
			}

			second := call()
			warmRequests := fixtureRequests(fixtures)
			switch tc.wantCacheState {
			case "hit":
				if warmRequests != coldRequests {
					t.Fatalf("cache-enabled second call sent %d new requests", warmRequests-coldRequests)
				}
			case "disabled":
				if warmRequests != 2*coldRequests {
					t.Fatalf("cache-disabled second call requests=%d, want %d", warmRequests, 2*coldRequests)
				}
			}
			states := map[string]int{}
			for _, source := range lokiOutcomes(second) {
				states[source.CacheState]++
			}
			if states[tc.wantCacheState] != memberCount {
				t.Fatalf("cache states=%v, want %d x %q", states, memberCount, tc.wantCacheState)
			}
			if len(second.Items) != len(first.Items) {
				t.Fatalf("second call items=%d, first call items=%d", len(second.Items), len(first.Items))
			}

			sample := sampler.stopAndCollect()
			writeLoadReport(t, loadReportInput{
				scenario:       "scope-member-limit-" + tc.name,
				app:            app,
				sample:         sample,
				members:        memberCount,
				calls:          2,
				requests:       warmRequests,
				bundle:         second,
				cacheState:     tc.wantCacheState,
				linesPerSource: linesPerSource,
				lineBytes:      lineBytes,
			})
		})
	}
}

// TestLoadResponseAtMaxByteBudget runs one service call whose collected
// evidence exceeds the maximum response byte budget. It proves that the trim
// path holds at the maximum budget with deterministic checks.
func TestLoadResponseAtMaxByteBudget(t *testing.T) {
	windowEnd := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	windowStart := windowEnd.Add(-time.Hour)
	const linesPerSource = 260
	const lineBytes = 16000
	fixture := newLoadLokiFixture(t, linesPerSource, lineBytes, windowStart)
	raw := fmt.Sprintf(`version: 1
limits:
  default_window: 1h
  max_log_lines: 500
  max_evidence_items: 1000
  max_log_line_bytes: 16384
  max_body_bytes: 8388608
  max_incident_response_bytes: 4194304
  per_source_timeout: 30s
  total_timeout: 60s
  source_cache_ttl: 0s
  evidence_cache_max: 1000
  evidence_cache_max_bytes: 67108864
sources:
  loki:
    kind: loki
    base_url: %s
services:
  - id: svc-big
    sources:
      loki: { source: loki, selector: '{app="big"}', retention: 24h }
`, fixture.server.URL)
	app := limitsApp(t, raw)
	sampler := startLoadSampler()
	t.Cleanup(func() { sampler.stopAndCollect() })

	in := incidentIn{
		ServiceID: "svc-big",
		Start:     windowStart.Format(time.RFC3339),
		End:       windowEnd.Format(time.RFC3339),
	}
	res, out, err := app.toolIncidentContext(context.Background(), nil, in)
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("call failed: %+v", res)
	}
	bundle := evidence.Bundle(out.(IncidentContextOut))
	if bundle.ByteBudget != 4194304 {
		t.Fatalf("byte_budget=%d, want the maximum 4194304", bundle.ByteBudget)
	}
	if bundle.ByteSize > bundle.ByteBudget {
		t.Fatalf("size=%d exceeds budget=%d", bundle.ByteSize, bundle.ByteBudget)
	}
	if !bundle.ByteBudgetTruncated || bundle.OmittedItems == 0 {
		t.Fatalf("truncated=%v omitted=%d, want a trim at the maximum budget", bundle.ByteBudgetTruncated, bundle.OmittedItems)
	}
	if bundle.DeliveryComplete {
		t.Fatal("a trimmed response claims complete delivery")
	}
	if snap := app.Metrics.Snapshot(); snap.TruncatedItems != uint64(bundle.OmittedItems) {
		t.Fatalf("truncated_items=%d, want the reported omitted_items=%d", snap.TruncatedItems, bundle.OmittedItems)
	}
	if got := fixture.requests.Load(); got != 1 {
		t.Fatalf("fixture requests=%d, want 1", got)
	}

	// Derive the report shape from the configuration and the observed
	// bundle, so a configuration edit cannot leave a stale literal in the
	// report. A zero source cache TTL disables the cache; a positive TTL
	// makes the first read a miss.
	outcomes := lokiOutcomes(bundle)
	if len(outcomes) != 1 {
		t.Fatalf("loki outcomes=%d, want the one binding of svc-big", len(outcomes))
	}
	cacheState := "miss"
	if app.Cfg.Limits.SourceCacheTTL <= 0 {
		cacheState = "disabled"
	}
	if outcomes[0].CacheState != cacheState {
		t.Fatalf("observed cache state=%q, want the derived %q", outcomes[0].CacheState, cacheState)
	}
	if got := readOutcomeCount(bundle); got != len(outcomes) {
		t.Fatalf("readings=%d, loki outcomes=%d, want every reading to be a loki read", got, len(outcomes))
	}

	sample := sampler.stopAndCollect()
	writeLoadReport(t, loadReportInput{
		scenario:       "response-max-byte-budget",
		app:            app,
		sample:         sample,
		members:        0,
		calls:          1,
		requests:       fixture.requests.Load(),
		bundle:         bundle,
		cacheState:     cacheState,
		linesPerSource: linesPerSource,
		lineBytes:      lineBytes,
	})
}

// loadReportInput carries one finished scenario to the report writer.
type loadReportInput struct {
	scenario       string
	app            *App
	sample         loadSample
	members        int
	calls          int
	requests       int64
	bundle         evidence.Bundle
	cacheState     string
	linesPerSource int
	lineBytes      int
}

// loadReport is the external report of one load scenario. It holds numbers,
// logical names, and limit values only. It holds no raw evidence, no
// destination, and no credential. It identifies its own measurement with the
// source revision, the working tree identity hashes, the race build flag, the
// soft memory limit in force, and the GC parallelism, so a result can be tied
// to the code, the build, and the runtime environment.
type loadReport struct {
	Scenario                  string            `json:"scenario"`
	GeneratedAt               string            `json:"generated_at"`
	GoVersion                 string            `json:"go_version"`
	Platform                  string            `json:"platform"`
	SourceVersion             string            `json:"source_version"`
	SourceRevision            string            `json:"source_revision"`
	VCSModified               bool              `json:"vcs_modified"`
	TrackedDiffSHA256         string            `json:"tracked_diff_sha256"`
	WorkingTreeIdentitySHA256 string            `json:"working_tree_identity_sha256"`
	Race                      bool              `json:"race"`
	MemoryLimitBytes          int64             `json:"gomemlimit_bytes"`
	GOMAXPROCS                int               `json:"gomaxprocs"`
	Configuration             loadReportConfig  `json:"configuration"`
	Memory                    loadReportMemory  `json:"memory"`
	Outcome                   loadReportOutcome `json:"outcome"`
}

// loadReportConfig records the shape of the load configuration and of the
// fixtures. The fixture shape names the source count, the lines per source,
// the line bytes, the scope members, and the cache TTL, so two scenarios
// cannot be confused. ScopeMembers is zero for a scenario that calls a service
// without a host scope, because such a scenario has no scope members.
type loadReportConfig struct {
	Limits         loadReportLimits `json:"limits"`
	SourceNames    []string         `json:"source_names"`
	SourceCount    int              `json:"source_count"`
	ServiceCount   int              `json:"service_count"`
	ScopeMembers   int              `json:"scope_members"`
	LinesPerSource int              `json:"lines_per_source"`
	LineBytes      int              `json:"line_bytes"`
	SourceCacheTTL string           `json:"source_cache_ttl"`
}

// loadReportLimits records the effective limits. Most fields use the
// configuration keys of docs/configuration.md, so an operator can map each
// value to its YAML key. The journal fields record the bounds of the optional
// transition journal. The journal retains entries in the measured process
// memory, so the report names its bounds. The freshness threshold fields hold
// the effective values that limits.freshness_profile derives, named as in the
// limits object of evidence_capabilities, because the configuration accepts
// no per-threshold key. The durations are strings, not nanosecond counts.
type loadReportLimits struct {
	DefaultWindow               string `json:"default_window"`
	MaxIncidentWindow           string `json:"max_incident_window"`
	MaxCronWindow               string `json:"max_cron_window"`
	MaxLogLines                 int    `json:"max_log_lines"`
	MaxEvidenceItems            int    `json:"max_evidence_items"`
	MaxIncidentBytes            int    `json:"max_incident_response_bytes"`
	PerSourceTimeout            string `json:"per_source_timeout"`
	TotalTimeout                string `json:"total_timeout"`
	MaxLogLineBytes             int    `json:"max_log_line_bytes"`
	MaxBodyBytes                int64  `json:"max_body_bytes"`
	EvidenceCacheTTL            string `json:"evidence_cache_ttl"`
	EvidenceCacheMax            int    `json:"evidence_cache_max"`
	EvidenceCacheMaxBytes       int64  `json:"evidence_cache_max_bytes"`
	JournalMaxEntries           int    `json:"journal_max_entries"`
	JournalMaxBytes             int64  `json:"journal_max_bytes"`
	SourceCacheTTL              string `json:"source_cache_ttl"`
	FreshnessProfile            string `json:"freshness_profile"`
	FreshnessLiveMaxAge         string `json:"freshness_live_max_age"`
	FreshnessRecentMaxAge       string `json:"freshness_recent_max_age"`
	FreshnessFutureTolerance    string `json:"freshness_future_tolerance"`
	SourceCacheMaxBytes         int64  `json:"source_cache_max_bytes"`
	MaxToolCallsPerMinute       int    `json:"max_tool_calls_per_minute"`
	MaxSourceRequestsPerMinute  int    `json:"max_source_requests_per_minute"`
	MaxConcurrentSourceRequests int    `json:"max_concurrent_source_requests"`
	MaxConcurrentTools          int    `json:"max_concurrent_tools"`
	MaxConcurrentSources        int    `json:"max_concurrent_sources"`
	MaxScopeMembers             int    `json:"max_scope_members"`
	WarnEmptyBindings           bool   `json:"warn_empty_bindings"`
}

// newLoadReportLimits converts the effective limits into the report form.
func newLoadReportLimits(l config.Limits) loadReportLimits {
	return loadReportLimits{
		DefaultWindow:               l.DefaultWindow.String(),
		MaxIncidentWindow:           l.MaxIncidentWindow.String(),
		MaxCronWindow:               l.MaxCronWindow.String(),
		MaxLogLines:                 l.MaxLogLines,
		MaxEvidenceItems:            l.MaxEvidenceItems,
		MaxIncidentBytes:            l.MaxIncidentBytes,
		PerSourceTimeout:            l.PerSourceTimeout.String(),
		TotalTimeout:                l.TotalTimeout.String(),
		MaxLogLineBytes:             l.MaxLogLineBytes,
		MaxBodyBytes:                l.MaxBodyBytes,
		EvidenceCacheTTL:            l.EvidenceCacheTTL.String(),
		EvidenceCacheMax:            l.EvidenceCacheMax,
		EvidenceCacheMaxBytes:       l.EvidenceCacheMaxBytes,
		JournalMaxEntries:           l.JournalMaxEntries,
		JournalMaxBytes:             l.JournalMaxBytes,
		SourceCacheTTL:              l.SourceCacheTTL.String(),
		FreshnessProfile:            l.FreshnessProfile,
		FreshnessLiveMaxAge:         l.FreshnessThresholds.LiveMaxAge.String(),
		FreshnessRecentMaxAge:       l.FreshnessThresholds.RecentMaxAge.String(),
		FreshnessFutureTolerance:    l.FreshnessThresholds.FutureTolerance.String(),
		SourceCacheMaxBytes:         l.SourceCacheMaxBytes,
		MaxToolCallsPerMinute:       l.MaxToolCallsPerMinute,
		MaxSourceRequestsPerMinute:  l.MaxSourceRequestsPerMinute,
		MaxConcurrentSourceRequests: l.MaxConcurrentSourceRequests,
		MaxConcurrentTools:          l.MaxConcurrentTools,
		MaxConcurrentSources:        l.MaxConcurrentSources,
		MaxScopeMembers:             l.MaxScopeMembers,
		WarnEmptyBindings:           l.WarnEmptyBindings,
	}
}

// loadReportMemory records the memory of the whole test process during one
// scenario window, together with the baseline that the sampler read before
// the window started. The peak fields start at the baseline read, so a peak
// is the highest of the baseline and every process-wide sample during the
// window. They include memory that earlier scenarios and earlier tests of
// the same binary retain. The delta fields subtract the baseline from the
// peak, so a delta is attributable to the scenario. The goroutine fields
// exclude the sampler goroutine itself, in the baseline and in every sample.
// RSSSource records "none" when the platform has no RSS read method,
// "failed" when its read failed, and the method name when a read succeeded.
// The sampler reads the heap and the goroutine count every
// loadHeapSampleIntervalMS and the RSS every loadRSSSampleIntervalMS. The GC
// delta fields count one scenario only. The GC CPU fraction counts since the
// process start. The runtime metrics of evidence_capabilities hold heap
// gauges at the snapshot time, and their num_gc and pause_total_ms count
// since the process start.
type loadReportMemory struct {
	BaselineHeapAllocBytes  uint64  `json:"baseline_heap_alloc_bytes"`
	BaselineHeapSysBytes    uint64  `json:"baseline_heap_sys_bytes"`
	BaselineRSSBytes        *uint64 `json:"baseline_rss_bytes"`
	BaselineGoroutines      int     `json:"baseline_goroutines"`
	PeakHeapAllocBytes      uint64  `json:"peak_heap_alloc_bytes"`
	PeakHeapSysBytes        uint64  `json:"peak_heap_sys_bytes"`
	PeakRSSBytes            *uint64 `json:"peak_rss_bytes"`
	HeapAllocDeltaBytes     uint64  `json:"heap_alloc_delta_bytes"`
	HeapSysDeltaBytes       uint64  `json:"heap_sys_delta_bytes"`
	RSSDeltaBytes           *uint64 `json:"rss_delta_bytes"`
	RSSSource               string  `json:"rss_source"`
	HeapSampleIntervalMS    int     `json:"heap_sample_interval_ms"`
	RSSSampleIntervalMS     int     `json:"rss_sample_interval_ms"`
	NumGCDelta              uint32  `json:"num_gc_delta"`
	GCPauseTotalDeltaMS     uint64  `json:"gc_pause_total_delta_ms"`
	GCCPUFractionSinceStart float64 `json:"gc_cpu_fraction_since_start"`
	PeakGoroutines          int     `json:"peak_goroutines"`
	GoroutinesDelta         int     `json:"goroutines_delta"`
}

// loadReportOutcome records the deterministic result of one scenario. The
// omission fields come from the bundle, so the report names the limit that
// omitted items.
type loadReportOutcome struct {
	Result              string `json:"result"`
	Calls               int    `json:"calls"`
	FixtureRequests     int64  `json:"fixture_requests"`
	Readings            int    `json:"readings"`
	ItemsReturned       int    `json:"items_returned"`
	ByteSize            int    `json:"byte_size"`
	ByteBudget          int    `json:"byte_budget"`
	SelectionTruncated  bool   `json:"selection_truncated"`
	ByteBudgetTruncated bool   `json:"byte_budget_truncated"`
	DeliveryComplete    bool   `json:"delivery_complete"`
	OmittedItems        int    `json:"omitted_items"`
	CacheState          string `json:"cache_state"`
}

// sourceRevision reads the source revision of the module root. It prefers the
// VCS data that the Go tool stamped into the test binary. When the build
// carries none, it asks git at the module root. It returns "unknown" when
// both sources fail. The modified flag always comes from the run-time tree
// state, so it stays consistent with the identity hashes that writeLoadReport
// computes at run time. The build stamp can predate a tree edit.
func sourceRevision(t *testing.T) (string, bool) {
	t.Helper()
	root := repoRoot(t)
	git := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	modified := git("status", "--porcelain") != ""
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && setting.Value != "" {
				return setting.Value, modified
			}
		}
	}
	revision := git("rev-parse", "HEAD")
	if revision == "" {
		return "unknown", modified
	}
	return revision, modified
}

// repoRoot walks up from the working directory to the module root.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod above the working directory")
		}
		dir = parent
	}
}

// gitRootOutput runs one git command at the module root and returns its
// stdout. The report identity needs git, so a failure stops the test: an
// artifact without a revision identity cannot be tied to code.
func gitRootOutput(t *testing.T, root string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s failed at %s: %v", strings.Join(args, " "), root, err)
	}
	return out
}

// trackedDiffSHA256 returns the SHA-256 of the tracked diff against HEAD. It
// runs the same Git command as scripts/test-e2e.sh, so the load report and
// the E2E metadata name the same tracked diff identity.
func trackedDiffSHA256(t *testing.T, root string) string {
	t.Helper()
	sum := sha256.Sum256(gitRootOutput(t, root, "diff", "--binary", "HEAD"))
	return hex.EncodeToString(sum[:])
}

// workingTreeIdentitySHA256 returns the SHA-256 of the tracked diff and of
// every untracked file hash. It runs the same Git commands as
// scripts/test-e2e.sh. Both use the -z ls-files call and sort the raw path
// bytes. The load report and the E2E metadata therefore name the same
// working tree identity. A path that git would quote without -z (a quote, a
// newline, a non-ASCII name) reaches this hash as its raw bytes in both
// artifacts. Two different dirty trees produce two different hashes, so two
// measurements cannot be confused.
func workingTreeIdentitySHA256(t *testing.T, root string) string {
	t.Helper()
	h := sha256.New()
	h.Write(gitRootOutput(t, root, "diff", "--binary", "HEAD"))
	out := gitRootOutput(t, root, "ls-files", "-z", "--others", "--exclude-standard")
	var files []string
	for _, file := range strings.Split(string(out), "\x00") {
		if file != "" {
			files = append(files, file)
		}
	}
	slices.Sort(files)
	for _, file := range files {
		hash := strings.TrimSpace(string(gitRootOutput(t, root, "hash-object", file)))
		_, _ = fmt.Fprintf(h, "%s  %s\n", hash, file)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// resolveLoadReportDir validates the report directory against the repository
// root. It resolves the symbolic links of the deepest existing ancestor before
// it creates anything, so a path that reaches the repository through a
// symbolic link is refused before any creation. The refusal compares file
// identity, not path text. A walk over the existing ancestors of the resolved
// path compares each one with the root through os.SameFile. A case-varied
// path on a case-insensitive filesystem names the same directory as the root,
// so the walk refuses it too. It creates an external directory and returns
// its resolved path.
func resolveLoadReportDir(root, dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	resolved, err := resolveExistingAncestor(abs)
	if err != nil {
		return "", err
	}
	rootInfo, err := os.Stat(root)
	if err != nil {
		return "", err
	}
	for ancestor := resolved; ; ancestor = filepath.Dir(ancestor) {
		if info, statErr := os.Stat(ancestor); statErr == nil && os.SameFile(info, rootInfo) {
			return "", fmt.Errorf("%s must point outside the repository: %s", loadReportDirEnv, resolved)
		}
		if parent := filepath.Dir(ancestor); parent == ancestor {
			break
		}
	}
	if err := os.MkdirAll(resolved, 0o700); err != nil {
		return "", err
	}
	return resolved, nil
}

// resolveExistingAncestor resolves the symbolic links of the deepest existing
// ancestor of path and appends the missing elements. The result names the
// location that a creation of path would reach.
func resolveExistingAncestor(path string) (string, error) {
	var rest []string
	dir := path
	for {
		if _, err := os.Stat(dir); err == nil {
			resolved, err := filepath.EvalSymlinks(dir)
			if err != nil {
				return "", err
			}
			for index := len(rest) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, rest[index])
			}
			return resolved, nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no existing ancestor of %s", path)
		}
		rest = append(rest, filepath.Base(dir))
		dir = parent
	}
}

// loadReportIdentity carries the source identity of one load report.
// writeLoadReport reads it from git. A test that checks no identity field
// builds a report with a fixed probe identity, so its checks run without git.
type loadReportIdentity struct {
	sourceRevision            string
	vcsModified               bool
	trackedDiffSHA256         string
	workingTreeIdentitySHA256 string
}

// gitLoadReportIdentity reads the source identity of the module root with
// git. A git failure stops the test, because an artifact without a revision
// identity cannot be tied to code.
func gitLoadReportIdentity(t *testing.T, root string) loadReportIdentity {
	t.Helper()
	revision, modified := sourceRevision(t)
	return loadReportIdentity{
		sourceRevision:            revision,
		vcsModified:               modified,
		trackedDiffSHA256:         trackedDiffSHA256(t, root),
		workingTreeIdentitySHA256: workingTreeIdentitySHA256(t, root),
	}
}

// newLoadReport builds the report of one scenario from the input and the
// identity. It reads no git state and writes no file, so a test checks the
// report fields without git.
func newLoadReport(in loadReportInput, id loadReportIdentity) loadReport {
	rssSource := loadRSSSourceNone
	if rssSourceName != loadRSSSourceNone {
		rssSource = loadRSSSourceFailed
		if in.sample.rssAvailable {
			rssSource = rssSourceName
		}
	}
	report := loadReport{
		Scenario:                  in.scenario,
		GeneratedAt:               time.Now().UTC().Format(time.RFC3339),
		GoVersion:                 runtime.Version(),
		Platform:                  runtime.GOOS + "/" + runtime.GOARCH,
		SourceVersion:             version.Version,
		SourceRevision:            id.sourceRevision,
		VCSModified:               id.vcsModified,
		TrackedDiffSHA256:         id.trackedDiffSHA256,
		WorkingTreeIdentitySHA256: id.workingTreeIdentitySHA256,
		Race:                      loadRaceBuild,
		MemoryLimitBytes:          debug.SetMemoryLimit(-1),
		GOMAXPROCS:                runtime.GOMAXPROCS(0),
		Configuration: loadReportConfig{
			Limits:         newLoadReportLimits(in.app.Cfg.Limits),
			SourceNames:    sourceNames(in.app.Cfg),
			SourceCount:    len(in.app.Cfg.Sources),
			ServiceCount:   len(in.app.Cfg.Services),
			ScopeMembers:   in.members,
			LinesPerSource: in.linesPerSource,
			LineBytes:      in.lineBytes,
			SourceCacheTTL: in.app.Cfg.Limits.SourceCacheTTL.String(),
		},
		Memory: loadReportMemory{
			BaselineHeapAllocBytes:  in.sample.baselineHeapAllocBytes,
			BaselineHeapSysBytes:    in.sample.baselineHeapSysBytes,
			BaselineGoroutines:      in.sample.baselineGoroutines,
			PeakHeapAllocBytes:      in.sample.peakHeapAllocBytes,
			PeakHeapSysBytes:        in.sample.peakHeapSysBytes,
			HeapAllocDeltaBytes:     in.sample.peakHeapAllocBytes - in.sample.baselineHeapAllocBytes,
			HeapSysDeltaBytes:       in.sample.peakHeapSysBytes - in.sample.baselineHeapSysBytes,
			GoroutinesDelta:         in.sample.peakGoroutines - in.sample.baselineGoroutines,
			RSSSource:               rssSource,
			HeapSampleIntervalMS:    loadHeapSampleIntervalMS,
			RSSSampleIntervalMS:     loadRSSSampleIntervalMS,
			NumGCDelta:              in.sample.numGCEnd - in.sample.numGCStart,
			GCPauseTotalDeltaMS:     (in.sample.pauseEndNS - in.sample.pauseStartNS) / 1e6,
			GCCPUFractionSinceStart: in.sample.gcCPUFraction,
			PeakGoroutines:          in.sample.peakGoroutines,
		},
		Outcome: loadReportOutcome{
			Result:              observedResult(in.bundle),
			Calls:               in.calls,
			FixtureRequests:     in.requests,
			Readings:            readOutcomeCount(in.bundle),
			ItemsReturned:       len(in.bundle.Items),
			ByteSize:            in.bundle.ByteSize,
			ByteBudget:          in.bundle.ByteBudget,
			SelectionTruncated:  in.bundle.SelectionTruncated,
			ByteBudgetTruncated: in.bundle.ByteBudgetTruncated,
			DeliveryComplete:    in.bundle.DeliveryComplete,
			OmittedItems:        in.bundle.OmittedItems,
			CacheState:          in.cacheState,
		},
	}
	if in.sample.baselineRSSAvailable {
		rss := in.sample.baselineRSSBytes
		report.Memory.BaselineRSSBytes = &rss
	}
	if in.sample.rssAvailable {
		rss := in.sample.peakRSSBytes
		report.Memory.PeakRSSBytes = &rss
	}
	if in.sample.rssAvailable && in.sample.baselineRSSAvailable {
		delta := in.sample.peakRSSBytes - in.sample.baselineRSSBytes
		report.Memory.RSSDeltaBytes = &delta
	}
	return report
}

// checkLoadReportLeaks fails when the report bytes hold raw evidence or a
// fixture destination. Every report of the suite passes this check, in
// memory or on disk.
func checkLoadReportLeaks(t *testing.T, name string, data []byte) {
	t.Helper()
	for _, forbidden := range []string{loadLineMarker, "127.0.0.1", "::1", "localhost", "http://", "https://"} {
		if strings.Contains(string(data), forbidden) {
			t.Fatalf("report %s leaks %q", name, forbidden)
		}
	}
}

// writeLoadReport writes the report of one scenario to the external directory
// that loadReportDirEnv names. It refuses a directory inside the repository.
// When the variable is unset, it writes nothing. The read-back check proves
// that the report holds no raw evidence and no fixture destination.
func writeLoadReport(t *testing.T, in loadReportInput) {
	t.Helper()
	raw := os.Getenv(loadReportDirEnv)
	if raw == "" {
		return
	}
	root, err := filepath.EvalSymlinks(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := resolveLoadReportDir(root, raw)
	if err != nil {
		t.Fatal(err)
	}
	report := newLoadReport(in, gitLoadReportIdentity(t, root))
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("load-%s-%d.json", in.scenario, time.Now().UnixNano())
	path := filepath.Join(resolved, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}

	back, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	checkLoadReportLeaks(t, name, back)
	t.Logf("load report: %s", path)
}

// observedResult derives the report result from the source outcomes of the
// bundle. The absent and skipped rows name an unbound source or an unqueried
// kind, so they stay outside the result, as outcomeCoverage defines it. A
// bundle with no reading at all reports "no_readings", because an empty list
// must not look healthy. A fixed literal could go stale after a configuration
// edit, so the report names the observed outcome instead.
func observedResult(bundle evidence.Bundle) string {
	readings := 0
	for _, source := range bundle.Sources {
		switch source.Status {
		case "absent", "skipped":
			continue
		}
		readings++
		if source.Status != "ok" {
			return "fail"
		}
	}
	if readings == 0 {
		return "no_readings"
	}
	return "pass"
}

// readOutcomeCount counts the source outcomes that carry an actual read. The
// absent and skipped rows stay outside the count, as outcomeCoverage defines
// it.
func readOutcomeCount(bundle evidence.Bundle) int {
	count := 0
	for _, source := range bundle.Sources {
		switch source.Status {
		case "absent", "skipped":
			continue
		}
		count++
	}
	return count
}

// sourceNames gives the logical source names of a configuration in order.
func sourceNames(cfg *config.Config) []string {
	names := make([]string, 0, len(cfg.Sources))
	for name := range cfg.Sources {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
