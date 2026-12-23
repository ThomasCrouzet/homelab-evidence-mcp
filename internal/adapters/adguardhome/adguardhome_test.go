package adguardhome

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

var readTime = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

type testServer struct {
	client *Client
	mu     sync.Mutex
	uris   []string
	method []string
}

func newTestServer(t *testing.T, handler http.HandlerFunc) *testServer {
	t.Helper()
	server := &testServer{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		server.mu.Lock()
		server.uris = append(server.uris, r.URL.RequestURI())
		server.method = append(server.method, r.Method)
		server.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(ts.Close)
	hc := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, Now: func() time.Time { return readTime }})
	if err := hc.RegisterDestination("agh", ts.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	server.client = &Client{
		HTTP:     hc,
		DestName: "agh",
		Redact:   engine,
		Now:      func() time.Time { return readTime },
		MaxItems: 200,
	}
	return server
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "upstream", "testdata", "adguard-home", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func fixtureHandler(t *testing.T) http.HandlerFunc {
	status := fixture(t, "status-v1.0.3.json")
	stats := fixture(t, "stats-v1.0.3.json")
	page1 := fixture(t, "querylog-page1-v1.0.3.json")
	page2 := fixture(t, "querylog-page2-v1.0.3.json")
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case statusPath:
			_, _ = w.Write(status)
		case statsPath:
			_, _ = w.Write(stats)
		case queryLogPath:
			if r.URL.Query().Get("older_than") == "2026-12-20T05:00:00Z" {
				return
			}
			if strings.Contains(r.URL.RequestURI(), "older_than=2026-12-20T08") {
				_, _ = w.Write(page2)
				return
			}
			_, _ = w.Write(page1)
		default:
			http.NotFound(w, r)
		}
	}
}

func encode(t *testing.T, item any) string {
	t.Helper()
	raw, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSnapshotFromFixtures(t *testing.T) {
	server := newTestServer(t, fixtureHandler(t))
	result, err := server.client.Snapshot(context.Background(), "dns", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Partial || result.Truncated || result.Empty || len(result.Items) != 1 {
		t.Fatalf("unexpected result %+v with %d items", result, len(result.Items))
	}
	item := result.Items[0]
	if item.Kind != "resource_state" || item.SourceID != "dns_status" || item.Severity != "info" {
		t.Fatalf("unexpected item %+v", item)
	}
	raw := encode(t, item)
	for _, hidden := range []string{"v1.0.3", "192.0.2.53", "example.invalid", "192.0.2.54", "192.0.2.10"} {
		if strings.Contains(raw, hidden) {
			t.Fatalf("status evidence shows %q: %s", hidden, raw)
		}
	}
	for _, want := range []string{`"running":true`, `"num_dns_queries":42`, `"statistics_bucket_count":3`, `"top_clients_count":1`, `"web_started_at":"2026-09-21T14:13:20Z"`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("status evidence lacks %s: %s", want, raw)
		}
	}
}

func TestSnapshotPausedAndDisabled(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		severity   string
		protection string
	}{
		{"paused", `{"protection_enabled":false,"protection_disabled_duration":900000,"running":true,"dhcp_available":false}`, "warning", "paused"},
		{"disabled", `{"protection_enabled":false,"protection_disabled_duration":0,"running":true,"dhcp_available":false}`, "warning", "disabled"},
		{"not running", `{"protection_enabled":true,"protection_disabled_duration":0,"running":false,"dhcp_available":false}`, "error", "enabled"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case statusPath:
					_, _ = w.Write([]byte(tc.body))
				case statsPath:
					_, _ = w.Write([]byte(`{"time_units":"hours","dns_queries":[1],"blocked_filtering":[0]}`))
				default:
					http.NotFound(w, r)
				}
			})
			result, err := server.client.Snapshot(context.Background(), "dns", Options{})
			if err != nil {
				t.Fatal(err)
			}
			item := result.Items[0]
			if item.Severity != evidence.Severity(tc.severity) {
				t.Fatalf("severity=%s, want %s", item.Severity, tc.severity)
			}
			if item.Attributes["protection"] != tc.protection {
				t.Fatalf("protection=%v, want %s", item.Attributes["protection"], tc.protection)
			}
		})
	}
}

func TestSnapshotEmptyStatsIsExplicit(t *testing.T) {
	status := fixture(t, "status-v1.0.3.json")
	stats := fixture(t, "stats-empty-v1.0.3.json")
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case statusPath:
			_, _ = w.Write(status)
		case statsPath:
			_, _ = w.Write(stats)
		default:
			http.NotFound(w, r)
		}
	})
	result, err := server.client.Snapshot(context.Background(), "dns", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Empty || result.Items[0].Attributes["statistics_empty"] != true || result.Items[0].Severity != "unknown" {
		t.Fatalf("empty statistics must be explicit and unknown: %+v %+v", result, result.Items[0])
	}
}

