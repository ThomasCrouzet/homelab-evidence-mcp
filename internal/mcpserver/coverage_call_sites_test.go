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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// Each tool that annotates source outcomes carries the coverage fields in its
// response. These tests call each tool in process and assert the fields, so
// the deletion of one annotation call fails one test.

// lokiCoverageApp gives an app with one loki binding. The server answers the
// query range route with the given lines, each a nanosecond stamp and a text.
// The binding states a retention, so a window inside it can prove coverage.
func lokiCoverageApp(t *testing.T, lines [][2]string) *App {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/loki/api/v1/query_range" {
			http.NotFound(w, r)
			return
		}
		values := make([][]string, 0, len(lines))
		for _, line := range lines {
			values = append(values, []string{line[0], line[1]})
		}
		writeJSON(w, map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "streams",
				"result": []map[string]any{{
					"stream": map[string]string{"container": "app"},
					"values": values,
				}},
			},
		})
	}))
	t.Cleanup(server.Close)
	raw := `version: 1
limits:
  default_window: 1h
  max_incident_window: 72h
  max_evidence_items: 20
  max_log_lines: 200
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  loki:
    kind: loki
    base_url: ` + server.URL + `
services:
  - id: logs
    display_name: Logs
    sources:
      loki:
        source: loki
        selector: '{container="app"}'
        retention: 24h
`
	return appFromConfig(t, raw)
}

// lokiNoRetentionApp gives an app with one loki binding that states no
// retention. A windowed read reports unknown history coverage.
func lokiNoRetentionApp(t *testing.T, lines [][2]string) *App {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/loki/api/v1/query_range" {
			http.NotFound(w, r)
			return
		}
		values := make([][]string, 0, len(lines))
		for _, line := range lines {
			values = append(values, []string{line[0], line[1]})
		}
		writeJSON(w, map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "streams",
				"result": []map[string]any{{
					"stream": map[string]string{"container": "app"},
					"values": values,
				}},
			},
		})
	}))
	t.Cleanup(server.Close)
	raw := `version: 1
limits:
  default_window: 1h
  max_incident_window: 72h
  max_evidence_items: 20
  max_log_lines: 200
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  loki:
    kind: loki
    base_url: ` + server.URL + `
services:
  - id: logs
    display_name: Logs
    sources:
      loki:
        source: loki
        selector: '{container="app"}'
`
	return appFromConfig(t, raw)
}

// healthchecksCoverageApp gives an app with one healthchecks binding that
// selects one down check. The fixture unique key repeats one letter, so the
// secret scan does not mistake it for a credential.
func healthchecksCoverageApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("HC_COVERAGE_TOKEN", "fixture-token")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]any{"checks": []map[string]any{{
			"name": "backup", "slug": "backup", "status": "down", "grace": 60,
			"tags": "bulk", "unique_key": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		}}})
	}))
	t.Cleanup(server.Close)
	raw := `version: 1
limits:
  default_window: 1h
  max_incident_window: 72h
  max_evidence_items: 20
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  hc:
    kind: healthchecks
    base_url: ` + server.URL + `
    token_env: HC_COVERAGE_TOKEN
services:
  - id: crons
    display_name: Crons
    sources:
      healthchecks: { source: hc, check_tags: [bulk] }
`
	return appFromConfig(t, raw)
}

// appFromConfig parses one configuration and builds its app.
func appFromConfig(t *testing.T, raw string) *App {
	t.Helper()
	return appFromConfigWithClock(t, raw, nil)
}

// appFromConfigWithClock parses one configuration and builds its app with the
// given clock for the source clients. A nil clock keeps the wall clock.
func appFromConfigWithClock(t *testing.T, raw string, now func() time.Time) *App {
	t.Helper()
	cfg, err := config.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	app, err := newAppWithClock(builtinCatalog(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard), now)
	if err != nil {
		t.Fatal(err)
	}
	return app
}

// fakeClock gives a clock that a test advances by hand, so no test sleeps to
// cross a time boundary. The mutex keeps the race detector quiet when a
// collector reads the clock from another goroutine.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

// Now gives the current time of the test clock.
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the test clock forward by the given span.
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(body)
}

// service_status annotates the outcomes of its snapshot call. A sample with a
// source timestamp proves its instant, because the call has no window.
func TestServiceStatusCarriesCoverageFields(t *testing.T) {
	stamp := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	app := metricsWindowApp(t, fmt.Sprintf("# TYPE node_load1 gauge\nnode_load1 1.42 %d\n", stamp.UnixMilli()))
	_, out, err := app.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "app"})
	if err != nil {
		t.Fatal(err)
	}
	status := out.(ServiceStatusOut)
	var source evidence.SourceOutcome
	for _, candidate := range status.Sources {
		if candidate.Kind == "metrics" {
			source = candidate
		}
	}
	if source.Kind != "metrics" {
		t.Fatalf("no metrics outcome in %+v", status.Sources)
	}
	if source.CoverageUnknown {
		t.Fatalf("service_status reports unknown coverage: %+v", source)
	}
	if source.CoveredStart == nil || source.CoveredEnd == nil {
		t.Fatalf("service_status carries no coverage interval: %+v", source)
	}
	want := time.UnixMilli(stamp.UnixMilli()).UTC()
	if !source.CoveredStart.Equal(want) || !source.CoveredEnd.Equal(want) {
		t.Fatalf("covered %v..%v, want the sample instant %v", source.CoveredStart, source.CoveredEnd, want)
	}
}

