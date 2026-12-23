package alertmanager

import (
	"context"
	"encoding/json"
	"fmt"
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

// The fixed source clock of these tests.
var readTime = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

// receiverName and buildAccount are not credentials. They are built from parts,
// so a secret scan does not read them as one.
var (
	receiverName = "am_" + "secret" + "_receiver"
	buildAccount = "am_" + "build" + "_account"
)

var statusBody = fmt.Sprintf(`{
  "cluster": {"status": "ready", "peers": []},
  "config": {"original": "global:\n  resolve_timeout: 5m\nroute:\n  receiver: %s"},
  "uptime": "2026-12-20T08:00:00Z",
  "versionInfo": {"version": "0.35.1", "revision": "abc"},
  "buildUser": "%s"
}`, receiverName, buildAccount)

// alertsBody has one active alert, one suppressed alert, and one record whose
// endsAt is in the past. The last one is the "resolved" fixture row: the API
// never returns it, and the adapter must not report it as firing.
var alertsBody = fmt.Sprintf(`[
  {
    "labels": {"alertname": "ServiceDown", "instance": "db1.example.internal", "job": "node"},
    "annotations": {"summary": "db1 is down", "runbook_url": "https://runbooks.example.internal/db"},
    "startsAt": "2026-12-22T09:00:00Z",
    "endsAt": "0001-01-01T00:00:00Z",
    "generatorURL": "https://prometheus.example.internal/graph?g0.expr=up",
    "fingerprint": "ab12cd34ef560011",
    "receivers": [{"name": "%s"}],
    "status": {"state": "active", "silencedBy": [], "inhibitedBy": ["deadbeefdeadbeef"], "mutedBy": []}
  },
  {
    "labels": {"alertname": "DiskFull", "instance": "nas.example.internal"},
    "annotations": {"summary": "disk 91%%"},
    "startsAt": "2026-12-22T10:30:00Z",
    "endsAt": "0001-01-01T00:00:00Z",
    "fingerprint": "0f0f0f0f0f0f0f0f",
    "status": {"state": "suppressed", "silencedBy": ["5b3f0f6e-1f0a-4a55-9a49-2f93f4dbb6c1"], "inhibitedBy": [], "mutedBy": []}
  },
  {
    "labels": {"alertname": "BackupStale", "instance": "backup1.example.internal"},
    "startsAt": "2026-12-22T06:00:00Z",
    "endsAt": "2026-12-22T07:00:00.434Z",
    "fingerprint": "9999888877776666",
    "status": {"state": "active", "silencedBy": [], "inhibitedBy": [], "mutedBy": []}
  }
]`, receiverName)

const silencesBody = `[
  {
    "id": "5b3f0f6e-1f0a-4a55-9a49-2f93f4dbb6c1",
    "status": {"state": "active"},
    "createdBy": "am_operator_login",
    "comment": "nightly maintenance window",
    "startsAt": "2026-12-22T10:00:00Z",
    "endsAt": "2026-12-22T14:00:00.434Z",
    "matchers": [
      {"name": "alertname", "value": "DiskFull", "isRegex": false, "isEqual": true},
      {"name": "instance", "value": "nas.example.internal", "isRegex": false, "isEqual": true}
    ]
  },
  {
    "id": "aa0c9b12-77de-4b1f-8a11-77e2aa21c001",
    "status": {"state": "expired"},
    "createdBy": "am_operator_login",
    "comment": "expired window",
    "startsAt": "2026-12-21T10:00:00Z",
    "endsAt": "2026-12-21T11:00:00Z",
    "matchers": [{"name": "alertname", "value": "OldAlert", "isRegex": false, "isEqual": true}]
  }
]`

func setup(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)
	hc := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, Now: func() time.Time { return readTime }})
	if err := hc.RegisterDestination("am", ts.URL); err != nil {
		t.Fatal(err)
	}
	eng, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &Client{HTTP: hc, DestName: "am", Redact: eng, Now: func() time.Time { return readTime }}
}

