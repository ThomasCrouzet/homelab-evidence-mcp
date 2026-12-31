package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// scrutinySummaryWithDates reads the documented summary replay fixture and sets
// the collector date of the named records. The date comes from the test clock,
// so the read never depends on the current date.
func scrutinySummaryWithDates(t *testing.T, dates map[string]time.Time) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "adapters", "upstream", "testdata", "scrutiny", "summary-states-v0.11.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	data, ok := body["data"].(map[string]any)
	if !ok {
		t.Fatalf("the fixture has no data object: %s", raw)
	}
	summary, ok := data["summary"].(map[string]any)
	if !ok {
		t.Fatalf("the fixture has no summary map: %s", raw)
	}
	for uuid, when := range dates {
		record, ok := summary[uuid].(map[string]any)
		if !ok {
			t.Fatalf("the fixture has no record %s", uuid)
		}
		smart, ok := record["smart"].(map[string]any)
		if !ok {
			smart = map[string]any{}
			record["smart"] = smart
		}
		smart["collector_date"] = when.UTC().Format(time.RFC3339)
	}
	out, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// scrutinyFixture serves the summary and health routes of one Scrutiny server.
// It counts every request and refuses a route that the real server does not
// have.
type scrutinyFixture struct {
	server *httptest.Server
	mu     sync.Mutex
	uris   []string
}

func newScrutinyFixture(t *testing.T, summary, health []byte) *scrutinyFixture {
	t.Helper()
	f := &scrutinyFixture{}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.uris = append(f.uris, r.Method+" "+r.URL.RequestURI())
		f.mu.Unlock()
		if r.Method != http.MethodGet || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/api/summary":
			_, _ = w.Write(summary)
		case "/api/health":
			_, _ = w.Write(health)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

// calls gives the number of the upstream requests so far.
func (f *scrutinyFixture) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.uris)
}

// requests gives the request lines of the whole test run.
func (f *scrutinyFixture) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.uris...)
}

// scrutinyOutcome gives the source outcome of the scrutiny binding in one
// response.
func scrutinyOutcome(t *testing.T, raw []byte) evidence.SourceOutcome {
	t.Helper()
	var out scopeResponse
	executableE2EDecode(t, raw, &out)
	for _, source := range out.Sources {
		if source.Kind == "scrutiny" {
			return source
		}
	}
	t.Fatalf("the response has no scrutiny source outcome: %s", raw)
	return evidence.SourceOutcome{}
}

// scrutinyDisks gives the disk items of one response, by binding label.
func scrutinyDisks(t *testing.T, raw []byte) map[string]evidence.Item {
	t.Helper()
	var out scopeResponse
	executableE2EDecode(t, raw, &out)
	got := make(map[string]evidence.Item, len(out.Items))
	for _, item := range out.Items {
		if item.Source != "scrutiny" {
			t.Fatalf("unexpected item source %q: %s", item.Source, raw)
		}
		label, _ := item.Attributes["disk"].(string)
		got[label] = item
	}
	return got
}

// scrutinyWindow gives the requested window of one response.
func scrutinyWindow(t *testing.T, raw []byte) (time.Time, time.Time) {
	t.Helper()
	var out struct {
		Start time.Time `json:"requested_start"`
		End   time.Time `json:"requested_end"`
	}
	executableE2EDecode(t, raw, &out)
	return out.Start, out.End
}

// scrutinyState gives the state word of one disk item.
func scrutinyState(t *testing.T, item evidence.Item) string {
	t.Helper()
	state, _ := item.Attributes["state"].(string)
	return state
}