// search_logs annotates the outcomes of its windowed log reads. A complete
// loki read enumerates the window, so it proves the whole window.
func TestSearchLogsCarriesCoverageFields(t *testing.T) {
	now := time.Now().UTC()
	lines := [][2]string{
		{strconv.FormatInt(now.Add(-30*time.Minute).UnixNano(), 10), "line one"},
		{strconv.FormatInt(now.Add(-20*time.Minute).UnixNano(), 10), "line two"},
		{strconv.FormatInt(now.Add(-10*time.Minute).UnixNano(), 10), "line three"},
	}
	app := lokiCoverageApp(t, lines)
	_, out, err := app.toolSearchLogs(context.Background(), nil, searchLogsIn{ServiceID: "logs", Duration: "1h"})
	if err != nil {
		t.Fatal(err)
	}
	logs := out.(SearchLogsOut)
	source := logs.Source
	if source.Kind != "loki" {
		t.Fatalf("source kind=%q, want loki", source.Kind)
	}
	start, err := time.Parse(time.RFC3339Nano, logs.EffectiveStart)
	if err != nil {
		t.Fatal(err)
	}
	end, err := time.Parse(time.RFC3339Nano, logs.EffectiveEnd)
	if err != nil {
		t.Fatal(err)
	}
	if source.CoverageUnknown {
		t.Fatalf("search_logs reports unknown coverage: %+v", source)
	}
	if source.CoveredStart == nil || !source.CoveredStart.Equal(start) {
		t.Fatalf("covered_start=%v, want the window start %v", source.CoveredStart, start)
	}
	if source.CoveredEnd == nil || !source.CoveredEnd.Equal(end) {
		t.Fatalf("covered_end=%v, want the window end %v", source.CoveredEnd, end)
	}
}

// failed_crons annotates the outcomes of its windowed reads. The healthchecks
// read serves the current state of the checks, so it proves the collection
// instant that the server dated itself.
func TestFailedCronsCarriesCoverageFields(t *testing.T) {
	app := healthchecksCoverageApp(t)
	_, out, err := app.toolFailedCrons(context.Background(), nil, failedCronsIn{Duration: "1h"})
	if err != nil {
		t.Fatal(err)
	}
	crons := out.(FailedCronsOut)
	var source evidence.SourceOutcome
	for _, candidate := range crons.Sources {
		if candidate.Kind == "healthchecks" && candidate.Status == "ok" {
			source = candidate
		}
	}
	if source.Kind != "healthchecks" {
		t.Fatalf("no healthchecks outcome in %+v", crons.Sources)
	}
	if source.ItemCount != 1 {
		t.Fatalf("item_count=%d, want the one down check", source.ItemCount)
	}
	if source.CoverageUnknown {
		t.Fatalf("failed_crons reports unknown coverage: %+v", source)
	}
	if source.CoveredStart == nil || source.CoveredEnd == nil {
		t.Fatalf("failed_crons carries no coverage interval: %+v", source)
	}
	if !source.CoveredStart.Equal(*source.CoveredEnd) {
		t.Fatalf("covered %v..%v, want one collection instant", source.CoveredStart, source.CoveredEnd)
	}
}

// The host scope annotates the outcomes of each member in member.finish. A
// metrics binding serves a snapshot, so its source-dated sample proves no part
// of the requested window.
func TestHostScopeCarriesCoverageFields(t *testing.T) {
	stamp := time.Now().UTC().Add(-10 * time.Minute).UnixMilli()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, "# TYPE node_load1 gauge\nnode_load1 1.42 %d\n", stamp)
	}))
	t.Cleanup(server.Close)
	raw := `version: 1
limits:
  default_window: 1h
  max_incident_window: 72h
  max_evidence_items: 20
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  prom:
    kind: metrics
    base_url: ` + server.URL + `
services:
  - id: app
    display_name: App
    sources:
      metrics:
        source: prom
        families: [node_load1]
        labels: [instance]
hosts:
  - id: host-main
    display_name: Main host
    members: [app]
`
	app := appFromConfig(t, raw)
	_, out, err := app.toolScopedIncidentContext(context.Background(), nil, scopedIncidentIn{HostID: "host-main", Duration: "1h"})
	if err != nil {
		t.Fatal(err)
	}
	bundle := out.(IncidentContextOut)
	source := metricsOutcomeOf(t, bundle)
	if !source.CoverageUnknown {
		t.Fatalf("the scope read claims a proven interval: %+v", source)
	}
	if source.CoverageReason != evidence.CoverageReasonRetentionLimited {
		t.Fatalf("coverage_reason=%q, want %q", source.CoverageReason, evidence.CoverageReasonRetentionLimited)
	}
	if source.CoveredStart != nil || source.CoveredEnd != nil {
		t.Fatalf("the scope read claims a covered interval: %+v", source)
	}
}