// serveFixture answers the three routes of the coverage fixture and records
// every request line.
func serveFixture(t *testing.T) (*Client, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var paths []string
	cli := setup(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		switch r.URL.Path {
		case "/api/v2/status":
			_, _ = w.Write([]byte(statusBody))
		case "/api/v2/alerts":
			_, _ = w.Write([]byte(alertsBody))
		case "/api/v2/silences":
			_, _ = w.Write([]byte(silencesBody))
		default:
			http.NotFound(w, r)
		}
	})
	return cli, &paths
}

func TestSnapshotKeepsAlertStateAndDropsFreeText(t *testing.T) {
	cli, paths := serveFixture(t)
	res, err := cli.Snapshot(context.Background(), "svc", Filters{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(*paths) != 3 {
		t.Fatalf("requests = %v, want the three v2 routes", *paths)
	}
	if len(res.Items) != 5 {
		t.Fatalf("items = %d, want 3 alerts and 2 silences", len(res.Items))
	}
	raw, _ := json.Marshal(res.Items)
	for _, dropped := range []string{
		"db1 is down", "runbooks.example.internal", "disk 91%", receiverName, buildAccount,
		"am_operator_login", "nightly maintenance window", "db1.example.internal", "nas.example.internal",
		"5b3f0f6e-1f0a-4a55-9a49-2f93f4dbb6c1", "deadbeefdeadbeef",
	} {
		if strings.Contains(string(raw), dropped) {
			t.Fatalf("evidence shows %q, which the allowlist removes: %s", dropped, raw)
		}
	}
	if !strings.Contains(string(raw), `"ends_at":"2026-12-22T14:00:00.434Z"`) {
		t.Fatalf("the silence end must keep the source precision: %s", raw)
	}
	if !strings.Contains(string(raw), "ServiceDown") {
		t.Fatalf("the alertname must stay: %s", raw)
	}
	var firing, suppressed evidence.Item
	for _, item := range res.Items {
		if item.SourceID == "" {
			t.Fatalf("item without a source id: %+v", item)
		}
		if item.Kind != evidence.KindAlertState {
			t.Fatalf("kind = %s, want alert_state", item.Kind)
		}
		if item.Source != Kind {
			t.Fatalf("source = %s, want %s", item.Source, Kind)
		}
		if !item.Untrusted {
			t.Fatalf("source text must be marked untrusted: %+v", item)
		}
		name, _ := item.Attributes["alertname"].(string)
		switch name {
		case "ServiceDown":
			firing = item
		case "DiskFull":
			suppressed = item
		}
	}
	if firing.Severity != evidence.SeverityError {
		t.Fatalf("an active alert must be an error, got %s", firing.Severity)
	}
	if suppressed.Severity != evidence.SeverityWarning {
		t.Fatalf("a suppressed alert is still active, got %s", suppressed.Severity)
	}
	ids, _ := suppressed.Attributes["silenced_by"].([]string)
	if len(ids) != 1 {
		t.Fatalf("silenced_by = %v, want one keyed silence id", suppressed.Attributes["silenced_by"])
	}
	var correlated bool
	for _, item := range res.Items {
		if item.Attributes["state"] == "active" && strings.HasPrefix(item.SourceID, "silence_") {
			if item.SourceID == ids[0] {
				correlated = true
			}
		}
	}
	if !correlated {
		t.Fatalf("the alert silence id %q does not match a silence item", ids[0])
	}
}

func TestPastEndsAtIsNeverReportedAsFiring(t *testing.T) {
	cli, _ := serveFixture(t)
	res, err := cli.Snapshot(context.Background(), "svc", Filters{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, item := range res.Items {
		if item.Attributes["alertname"] != "BackupStale" {
			continue
		}
		found = true
		if item.Severity == evidence.SeverityError || item.Severity == evidence.SeverityCritical {
			t.Fatalf("a past endsAt is not firing: %+v", item)
		}
		if item.Attributes["ends_at_passed"] != true {
			t.Fatalf("the record must state that its endsAt has passed: %v", item.Attributes)
		}
		if item.Attributes["ends_at"] != "2026-12-22T07:00:00.434Z" {
			t.Fatalf("ends_at must keep the source precision: %v", item.Attributes)
		}
		if strings.Contains(item.Summary, "active") || strings.Contains(item.Summary, "resolved") {
			t.Fatalf("a past endsAt is neither active nor resolved: %q", item.Summary)
		}
	}
	if !found {
		t.Fatal("the past-endsAt record must still be evidence")
	}
	for _, item := range res.Items {
		if item.Attributes["alertname"] == "ServiceDown" {
			if _, ok := item.Attributes["ends_at_passed"]; ok {
				t.Fatalf("a zero endsAt is not a passed end time: %v", item.Attributes)
			}
		}
	}
}

func TestReadSendsOnlyGetAndStopsAtTheFirstError(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	cli := setup(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		if r.URL.Path == "/api/v2/status" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(silencesBody))
	})
	if _, err := cli.Snapshot(context.Background(), "svc", Filters{}, 50); err == nil {
		t.Fatal("a failed status route must fail the read")
	}
	if len(paths) != 1 {
		t.Fatalf("requests = %v, want a stop at the first error", paths)
	}
	for _, p := range paths {
		if !strings.HasPrefix(p, http.MethodGet+" ") {
			t.Fatalf("request %q is not a GET", p)
		}
	}
}

func TestFiltersComeFromConfiguration(t *testing.T) {
	var uri string
	cli := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/alerts" {
			uri = r.URL.RequestURI()
		}
		switch r.URL.Path {
		case "/api/v2/status":
			_, _ = w.Write([]byte(statusBody))
		case "/api/v2/alerts", "/api/v2/silences":
			_, _ = w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	})
	if _, err := cli.Snapshot(context.Background(), "svc", Filters{Alerts: []string{`alertname="ServiceDown"`}}, 50); err != nil {
		t.Fatal(err)
	}
	want := "/api/v2/alerts?filter=alertname%3D%22ServiceDown%22"
	if uri != want {
		t.Fatalf("uri = %q, want %q", uri, want)
	}
}