func TestSnapshotNotRunningFixture(t *testing.T) {
	status := fixture(t, "status-not-running-v1.0.3.json")
	stats := fixture(t, "stats-v1.0.3.json")
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case statusPath:
			_, _ = w.Write(status)
		case statsPath:
			_, _ = w.Write(stats)
		default:
			http.NotFound(w, r)
		}
	})
	result, err := server.client.Snapshot(context.Background(), "dns", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Items[0].Severity != "error" || result.Items[0].Attributes["protection"] != "disabled" {
		t.Fatalf("stopped server: %+v", result.Items[0])
	}
}

func TestSnapshotUnauthorizedDoesNotRetry(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	_, err := server.client.Snapshot(context.Background(), "dns", Options{})
	if err == nil || reasonOf(err) != "authentication_failed" {
		t.Fatalf("err=%v, want authentication_failed", err)
	}
	if len(server.uris) != 1 {
		t.Fatalf("HTTP 401 made %d requests, want 1: %v", len(server.uris), server.uris)
	}
}

func TestWindowRedactionAndDroppedFields(t *testing.T) {
	server := newTestServer(t, fixtureHandler(t))
	start := time.Date(2026, 12, 20, 6, 30, 0, 0, time.UTC)
	end := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	result, err := server.client.Window(context.Background(), "dns", start, end, 100, Options{QueryLog: true, QueryLogLimit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !result.RetentionLimited || result.Discarded != 0 {
		t.Fatalf("unexpected coverage %+v", result)
	}
	if len(result.Items) != 3 {
		t.Fatalf("items=%d, want 3", len(result.Items))
	}
	raw := encode(t, result.Items)
	for _, hidden := range []string{
		"laptop.example.invalid", "ads.example.invalid", "missing.example.invalid",
		"192.0.2.10", "192.0.2.11", "192.0.2.12", "192.0.2.20", "192.0.2.54",
		"laptop", "Example City", "example rule", "192.0.2.0/24", "cli-example",
	} {
		if strings.Contains(raw, hidden) {
			t.Fatalf("query evidence shows %q: %s", hidden, raw)
		}
	}
	for _, item := range result.Items {
		if item.Kind != "log_line" {
			t.Fatalf("kind=%s, want log_line", item.Kind)
		}
		if item.Attributes["domain_key"] == nil || item.Attributes["client_key"] == nil {
			t.Fatalf("missing keyed ids: %+v", item.Attributes)
		}
	}
	if result.Items[0].Attributes["domain_key"] == result.Items[1].Attributes["domain_key"] {
		t.Fatal("two domains share one key")
	}
	if result.Items[2].Attributes["elapsed_ms"] != 0.034 {
		t.Fatalf("elapsed_ms=%v, want 0.034", result.Items[2].Attributes["elapsed_ms"])
	}
	// The same source value gets one key within one process.
	again, err := server.client.Window(context.Background(), "dns", start, time.Date(2026, 12, 20, 9, 30, 0, 0, time.UTC), 100, Options{QueryLog: true, QueryLogLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if again.Items[0].Attributes["domain_key"] != result.Items[0].Attributes["domain_key"] {
		t.Fatal("one domain got two keys in one process")
	}
}

// A short page is not the end of the log. Upstream stops a page at
// maxFileScanEntries, and a reason filter skips records, so the read asks for
// the next page while the window is open.
func TestWindowShortPageIsNotTheEndOfTheLog(t *testing.T) {
	entry := func(at string) string {
		return `{"time":"` + at + `","question":{"name":"a.example.invalid"},"status":"NOERROR","client":"192.0.2.10","reason":"NotFilteredNotFound"}`
	}
	page1 := `{"oldest":"2026-12-21T09:40:00Z","data":[` + entry("2026-12-21T09:50:00Z") + `,` + entry("2026-12-21T09:40:00Z") + `]}`
	page2 := `{"oldest":"2026-12-21T07:30:00Z","data":[` + entry("2026-12-21T09:20:00Z") + `]}`
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("older_than") == "2026-12-21T09:40:00Z" {
			_, _ = w.Write([]byte(page2))
			return
		}
		_, _ = w.Write([]byte(page1))
	})
	start := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	result, err := server.client.Window(context.Background(), "dns", start, end, 100, Options{QueryLog: true, QueryLogLimit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(server.uris) != 2 {
		t.Fatalf("a short page stopped the read: requests=%v", server.uris)
	}
	if len(result.Items) != 3 {
		t.Fatalf("items=%d, want the three records of both pages", len(result.Items))
	}
	if result.Truncated {
		t.Fatalf("a short page is not a truncation: %+v", result)
	}
}

// Upstream drops every record at exactly older_than from the next page, so a
// full page whose oldest time repeats cannot prove a complete read.
func TestWindowBoundaryTimeRepeats(t *testing.T) {
	entry := func(at string) string {
		return `{"time":"` + at + `","question":{"name":"a.example.invalid"},"status":"NOERROR","client":"192.0.2.10","reason":"NotFilteredNotFound"}`
	}
	page1 := `{"oldest":"2026-12-21T09:40:00Z","data":[` + entry("2026-12-21T09:40:00Z") + `,` + entry("2026-12-21T09:40:00Z") + `]}`
	page2 := `{"oldest":"2026-12-21T07:30:00Z","data":[` + entry("2026-12-21T09:00:00Z") + `]}`
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("older_than") == "2026-12-21T09:40:00Z" {
			_, _ = w.Write([]byte(page2))
			return
		}
		_, _ = w.Write([]byte(page1))
	})
	start := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	result, err := server.client.Window(context.Background(), "dns", start, end, 100, Options{QueryLog: true, QueryLogLimit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 3 || !result.Truncated {
		t.Fatalf("a shared boundary time must not look complete: items=%d truncated=%t", len(result.Items), result.Truncated)
	}
}

func TestWindowReadsAtMostTwoPages(t *testing.T) {
	body := `{"oldest":"2026-12-21T09:00:00Z","data":[{"time":"2026-12-21T10:00:00+00:00","question":{"name":"a.example.invalid"},"status":"NOERROR","client":"192.0.2.10","reason":"NotFilteredNotFound"}]}`
	server := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	start := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	result, err := server.client.Window(context.Background(), "dns", start, end, 100, Options{QueryLog: true, QueryLogLimit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(server.uris) != 2 {
		t.Fatalf("page requests=%d, want 2: %v", len(server.uris), server.uris)
	}
	if !result.Truncated || len(result.Items) != 2 {
		t.Fatalf("unexpected bound result %+v with %d items", result, len(result.Items))
	}
}

func TestWindowRecordBoundAndOneAbove(t *testing.T) {
	entries := `{"time":"2026-12-21T10:00:00+00:00","question":{"name":"a.example.invalid"},"status":"NOERROR","client":"192.0.2.10","reason":"NotFilteredNotFound"}`
	start := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		records   int
		limit     int
		wantItems int
		truncated bool
	}{
		{2, 2, 2, false},
		{3, 2, 2, true},
	} {
		parts := make([]string, tc.records)
		for index := range parts {
			parts[index] = entries
		}
		body := `{"oldest":"","data":[` + strings.Join(parts, ",") + `]}`
		server := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		})
		result, err := server.client.Window(context.Background(), "dns", start, end, tc.limit, Options{QueryLog: true, QueryLogLimit: 10})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Items) != tc.wantItems || result.Truncated != tc.truncated {
			t.Fatalf("records=%d limit=%d gives %d items truncated=%t, want %d truncated=%t", tc.records, tc.limit, len(result.Items), result.Truncated, tc.wantItems, tc.truncated)
		}
	}
}

func TestWindowDisabledSendsNoRequest(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unexpected request", http.StatusInternalServerError)
	})
	_, err := server.client.Window(context.Background(), "dns", readTime.Add(-time.Hour), readTime, 100, Options{})
	if err == nil || len(server.uris) != 0 {
		t.Fatalf("a disabled query log must make no request: err=%v %v", err, server.uris)
	}
}