// A Loki binding that states no retention cannot prove an interval of a
// windowed read. The upstream does not document its retention, so the read
// reports unknown history coverage.
func TestSearchLogsLokiNoRetentionReportsUnknownCoverage(t *testing.T) {
	now := time.Now().UTC()
	lines := [][2]string{
		{strconv.FormatInt(now.Add(-30*time.Minute).UnixNano(), 10), "line one"},
		{strconv.FormatInt(now.Add(-10*time.Minute).UnixNano(), 10), "line two"},
	}
	app := lokiNoRetentionApp(t, lines)
	_, out, err := app.toolSearchLogs(context.Background(), nil, searchLogsIn{ServiceID: "logs", Duration: "1h"})
	if err != nil {
		t.Fatal(err)
	}
	logs := out.(SearchLogsOut)
	source := logs.Source
	if source.Kind != "loki" {
		t.Fatalf("source kind=%q, want loki", source.Kind)
	}
	if source.Complete {
		t.Fatalf("source %+v, want complete=false without a stated retention", source)
	}
	if source.Reason != "unknown_history_coverage" {
		t.Fatalf("reason=%q, want unknown_history_coverage", source.Reason)
	}
	if !source.CoverageUnknown {
		t.Fatalf("source %+v, want coverage_unknown", source)
	}
	if source.CoverageReason != evidence.CoverageReasonUnknownHistory {
		t.Fatalf("coverage_reason=%q, want %q", source.CoverageReason, evidence.CoverageReasonUnknownHistory)
	}
	if source.CoveredStart != nil || source.CoveredEnd != nil {
		t.Fatalf("source %+v, want no covered interval", source)
	}
}

// A Loki window that starts before the stated retention cannot prove an
// interval. The read reports retention_limited and claims no interval.
func TestSearchLogsLokiWindowBeforeRetentionReportsUnknownCoverage(t *testing.T) {
	now := time.Now().UTC()
	lines := [][2]string{
		{strconv.FormatInt(now.Add(-30*time.Minute).UnixNano(), 10), "line one"},
		{strconv.FormatInt(now.Add(-10*time.Minute).UnixNano(), 10), "line two"},
	}
	app := lokiCoverageApp(t, lines)
	// The binding states retention: 24h. A 48h window starts before
	// now - 24h, so the read cannot prove the first 24 hours.
	_, out, err := app.toolSearchLogs(context.Background(), nil, searchLogsIn{ServiceID: "logs", Duration: "48h"})
	if err != nil {
		t.Fatal(err)
	}
	logs := out.(SearchLogsOut)
	source := logs.Source
	if source.Complete {
		t.Fatalf("source %+v, want complete=false for a window before the retention", source)
	}
	if !source.RetentionLimited {
		t.Fatalf("source %+v, want retention_limited", source)
	}
	if source.Reason != "retention_limited" {
		t.Fatalf("reason=%q, want retention_limited", source.Reason)
	}
	if !source.CoverageUnknown {
		t.Fatalf("source %+v, want coverage_unknown", source)
	}
	if source.CoverageReason != evidence.CoverageReasonRetentionLimited {
		t.Fatalf("coverage_reason=%q, want %q", source.CoverageReason, evidence.CoverageReasonRetentionLimited)
	}
	if source.CoveredStart != nil || source.CoveredEnd != nil {
		t.Fatalf("source %+v, want no covered interval", source)
	}
}

// A requested end in the future cannot become a proven coverage end. The
// proven end clamps to the read time, so covered_end never exceeds
// retrieved_at of the returned records.
func TestSearchLogsFutureEndClampsCoveredEnd(t *testing.T) {
	now := time.Now().UTC()
	lines := [][2]string{
		{strconv.FormatInt(now.Add(-30*time.Minute).UnixNano(), 10), "line one"},
		{strconv.FormatInt(now.Add(-10*time.Minute).UnixNano(), 10), "line two"},
	}
	app := lokiCoverageApp(t, lines)
	futureEnd := now.Add(10 * time.Minute).Format(time.RFC3339)
	_, out, err := app.toolSearchLogs(context.Background(), nil, searchLogsIn{
		ServiceID: "logs",
		Start:     now.Add(-30 * time.Minute).Format(time.RFC3339),
		End:       futureEnd,
	})
	if err != nil {
		t.Fatal(err)
	}
	logs := out.(SearchLogsOut)
	source := logs.Source
	if source.CoveredEnd == nil {
		t.Fatalf("source %+v, want a covered_end clamped to the read time", source)
	}
	for _, item := range logs.Items {
		if source.CoveredEnd.After(item.RetrievedAt) {
			t.Fatalf("covered_end=%v is after retrieved_at=%v of item %s", source.CoveredEnd, item.RetrievedAt, item.ID)
		}
	}
}