func TestBudgetsBoundItemsAndLabelValues(t *testing.T) {
	long := strings.Repeat("x", 4096)
	records := make([]map[string]any, 0, 6)
	for i := 0; i < 6; i++ {
		records = append(records, map[string]any{
			"labels":      map[string]string{"alertname": "A" + string(rune('a'+i)), "instance": long},
			"startsAt":    readTime.Add(time.Duration(i) * time.Minute).Format(time.RFC3339),
			"fingerprint": "f" + string(rune('0'+i)),
			"status": map[string]any{
				"state":      "active",
				"silencedBy": []string{"s1", "s2", "s3", "s4", "s5", "s6", "s7", "s8", "s9", "s10"},
			},
		})
	}
	body, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	cli := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/status":
			_, _ = w.Write([]byte(statusBody))
		case "/api/v2/alerts":
			_, _ = w.Write(body)
		case "/api/v2/silences":
			_, _ = w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	})
	res, err := cli.Snapshot(context.Background(), "svc", Filters{}, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 3 {
		t.Fatalf("items = %d, want the bound of 3", len(res.Items))
	}
	if !res.Truncated {
		t.Fatal("a read above the record bound must report truncation")
	}
	for _, item := range res.Items {
		if item.Attributes["alertname"] == "Aa" {
			// The newest three records are Ad, Ae, and Af.
			t.Fatalf("the bound keeps the newest records, got %v", item.Attributes)
		}
		value, _ := item.Attributes["alertname"].(string)
		if len(value) > 256 {
			t.Fatalf("label value is %d bytes, want at most 256", len(value))
		}
	}
	// The label budget and the id budget cut long values.
	near := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/status":
			_, _ = w.Write([]byte(statusBody))
		case "/api/v2/alerts":
			_, _ = w.Write(body)
		case "/api/v2/silences":
			_, _ = w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	})
	all, err := near.Snapshot(context.Background(), "svc", Filters{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range all.Items {
		if !item.Truncated {
			t.Fatalf("a cut label value must mark truncation: %v", item.Attributes)
		}
		count, ok := item.Attributes["silenced_by_count"].(int)
		if !ok || count != 10 {
			t.Fatalf("silenced_by_count = %v, want the upstream count 10", item.Attributes["silenced_by_count"])
		}
		ids, _ := item.Attributes["silenced_by"].([]string)
		if len(ids) > 8 {
			t.Fatalf("silenced_by keeps %d ids, want at most 8", len(ids))
		}
	}
}

func TestWindowKeepsOnlyRecordsThatStartInside(t *testing.T) {
	cli := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/status":
			_, _ = w.Write([]byte(statusBody))
		case "/api/v2/alerts":
			_, _ = w.Write([]byte(alertsBody))
		case "/api/v2/silences":
			_, _ = w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	})
	start := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	res, err := cli.Window(context.Background(), "svc", Filters{}, start, end, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d, want the alert that started at 09:00", len(res.Items))
	}
	if res.Items[0].Attributes["alertname"] != "ServiceDown" {
		t.Fatalf("window item = %v", res.Items[0].Attributes)
	}
	if res.Items[0].WindowStart == nil || res.Items[0].WindowEnd == nil {
		t.Fatal("a window item must carry its window")
	}
}