func TestWindowDecodeFailureIsAnError(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"oldest":"","data":[{"time":"2026-12-21T10:00:00+00:00","cached":"yes"}]}`))
	})
	_, err := server.client.Window(context.Background(), "dns", readTime.Add(-3*time.Hour), readTime, 100, Options{QueryLog: true, QueryLogLimit: 10})
	if err == nil {
		t.Fatal("a wrong type must fail the read")
	}
	var coded interface{ Reason() string }
	if errors.As(err, &coded) {
		t.Fatalf("decode error has a coded reason %q", coded.Reason())
	}
}

// logEntry gives one query-log record as the server writes it.
func logEntry(at, elapsed string) string {
	return `{"time":"` + at + `","question":{"name":"a.example.invalid"},"status":"NOERROR","elapsedMs":"` + elapsed + `","client":"192.0.2.10","client_proto":"","reason":"NotFilteredNotFound"}`
}

// The log goes from new to old, so the page that reaches the window start also
// holds older records. These records are valid and they complete the window.
func TestWindowStopsAtTheWindowStart(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"oldest":"2026-12-21T07:00:00Z","data":[` + logEntry("2026-12-21T10:00:00Z", "1") + `,` + logEntry("2026-12-21T07:00:00Z", "1") + `]}`))
	})
	start := time.Date(2026, 12, 21, 8, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	for _, limit := range []int{100, 1} {
		before := len(server.uris)
		result, err := server.client.Window(context.Background(), "dns", start, end, limit, Options{QueryLog: true, QueryLogLimit: 2})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Items) != 1 || result.Discarded != 0 || result.Truncated || result.Partial {
			t.Fatalf("limit=%d: a record before the window is not invalid and not a cut: %+v", limit, result)
		}
		if sent := len(server.uris) - before; sent != 1 {
			t.Fatalf("limit=%d: %d requests, want 1 because the first page reaches the window start", limit, sent)
		}
	}
}