// gatusEmptyApp gives an app with one gatus binding whose endpoint answers
// with an empty results list. The adapter returns a placeholder item that
// states the absence of records, not an observed instant.
func gatusEmptyApp(t *testing.T) *App {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/endpoints/statuses" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, []map[string]any{{
			"name": "empty endpoint", "group": "app", "key": "app",
			"results": []map[string]any{},
		}})
	}))
	t.Cleanup(server.Close)
	raw := `version: 1
limits:
  default_window: 1h
  max_incident_window: 72h
  max_evidence_items: 20
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  gatus:
    kind: gatus
    base_url: ` + server.URL + `
services:
  - id: app
    display_name: App
    sources:
      gatus:
        source: gatus
        endpoint_key: app
`
	return appFromConfig(t, raw)
}

// A gatus endpoint with an empty results list returns a placeholder item. The
// placeholder states the absence of records, so the outcome reports unknown
// coverage with empty_result and proves no interval, in service_status and in
// incident_context.
func TestGatusEmptyResultReportsUnknownCoverage(t *testing.T) {
	app := gatusEmptyApp(t)

	_, statusOut, err := app.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "app"})
	if err != nil {
		t.Fatal(err)
	}
	status := statusOut.(ServiceStatusOut)
	var statusSource evidence.SourceOutcome
	for _, candidate := range status.Sources {
		if candidate.Kind == "gatus" {
			statusSource = candidate
		}
	}
	if statusSource.Kind != "gatus" {
		t.Fatalf("no gatus outcome in %+v", status.Sources)
	}
	if statusSource.Reason != "empty_result" {
		t.Fatalf("service_status reason=%q, want empty_result", statusSource.Reason)
	}
	if !statusSource.CoverageUnknown || statusSource.CoverageReason != evidence.CoverageReasonEmptyResult {
		t.Fatalf("service_status coverage %+v, want unknown empty_result", statusSource)
	}
	if statusSource.CoveredStart != nil || statusSource.CoveredEnd != nil {
		t.Fatalf("service_status coverage %+v, want no covered interval", statusSource)
	}

	_, incidentOut, err := app.toolIncidentContext(context.Background(), nil, incidentIn{ServiceID: "app"})
	if err != nil {
		t.Fatal(err)
	}
	incident := incidentOut.(IncidentContextOut)
	var incidentSource evidence.SourceOutcome
	for _, candidate := range incident.Sources {
		if candidate.Kind == "gatus" {
			incidentSource = candidate
		}
	}
	if incidentSource.Kind != "gatus" {
		t.Fatalf("no gatus outcome in %+v", incident.Sources)
	}
	// The windowed gatus read keeps a bounded result count, so it reports
	// retention_limited, not empty_result. Both states prove no interval.
	if !incidentSource.CoverageUnknown {
		t.Fatalf("incident_context coverage %+v, want unknown coverage", incidentSource)
	}
	if incidentSource.CoveredStart != nil || incidentSource.CoveredEnd != nil {
		t.Fatalf("incident_context coverage %+v, want no covered interval", incidentSource)
	}
}

// lokiCachedApp gives an app with one loki binding and a source cache. The
// server counts its requests, so a test can tell a cache hit from a miss.
func lokiCachedApp(t *testing.T, lines [][2]string) (*App, *atomic.Int32) {
	t.Helper()
	return lokiCachedRetentionApp(t, lines, "24h", nil)
}

// lokiCachedRetentionApp gives an app with one loki binding that states the
// given retention, and a source cache. The server counts its requests, so a
// test can tell a cache hit from a miss. The now clock supplies the collection
// times of the source client. A nil clock keeps the wall clock.
func lokiCachedRetentionApp(t *testing.T, lines [][2]string, retention string, now func() time.Time) (*App, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/loki/api/v1/query_range" {
			http.NotFound(w, r)
			return
		}
		requests.Add(1)
		values := make([][]string, 0, len(lines))
		for _, line := range lines {
			values = append(values, []string{line[0], line[1]})
		}
		writeJSON(w, map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "streams",
				"result": []map[string]any{{
					"stream": map[string]string{"container": "app"},
					"values": values,
				}},
			},
		})
	}))
	t.Cleanup(server.Close)
	raw := `version: 1
limits:
  default_window: 1h
  max_incident_window: 72h
  max_evidence_items: 20
  max_log_lines: 200
  per_source_timeout: 30s
  total_timeout: 60s
  source_cache_ttl: 60s
sources:
  loki:
    kind: loki
    base_url: ` + server.URL + `
services:
  - id: logs
    display_name: Logs
    sources:
      loki:
        source: loki
        selector: '{container="app"}'
        retention: ` + retention + `
`
	return appFromConfigWithClock(t, raw, now), &requests
}