// TestStdioScrutinyIncidentContext proves the incident_context read of the
// Scrutiny kind. Scrutiny collects once a day by default, so the usual read is
// a default window of one hour. Such a window contains the current time and
// gives every configured disk, with the collector date as observed_at. A window
// that ends in the past holds only the samples inside it and reports
// unsupported_history. A window that starts after the current time gives no
// item. A host and a dependency group include the disks.
func TestStdioScrutinyIncidentContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	now := time.Now().UTC().Truncate(time.Second)
	const (
		freshDisk   = "00000000-0000-4000-8000-000000000101"
		failedDisk  = "00000000-0000-4000-8000-000000000102"
		staleDisk   = "00000000-0000-4000-8000-000000000106"
		undatedDisk = "00000000-0000-4000-8000-000000000107"
	)
	freshAt := now.Add(-2 * time.Hour)
	failedAt := now.Add(-3 * time.Hour)
	staleAt := now.Add(-30 * time.Hour)
	// The fixture record 107 has no smart block, so it carries no collector
	// date and its observed_at is the read time.
	summary := scrutinySummaryWithDates(t, map[string]time.Time{
		freshDisk:  freshAt,
		failedDisk: failedAt,
		staleDisk:  staleAt,
	})
	health, err := os.ReadFile(filepath.Join("..", "adapters", "upstream", "testdata", "scrutiny", "health-ok-v0.11.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	fixture := newScrutinyFixture(t, summary, health)

	configPath := writeScopeConfig(t, `version: 1
limits:
  default_window: 1h
  max_incident_window: 72h
  max_evidence_items: 20
  per_source_timeout: 30s
  total_timeout: 60s
  max_scope_members: 4
sources:
  scr:
    kind: "scrutiny"
    base_url: `+fixture.server.URL+`
services:
  - id: nas
    display_name: NAS
    sources:
      scrutiny:
        source: scr
        stale_after: 24h
        disks:
          - scrutiny_uuid: "`+freshDisk+`"
            label: "pool-healthy"
          - scrutiny_uuid: "`+failedDisk+`"
            label: "pool-failed"
          - scrutiny_uuid: "`+staleDisk+`"
            label: "pool-stale"
          - scrutiny_uuid: "`+undatedDisk+`"
            label: "pool-undated"
hosts:
  - id: host-nas
    display_name: NAS host
    members: [nas]
dependency_groups:
  - id: storage-stack
    display_name: Storage stack
    dependency: nas
    members: [nas]
`)
	session := startScopeSession(t, ctx, stdioTestBinary(t, ctx), configPath)

	// checkDisks states the four disks of a window that contains the current
	// time, and proves that a disk with a sample before the window start stays
	// in the result.
	checkDisks := func(t *testing.T, raw []byte) {
		t.Helper()
		got := scrutinyDisks(t, raw)
		if len(got) != 4 {
			t.Fatalf("disk items=%d, want 4: %s", len(got), raw)
		}
		failed, ok := got["pool-failed"]
		if !ok || scrutinyState(t, failed) != "failed" || failed.Severity != evidence.SeverityError {
			t.Fatalf("the failed disk is missing or wrong: %s", raw)
		}
		stale, ok := got["pool-stale"]
		if !ok || scrutinyState(t, stale) != "stale" || stale.Severity != evidence.SeverityWarning {
			t.Fatalf("the stale disk is missing or wrong: %s", raw)
		}
		if stale.Attributes["collector_stale"] != true {
			t.Fatalf("the stale sample lost its marker: %s", raw)
		}
		if !stale.ObservedAt.Equal(staleAt) {
			t.Fatalf("observed_at=%s, want the collector date %s: %s", stale.ObservedAt, staleAt, raw)
		}
		start, end := scrutinyWindow(t, raw)
		if !stale.ObservedAt.Before(start) || !stale.ObservedAt.Before(end) {
			t.Fatalf("the sample must stay before the window start %s: %s", start, raw)
		}
		if end.Before(now) {
			t.Fatalf("the window must contain the current time: %s", raw)
		}
		if healthy, ok := got["pool-healthy"]; !ok || scrutinyState(t, healthy) != "healthy" {
			t.Fatalf("the healthy disk is missing or wrong: %s", raw)
		}
		if undated, ok := got["pool-undated"]; !ok || scrutinyState(t, undated) != "unknown" {
			t.Fatalf("the disk without a collector date is missing or wrong: %s", raw)
		}
		if outcome := scrutinyOutcome(t, raw); outcome.Status != "ok" || outcome.Reason != "" || !outcome.Complete || outcome.ItemCount != 4 {
			t.Fatalf("source outcome %+v: %s", outcome, raw)
		}
		var out scopeResponse
		executableE2EDecode(t, raw, &out)
		if !strings.Contains(out.FactualSummary, "4 returned evidence item(s)") &&
			!strings.Contains(out.FactualSummary, "4 evidence item(s)") {
			t.Fatalf("the summary hides the disk items: %s", raw)
		}
	}

	t.Run("default window shows every disk", func(t *testing.T) {
		before := fixture.calls()
		raw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{"service_id": "nas"})
		checkDisks(t, raw)
		if got := fixture.calls() - before; got != 2 {
			t.Fatalf("one incident read sends %d requests, want 2: %v", got, fixture.requests())
		}
	})

	t.Run("past window holds only the samples inside it", func(t *testing.T) {
		before := fixture.calls()
		raw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
			"service_id": "nas",
			"start":      now.Add(-48 * time.Hour).Format(time.RFC3339),
			"end":        now.Add(-24 * time.Hour).Format(time.RFC3339),
		})
		got := scrutinyDisks(t, raw)
		if len(got) != 1 {
			t.Fatalf("disk items=%d, want 1: %s", len(got), raw)
		}
		stale, ok := got["pool-stale"]
		if !ok || scrutinyState(t, stale) != "stale" || !stale.ObservedAt.Equal(staleAt) {
			t.Fatalf("the sample inside the past window is missing or wrong: %s", raw)
		}
		if outcome := scrutinyOutcome(t, raw); outcome.Reason != "unsupported_history" || outcome.Complete || outcome.ItemCount != 1 {
			t.Fatalf("source outcome %+v: %s", outcome, raw)
		}
		if got := fixture.calls() - before; got != 2 {
			t.Fatalf("a past window sends %d requests, want 2: %v", got, fixture.requests())
		}
	})

	t.Run("past window omits a sample from before its start", func(t *testing.T) {
		raw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
			"service_id": "nas",
			"start":      now.Add(-24 * time.Hour).Format(time.RFC3339),
			"end":        now.Add(-150 * time.Minute).Format(time.RFC3339),
		})
		got := scrutinyDisks(t, raw)
		failed, ok := got["pool-failed"]
		if len(got) != 1 || !ok || !failed.ObservedAt.Equal(failedAt) {
			t.Fatalf("the past window must hold the failed disk only: %s", raw)
		}
		if outcome := scrutinyOutcome(t, raw); outcome.Reason != "unsupported_history" || outcome.Complete || outcome.ItemCount != 1 {
			t.Fatalf("source outcome %+v: %s", outcome, raw)
		}
	})

	t.Run("future window gives no item", func(t *testing.T) {
		before := fixture.calls()
		raw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
			"service_id": "nas",
			"start":      now.Add(10 * time.Second).Format(time.RFC3339),
			"end":        now.Add(time.Hour).Format(time.RFC3339),
		})
		if got := scrutinyDisks(t, raw); len(got) != 0 {
			t.Fatalf("a window that starts in the future gives %d items: %s", len(got), raw)
		}
		if outcome := scrutinyOutcome(t, raw); outcome.Reason != "unsupported_history" || outcome.Complete {
			t.Fatalf("source outcome %+v: %s", outcome, raw)
		}
		if got := fixture.calls() - before; got != 0 {
			t.Fatalf("a future window sends %d requests: %v", got, fixture.requests())
		}
	})

	t.Run("host scope includes the disk evidence", func(t *testing.T) {
		raw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{"host_id": "host-nas"})
		var out scopeResponse
		executableE2EDecode(t, raw, &out)
		if out.Scope == nil || out.Scope.Kind != "host" || out.Scope.ID != "host-nas" {
			t.Fatalf("host scope is missing: %s", raw)
		}
		checkDisks(t, raw)
	})

	t.Run("dependency group includes the disk evidence", func(t *testing.T) {
		raw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{"group_id": "storage-stack"})
		var out scopeResponse
		executableE2EDecode(t, raw, &out)
		if out.Scope == nil || out.Scope.Kind != "dependency_group" || out.Scope.ID != "storage-stack" {
			t.Fatalf("group scope is missing: %s", raw)
		}
		checkDisks(t, raw)
	})

	for _, uri := range fixture.requests() {
		if uri != "GET /api/summary" && uri != "GET /api/health" {
			t.Fatalf("unexpected request: %s", uri)
		}
	}
}