// TestMalformedFixtureIsCounted covers the synthetic-contract fixture: one
// valid alert, one record with a wrong label type, and one record without a
// fingerprint. The valid record stays evidence.
func TestMalformedFixtureIsCounted(t *testing.T) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "upstream", "testdata", "alertmanager", "alerts-malformed-v0.35.1.json"))
	if err != nil {
		t.Fatal(err)
	}
	cli := setup(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/status":
			_, _ = w.Write([]byte(statusBody))
		case "/api/v2/alerts":
			_, _ = w.Write(body)
		case "/api/v2/silences":
			_, _ = w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	})
	res, err := cli.Snapshot(context.Background(), "media", Filters{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 || res.Discarded != 2 || res.UnknownTime != 0 {
		t.Fatalf("items=%d discarded=%d unknown=%d, want one item and two discarded records",
			len(res.Items), res.Discarded, res.UnknownTime)
	}
	if got := res.Items[0].Attributes["alertname"]; got != "ServiceDown" {
		t.Fatalf("alertname=%v", got)
	}
}

// routes answers the three v2 routes with the given bodies.
func routes(status, alerts, silences string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(map[string]string{
			statusPath: status, alertsPath: alerts, silencesPath: silences,
		}[r.URL.Path]))
	}
}

// TestMuteTimeIntervalIsNotASilence detects a time interval name that the
// evidence presents as a silence. compat.go gives mutedBy the names of the
// mute time intervals, not silence identifiers.
func TestMuteTimeIntervalIsNotASilence(t *testing.T) {
	cli := setup(t, routes(statusBody, `[{"labels":{"alertname":"A"},"startsAt":"2026-12-22T09:00:00Z","fingerprint":"aa",`+
		`"status":{"state":"suppressed","silencedBy":[],"inhibitedBy":[],"mutedBy":["office-hours"]}}]`, `[]`))
	res, err := cli.Snapshot(context.Background(), "svc", Filters{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	attributes := res.Items[0].Attributes
	if attributes["silenced_by"] != nil || attributes["silenced_by_count"] != nil || attributes["muted_by_count"] != 1 {
		t.Fatalf("attributes %+v", attributes)
	}
	if strings.Contains(fmt.Sprint(res.Items), "office-hours") {
		t.Fatal("the interval name reached the evidence")
	}
}

// TestUnknownStatesAreStated covers the default branch of the state maps. A
// value outside the documented set must read unknown and must not look
// healthy.
func TestUnknownStatesAreStated(t *testing.T) {
	alerts := `[{"labels":{"alertname":"Future"},"startsAt":"2026-12-22T09:00:00Z","fingerprint":"ff","status":{"state":"mystery"}}]`
	silences := `[{"id":"99999999-9999-4999-8999-999999999999","startsAt":"2026-12-22T07:00:00Z",` +
		`"endsAt":"2026-12-22T14:00:00Z","status":{"state":"mystery"},` +
		`"matchers":[{"name":"alertname","value":"Future","isRegex":false,"isEqual":true}]}]`
	cli := setup(t, routes(statusBody, alerts, silences))
	res, err := cli.Snapshot(context.Background(), "svc", Filters{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %d, want the alert and the silence", len(res.Items))
	}
	for _, item := range res.Items {
		if item.Attributes["state"] != "unknown" {
			t.Fatalf("state = %v, want unknown", item.Attributes["state"])
		}
		if item.Severity != evidence.SeverityUnknown {
			t.Fatalf("severity = %s, want unknown", item.Severity)
		}
	}
}

// TestStatusNeedsAClusterState detects a JSON body of another service that
// passes the API v2 check. An empty alert list would then look healthy.
func TestStatusNeedsAClusterState(t *testing.T) {
	for _, status := range []string{`{}`, `null`, `{"status":"success"}`} {
		cli := setup(t, routes(status, `[]`, `[]`))
		if _, err := cli.Snapshot(context.Background(), "svc", Filters{}, 0); err == nil {
			t.Errorf("status body %s passes the API v2 check", status)
		}
	}
}

// TestStatusBodyStaysOutOfTheSourceCache detects the running configuration of
// the server in the source cache. The status route returns it with each read.
func TestStatusBodyStaysOutOfTheSourceCache(t *testing.T) {
	server := httptest.NewServer(routes(statusBody, `[]`, `[]`))
	defer server.Close()
	hc := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, CacheTTL: time.Minute})
	if err := hc.RegisterDestination("am", server.URL); err != nil {
		t.Fatal(err)
	}
	cli := &Client{HTTP: hc, DestName: "am"}
	if _, err := cli.Snapshot(context.Background(), "svc", Filters{}, 0); err != nil {
		t.Fatal(err)
	}
	if stats := hc.Stats(); stats.Size != 2 || stats.Bytes != int64(len(`[]`)*2) {
		t.Fatalf("the cache holds %d entries and %d bytes, want the two lists only", stats.Size, stats.Bytes)
	}
}

// overlapAlerts carries one alert for each overlap case of issue #261. The
// window of the test is 08:00 to 10:00 of the read day.
var overlapAlerts = `[
  {"labels":{"alertname":"OpenBefore"},"startsAt":"2026-12-22T06:00:00Z","endsAt":"0001-01-01T00:00:00Z","fingerprint":"0a00000000000001"},
  {"labels":{"alertname":"EndsInside"},"startsAt":"2026-12-22T06:00:00Z","endsAt":"2026-12-22T09:00:00Z","fingerprint":"0a00000000000002"},
  {"labels":{"alertname":"EndsAfter"},"startsAt":"2026-12-22T06:00:00Z","endsAt":"2026-12-22T14:00:00Z","fingerprint":"0a00000000000003"},
  {"labels":{"alertname":"EndedBefore"},"startsAt":"2026-12-22T04:00:00Z","endsAt":"2026-12-22T06:00:00Z","fingerprint":"0a00000000000004"},
  {"labels":{"alertname":"StartsAtTheEnd"},"startsAt":"2026-12-22T10:00:00Z","endsAt":"0001-01-01T00:00:00Z","fingerprint":"0a00000000000005"},
  {"labels":{"alertname":"StartsAfter"},"startsAt":"2026-12-22T11:00:00Z","endsAt":"0001-01-01T00:00:00Z","fingerprint":"0a00000000000006"},
  {"labels":{"alertname":"NoStart"},"fingerprint":"0a00000000000007"}
]`

// overlapSilences carries one silence for each overlap case of issue #261.
var overlapSilences = `[
  {"id":"11111111-1111-4111-8111-111111111111","status":{"state":"active"},"startsAt":"2026-12-22T07:00:00Z","endsAt":"2026-12-22T09:00:00Z",
   "matchers":[{"name":"alertname","value":"SilenceOverlaps","isRegex":false,"isEqual":true}]},
  {"id":"22222222-2222-4222-8222-222222222222","status":{"state":"pending"},"startsAt":"2026-12-22T06:00:00Z","endsAt":"2026-12-22T11:00:00Z",
   "matchers":[{"name":"alertname","value":"SilenceSpans","isRegex":false,"isEqual":true}]},
  {"id":"33333333-3333-4333-8333-333333333333","status":{"state":"expired"},"startsAt":"2026-12-22T04:00:00Z","endsAt":"2026-12-22T07:00:00Z",
   "matchers":[{"name":"alertname","value":"SilenceEndedBefore","isRegex":false,"isEqual":true}]}
]`

// TestWindowKeepsRecordsThatOverlapTheWindow covers issue #261 for the
// Alertmanager kind: a record enters the window when its active interval
// overlaps it, and a record that starts before the window says so.
func TestWindowKeepsRecordsThatOverlapTheWindow(t *testing.T) {
	cli := setup(t, routes(statusBody, overlapAlerts, overlapSilences))
	start := time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	res, err := cli.Window(context.Background(), "svc", Filters{}, start, end, 50)
	if err != nil {
		t.Fatal(err)
	}
	if res.UnknownTime != 1 {
		t.Fatalf("unknown_time_records = %d, want the record without startsAt", res.UnknownTime)
	}
	kept := map[string]evidence.Item{}
	for _, item := range res.Items {
		name, _ := item.Attributes["alertname"].(string)
		kept[name] = item
	}
	for name, before := range map[string]bool{
		"OpenBefore": true, "EndsInside": true, "EndsAfter": true,
		"StartsAtTheEnd": false, "SilenceOverlaps": true, "SilenceSpans": true,
	} {
		item, ok := kept[name]
		if !ok {
			t.Fatalf("%s is not in the window read: %+v", name, kept)
		}
		flag, present := item.Attributes["started_before_window"]
		if before && (!present || flag != true) {
			t.Fatalf("%s must carry started_before_window: true: %+v", name, item.Attributes)
		}
		if !before && present {
			t.Fatalf("%s starts inside the window and must not carry the key: %+v", name, item.Attributes)
		}
	}
	for _, name := range []string{"EndedBefore", "StartsAfter", "SilenceEndedBefore", "NoStart"} {
		if _, ok := kept[name]; ok {
			t.Fatalf("%s must stay out of the window read", name)
		}
	}
	if len(res.Items) != 6 {
		t.Fatalf("items = %d, want 6 records that overlap the window", len(res.Items))
	}
	// The snapshot read keeps every record and marks none of them.
	snapshot, err := cli.Snapshot(context.Background(), "svc", Filters{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range snapshot.Items {
		if _, present := item.Attributes["started_before_window"]; present {
			t.Fatalf("a snapshot item carries started_before_window: %+v", item.Attributes)
		}
	}
}

// TestExpiredSilencesDoNotDisplaceActiveAlerts covers issue #266: the item
// limit selects active alerts before silences, so recent expired silences
// cannot hide an older alert that still fires.
func TestExpiredSilencesDoNotDisplaceActiveAlerts(t *testing.T) {
	alerts := `[{"labels":{"alertname":"StillFiring"},"startsAt":"2026-12-22T06:00:00Z",` +
		`"endsAt":"0001-01-01T00:00:00Z","fingerprint":"0b00000000000001"}]`
	expired := func(index int, id string) string {
		return fmt.Sprintf(`{"id":%q,"status":{"state":"expired"},"startsAt":"2026-12-22T0%d:00:00Z",`+
			`"endsAt":"2026-12-22T0%d:30:00Z","matchers":[{"name":"alertname","value":"Expired%d"}]}`,
			id, index+1, index+1, index+1)
	}
	silences := `[` +
		`{"id":"44444444-4444-4444-8444-444444444444","status":{"state":"active"},"startsAt":"2026-12-22T10:30:00Z",` +
		`"endsAt":"2026-12-22T14:00:00Z","matchers":[{"name":"alertname","value":"Silenced"}]},` +
		expired(7, "55555555-5555-4555-8555-555555555551") + `,` +
		expired(8, "55555555-5555-4555-8555-555555555552") + `,` +
		expired(9, "55555555-5555-4555-8555-555555555553") + `]`
	cli := setup(t, routes(statusBody, alerts, silences))
	res, err := cli.Snapshot(context.Background(), "svc", Filters{}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Fatal("a cut at the item limit must stay visible as truncated")
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %d, want the active alert and the active silence", len(res.Items))
	}
	if res.Items[0].Attributes["alertname"] != "StillFiring" || res.Items[1].Attributes["alertname"] != "Silenced" {
		t.Fatalf("selection = %v, %v, want the active alert then the active silence in timeline order",
			res.Items[0].Attributes["alertname"], res.Items[1].Attributes["alertname"])
	}
	if !res.Items[0].ObservedAt.Before(res.Items[1].ObservedAt) {
		t.Fatal("the timeline must stay oldest first")
	}
}

// TestUnusableTimeStaysEncodable detects a source time that JSON cannot hold.
// One such item makes the complete tool response unencodable.
func TestUnusableTimeStaysEncodable(t *testing.T) {
	cli := setup(t, routes(statusBody, `[{"labels":{},"startsAt":"9999-12-31T23:59:59-01:00","fingerprint":"aa"}]`, `[]`))
	res, err := cli.Snapshot(context.Background(), "svc", Filters{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := json.Marshal(res.Items); err != nil || res.UnknownTime != 1 {
		t.Fatalf("encode: %v, unknown times %d", err, res.UnknownTime)
	}
}

// TestWindowUsesTheCollectionTimeOfACachedBody covers the fault of FIX1 item 2:
// an endsAt between the collection time and the read time is not an observed
// end, because the same item states ends_at_passed: false.
func TestWindowUsesTheCollectionTimeOfACachedBody(t *testing.T) {
	alerts := `[{"labels":{"alertname":"TimeoutAfterCollection"},"startsAt":"2026-12-22T06:00:00Z",` +
		`"endsAt":"2026-12-22T12:30:00Z","fingerprint":"0c00000000000001"}]`
	server := httptest.NewServer(routes(statusBody, alerts, `[]`))
	defer server.Close()
	hc := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, CacheTTL: 10 * time.Minute,
		Now: func() time.Time { return readTime }})
	if err := hc.RegisterDestination("am", server.URL); err != nil {
		t.Fatal(err)
	}
	eng, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	cli := &Client{HTTP: hc, DestName: "am", Redact: eng, Now: func() time.Time { return readTime }}
	if _, err := cli.Snapshot(context.Background(), "svc", Filters{}, 10); err != nil {
		t.Fatal(err)
	}
	// The second read comes from the cache: the body keeps the collection time.
	cli.Now = func() time.Time { return readTime.Add(90 * time.Minute) }
	res, err := cli.Window(context.Background(), "svc", Filters{},
		readTime.Add(50*time.Minute), readTime.Add(80*time.Minute), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d, want the alert whose endsAt is still a timeout", len(res.Items))
	}
	item := res.Items[0]
	if passed, _ := item.Attributes["ends_at_passed"].(bool); passed {
		t.Fatal("the item claims ends_at_passed and also stays in the window")
	}
	if flag, _ := item.Attributes["started_before_window"].(bool); !flag {
		t.Fatalf("started_before_window missing: %+v", item.Attributes)
	}
}

// TestActiveSilenceEndsAfterTheWindow covers FIX1 item 3: an active silence
// keeps an endsAt in the future, and it enters a window that it spans.
func TestActiveSilenceEndsAfterTheWindow(t *testing.T) {
	silences := `[{"id":"66666666-6666-4666-8666-666666666666","status":{"state":"active"},` +
		`"startsAt":"2026-12-22T07:00:00Z","endsAt":"2026-12-22T15:00:00Z",` +
		`"matchers":[{"name":"alertname","value":"ActiveSpans","isRegex":false,"isEqual":true}]}]`
	cli := setup(t, routes(statusBody, `[]`, silences))
	res, err := cli.Window(context.Background(), "svc", Filters{},
		time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC), time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d, want the active silence", len(res.Items))
	}
	item := res.Items[0]
	if state, _ := item.Attributes["state"].(string); state != "active" {
		t.Fatalf("state = %v", item.Attributes["state"])
	}
	if flag, _ := item.Attributes["started_before_window"].(bool); !flag {
		t.Fatalf("started_before_window missing: %+v", item.Attributes)
	}
}

// TestPendingSilenceAfterTheWindowStaysOut covers the second half of FIX1 item
// 3: a pending silence that starts after the window end is not evidence of the
// window, although its state is not expired.
func TestPendingSilenceAfterTheWindowStaysOut(t *testing.T) {
	silences := `[{"id":"77777777-7777-4777-8777-777777777777","status":{"state":"pending"},` +
		`"startsAt":"2026-12-22T12:00:00Z","endsAt":"2026-12-22T13:00:00Z",` +
		`"matchers":[{"name":"alertname","value":"PendingLater","isRegex":false,"isEqual":true}]}]`
	cli := setup(t, routes(statusBody, `[]`, silences))
	res, err := cli.Window(context.Background(), "svc", Filters{},
		time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC), time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 0 {
		t.Fatalf("items = %d, want no item for a silence that starts after the window", len(res.Items))
	}
}

// TestSelectionKeepsTheFiringAlertOverALaterPastEndsAtAlert proves the class
// order of the alerts. The alert whose endsAt has passed is
// newer, so a cut that uses only the source time keeps the wrong one.
func TestSelectionKeepsTheFiringAlertOverALaterPastEndsAtAlert(t *testing.T) {
	alerts := `[` +
		`{"labels":{"alertname":"Firing"},"startsAt":"2026-12-22T06:00:00Z","endsAt":"0001-01-01T00:00:00Z","fingerprint":"0d00000000000001"},` +
		`{"labels":{"alertname":"PastEnds"},"startsAt":"2026-12-22T09:00:00Z","endsAt":"2026-12-22T09:30:00Z","fingerprint":"0d00000000000002"}]`
	cli := setup(t, routes(statusBody, alerts, `[]`))
	res, err := cli.Snapshot(context.Background(), "svc", Filters{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(res.Items))
	}
	if got := res.Items[0].Attributes["alertname"]; got != "Firing" {
		t.Fatalf("kept %v, want the alert that still fires", got)
	}
}

// TestRequestedBoundClampsToClientMaxItems detects a requested bound above the
// client budget that raises the record bound. The configured budget wins.
func TestRequestedBoundClampsToClientMaxItems(t *testing.T) {
	alerts := `[` +
		`{"labels":{"alertname":"One"},"startsAt":"2026-12-22T06:00:00Z","fingerprint":"f1"},` +
		`{"labels":{"alertname":"Two"},"startsAt":"2026-12-22T07:00:00Z","fingerprint":"f2"},` +
		`{"labels":{"alertname":"Three"},"startsAt":"2026-12-22T08:00:00Z","fingerprint":"f3"}]`
	cli := setup(t, routes(statusBody, alerts, `[]`))
	cli.MaxItems = 2
	res, err := cli.Snapshot(context.Background(), "svc", Filters{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 || !res.Truncated {
		t.Fatalf("items = %d truncated = %t, want the client bound of 2", len(res.Items), res.Truncated)
	}
}

// TestTimelineStaysOldestFirstAtTheCut proves the timeline order after
// the cut. The active alert is newer than the active silence, so a
// selection that is not re-sorted returns newest first.
func TestTimelineStaysOldestFirstAtTheCut(t *testing.T) {
	alerts := `[{"labels":{"alertname":"Firing"},"startsAt":"2026-12-22T10:00:00Z",` +
		`"endsAt":"0001-01-01T00:00:00Z","fingerprint":"0e00000000000001"}]`
	silences := `[{"id":"88888888-8888-4888-8888-888888888888","status":{"state":"active"},` +
		`"startsAt":"2026-12-22T07:00:00Z","endsAt":"2026-12-22T15:00:00Z",` +
		`"matchers":[{"name":"alertname","value":"SilenceInWindow"}]}]`
	cli := setup(t, routes(statusBody, alerts, silences))
	res, err := cli.Snapshot(context.Background(), "svc", Filters{}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(res.Items))
	}
	if !res.Items[0].ObservedAt.Before(res.Items[1].ObservedAt) {
		t.Fatalf("timeline order is %s then %s, want oldest first",
			res.Items[0].ObservedAt, res.Items[1].ObservedAt)
	}
	if got := res.Items[0].Attributes["alertname"]; got != "SilenceInWindow" {
		t.Fatalf("the oldest item is %v, want the silence", got)
	}
}