// A source cache hit keeps observed_at and moves retrieved_at to the cache
// read time. The proven covered_end can move forward to that read, by up to
// the cache TTL. The cache never clears coverage_unknown.
func TestSearchLogsCacheHitCoverage(t *testing.T) {
	now := time.Now().UTC()
	lines := [][2]string{
		{strconv.FormatInt(now.Add(-30*time.Minute).UnixNano(), 10), "line one"},
		{strconv.FormatInt(now.Add(-10*time.Minute).UnixNano(), 10), "line two"},
	}
	app, requests := lokiCachedApp(t, lines)
	// Use explicit start and end, so both calls share one cache key. A
	// duration would compute the window from the current time on each call.
	args := searchLogsIn{
		ServiceID: "logs",
		Start:     now.Add(-40 * time.Minute).Format(time.RFC3339),
		End:       now.Add(10 * time.Minute).Format(time.RFC3339),
	}

	_, firstOut, err := app.toolSearchLogs(context.Background(), nil, args)
	if err != nil {
		t.Fatal(err)
	}
	first := firstOut.(SearchLogsOut)
	if first.Source.CacheState != "miss" {
		t.Fatalf("first call cache_state=%q, want miss", first.Source.CacheState)
	}

	_, secondOut, err := app.toolSearchLogs(context.Background(), nil, args)
	if err != nil {
		t.Fatal(err)
	}
	second := secondOut.(SearchLogsOut)
	if second.Source.CacheState != "hit" {
		t.Fatalf("second call cache_state=%q, want hit", second.Source.CacheState)
	}
	if requests.Load() != 1 {
		t.Fatalf("upstream requests=%d, want 1 (the second call is a cache hit)", requests.Load())
	}

	// observed_at keeps the source time across the cache hit.
	for index, item := range second.Items {
		if !item.ObservedAt.Equal(first.Items[index].ObservedAt) {
			t.Fatalf("item %d observed_at moved from %s to %s on a cache hit",
				index, first.Items[index].ObservedAt, item.ObservedAt)
		}
	}

	// retrieved_at moves to the cache read time, so covered_end can extend.
	if second.Source.CoveredEnd == nil || first.Source.CoveredEnd == nil {
		t.Fatalf("covered_end missing: first=%+v second=%+v", first.Source, second.Source)
	}
	if second.Source.CoveredEnd.Before(*first.Source.CoveredEnd) {
		t.Fatalf("covered_end moved backwards: %s -> %s",
			first.Source.CoveredEnd, second.Source.CoveredEnd)
	}
	for _, item := range second.Items {
		if second.Source.CoveredEnd.After(item.RetrievedAt) {
			t.Fatalf("covered_end=%s is after retrieved_at=%s of item %s",
				second.Source.CoveredEnd, item.RetrievedAt, item.ID)
		}
	}
}

// A source cache hit keeps the retention verdict of the original collection.
// The verdict is evaluated at the collection time of the read, not at the wall
// clock of each call, so two identical calls agree across the retention
// boundary. The test advances its own clock instead of sleeping. The clock
// starts in the past, so a verdict that read the wall clock would already
// report retention_limited on the first call.
func TestSearchLogsCacheHitKeepsRetentionVerdict(t *testing.T) {
	clock := &fakeClock{now: time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Second)}
	start := clock.Now()
	// The lines lie inside the requested window, stamped from the test clock.
	lines := [][2]string{
		{strconv.FormatInt(start.Add(-2*time.Minute).UnixNano(), 10), "line one"},
	}
	app, requests := lokiCachedRetentionApp(t, lines, "1h", clock.Now)
	// The window starts 10s inside the stated retention at the first call, so
	// the first collection proves it. The second call runs after the test
	// clock crosses the boundary and is a cache hit of the same read.
	args := searchLogsIn{
		ServiceID: "logs",
		Start:     start.Add(-time.Hour + 10*time.Second).Format(time.RFC3339),
		End:       start.Format(time.RFC3339),
	}

	_, firstOut, err := app.toolSearchLogs(context.Background(), nil, args)
	if err != nil {
		t.Fatal(err)
	}
	first := firstOut.(SearchLogsOut).Source
	if first.CacheState != "miss" {
		t.Fatalf("first call cache_state=%q, want miss", first.CacheState)
	}
	if !first.Complete || first.CoverageUnknown {
		t.Fatalf("first call %+v, want a complete read with proven coverage", first)
	}

	clock.Advance(12 * time.Second)

	_, secondOut, err := app.toolSearchLogs(context.Background(), nil, args)
	if err != nil {
		t.Fatal(err)
	}
	second := secondOut.(SearchLogsOut).Source
	if second.CacheState != "hit" {
		t.Fatalf("second call cache_state=%q, want hit", second.CacheState)
	}
	if requests.Load() != 1 {
		t.Fatalf("upstream requests=%d, want 1 (the second call is a cache hit)", requests.Load())
	}
	// Both calls describe the same collected read, so the coverage facts agree.
	if first.Complete != second.Complete || first.Reason != second.Reason ||
		first.RetentionLimited != second.RetentionLimited ||
		first.CoverageUnknown != second.CoverageUnknown || first.CoverageReason != second.CoverageReason {
		t.Fatalf("the cache hit changed the coverage facts: first=%+v second=%+v", first, second)
	}
}