func TestWindowRejectsAnAbsentRecordList(t *testing.T) {
	for _, body := range []string{`null`, `{}`, `{"oldest":"","data":null}`} {
		server := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
		if _, err := server.client.Window(context.Background(), "dns", readTime.Add(-time.Hour), readTime, 100, Options{QueryLog: true}); err == nil {
			t.Fatalf("body %s must not be an empty query log", body)
		}
	}
}

// ParseFloat accepts inf, and JSON cannot hold it.
func TestWindowInfiniteElapsedStaysEncodable(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"oldest":"","data":[` + logEntry("2026-12-22T11:30:00Z", "inf") + `]}`))
	})
	result, err := server.client.Window(context.Background(), "dns", readTime.Add(-time.Hour), readTime, 100, Options{QueryLog: true})
	if err != nil {
		t.Fatal(err)
	}
	if raw := encode(t, result.Items); !strings.Contains(raw, `"elapsed_ms_unknown":true`) {
		t.Fatalf("an infinite duration must be unknown: %s", raw)
	}
}

// A failed read must not state a status value that it does not know. The
// known flags stay explicit, and the unknown value has no attribute.
func TestSnapshotOmitsAnUnknownStatusField(t *testing.T) {
	noStatus := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == statusPath {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"time_units":"hours","dns_queries":[1],"blocked_filtering":[0]}`))
	}
	noStats := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == statsPath {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"protection_enabled":true,"running":true}`))
	}
	for name, tc := range map[string]struct {
		handler http.HandlerFunc
		absent  []string
		known   []string
	}{
		"status route fails": {
			handler: noStatus,
			absent:  []string{"running", "protection_enabled"},
			known:   []string{"status_present"},
		},
		"statistics route fails": {
			handler: noStats,
			absent:  []string{"statistics_empty"},
			known:   []string{"statistics_present"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := newTestServer(t, tc.handler)
			result, err := server.client.Snapshot(context.Background(), "dns", Options{})
			if err != nil {
				t.Fatal(err)
			}
			attrs := result.Items[0].Attributes
			for _, key := range tc.absent {
				if value, ok := attrs[key]; ok {
					t.Fatalf("attribute %s=%v states a value that the read does not know", key, value)
				}
			}
			for _, key := range tc.known {
				if _, ok := attrs[key]; !ok {
					t.Fatalf("the absence marker %s is missing from %v", key, attrs)
				}
			}
		})
	}
}

func TestSnapshotIncompleteStatusIsPartial(t *testing.T) {
	for _, body := range []string{`null`, `{}`, `{"running":true}`} {
		server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == statusPath {
				_, _ = w.Write([]byte(body))
				return
			}
			_, _ = w.Write(fixture(t, "stats-v1.0.3.json"))
		})
		result, err := server.client.Snapshot(context.Background(), "dns", Options{})
		if err != nil {
			t.Fatal(err)
		}
		if !result.Partial || result.Items[0].Severity != "unknown" {
			t.Fatalf("body %s must give a partial read with unknown severity: %+v", body, result)
		}
	}
}

func TestSnapshotNeverReportsAStartTimeOf1970(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == statusPath {
			_, _ = w.Write([]byte(`{"protection_enabled":true,"running":true,"start_time":0}`))
			return
		}
		_, _ = w.Write(fixture(t, "stats-v1.0.3.json"))
	})
	result, err := server.client.Snapshot(context.Background(), "dns", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if value, ok := result.Items[0].Attributes["web_started_at"]; ok {
		t.Fatalf("web_started_at=%v for a zero start time", value)
	}
}

func TestSnapshotKeepsTheStartTimePrecision(t *testing.T) {
	server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == statusPath {
			_, _ = w.Write([]byte(`{"protection_enabled":true,"running":true,"start_time":1790000000434}`))
			return
		}
		_, _ = w.Write(fixture(t, "stats-v1.0.3.json"))
	})
	result, err := server.client.Snapshot(context.Background(), "dns", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if value := result.Items[0].Attributes["web_started_at"]; value != "2026-09-21T14:13:20.434Z" {
		t.Fatalf("web_started_at=%v", value)
	}
}
