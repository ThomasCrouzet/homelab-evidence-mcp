package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

// TestStdioScrutinyIncidentContext proves the incident_context read of the
// Scrutiny kind: a current window serves the disk state, a past window reports
// unsupported_history without a request, a stale sample stays stale, and a host
// and a dependency group include the disk evidence.
func TestStdioScrutinyIncidentContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	now := time.Now().UTC().Truncate(time.Second)
	const (
		freshDisk  = "00000000-0000-4000-8000-000000000101"
		failedDisk = "00000000-0000-4000-8000-000000000102"
		staleDisk  = "00000000-0000-4000-8000-000000000106"
	)
	summary := scrutinySummaryWithDates(t, map[string]time.Time{
		freshDisk:  now.Add(-time.Hour),
		failedDisk: now.Add(-2 * time.Hour),
		staleDisk:  now.Add(-30 * time.Hour),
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
  per_source_timeout: 3s
  total_timeout: 10s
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

	current := map[string]any{
		"start": now.Add(-48 * time.Hour).Format(time.RFC3339),
		"end":   now.Add(5 * time.Minute).Format(time.RFC3339),
	}
	// states gives the disk state words that the read reports, by source id.
	states := func(t *testing.T, raw []byte) map[string]map[string]any {
		t.Helper()
		var out scopeResponse
		executableE2EDecode(t, raw, &out)
		got := make(map[string]map[string]any, len(out.Items))
		for _, item := range out.Items {
			if item.Source != "scrutiny" {
				t.Fatalf("unexpected item source %q: %s", item.Source, raw)
			}
			got[item.SourceID] = map[string]any{
				"state":    item.Attributes["state"],
				"severity": string(item.Severity),
				"stale":    item.Attributes["collector_stale"],
			}
		}
		return got
	}
	want := map[string]map[string]any{
		"pool-healthy": {"state": "healthy", "severity": "info", "stale": false},
		"pool-failed":  {"state": "failed", "severity": "error", "stale": false},
		"pool-stale":   {"state": "stale", "severity": "warning", "stale": true},
	}
	check := func(t *testing.T, raw []byte) {
		t.Helper()
		got := states(t, raw)
		if len(got) != len(want) {
			t.Fatalf("disk items=%d, want %d: %s", len(got), len(want), raw)
		}
		for id, expect := range want {
			item, ok := got[id]
			if !ok {
				t.Fatalf("no evidence for %s: %s", id, raw)
			}
			for field, value := range expect {
				if value == nil {
					continue
				}
				if item[field] != value {
					t.Fatalf("%s %s=%v, want %v: %s", id, field, item[field], value, raw)
				}
			}
		}
	}

	t.Run("current window serves the failed disk", func(t *testing.T) {
		args := map[string]any{"service_id": "nas"}
		for key, value := range current {
			args[key] = value
		}
		raw := executableE2ECall(t, ctx, session, "incident_context", args)
		check(t, raw)
		if got := scrutinyOutcome(t, raw); got.Status != "ok" || got.Reason != "" || !got.Complete {
			t.Fatalf("source outcome %+v: %s", got, raw)
		}
		if got := fixture.calls(); got != 2 {
			t.Fatalf("one incident read sends %d requests, want 2: %v", got, fixture.requests())
		}
	})

	t.Run("past window sends no request", func(t *testing.T) {
		before := fixture.calls()
		raw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
			"service_id": "nas",
			"start":      now.Add(-72 * time.Hour).Format(time.RFC3339),
			"end":        now.Add(-48 * time.Hour).Format(time.RFC3339),
		})
		var out scopeResponse
		executableE2EDecode(t, raw, &out)
		if len(out.Items) != 0 {
			t.Fatalf("a past window presents the current state: %s", raw)
		}
		if got := scrutinyOutcome(t, raw); got.Reason != "unsupported_history" || got.Complete {
			t.Fatalf("source outcome %+v: %s", got, raw)
		}
		if after := fixture.calls(); after != before {
			t.Fatalf("a past window sends %d requests: %v", after-before, fixture.requests())
		}
	})

	t.Run("host scope includes the disk evidence", func(t *testing.T) {
		args := map[string]any{"host_id": "host-nas"}
		for key, value := range current {
			args[key] = value
		}
		raw := executableE2ECall(t, ctx, session, "incident_context", args)
		var out scopeResponse
		executableE2EDecode(t, raw, &out)
		if out.Scope == nil || out.Scope.Kind != "host" || out.Scope.ID != "host-nas" {
			t.Fatalf("host scope is missing: %s", raw)
		}
		check(t, raw)
	})

	t.Run("dependency group includes the disk evidence", func(t *testing.T) {
		args := map[string]any{"group_id": "storage-stack"}
		for key, value := range current {
			args[key] = value
		}
		raw := executableE2ECall(t, ctx, session, "incident_context", args)
		var out scopeResponse
		executableE2EDecode(t, raw, &out)
		if out.Scope == nil || out.Scope.Kind != "dependency_group" || out.Scope.ID != "storage-stack" {
			t.Fatalf("group scope is missing: %s", raw)
		}
		check(t, raw)
	})

	for _, uri := range fixture.requests() {
		if uri != "GET /api/summary" && uri != "GET /api/health" {
			t.Fatalf("unexpected request: %s", uri)
		}
	}
}