// proxmoxBackupCronsApp gives an app with one proxmox_backup binding. The
// server answers the tasks route with one failed task. The binding states a
// short task window, so a wider failed_crons call clamps it.
func proxmoxBackupCronsApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("PBS_COVERAGE_SECRET", "fixture-secret")
	base := time.Now().UTC().Truncate(time.Second).Add(-5 * time.Minute)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api2/json/nodes/node-a/tasks" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{"data": []map[string]any{{
			"upid":        "UPID:node-a:fixture:000000000001:backup:store-a:101:reader@pbs!audit:",
			"node":        "node-a",
			"starttime":   base.Unix(),
			"endtime":     base.Add(time.Minute).Unix(),
			"worker_type": "backup",
			"worker_id":   "store-a:vm/101",
			"user":        "reader@pbs!audit",
			"status":      "backup failed",
		}}})
	}))
	t.Cleanup(server.Close)
	raw := `version: 1
limits:
  default_window: 1h
  max_incident_window: 72h
  max_cron_window: 72h
  max_evidence_items: 20
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  pbs:
    kind: proxmox_backup
    base_url: ` + server.URL + `/api2/json
    auth:
      scheme: pbs_api_token
      token_id: reader@pbs!audit
      secret_env: PBS_COVERAGE_SECRET
services:
  - id: backups
    display_name: Backups
    sources:
      proxmox_backup:
        source: pbs
        datastore: store-a
        node: node-a
        task_limit: 100
        task_window: 1h
`
	return appFromConfig(t, raw)
}

// failed_crons annotates the outcomes of its windowed reads. A proxmox_backup
// binding with a task window shorter than the requested window clamps the
// read, so the outcome reports unknown coverage with truncated.
func TestFailedCronsClampedTaskWindowCoverage(t *testing.T) {
	app := proxmoxBackupCronsApp(t)
	// The binding states a 1h task window. A 2h call clamps it.
	_, out, err := app.toolFailedCrons(context.Background(), nil, failedCronsIn{
		Start: time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339),
		End:   time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	crons := out.(FailedCronsOut)
	var source evidence.SourceOutcome
	for _, candidate := range crons.Sources {
		if candidate.Kind == "proxmox_backup" && candidate.Status == "ok" {
			source = candidate
		}
	}
	if source.Kind != "proxmox_backup" {
		t.Fatalf("no proxmox_backup outcome in %+v", crons.Sources)
	}
	if !source.Truncated {
		t.Fatalf("proxmox_backup outcome %+v, want truncated after the clamp", source)
	}
	if !source.CoverageUnknown || source.CoverageReason != evidence.CoverageReasonTruncated {
		t.Fatalf("proxmox_backup coverage %+v, want unknown truncated", source)
	}
	if source.CoveredStart != nil || source.CoveredEnd != nil {
		t.Fatalf("proxmox_backup coverage %+v, want no covered interval", source)
	}
}

// prometheusCachedRetentionApp gives an app with one prometheus binding that
// states the given retention, and a source cache. The server counts its
// requests, so a test can tell a cache hit from a miss. The now clock supplies
// the collection times of the source client and the stamp of the sample. A nil
// clock keeps the wall clock.
func prometheusCachedRetentionApp(t *testing.T, retention string, now func() time.Time) (*App, *atomic.Int32) {
	t.Helper()
	stampBase := time.Now().UTC()
	if now != nil {
		stampBase = now()
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query_range" {
			http.NotFound(w, r)
			return
		}
		requests.Add(1)
		writeJSON(w, map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "matrix",
				"result": []map[string]any{{
					"metric": map[string]string{"__name__": "up", "job": "api"},
					"values": [][]any{{float64(stampBase.Add(-30 * time.Minute).Unix()), "1"}},
				}},
			},
		})
	}))
	t.Cleanup(server.Close)
	raw := `version: 1
limits:
  default_window: 1h
  max_incident_window: 72h
  max_evidence_items: 20
  per_source_timeout: 30s
  total_timeout: 60s
  source_cache_ttl: 60s
sources:
  prom:
    kind: prometheus
    base_url: ` + server.URL + `
services:
  - id: app
    display_name: App
    sources:
      prometheus:
        source: prom
        retention: ` + retention + `
        step: 60s
        metrics: [up]
        labels: [job]
        queries:
          - name: up
            query: up{job="api"}
`
	return appFromConfigWithClock(t, raw, now), &requests
}

