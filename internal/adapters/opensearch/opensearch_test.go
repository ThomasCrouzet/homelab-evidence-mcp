package opensearch

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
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

const rootOpenSearch = `{"name":"node-1","cluster_name":"example-cluster","version":{"distribution":"opensearch","number":"3.10.1","build_type":"tar"}}`

type testServer struct {
	mu      sync.Mutex
	root    string
	bodies  map[string]string
	status  map[string]int
	methods []string
	uris    []string
	queries []url.Values
	bodyLen []int
}

func (s *testServer) handler(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.methods = append(s.methods, r.Method)
	s.uris = append(s.uris, r.URL.RequestURI())
	s.queries = append(s.queries, r.URL.Query())
	s.bodyLen = append(s.bodyLen, int(r.ContentLength))
	s.mu.Unlock()
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if code := s.status[r.URL.Path]; code != 0 {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{"error":"upstream-secret-body","status":500}`))
		return
	}
	if r.URL.Path == "/" {
		_, _ = w.Write([]byte(s.root))
		return
	}
	body, ok := s.bodies[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write([]byte(body))
}

func newTestClient(t *testing.T, server *testServer) *Client {
	t.Helper()
	if server.root == "" {
		server.root = rootOpenSearch
	}
	if server.bodies == nil {
		server.bodies = map[string]string{}
	}
	if server.status == nil {
		server.status = map[string]int{}
	}
	ts := httptest.NewServer(http.HandlerFunc(server.handler))
	t.Cleanup(ts.Close)
	hc := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second})
	if err := hc.RegisterDestination("os", ts.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	readTime := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	return &Client{
		HTTP:         hc,
		DestName:     "os",
		Redact:       engine,
		Now:          func() time.Time { return readTime },
		MaxLineBytes: 512,
		MaxItems:     0,
	}
}

func TestHealthStates(t *testing.T) {
	cases := []struct {
		name     string
		status   string
		severity evidence.Severity
	}{
		{"green", "green", evidence.SeverityInfo},
		{"yellow", "yellow", evidence.SeverityWarning},
		{"red", "red", evidence.SeverityError},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			server := &testServer{bodies: map[string]string{
				HealthPath: `{"cluster_name":"example-cluster","status":"` + test.status + `","timed_out":false,"number_of_nodes":1,"number_of_data_nodes":1,"discovered_master":true,"discovered_cluster_manager":true,"active_primary_shards":1,"active_shards":2,"relocating_shards":0,"initializing_shards":0,"unassigned_shards":0,"delayed_unassigned_shards":0,"number_of_pending_tasks":0,"number_of_in_flight_fetch":0,"task_max_waiting_in_queue_millis":0,"active_shards_percent_as_number":100.0}`,
			}}
			client := newTestClient(t, server)
			result, err := client.Snapshot(context.Background(), "logs", "")
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Items) != 1 {
				t.Fatalf("items %d", len(result.Items))
			}
			item := result.Items[0]
			if item.Kind != evidence.KindResourceState || item.Severity != test.severity || !item.Untrusted {
				t.Fatalf("item %+v", item)
			}
			if item.Attributes["status"] != test.status {
				t.Fatalf("attrs %+v", item.Attributes)
			}
			if _, ok := item.Attributes["cluster_name"]; ok {
				t.Fatal("cluster_name must be dropped")
			}
			if item.Attributes["source_time_known"] != false {
				t.Fatalf("source_time_known %v", item.Attributes["source_time_known"])
			}
			if item.ObservedAt.IsZero() || item.ObservedAt.After(item.RetrievedAt) {
				t.Fatalf("times observed=%s retrieved=%s", item.ObservedAt, item.RetrievedAt)
			}
			if result.Partial || !result.Items[0].ObservedAt.Equal(item.ObservedAt) {
				t.Fatalf("result %+v", result)
			}
			for _, method := range server.methods {
				if method != http.MethodGet {
					t.Fatalf("method %s", method)
				}
			}
			healthQuery := server.queries[len(server.queries)-1]
			if healthQuery.Get("level") != "cluster" {
				t.Fatalf("health query %v", healthQuery)
			}
			for key := range healthQuery {
				if strings.HasPrefix(key, "wait_for_") {
					t.Fatalf("wait_for parameter %s", key)
				}
			}
		})
	}
}

func TestHealthTimedOutIsPartial(t *testing.T) {
	server := &testServer{bodies: map[string]string{
		HealthPath: `{"status":"green","timed_out":true,"number_of_nodes":1,"number_of_data_nodes":1,"active_primary_shards":1,"active_shards":2,"relocating_shards":0,"initializing_shards":0,"unassigned_shards":0,"delayed_unassigned_shards":0,"active_shards_percent_as_number":100.0}`,
	}}
	result, err := newTestClient(t, server).Snapshot(context.Background(), "logs", "")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Partial {
		t.Fatalf("timed_out is not partial: %+v", result)
	}
}

func TestHealthMissingStatusIsPartial(t *testing.T) {
	server := &testServer{bodies: map[string]string{
		HealthPath: `{"timed_out":false,"number_of_nodes":1,"active_shards":1,"unassigned_shards":0}`,
	}}
	result, err := newTestClient(t, server).Snapshot(context.Background(), "logs", "")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Partial || len(result.Items) != 0 {
		t.Fatalf("missing status gives %+v", result)
	}
}

func TestRefusesServerThatIsNotOpenSearch(t *testing.T) {
	for _, distribution := range []string{"", "elasticsearch", "default"} {
		root := `{"version":{"number":"8.15.0"}}`
		if distribution != "" {
			root = `{"version":{"distribution":"` + distribution + `","number":"8.15.0"}}`
		}
		server := &testServer{root: root, bodies: map[string]string{HealthPath: `{"status":"green"}`}}
		_, err := newTestClient(t, server).Snapshot(context.Background(), "logs", "")
		if err == nil || !strings.Contains(err.Error(), "OpenSearch") {
			t.Fatalf("distribution %q: error %v", distribution, err)
		}
		if strings.Contains(err.Error(), "example-cluster") || strings.Contains(err.Error(), "8.15") {
			t.Fatalf("error shows the response body: %v", err)
		}
	}
}

func TestSearchFixedRequestAndEnvelope(t *testing.T) {
	start := time.Date(2026, 12, 21, 8, 5, 0, 0, time.UTC)
	end := time.Date(2026, 12, 21, 11, 5, 0, 0, time.UTC)
	server := &testServer{bodies: map[string]string{
		"/app-logs/_search": `{"took":3,"timed_out":false,"_shards":{"total":2,"successful":2,"skipped":0,"failed":0},"hits":{"total":{"value":2,"relation":"eq"},"max_score":1.0,"hits":[{"_index":"app-logs","_id":"secret-id-1","_score":1.0,"_source":{"@timestamp":"2026-12-21T10:05:00.000Z","message":"level=warn request ok","level":"warning","service":"api","client_ip":"192.0.2.10","password":"do-not-show"}},{"_index":"app-logs","_id":"secret-id-2","_score":0.5,"_source":{"@timestamp":1797846000000,"message":"request done","level":"info","service":"api"}}]}}`,
	}}
	client := newTestClient(t, server)
	binding := Binding{
		Indices: []string{"app-logs"}, Query: "level:ERROR AND service:api", TimeField: "@timestamp",
		MessageField: "message", Fields: []string{"@timestamp", "message", "level", "service"}, Size: 100,
		Timeout: time.Second, TerminateAfter: 500, MaxWindow: 24 * time.Hour,
	}
	result, err := client.Window(context.Background(), Options{ServiceID: "logs", Binding: binding, Start: start, End: end, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 {
		t.Fatalf("items %d", len(result.Items))
	}
	for _, item := range result.Items {
		if item.Kind != evidence.KindLogLine || item.Source != Kind || item.ServiceID != "logs" {
			t.Fatalf("item %+v", item)
		}
		if strings.Contains(item.SourceID, "secret-id") || strings.Contains(item.SourceID, "app-logs") {
			t.Fatalf("source id leaks identity: %s", item.SourceID)
		}
		if item.Attributes["source_time_known"] != true {
			t.Fatalf("attrs %+v", item.Attributes)
		}
		if item.Attributes["field_password"] != nil {
			t.Fatalf("non-allowlisted field reached attrs: %+v", item.Attributes)
		}
	}
	var searchQuery url.Values
	for index, uri := range server.uris {
		if strings.Contains(uri, "/_search") {
			searchQuery = server.queries[index]
		}
		if server.methods[index] != http.MethodGet || server.bodyLen[index] != 0 {
			t.Fatalf("request %s body %d", uri, server.bodyLen[index])
		}
	}
	if searchQuery == nil {
		t.Fatalf("no search request: %v", server.uris)
	}
	q := searchQuery.Get("q")
	if !strings.HasPrefix(q, "(level:ERROR AND service:api)") || !strings.Contains(q, `@timestamp:["2026-12-21T08:05:00.000Z" TO "2026-12-21T11:05:00.000Z"]`) {
		t.Fatalf("q %q", q)
	}
	for key, want := range map[string]string{
		"size": "101", "sort": "@timestamp:desc", "timeout": "1000ms", "terminate_after": "500",
		"track_total_hits": "10000", "_source": "@timestamp,message,level,service",
	} {
		if got := searchQuery.Get(key); got != want {
			t.Fatalf("%s = %q, want %q", key, got, want)
		}
	}
	if searchQuery.Has("source") || searchQuery.Has("scroll") {
		t.Fatalf("forbidden parameter: %v", searchQuery)
	}
	if strings.Contains(strings.Join(server.uris, " "), "/_search") && !strings.Contains(strings.Join(server.uris, " "), "/app-logs/_search") {
		t.Fatalf("search path %v", server.uris)
	}
}

func TestSearchPartialShardTimedOutTerminatedAndGte(t *testing.T) {
	start := time.Date(2026, 12, 21, 8, 5, 0, 0, time.UTC)
	end := time.Date(2026, 12, 21, 11, 5, 0, 0, time.UTC)
	hit := `{"_index":"app-logs","_id":"1","_source":{"@timestamp":"2026-12-21T10:05:00.000Z","message":"ok","level":"info"}}`
	bodies := map[string]string{
		"shard-failed": `{"timed_out":false,"_shards":{"total":2,"successful":1,"skipped":0,"failed":1,"failures":[{"index":"app-logs","shard":1,"node":"node-secret","reason":"boom"}]},"hits":{"total":{"value":1,"relation":"eq"},"hits":[` + hit + `]}}`,
		"timed-out":    `{"timed_out":true,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},"hits":{"total":{"value":1,"relation":"eq"},"hits":[` + hit + `]}}`,
		"terminated":   `{"timed_out":false,"terminated_early":true,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},"hits":{"total":{"value":1,"relation":"eq"},"hits":[` + hit + `]}}`,
		"gte":          `{"timed_out":false,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},"hits":{"total":{"value":10000,"relation":"gte"},"hits":[` + hit + `]}}`,
		"empty":        `{"timed_out":false,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},"hits":{"total":{"value":0,"relation":"eq"},"hits":[]}}`,
	}
	binding := Binding{Indices: []string{"app-logs"}, Query: "level:ERROR", TimeField: "@timestamp", MessageField: "message", Fields: []string{"@timestamp", "message", "level"}, Size: 100, Timeout: time.Second, TerminateAfter: 500, MaxWindow: 24 * time.Hour}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			server := &testServer{bodies: map[string]string{"/app-logs/_search": body}}
			result, err := newTestClient(t, server).Window(context.Background(), Options{ServiceID: "logs", Binding: binding, Start: start, End: end, Limit: 100})
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "shard-failed", "timed-out":
				if !result.Partial || result.UpstreamTruncated {
					t.Fatalf("result %+v", result)
				}
				if len(result.Items) != 1 {
					t.Fatalf("items %d", len(result.Items))
				}
				for _, text := range evidenceTexts(result.Items) {
					if strings.Contains(text, "node-secret") || strings.Contains(text, "boom") {
						t.Fatalf("failure reason leaked: %s", text)
					}
				}
			case "terminated", "gte":
				if !result.UpstreamTruncated || result.Partial {
					t.Fatalf("result %+v", result)
				}
			case "empty":
				if len(result.Items) != 0 || result.Partial || result.Truncated || result.UpstreamTruncated {
					t.Fatalf("empty result %+v", result)
				}
			}
		})
	}
}

func TestSearchInvalidRecordAndWindowFilter(t *testing.T) {
	start := time.Date(2026, 12, 21, 8, 5, 0, 0, time.UTC)
	end := time.Date(2026, 12, 21, 11, 5, 0, 0, time.UTC)
	server := &testServer{bodies: map[string]string{
		"/app-logs/_search": `{"timed_out":false,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},"hits":{"total":{"value":4,"relation":"eq"},"hits":[
			{"_source":{"@timestamp":"2026-12-21T10:05:00.000Z","message":"valid","level":"info"}},
			{"_source":{"@timestamp":"2026-12-21T10:06:00","message":"naive time","level":"info"}},
			{"_source":{"@timestamp":"2026-12-21T07:00:00.000Z","message":"before window","level":"info"}},
			{"_source":{"@timestamp":"2026-12-21T10:07:00.000Z","level":"info"}}
		]}}`,
	}}
	binding := Binding{Indices: []string{"app-logs"}, Query: "level:ERROR", TimeField: "@timestamp", MessageField: "message", Fields: []string{"@timestamp", "message", "level"}, Size: 100, Timeout: time.Second, TerminateAfter: 500, MaxWindow: 24 * time.Hour}
	result, err := newTestClient(t, server).Window(context.Background(), Options{ServiceID: "logs", Binding: binding, Start: start, End: end, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Discarded != 2 || !result.Partial {
		t.Fatalf("result %+v", result)
	}
	if result.Items[0].Summary != "valid" {
		t.Fatalf("summary %q", result.Items[0].Summary)
	}
}

func TestSearchFullPageTruncatedAndClamp(t *testing.T) {
	start := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	hit := func(minute int) string {
		at := time.Date(2026, 12, 21, 10, minute, 0, 0, time.UTC).Format("2006-01-02T15:04:05.000Z")
		return `{"_source":{"@timestamp":"` + at + `","message":"line","level":"info"}}`
	}
	server := &testServer{bodies: map[string]string{
		"/app-logs/_search": `{"timed_out":false,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},"hits":{"total":{"value":3,"relation":"eq"},"hits":[` + hit(3) + `,` + hit(2) + `,` + hit(1) + `]}}`,
	}}
	binding := Binding{Indices: []string{"app-logs"}, Query: "level:ERROR", TimeField: "@timestamp", MessageField: "message", Fields: []string{"@timestamp", "message", "level"}, Size: 2, Timeout: time.Second, TerminateAfter: 500, MaxWindow: 6 * time.Hour}
	result, err := newTestClient(t, server).Window(context.Background(), Options{ServiceID: "logs", Binding: binding, Start: start, End: end, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 || !result.Truncated || !result.WindowClamped {
		t.Fatalf("result %+v", result)
	}
	if !result.Items[0].ObservedAt.Equal(time.Date(2026, 12, 21, 10, 2, 0, 0, time.UTC)) ||
		!result.Items[1].ObservedAt.Equal(time.Date(2026, 12, 21, 10, 3, 0, 0, time.UTC)) {
		t.Fatalf("kept %+v", result.Items)
	}
	if len(result.Items) != 2 || result.Items[0].Order == result.Items[1].Order {
		t.Fatalf("orders %+v", result.Items)
	}
}

func TestErrorsDoNotShowResponseBody(t *testing.T) {
	server := &testServer{bodies: map[string]string{"/app-logs/_search": `{"error":{"reason":"upstream-secret-body"},"status":500}`}, status: map[string]int{"/app-logs/_search": http.StatusInternalServerError}}
	binding := Binding{Indices: []string{"app-logs"}, Query: "level:ERROR", TimeField: "@timestamp", MessageField: "message", Fields: []string{"@timestamp", "message"}, Size: 10, Timeout: time.Second, TerminateAfter: 500, MaxWindow: time.Hour}
	_, err := newTestClient(t, server).Window(context.Background(), Options{ServiceID: "logs", Binding: binding, Start: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC), Limit: 10})
	if err == nil {
		t.Fatal("HTTP 500 accepted")
	}
	if strings.Contains(err.Error(), "upstream-secret-body") {
		t.Fatalf("error leaks body: %v", err)
	}
}

func evidenceTexts(items []evidence.Item) []string {
	var out []string
	for _, item := range items {
		out = append(out, item.Summary)
		raw, _ := json.Marshal(item.Attributes)
		out = append(out, string(raw))
	}
	return out
}

func searchFixture(source string, total int) string {
	return fmt.Sprintf(`{"timed_out":false,"_shards":{"total":%d,"successful":%d,"skipped":0,"failed":0},"hits":{"total":{"value":1,"relation":"eq"},"hits":[%s]}}`, total, total, source)
}

// OpenSearch refuses a fractional time value (TimeValue.java 431).
func TestSearchTimeoutIsWholeMilliseconds(t *testing.T) {
	server := &testServer{bodies: map[string]string{"/app-logs/_search": searchFixture("", 1)}}
	end := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	binding := Binding{Indices: []string{"app-logs"}, Query: "a", TimeField: "t", MessageField: "m", Fields: []string{"t", "m"}, Timeout: 1500 * time.Millisecond}
	if _, err := newTestClient(t, server).Window(context.Background(), Options{Binding: binding, Start: end.Add(-time.Hour), End: end}); err != nil {
		t.Fatal(err)
	}
	if got := server.queries[len(server.queries)-1].Get("timeout"); got != "1500ms" {
		t.Fatalf("timeout %q, want 1500ms", got)
	}
}

// The _source filter takes a dotted path and returns the object as the client
// indexed it: one dotted key or nested objects.
func TestSearchReadsDottedFieldsInBothForms(t *testing.T) {
	end := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	for name, source := range map[string]string{
		"nested":  `{"event":{"created":"2026-12-21T10:05:00.000Z"},"log":{"text":{"raw":"disk failed"}},"service":{"name":"api"}}`,
		"literal": `{"event.created":"2026-12-21T10:05:00.000Z","log.text.raw":"disk failed","service.name":"api"}`,
		"mixed":   `{"event":{"created":"2026-12-21T10:05:00.000Z"},"log.text":{"raw":"disk failed"},"service":{"name":"api"}}`,
	} {
		server := &testServer{bodies: map[string]string{"/app-logs/_search": searchFixture(`{"_source":`+source+`}`, 1)}}
		binding := Binding{Indices: []string{"app-logs"}, Query: "a", TimeField: "event.created", MessageField: "log.text.raw",
			Fields: []string{"event.created", "log.text.raw", "service.name"}}
		result, err := newTestClient(t, server).Window(context.Background(), Options{Binding: binding, Start: end.Add(-time.Hour), End: end})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Items) != 1 || result.Discarded != 0 || result.Items[0].Attributes["line"] != "disk failed" ||
			result.Items[0].Attributes["field_service.name"] != "api" {
			t.Errorf("%s: result %+v", name, result)
		}
	}
}

// An index pattern that matches no index gives HTTP 200, no shard, and no hit.
func TestSearchWithoutAShardIsNotComplete(t *testing.T) {
	server := &testServer{bodies: map[string]string{"/app-*/_search": searchFixture("", 0)}}
	end := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	binding := Binding{Indices: []string{"app-*"}, Query: "a", TimeField: "t", MessageField: "m", Fields: []string{"t", "m"}}
	result, err := newTestClient(t, server).Window(context.Background(), Options{Binding: binding, Start: end.Add(-time.Hour), End: end})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Partial {
		t.Fatalf("a search without a shard looks complete: %+v", result)
	}
}

// The server applies the window. A record outside the window then has a time
// that the adapter reads wrongly, for example an epoch in seconds.
func TestSearchRecordWithAMisreadTimeLeavesATrace(t *testing.T) {
	server := &testServer{bodies: map[string]string{"/app-logs/_search": searchFixture(`{"_source":{"t":1797847500,"m":"disk failed"}}`, 1)}}
	end := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	binding := Binding{Indices: []string{"app-logs"}, Query: "a", TimeField: "t", MessageField: "m", Fields: []string{"t", "m"}}
	result, err := newTestClient(t, server).Window(context.Background(), Options{Binding: binding, Start: end.Add(-time.Hour), End: end})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 0 || !result.Partial {
		t.Fatalf("the dropped record leaves no trace: %+v", result)
	}
}

// The server answers HTTP 408 when the health request times out
// (ClusterHealthResponse.java 467).
func TestHealthRequestTimeoutGivesNoState(t *testing.T) {
	server := &testServer{status: map[string]int{HealthPath: http.StatusRequestTimeout}}
	result, err := newTestClient(t, server).Snapshot(context.Background(), "logs", "")
	if err == nil || len(result.Items) != 0 || strings.Contains(err.Error(), "upstream-secret-body") {
		t.Fatalf("result %+v, error %v", result, err)
	}
}

// A date field has a millisecond resolution, but _source keeps the text of the
// client. A record in the last millisecond of the window stays.
func TestSearchKeepsARecordOfTheLastMillisecond(t *testing.T) {
	server := &testServer{bodies: map[string]string{"/app-logs/_search": searchFixture(`{"_source":{"t":"2026-12-21T11:00:00.000456Z","m":"disk failed"}}`, 1)}}
	end := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	binding := Binding{Indices: []string{"app-logs"}, Query: "a", TimeField: "t", MessageField: "m", Fields: []string{"t", "m"}}
	result, err := newTestClient(t, server).Window(context.Background(), Options{Binding: binding, Start: end.Add(-time.Hour), End: end})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Partial {
		t.Fatalf("the record of the last millisecond is lost: %+v", result)
	}
}

// searchSeverity reads one record and gives the severity and its stated source.
func searchSeverity(t *testing.T, source string, fields []string, severityField string) (evidence.Severity, map[string]any) {
	t.Helper()
	end := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	server := &testServer{bodies: map[string]string{
		"/app-logs/_search": searchFixture(`{"_source":`+source+`}`, 1),
	}}
	binding := Binding{Indices: []string{"app-logs"}, Query: "a", TimeField: "t", MessageField: "m",
		SeverityField: severityField, Fields: fields}
	result, err := newTestClient(t, server).Window(context.Background(), Options{Binding: binding, Start: end.Add(-time.Hour), End: end})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 {
		t.Fatalf("items %d, result %+v", len(result.Items), result)
	}
	return result.Items[0].Severity, result.Items[0].Attributes
}

// #265: a record can hold its severity in a dotted key or in nested objects.
// The adapter keeps the present names and reads a small list of common names,
// but only when the binding allowlists the field.
func TestSearchReadsSeverityFromCommonNames(t *testing.T) {
	cases := []struct {
		name     string
		source   string
		fields   []string
		severity evidence.Severity
		field    string
	}{
		{"dotted key", `{"log.level":"error"}`, []string{"t", "m", "log.level"}, evidence.SeverityError, "log.level"},
		{"nested objects", `{"log":{"level":"warn"}}`, []string{"t", "m", "log.level"}, evidence.SeverityWarning, "log.level"},
		{"mixed form", `{"log":{"level":"critical"}}`, []string{"t", "m", "log.level"}, evidence.SeverityCritical, "log.level"},
		{"serilog level", `{"@level":"warning"}`, []string{"t", "m", "@level"}, evidence.SeverityWarning, "@level"},
		{"otel severity", `{"severity_text":"INFO"}`, []string{"t", "m", "severity_text"}, evidence.SeverityInfo, "severity_text"},
		{"python level name", `{"levelname":"ERROR"}`, []string{"t", "m", "levelname"}, evidence.SeverityError, "levelname"},
		{"present name states no path", `{"level":"warning"}`, []string{"t", "m", "level"}, evidence.SeverityWarning, ""},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			source := `{"t":"2026-12-21T10:05:00.000Z","m":"disk full",` + strings.TrimPrefix(test.source, "{")
			severity, attrs := searchSeverity(t, source, test.fields, "")
			if severity != test.severity {
				t.Fatalf("severity %s, want %s", severity, test.severity)
			}
			if attrs["severity_source"] != "field" {
				t.Fatalf("severity_source %v", attrs["severity_source"])
			}
			if got, _ := attrs["severity_field"].(string); got != test.field {
				t.Fatalf("severity_field %q, want %q", got, test.field)
			}
		})
	}
}

// #265: the configured severity field is read before the common names, and it
// can hold a path through an array of objects.
func TestSearchReadsConfiguredSeverityField(t *testing.T) {
	cases := []struct {
		name     string
		source   string
		field    string
		fields   []string
		severity evidence.Severity
		stated   string
	}{
		{"array of objects", `{"t":"2026-12-21T10:05:00.000Z","m":"disk full","checks":[{"level":"error"}]}`,
			"checks.level", []string{"t", "m", "checks.level"}, evidence.SeverityError, "checks.level"},
		{"nested array", `{"t":"2026-12-21T10:05:00.000Z","m":"disk full","a":{"b":[{"c":{"level":"warn"}}]}}`,
			"a.b.c.level", []string{"t", "m", "a.b.c.level"}, evidence.SeverityWarning, "a.b.c.level"},
		{"field before common name", `{"t":"2026-12-21T10:05:00.000Z","m":"disk full","sev":"critical","log.level":"info"}`,
			"sev", []string{"t", "m", "sev", "log.level"}, evidence.SeverityCritical, "sev"},
		{"absent path falls back to the text", `{"t":"2026-12-21T10:05:00.000Z","m":"connection refused"}`,
			"checks.level", []string{"t", "m", "checks.level"}, evidence.SeverityError, ""},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			severity, attrs := searchSeverity(t, test.source, test.fields, test.field)
			if severity != test.severity {
				t.Fatalf("severity %s, want %s", severity, test.severity)
			}
			if got, _ := attrs["severity_field"].(string); got != test.stated {
				t.Fatalf("severity_field %q, want %q", got, test.stated)
			}
			if test.stated == "" && attrs["severity_source"] == "field" {
				t.Fatalf("absent path claims a field source: %v", attrs)
			}
			if test.stated != "" && attrs["severity_source"] != "field" {
				t.Fatalf("severity_source %v", attrs["severity_source"])
			}
		})
	}
}

// #265: different values in one array, or one value that is not a known
// severity, give an unknown severity. The adapter does not guess.
func TestSearchSeverityInArraysStaysUnknownOnDisagreement(t *testing.T) {
	cases := []struct {
		name   string
		source string
		field  string
		fields []string
	}{
		{"different severities", `{"t":"2026-12-21T10:05:00.000Z","m":"disk full","checks":[{"level":"error"},{"level":"info"}]}`,
			"checks.level", []string{"t", "m", "checks.level"}},
		{"one unknown value", `{"t":"2026-12-21T10:05:00.000Z","m":"disk full","checks":[{"level":"error"},{"level":"verbose"}]}`,
			"checks.level", []string{"t", "m", "checks.level"}},
		{"list of values", `{"t":"2026-12-21T10:05:00.000Z","m":"disk full","sev":["error","warning"]}`,
			"sev", []string{"t", "m", "sev"}},
		{"unknown value in a common name", `{"t":"2026-12-21T10:05:00.000Z","m":"disk full","log.level":"verbose"}`,
			"", []string{"t", "m", "log.level"}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			severity, attrs := searchSeverity(t, test.source, test.fields, test.field)
			if severity != evidence.SeverityUnknown {
				t.Fatalf("severity %s, want unknown", severity)
			}
			if attrs["severity_source"] != "field" {
				t.Fatalf("severity_source %v", attrs["severity_source"])
			}
		})
	}
}

// #265: the walk has a fixed bound on elements and on depth. A walk that stops
// at a bound cannot state the severity.
func TestSearchSeverityWalkIsBounded(t *testing.T) {
	parts := make([]string, 0, 17)
	for index := 0; index < 17; index++ {
		parts = append(parts, `{"level":"error"}`)
	}
	cases := []struct {
		name   string
		source string
		field  string
		fields []string
	}{
		{"too many elements", `{"t":"2026-12-21T10:05:00.000Z","m":"disk full","checks":[` + strings.Join(parts, ",") + `]}`,
			"checks.level", []string{"t", "m", "checks.level"}},
		{"too deep", `{"t":"2026-12-21T10:05:00.000Z","m":"disk full","a":{"b":{"c":{"d":{"e":{"f":{"g":{"level":"error"}}}}}}}}`,
			"a.b.c.d.e.f.g.level", []string{"t", "m", "a.b.c.d.e.f.g.level"}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			severity, attrs := searchSeverity(t, test.source, test.fields, test.field)
			if severity != evidence.SeverityUnknown {
				t.Fatalf("severity %s, want unknown", severity)
			}
			if attrs["severity_source"] != "field" {
				t.Fatalf("severity_source %v", attrs["severity_source"])
			}
		})
	}
}

// #265: only an allowlisted field can give the severity. A dotted field that
// the binding does not allowlist stays out of the evidence.
func TestSearchSeverityFieldNeedsTheAllowlist(t *testing.T) {
	source := `{"t":"2026-12-21T10:05:00.000Z","m":"disk full","log.level":"error"}`
	for name, severityField := range map[string]string{"common name": "", "configured name": "log.level"} {
		t.Run(name, func(t *testing.T) {
			severity, attrs := searchSeverity(t, source, []string{"t", "m"}, severityField)
			if severity != evidence.SeverityInfo || attrs["severity_source"] != "text" {
				t.Fatalf("not allowlisted field reached the evidence: %s %v", severity, attrs)
			}
			if attrs["field_log.level"] != nil {
				t.Fatalf("not allowlisted field in attributes: %v", attrs)
			}
		})
	}
}

// TestSearchUnknownTotalRelationIsAnError covers the default branch of the
// total relation switch. A relation outside eq and gte must not look complete.
func TestSearchUnknownTotalRelationIsAnError(t *testing.T) {
	end := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	body := `{"timed_out":false,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},` +
		`"hits":{"total":{"value":1,"relation":"all"},"hits":[]}}`
	server := &testServer{bodies: map[string]string{"/app-logs/_search": body}}
	binding := Binding{Indices: []string{"app-logs"}, Query: "a", TimeField: "t", MessageField: "m", Fields: []string{"t", "m"}}
	_, err := newTestClient(t, server).Window(context.Background(), Options{Binding: binding, Start: end.Add(-time.Hour), End: end})
	if err == nil || !strings.Contains(err.Error(), "total relation") {
		t.Fatalf("err %v, want an unknown total relation error", err)
	}
}

// TestSearchMessageFieldIsNotASeverityField detects a severity read of the
// message field when the binding names it as the severity field. The message
// stays the log line, even when it looks like a level name.
func TestSearchMessageFieldIsNotASeverityField(t *testing.T) {
	source := `{"t":"2026-12-21T10:05:00.000Z","m":"ERROR"}`
	severity, attrs := searchSeverity(t, source, []string{"t", "m"}, "m")
	if severity != evidence.SeverityError {
		t.Fatalf("severity %s, want the error word of the message", severity)
	}
	if attrs["severity_source"] != "text" {
		t.Fatalf("severity_source %v, want the message text, not a severity field", attrs["severity_source"])
	}
	if attrs["severity_field"] != nil {
		t.Fatalf("severity_field %v, want none for the message field", attrs["severity_field"])
	}
}

// readFixture loads one versioned upstream fixture. No test contacts a live
// service.
func readFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "upstream", "testdata", "opensearch", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// #271: the declared product decides the root marker. Each product refuses the
// root of the other one, and the message names the declared product without
// response content.
func TestProductDeclarationRefusesTheOtherRoot(t *testing.T) {
	cases := []struct {
		name    string
		product string
		root    string
		want    string
	}{
		{"elasticsearch refuses opensearch", ProductElasticsearch, readFixture(t, "root-3.10.1.json"), "not Elasticsearch"},
		{"opensearch refuses elasticsearch", ProductOpensearch, readFixture(t, "elasticsearch-root-8.15.0.json"), "not OpenSearch"},
		{"default refuses elasticsearch", "", readFixture(t, "elasticsearch-root-8.15.0.json"), "not OpenSearch"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			server := &testServer{root: test.root}

			_, err := newTestClient(t, server).Snapshot(context.Background(), "logs", test.product)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error %v does not name %q", err, test.want)
			}
			if strings.Contains(err.Error(), "You Know") || strings.Contains(err.Error(), "distribution") {
				t.Fatalf("error carries response content: %v", err)
			}
		})
	}
}

// #271: the three routes of the documented Elasticsearch fixtures replay for
// both versions of the proven range.
func TestElasticsearchFixtureReadSet(t *testing.T) {
	for _, root := range []string{"elasticsearch-root-8.15.0.json", "elasticsearch-root-9.6.0.json"} {
		t.Run(root, func(t *testing.T) {
			end := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
			server := &testServer{root: readFixture(t, root), bodies: map[string]string{
				"/_cluster/health":  readFixture(t, "elasticsearch-health-8.15.0.json"),
				"/app-logs/_search": readFixture(t, "elasticsearch-search-8.15.0.json"),
			}}
			binding := Binding{Product: ProductElasticsearch, Indices: []string{"app-logs"}, Query: "level:ERROR", TimeField: "@timestamp",
				MessageField: "message", Fields: []string{"@timestamp", "message", "level", "service"}}
			client := newTestClient(t, server)
			health, err := client.Snapshot(context.Background(), "logs", ProductElasticsearch)
			if err != nil || health.Partial || len(health.Items) != 1 || health.Items[0].Attributes["status"] != "green" {
				t.Fatalf("health %+v err %v", health, err)
			}
			window, err := client.Window(context.Background(), Options{Binding: binding, Start: end.Add(-time.Hour), End: end})
			if err != nil || window.Partial || len(window.Items) != 2 || window.Discarded != 0 {
				t.Fatalf("window %+v err %v", window, err)
			}
			if window.Items[0].Attributes["log.level"] != nil {
				t.Fatalf("a field outside the allowlist reached the evidence")
			}
		})
	}
}

// #271: a release outside the proven range is read and reported as a partial
// read, the same way the adapter reports an OpenSearch read that it cannot
// trust.
func TestElasticsearchVersionOutsideTheRangeIsPartial(t *testing.T) {
	root := strings.Replace(readFixture(t, "elasticsearch-root-8.15.0.json"), `"8.15.0"`, `"7.17.9"`, 1)
	server := &testServer{root: root, bodies: map[string]string{
		"/_cluster/health": readFixture(t, "elasticsearch-health-8.15.0.json"),
	}}
	health, err := newTestClient(t, server).Snapshot(context.Background(), "logs", ProductElasticsearch)
	if err != nil {
		t.Fatal(err)
	}
	if !health.Partial {
		t.Fatalf("a release outside the proven range is not reported: %+v", health)
	}
}

// #271 review: the product check refuses a wrong tagline, a missing tagline, a
// foreign distribution, and a missing version number. No error carries
// response content.
func TestProductCheckRefusesEveryWrongMarker(t *testing.T) {
	const (
		openSearchRoot = `{"version":{"distribution":"opensearch","number":"3.10.1"},"tagline":"The OpenSearch Project: https://opensearch.org/"}`
		elasticRoot    = `{"version":{"number":"8.15.0","build_flavor":"default"},"tagline":"You Know, for Search"}`
	)
	cases := []struct {
		name string
		root string
		want string
	}{
		{"wrong tagline", strings.Replace(elasticRoot, "You Know, for Search", "The OpenSearch Project", 1), "not Elasticsearch"},
		{"no tagline", `{"version":{"number":"8.15.0"}}`, "not Elasticsearch"},
		{"foreign distribution", strings.Replace(elasticRoot, `"number":"8.15.0"`, `"number":"8.15.0","distribution":"opensearch"`, 1), "not Elasticsearch"},
		{"no version number", `{"version":{"build_flavor":"default"},"tagline":"You Know, for Search"}`, "not Elasticsearch"},
		{"no version object", `{"tagline":"You Know, for Search"}`, "not Elasticsearch"},
		{"opensearch root under opensearch", openSearchRoot, ""},
		{"elasticsearch root under elasticsearch", elasticRoot, ""},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			product := ProductElasticsearch
			if test.name == "opensearch root under opensearch" {
				product = ProductOpensearch
			}
			server := &testServer{root: test.root, bodies: map[string]string{
				"/_cluster/health": readFixture(t, "elasticsearch-health-8.15.0.json"),
			}}
			_, err := newTestClient(t, server).Snapshot(context.Background(), "logs", product)
			if test.want == "" {
				if err != nil {
					t.Fatalf("the declared product was refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error %v does not name %q", err, test.want)
			}
			for _, content := range []string{"You Know", "The OpenSearch Project", "opensearch.org", "distribution", "8.15.0", "3.10.1"} {
				if strings.Contains(err.Error(), content) {
					t.Fatalf("the error carries response content %q: %v", content, err)
				}
			}
		})
	}
}

// #271 review: the proven range has a fixed lower and upper bound.
func TestElasticsearchProvenRange(t *testing.T) {
	cases := []struct {
		number string
		want   bool
	}{
		{"7.17.0", false},
		{"8.14.9", false},
		{"8.15.0", true},
		{"8.19.0", true},
		{"9.0.0", true},
		{"9.6.0", true},
		{"9.6.5", true},
		{"9.7.0", false},
		{"10.0.0", false},
		{"9", false},
		{"x.y", false},
		{"", false},
	}
	for _, test := range cases {
		if got := elasticVersionProven(test.number); got != test.want {
			t.Fatalf("version %q proven %v, want %v", test.number, got, test.want)
		}
	}
}