// A source cache hit keeps the retention verdict of the original collection
// for a Prometheus window read. The verdict is evaluated at the collection
// time of the read, not at the wall clock of each call, so two identical
// calls agree across the retention boundary. The test advances its own clock
// instead of sleeping. The clock starts in the past, so a verdict that read
// the wall clock would already report retention_limited on the first call.
func TestIncidentContextPrometheusCacheHitKeepsRetentionVerdict(t *testing.T) {
	clock := &fakeClock{now: time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Second)}
	start := clock.Now()
	app, requests := prometheusCachedRetentionApp(t, "1h", clock.Now)
	// The window starts 10s inside the stated retention at the first call, so
	// the first collection proves it. The second call runs after the test
	// clock crosses the boundary and is a cache hit of the same read.
	args := incidentIn{
		ServiceID: "app",
		Start:     start.Add(-time.Hour + 10*time.Second).Format(time.RFC3339),
		End:       start.Format(time.RFC3339),
	}

	_, firstOut, err := app.toolIncidentContext(context.Background(), nil, args)
	if err != nil {
		t.Fatal(err)
	}
	first := prometheusOutcomeOf(t, firstOut.(IncidentContextOut))
	if first.CacheState != "miss" {
		t.Fatalf("first call cache_state=%q, want miss", first.CacheState)
	}
	if !first.Complete || first.CoverageUnknown {
		t.Fatalf("first call %+v, want a complete read with proven coverage", first)
	}

	clock.Advance(12 * time.Second)

	_, secondOut, err := app.toolIncidentContext(context.Background(), nil, args)
	if err != nil {
		t.Fatal(err)
	}
	second := prometheusOutcomeOf(t, secondOut.(IncidentContextOut))
	if second.CacheState != "hit" {
		t.Fatalf("second call cache_state=%q, want hit", second.CacheState)
	}
	if requests.Load() != 1 {
		t.Fatalf("upstream requests=%d, want 1 (the second call is a cache hit)", requests.Load())
	}
	// Both calls describe the same collected read, so the coverage facts agree.
	if first.Complete != second.Complete || first.Reason != second.Reason ||
		first.RetentionLimited != second.RetentionLimited ||
		first.CoverageUnknown != second.CoverageUnknown || first.CoverageReason != second.CoverageReason {
		t.Fatalf("the cache hit changed the coverage facts: first=%+v second=%+v", first, second)
	}
}

// prometheusWindowApp gives an app with one prometheus binding that states the
// given retention. The server answers the range query route with one matrix
// sample stamped at the given time.
func prometheusWindowApp(t *testing.T, retention string, sampleAt time.Time) *App {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/query_range" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "matrix",
				"result": []map[string]any{{
					"metric": map[string]string{"__name__": "up", "job": "api"},
					"values": [][]any{{float64(sampleAt.Unix()), "1"}},
				}},
			},
		})
	}))
	t.Cleanup(server.Close)
	raw := `version: 1
limits:
  default_window: 1h
  max_incident_window: 72h
  max_evidence_items: 20
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  prom:
    kind: prometheus
    base_url: ` + server.URL + `
services:
  - id: app
    display_name: App
    sources:
      prometheus:
        source: prom
        retention: ` + retention + `
        step: 60s
        metrics: [up]
        labels: [job]
        queries:
          - name: up
            query: up{job="api"}
`
	return appFromConfig(t, raw)
}

// A Prometheus window that starts before the stated retention cannot prove an
// interval. The server answers such a window with a matrix and no error, so
// the collector states the verdict at the collection time of the read. The
// read reports retention_limited and claims no interval, even when a sample
// lies inside the window.
func TestIncidentContextPrometheusWindowBeforeRetentionReportsUnknownCoverage(t *testing.T) {
	now := time.Now().UTC()
	// The binding states retention: 1h. The window starts two hours before the
	// read and ends 90 minutes before it, so the collection time minus the
	// window start exceeds the retention. The sample lies inside the window.
	app := prometheusWindowApp(t, "1h", now.Add(-100*time.Minute))
	_, out, err := app.toolIncidentContext(context.Background(), nil, incidentIn{
		ServiceID: "app",
		Start:     now.Add(-2 * time.Hour).Format(time.RFC3339),
		End:       now.Add(-90 * time.Minute).Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	source := prometheusOutcomeOf(t, out.(IncidentContextOut))
	if source.Complete {
		t.Fatalf("source %+v, want complete=false for a window before the retention", source)
	}
	if !source.RetentionLimited {
		t.Fatalf("source %+v, want retention_limited", source)
	}
	if source.Reason != "retention_limited" {
		t.Fatalf("reason=%q, want retention_limited", source.Reason)
	}
	if !source.CoverageUnknown {
		t.Fatalf("source %+v, want coverage_unknown", source)
	}
	if source.CoverageReason != evidence.CoverageReasonRetentionLimited {
		t.Fatalf("coverage_reason=%q, want %q", source.CoverageReason, evidence.CoverageReasonRetentionLimited)
	}
	if source.CoveredStart != nil || source.CoveredEnd != nil {
		t.Fatalf("source %+v, want no covered interval", source)
	}
}

// kubernetesNoEventRetentionApp gives an app with one kubernetes binding that
// states no event retention. The server answers the events route of the one
// namespace with an empty list.
func kubernetesNoEventRetentionApp(t *testing.T) *App {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/namespaces/media/events" {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]any{
			"kind": "EventList", "apiVersion": "v1",
			"metadata": map[string]any{}, "items": []map[string]any{},
		})
	}))
	t.Cleanup(server.Close)
	raw := `version: 1
limits:
  default_window: 1h
  max_incident_window: 72h
  max_evidence_items: 20
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  kube:
    kind: kubernetes
    base_url: ` + server.URL + `
services:
  - id: app
    display_name: App
    sources:
      kubernetes:
        source: kube
        namespaces: [media]
`
	return appFromConfig(t, raw)
}

// A Kubernetes window that starts before the event retention cannot prove an
// interval. A binding without event_retention falls back to the adapter
// default of one hour, and the collector states the verdict at the collection
// time of the read. The read reports retention_limited and claims no interval.
func TestIncidentContextKubernetesWindowWithoutEventRetentionReportsUnknownCoverage(t *testing.T) {
	now := time.Now().UTC()
	// The binding states no event retention, so the one-hour default applies.
	// The window starts two hours before the read, before that default bound.
	app := kubernetesNoEventRetentionApp(t)
	_, out, err := app.toolIncidentContext(context.Background(), nil, incidentIn{
		ServiceID: "app",
		Start:     now.Add(-2 * time.Hour).Format(time.RFC3339),
		End:       now.Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	bundle := out.(IncidentContextOut)
	var source evidence.SourceOutcome
	for _, candidate := range bundle.Sources {
		if candidate.Kind == "kubernetes" {
			source = candidate
		}
	}
	if source.Kind != "kubernetes" {
		t.Fatalf("no kubernetes outcome in %+v", bundle.Sources)
	}
	if source.Complete {
		t.Fatalf("source %+v, want complete=false for a window before the retention", source)
	}
	if !source.RetentionLimited {
		t.Fatalf("source %+v, want retention_limited", source)
	}
	if source.Reason != "retention_limited" {
		t.Fatalf("reason=%q, want retention_limited", source.Reason)
	}
	if !source.CoverageUnknown {
		t.Fatalf("source %+v, want coverage_unknown", source)
	}
	if source.CoverageReason != evidence.CoverageReasonRetentionLimited {
		t.Fatalf("coverage_reason=%q, want %q", source.CoverageReason, evidence.CoverageReasonRetentionLimited)
	}
	if source.CoveredStart != nil || source.CoveredEnd != nil {
		t.Fatalf("source %+v, want no covered interval", source)
	}
}

// prometheusOutcomeOf gives the prometheus source outcome of one
// incident_context response.
func prometheusOutcomeOf(t *testing.T, bundle IncidentContextOut) evidence.SourceOutcome {
	t.Helper()
	for _, source := range bundle.Sources {
		if source.Kind == "prometheus" {
			return source
		}
	}
	t.Fatalf("no prometheus outcome in %+v", bundle.Sources)
	return evidence.SourceOutcome{}
}

// The aggregate factual summary counts a source with unknown coverage as
// incomplete, so an empty result never looks healthy in the summary text.
func TestFactualSummaryCountsUnknownCoverageAsIncomplete(t *testing.T) {
	// An empty Loki result: the read completes, but no record proves an
	// interval, so the outcome reports unknown coverage with empty_result.
	app := lokiCoverageApp(t, nil)
	_, out, err := app.toolIncidentContext(context.Background(), nil, incidentIn{ServiceID: "logs"})
	if err != nil {
		t.Fatal(err)
	}
	bundle := out.(IncidentContextOut)
	var source evidence.SourceOutcome
	for _, candidate := range bundle.Sources {
		if candidate.Kind == "loki" {
			source = candidate
		}
	}
	if source.Kind != "loki" {
		t.Fatalf("no loki outcome in %+v", bundle.Sources)
	}
	if !source.CoverageUnknown || source.CoverageReason != evidence.CoverageReasonEmptyResult {
		t.Fatalf("loki coverage %+v, want unknown empty_result", source)
	}
	// The summary must count this source as incomplete, not as fully covered.
	if !strings.Contains(bundle.FactualSummary, "Sources with incomplete coverage=1") {
		t.Fatalf("factual_summary=%q, want incomplete coverage=1", bundle.FactualSummary)
	}
}
