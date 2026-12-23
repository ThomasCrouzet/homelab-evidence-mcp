package proxmoxbackup

import (
	"context"
	"encoding/json"
	"errors"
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

const fixtureT0 = 1795089600

var readTime = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

// fakeCredential is built from parts, so a secret scan does not read the test
// source as one credential.
var fakeCredential = strings.Repeat("pb", 2) + "_" + "fak" + "ecredential"

type testServer struct {
	client *Client
	mu     sync.Mutex
	lines  []string
	auth   []string
	nonGET int
}

func newTestServer(t *testing.T, handler http.HandlerFunc) *testServer {
	t.Helper()
	server := &testServer{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		server.mu.Lock()
		server.lines = append(server.lines, r.Method+" "+r.URL.RequestURI())
		server.auth = append(server.auth, r.Header.Get("Authorization"))
		if r.Method != http.MethodGet {
			server.nonGET++
		}
		server.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(ts.Close)
	hc := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, Now: func() time.Time { return readTime }})
	if err := hc.RegisterDestination("pbs", ts.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	server.client = &Client{
		HTTP:     hc,
		DestName: "pbs",
		Headers:  map[string]string{"Authorization": "PBSAPIToken reader@pbs!audit:" + fakeCredential},
		Redact:   engine,
		Now:      func() time.Time { return readTime },
		MaxItems: 200,
	}
	return server
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "upstream", "testdata", "proxmox-backup", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func fixtureHandler(t *testing.T, usage, admin, tasks []byte) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case usagePath:
			_, _ = w.Write(usage)
		case datastorePath:
			_, _ = w.Write(admin)
		case "/nodes/node-a/tasks":
			_, _ = w.Write(tasks)
		default:
			http.NotFound(w, r)
		}
	}
}

func decodeItem(t *testing.T, item evidence.Item) string {
	t.Helper()
	raw, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSnapshotFromFixtures(t *testing.T) {
	server := newTestServer(t, fixtureHandler(t,
		fixture(t, "datastore-usage-4.2.15-1.json"),
		fixture(t, "datastore-admin-4.2.15-1.json"), nil))
	result, err := server.client.Snapshot(context.Background(), "backups", "store-a")
	if err != nil {
		t.Fatal(err)
	}
	if result.Partial || result.Truncated || result.Discarded != 0 {
		t.Fatalf("unexpected coverage %+v", result)
	}
	if len(result.Items) != 1 {
		t.Fatalf("items=%d", len(result.Items))
	}
	item := result.Items[0]
	if item.Kind != evidence.KindResourceState || item.Severity != evidence.SeverityInfo || item.Summary != "proxmox_backup datastore available" {
		t.Fatalf("item %+v", item)
	}
	if !item.ObservedAt.Equal(readTime) || !item.RetrievedAt.Equal(readTime) {
		t.Fatalf("times observed=%s retrieved=%s", item.ObservedAt, item.RetrievedAt)
	}
	if item.Attributes["total_bytes"] != int64(1000000000000) || item.Attributes["used_bytes"] != int64(400000000000) || item.Attributes["avail_bytes"] != int64(600000000000) {
		t.Fatalf("sizes %+v", item.Attributes)
	}
	if item.Attributes["backend_type"] != "filesystem" || item.Attributes["maintenance_known"] != true || item.Attributes["source_time_known"] != false {
		t.Fatalf("attrs %+v", item.Attributes)
	}
	raw := decodeItem(t, item)
	for _, forbidden := range []string{"store-a", "store-other", "fixture comment", "mounted"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("the item shows %q: %s", forbidden, raw)
		}
	}
	server.mu.Lock()
	lines := append([]string(nil), server.lines...)
	auth := append([]string(nil), server.auth...)
	server.mu.Unlock()
	if len(lines) != 2 || lines[0] != "GET /status/datastore-usage" || lines[1] != "GET /admin/datastore" {
		t.Fatalf("requests %v", lines)
	}
	for _, header := range auth {
		if header != "PBSAPIToken reader@pbs!audit:"+fakeCredential {
			t.Fatalf("authorization header is not the PBS API token: %q", header)
		}
		if strings.Contains(raw, header) || strings.Contains(raw, fakeCredential) {
			t.Fatalf("the item shows the authorization header or secret: %s", raw)
		}
	}
	if server.nonGET != 0 {
		t.Fatalf("non-GET=%d", server.nonGET)
	}
}

func TestSnapshotErrorRowIsPartial(t *testing.T) {
	usage := `{"data":[{"store":"store-a","total":1000,"used":900,"avail":-1,"backend-type":"filesystem","error":"device did not answer"}]}`
	admin := `{"data":[{"store":"store-a","maintenance":null}]}`
	server := newTestServer(t, fixtureHandler(t, []byte(usage), []byte(admin), nil))
	result, err := server.client.Snapshot(context.Background(), "backups", "store-a")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Partial {
		t.Fatalf("a row with error must be partial: %+v", result)
	}
	item := result.Items[0]
	if item.Severity != evidence.SeverityError || item.Summary != "proxmox_backup datastore error" {
		t.Fatalf("item %+v", item)
	}
	if item.Attributes["datastore_error"] != true || item.Attributes["avail_unavailable"] != true {
		t.Fatalf("attrs %+v", item.Attributes)
	}
	if _, ok := item.Attributes["avail_bytes"]; ok {
		t.Fatalf("-1 is not a byte count: %+v", item.Attributes)
	}
	raw := decodeItem(t, item)
	if strings.Contains(raw, "device did not answer") {
		t.Fatalf("the item shows the source error text: %s", raw)
	}
}

func TestSnapshotMaintenanceAndMissingAdmin(t *testing.T) {
	for _, tc := range []struct {
		raw       string
		want      string
		severity  evidence.Severity
		wantAttrs any
	}{
		{`"read-only"`, "read-only", evidence.SeverityWarning, "read-only"},
		{`"type=offline"`, "offline", evidence.SeverityWarning, "offline"},
		{`"type=read-only,message=type=offline"`, "read-only", evidence.SeverityWarning, "read-only"},
		{`"delete,message=x"`, "delete", evidence.SeverityWarning, "delete"},
		{`"type=unmount"`, "unmount", evidence.SeverityWarning, "unmount"},
		{`"type=s3-refresh"`, "s3-refresh", evidence.SeverityWarning, "s3-refresh"},
		{`"type=new-upstream-mode"`, "other", evidence.SeverityWarning, "other"},
		{`"message=x"`, "unknown", evidence.SeverityWarning, "unknown"},
	} {
		usage := fixture(t, "datastore-usage-4.2.15-1.json")
		admin := fmt.Sprintf(`{"data":[{"store":"store-a","maintenance":%s}]}`, tc.raw)
		server := newTestServer(t, fixtureHandler(t, usage, []byte(admin), nil))
		result, err := server.client.Snapshot(context.Background(), "backups", "store-a")
		if err != nil {
			t.Errorf("%s: %v", tc.raw, err)
			continue
		}
		item := result.Items[0]
		if item.Severity != tc.severity || item.Attributes["maintenance"] != tc.wantAttrs {
			t.Errorf("%s: severity=%s attrs=%+v", tc.raw, item.Severity, item.Attributes)
		}
		if item.Summary != "proxmox_backup datastore maintenance "+tc.want {
			t.Errorf("%s: summary=%q", tc.raw, item.Summary)
		}
		raw := decodeItem(t, item)
		if strings.Contains(raw, "new-upstream-mode") {
			t.Errorf("unknown maintenance type reached evidence: %s", raw)
		}
	}

	usage := fixture(t, "datastore-usage-4.2.15-1.json")
	admin := `{"data":[{"store":"store-other","maintenance":null}]}`
	server := newTestServer(t, fixtureHandler(t, usage, []byte(admin), nil))
	result, err := server.client.Snapshot(context.Background(), "backups", "store-a")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Partial || result.Items[0].Attributes["maintenance_known"] != false {
		t.Fatalf("missing maintenance row must be partial: %+v", result)
	}
}

func TestSnapshotUnmatchedAndStrictDecode(t *testing.T) {
	usage := `{"data":[{"store":"store-other","total":1,"used":1,"avail":0}]}`
	admin := `{"data":[{"store":"store-a","maintenance":null}]}`
	server := newTestServer(t, fixtureHandler(t, []byte(usage), []byte(admin), nil))
	_, err := server.client.Snapshot(context.Background(), "backups", "store-a")
	var reason reasonError
	if !errors.As(err, &reason) || reason.Reason() != "unmatched_binding" {
		t.Fatalf("error %v, want unmatched_binding", err)
	}

	for _, body := range []string{`null`, `{"data":null}`, `[]`, `{"data":[{"store":42}]}`, `{"note":"no data"}`} {
		server := newTestServer(t, fixtureHandler(t, []byte(body), []byte(admin), nil))
		if _, err := server.client.Snapshot(context.Background(), "backups", "store-a"); err == nil {
			t.Errorf("body %s: want error", body)
		}
	}
}

func TestSnapshotSecondReadDoesNotCacheConfiguration(t *testing.T) {
	server := newTestServer(t, fixtureHandler(t,
		fixture(t, "datastore-usage-4.2.15-1.json"),
		fixture(t, "datastore-admin-4.2.15-1.json"), nil))
	if _, err := server.client.Snapshot(context.Background(), "backups", "store-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := server.client.Snapshot(context.Background(), "backups", "store-a"); err != nil {
		t.Fatal(err)
	}
	server.mu.Lock()
	lines := append([]string(nil), server.lines...)
	server.mu.Unlock()
	usageCount, adminCount := 0, 0
	for _, line := range lines {
		if strings.HasSuffix(line, usagePath) {
			usageCount++
		}
		if strings.HasSuffix(line, datastorePath) {
			adminCount++
		}
	}
	if adminCount != 2 {
		// The datastore list carries configuration and must not be cached.
		t.Fatalf("datastore list reads=%d, want 2: %v", adminCount, lines)
	}
	if usageCount == 0 {
		t.Fatalf("usage route was not read: %v", lines)
	}
}

func TestSnapshotEstimatedFullAndOutOfRange(t *testing.T) {
	for _, tc := range []struct {
		epoch  string
		valid  bool
		past   bool
		hasVal bool
	}{
		{"1798761600", true, false, true},
		{"1700000000", true, true, true},
		{"0", true, true, false}, // the upstream value for no estimated date
		{"999999999999", false, false, false},
		{"-5", false, false, false},
	} {
		usage := fmt.Sprintf(`{"data":[{"store":"store-a","total":1000,"used":1,"avail":999,"estimated-full-date":%s}]}`, tc.epoch)
		admin := `{"data":[{"store":"store-a","maintenance":null}]}`
		server := newTestServer(t, fixtureHandler(t, []byte(usage), []byte(admin), nil))
		result, err := server.client.Snapshot(context.Background(), "backups", "store-a")
		if err != nil {
			t.Errorf("epoch %s: %v", tc.epoch, err)
			continue
		}
		attrs := result.Items[0].Attributes
		_, hasValue := attrs["estimated_full_at"]
		if hasValue != tc.hasVal {
			t.Errorf("epoch %s: has value=%t", tc.epoch, hasValue)
		}
		if tc.valid && attrs["estimated_full_past"] != tc.past {
			t.Errorf("epoch %s: past=%v", tc.epoch, attrs["estimated_full_past"])
		}
		if !tc.valid && attrs["estimated_full_invalid"] != true {
			t.Errorf("epoch %s: invalid flag missing: %+v", tc.epoch, attrs)
		}
	}
}

func TestTaskStatesFromFixtures(t *testing.T) {
	cases := []struct {
		name        string
		fixture     string
		wantItems   int
		wantKind    evidence.Kind
		wantState   string
		wantSever   evidence.Severity
		wantSummary string
	}{
		{"success", "tasks-success-4.2.15-1.json", 1, evidence.KindEvent, "ok", evidence.SeverityInfo, "proxmox_backup task backup ok"},
		{"failed", "tasks-failed-4.2.15-1.json", 1, evidence.KindCronCheck, "error", evidence.SeverityError, "proxmox_backup task backup error"},
		{"warnings", "tasks-warnings-4.2.15-1.json", 1, evidence.KindEvent, "warning", evidence.SeverityWarning, "proxmox_backup task prune warning"},
		{"running", "tasks-running-4.2.15-1.json", 1, evidence.KindEvent, "running", evidence.SeverityInfo, "proxmox_backup task backup running"},
		{"empty", "tasks-empty-4.2.15-1.json", 0, "", "", "", ""},
		{"stale", "tasks-stale-4.2.15-1.json", 1, evidence.KindEvent, "ok", evidence.SeverityInfo, "proxmox_backup task backup ok"},
	}
	start := time.Unix(fixtureT0-20*86400, 0).UTC()
	end := time.Unix(fixtureT0+3600, 0).UTC()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			usage := fixture(t, "datastore-usage-4.2.15-1.json")
			admin := fixture(t, "datastore-admin-4.2.15-1.json")
			tasks := fixture(t, tc.fixture)
			server := newTestServer(t, fixtureHandler(t, usage, admin, tasks))
			result, err := server.client.Window(context.Background(), "backups", "store-a", "node-a", start, end, 100, 100, 720*time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			if !result.RetentionLimited {
				t.Fatalf("task read must be retention limited: %+v", result)
			}
			if len(result.Items) != tc.wantItems {
				t.Fatalf("items=%d, want %d", len(result.Items), tc.wantItems)
			}
			if tc.wantItems == 0 {
				return
			}
			item := result.Items[0]
			if item.Kind != tc.wantKind || item.Attributes["state"] != tc.wantState || item.Severity != tc.wantSever || item.Summary != tc.wantSummary {
				t.Fatalf("item %+v", item)
			}
			wantStart := time.Unix(fixtureT0, 0).UTC()
			if tc.name == "stale" {
				wantStart = time.Unix(fixtureT0-10*86400, 0).UTC()
			}
			if !item.ObservedAt.Equal(wantStart) {
				t.Fatalf("observed_at %s, want %s", item.ObservedAt, wantStart)
			}
			if item.Kind == evidence.KindCronCheck && item.Freshness == evidence.FreshnessMissing {
				t.Fatalf("a failed task keeps its time: %+v", item)
			}
			raw := decodeItem(t, item)
			for _, forbidden := range []string{"UPID:node-a", "reader@pbs", "audit", "guest backup failed", "store-a"} {
				if strings.Contains(raw, forbidden) {
					t.Fatalf("item shows %q: %s", forbidden, raw)
				}
			}
			if !strings.HasPrefix(item.SourceID, "task_") || len(item.SourceID) > 128 {
				t.Fatalf("source id %q", item.SourceID)
			}
			if tc.name == "success" || tc.name == "stale" {
				if item.Attributes["last_successful_backup"] != "observed" {
					t.Fatalf("last successful backup attribute missing: %+v", item.Attributes)
				}
				age, ok := item.Attributes["last_successful_backup_age_seconds"].(int64)
				if !ok || age <= 0 {
					t.Fatalf("age %v", item.Attributes["last_successful_backup_age_seconds"])
				}
				if tc.name == "stale" && age < 10*86400 {
					t.Fatalf("stale backup age=%d", age)
				}
			} else if item.Attributes["last_successful_backup"] != "missing_in_read_window" {
				if tc.name != "failed" || item.Attributes["last_successful_backup"] != "not_read_for_failed_crons" {
					t.Fatalf("missing backup must stay missing: %+v", item.Attributes)
				}
			}
		})
	}
}

func TestTasksExactSourceTimeAndOrder(t *testing.T) {
	usage := fixture(t, "datastore-usage-4.2.15-1.json")
	admin := fixture(t, "datastore-admin-4.2.15-1.json")
	body := fmt.Sprintf(`{"data":[
	  {"upid":"UPID:node-a:2:0:%d:backup:store-a:102:reader@pbs!audit:","node":"localhost","starttime":%d,"worker_type":"backup","status":"OK"},
	  {"upid":"UPID:node-a:1:0:%d:backup:store-a:101:reader@pbs!audit:","node":"localhost","starttime":%d,"worker_type":"backup","status":"OK"}
	]}`, fixtureT0, fixtureT0, fixtureT0-60, fixtureT0-60)
	server := newTestServer(t, fixtureHandler(t, usage, admin, []byte(body)))
	start := time.Unix(fixtureT0-3600, 0).UTC()
	end := time.Unix(fixtureT0+3600, 0).UTC()
	result, err := server.client.Window(context.Background(), "backups", "store-a", "node-a", start, end, 100, 100, 720*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 {
		t.Fatalf("items=%d", len(result.Items))
	}
	if result.Items[0].Order != 0 || result.Items[1].Order != 1 {
		t.Fatalf("order %d %d", result.Items[0].Order, result.Items[1].Order)
	}
	if !result.Items[0].ObservedAt.Equal(time.Unix(fixtureT0-60, 0).UTC()) || !result.Items[1].ObservedAt.Equal(time.Unix(fixtureT0, 0).UTC()) {
		t.Fatalf("times %s %s", result.Items[0].ObservedAt, result.Items[1].ObservedAt)
	}
	if result.Items[1].Attributes["source_time_known"] != true || result.Items[1].Attributes["source_zone_known"] != true {
		t.Fatalf("source time attrs %+v", result.Items[1].Attributes)
	}
}

func TestCronsFiltersAndQueries(t *testing.T) {
	usage := fixture(t, "datastore-usage-4.2.15-1.json")
	admin := fixture(t, "datastore-admin-4.2.15-1.json")
	start := time.Unix(fixtureT0-3600, 0).UTC()
	end := time.Unix(fixtureT0+3600, 0).UTC()
	for _, tc := range []struct {
		name      string
		tasks     string
		wantItems int
	}{
		{"success only", string(fixture(t, "tasks-success-4.2.15-1.json")), 0},
		{"failed", string(fixture(t, "tasks-failed-4.2.15-1.json")), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := newTestServer(t, fixtureHandler(t, usage, admin, []byte(tc.tasks)))
			result, err := server.client.Crons(context.Background(), "backups", "store-a", "node-a", start, end, 100, 100, 720*time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Items) != tc.wantItems {
				t.Fatalf("items=%d", len(result.Items))
			}
			server.mu.Lock()
			line := server.lines[0]
			server.mu.Unlock()
			parsed, err := url.ParseRequestURI(strings.TrimPrefix(line, "GET "))
			if err != nil {
				t.Fatal(err)
			}
			query := parsed.Query()
			if query.Get("errors") != "1" || query.Get("store") != "store-a" || query.Get("limit") != "101" || query.Get("since") != fmt.Sprint(start.Add(-24*time.Hour).Unix()) || query.Get("until") != fmt.Sprint(end.Unix()) {
				t.Fatalf("query %v from %s", query, line)
			}
		})
	}
}

func TestTaskBoundAndOneAbove(t *testing.T) {
	usage := fixture(t, "datastore-usage-4.2.15-1.json")
	admin := fixture(t, "datastore-admin-4.2.15-1.json")
	makeBody := func(count int) []byte {
		entries := make([]string, 0, count)
		for index := 0; index < count; index++ {
			entries = append(entries, fmt.Sprintf(`{"upid":"UPID:node-a:%d:0:%d:backup:store-a:10%d:reader@pbs!audit:","node":"localhost","starttime":%d,"worker_type":"backup","status":"OK"}`, index, fixtureT0, index, fixtureT0-index))
		}
		return []byte(`{"data":[` + strings.Join(entries, ",") + `]}`)
	}
	start := time.Unix(fixtureT0-3600, 0).UTC()
	end := time.Unix(fixtureT0+3600, 0).UTC()
	for _, tc := range []struct {
		name      string
		count     int
		max       int
		taskLimit int
		wantItems int
		wantCut   bool
	}{
		{"limit 1, one record", 1, 1, 100, 1, false},
		{"limit 1, two records", 2, 1, 100, 1, true},
		{"binding limit 1, one record", 1, 100, 1, 1, false},
		{"binding limit 1, two records", 2, 100, 1, 1, true},
		{"binding 2, two records", 2, 100, 2, 2, false},
		{"binding 2, three records", 3, 100, 2, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := newTestServer(t, fixtureHandler(t, usage, admin, makeBody(tc.count)))
			result, err := server.client.Window(context.Background(), "backups", "store-a", "node-a", start, end, tc.max, tc.taskLimit, 720*time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Items) != tc.wantItems || result.Truncated != tc.wantCut {
				t.Fatalf("items=%d truncated=%t, want %d %t", len(result.Items), result.Truncated, tc.wantItems, tc.wantCut)
			}
			bound := tc.max
			if tc.taskLimit < bound {
				bound = tc.taskLimit
			}
			server.mu.Lock()
			line := server.lines[0]
			server.mu.Unlock()
			if !strings.Contains(line, "limit="+fmt.Sprint(bound+1)) {
				t.Fatalf("request %s, want page bound+1=%d", line, bound+1)
			}
		})
	}
}

func TestTaskWindowClampAndRange(t *testing.T) {
	usage := fixture(t, "datastore-usage-4.2.15-1.json")
	admin := fixture(t, "datastore-admin-4.2.15-1.json")
	tasks := fixture(t, "tasks-success-4.2.15-1.json")
	server := newTestServer(t, fixtureHandler(t, usage, admin, tasks))
	start := time.Unix(fixtureT0-24*3600, 0).UTC()
	end := time.Unix(fixtureT0+3600, 0).UTC()
	result, err := server.client.Window(context.Background(), "backups", "store-a", "node-a", start, end, 100, 100, 2*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !result.WindowClamped || len(result.Items) != 1 {
		t.Fatalf("clamp %+v items=%d", result, len(result.Items))
	}
	wantStart := end.Add(-2 * time.Hour).Format(time.RFC3339)
	if result.Items[0].Attributes["backup_window_start"] != wantStart {
		t.Fatalf("window start %v, want %s", result.Items[0].Attributes["backup_window_start"], wantStart)
	}
	if result.Items[0].Attributes["window_clamped"] != true {
		t.Fatalf("clamp attribute missing: %+v", result.Items[0].Attributes)
	}

	year1969 := time.Date(1969, 12, 31, 0, 0, 0, 0, time.UTC)
	if _, err := server.client.Window(context.Background(), "backups", "store-a", "node-a", year1969, end, 100, 100, time.Hour); err == nil {
		t.Fatal("want an error for a year before 1970")
	}
	year10000 := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := server.client.Window(context.Background(), "backups", "store-a", "node-a", start, year10000, 100, 100, time.Hour); err == nil {
		t.Fatal("want an error for a year after 9999")
	}
	if _, err := server.client.Window(context.Background(), "backups", "store-a", "node-a", end, start, 100, 100, time.Hour); err == nil {
		t.Fatal("want an error for an empty window")
	}
}

// TestTaskStatesFollowTheUpstreamText uses the texts of the TaskState Display
// implementation. An error is the raw message, without a prefix.
func TestTaskStatesFollowTheUpstreamText(t *testing.T) {
	for _, tc := range []struct {
		fields string
		want   string
	}{
		{`"endtime":1795089660,"status":"OK"`, "ok"},
		{`"endtime":1795089660,"status":"unknown"`, "unknown"},
		{`"endtime":1795089660,"status":"WARNINGS: 3"`, "warning"},
		{`"endtime":1795089660,"status":"connection reset by peer"`, "error"},
		{`"endtime":1795089660,"status":"Warning: this is an error message"`, "error"},
		{`"endtime":1795089660`, "unknown"},
		{`"pid":1`, "running"},
	} {
		body := fmt.Sprintf(`{"data":[{"upid":"UPID:a","node":"localhost","starttime":%d,"worker_type":"backup",%s}]}`, fixtureT0, tc.fields)
		result := readTasks(t, body, 100, 720*time.Hour, false)
		if len(result.Items) != 1 || result.Items[0].Attributes["state"] != tc.want {
			t.Errorf("%s: items %+v, want state %s", tc.fields, result.Items, tc.want)
			continue
		}
		item := result.Items[0]
		wantSeverity := evidence.SeverityInfo
		switch tc.want {
		case "error":
			wantSeverity = evidence.SeverityError
		case "warning":
			wantSeverity = evidence.SeverityWarning
		case "unknown":
			wantSeverity = evidence.SeverityUnknown
		}
		if item.Severity != wantSeverity {
			t.Errorf("%s: severity = %s, want %s", tc.fields, item.Severity, wantSeverity)
		}
		current, hasCurrent := item.Attributes["current"]
		switch tc.want {
		case "running":
			if !hasCurrent || current != true {
				t.Errorf("%s: current = %v, present = %t, want true", tc.fields, current, hasCurrent)
			}
		case "ok":
			if !hasCurrent || current != false {
				t.Errorf("%s: current = %v, present = %t, want false", tc.fields, current, hasCurrent)
			}
		case "unknown":
			if hasCurrent {
				t.Errorf("%s: an unknown task states current=%v", tc.fields, current)
			}
		}
		if raw := decodeItem(t, result.Items[0]); strings.Contains(raw, "reset by peer") || strings.Contains(raw, "error message") {
			t.Errorf("the item shows the upstream message: %s", raw)
		}
	}
}

// readTasks reads one task list body for the configured node node-a.
func readTasks(t *testing.T, body string, limit int, span time.Duration, failedOnly bool) Result {
	t.Helper()
	server := newTestServer(t, fixtureHandler(t, nil, nil, []byte(body)))
	read := server.client.Window
	if failedOnly {
		read = server.client.Crons
	}
	result, err := read(context.Background(), "backups", "store-a", "node-a",
		time.Unix(fixtureT0-3600, 0).UTC(), time.Unix(fixtureT0+3600, 0).UTC(), limit, limit, span)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// TestFailedTaskReachesFailedCrons detects a failed task that failed_crons
// drops, because the server sends the raw message and the node localhost.
func TestFailedTaskReachesFailedCrons(t *testing.T) {
	result := readTasks(t, string(fixture(t, "tasks-failed-4.2.15-1.json")), 100, 720*time.Hour, true)
	if len(result.Items) != 1 || result.Discarded != 0 || result.Items[0].Severity != evidence.SeverityError {
		t.Fatalf("discarded=%d items %+v, want one failed task", result.Discarded, result.Items)
	}
}

// TestCronsReportAPageOfOtherStates proves the truncation report. The errors
// filter removes only the OK state, so other states use the limit.
func TestCronsReportAPageOfOtherStates(t *testing.T) {
	for _, status := range []string{`,"endtime":1795089660,"status":"WARNINGS: 1"`, `,"endtime":1795089660,"status":"unknown"`, ""} {
		rows := make([]string, 3)
		for index := range rows {
			rows[index] = fmt.Sprintf(`{"upid":"UPID:%d","node":"localhost","starttime":%d,"worker_type":"prunejob"%s}`, index, fixtureT0, status)
		}
		result := readTasks(t, `{"data":[`+strings.Join(rows, ",")+`]}`, 2, 720*time.Hour, true)
		if len(result.Items) != 0 || !result.Truncated {
			t.Errorf("%s: items=%d truncated=%t, want no item and a truncated read", status, len(result.Items), result.Truncated)
		}
	}
}

// TestIncompleteReadDoesNotDenyABackup detects a claim about a missing backup
// from a read that did not see each task.
func TestIncompleteReadDoesNotDenyABackup(t *testing.T) {
	failed := `{"upid":"UPID:%d","node":"localhost","starttime":%d,"worker_type":"backup","endtime":1795089660,"status":"failure"}`
	cut := fmt.Sprintf(`{"data":[`+failed+`,`+failed+`]}`, 1, fixtureT0, 2, fixtureT0-60)
	invalid := fmt.Sprintf(`{"data":[`+failed+`,{"node":"localhost","worker_type":"backup"}]}`, 1, fixtureT0)
	for name, result := range map[string]Result{
		"truncated": readTasks(t, cut, 1, 720*time.Hour, false),
		"discarded": readTasks(t, invalid, 100, 720*time.Hour, false),
	} {
		if len(result.Items) != 1 || result.Items[0].Attributes["last_successful_backup"] != "unknown_incomplete_read" {
			t.Errorf("%s: %+v", name, result.Items)
		}
	}
}

// TestSnapshotWithoutUsageIsNotAvailable uses the rows that the server sends
// without a size and without an error text.
func TestSnapshotWithoutUsageIsNotAvailable(t *testing.T) {
	for _, tc := range []struct {
		mount    string
		summary  string
		severity evidence.Severity
		partial  bool
	}{
		{"notmounted", "proxmox_backup datastore not mounted", evidence.SeverityWarning, false},
		{"nonremovable", "proxmox_backup datastore state unknown", evidence.SeverityUnknown, true},
	} {
		usage := fmt.Sprintf(`{"data":[{"store":"store-a","mount-status":%q,"backend-type":"filesystem"}]}`, tc.mount)
		server := newTestServer(t, fixtureHandler(t, []byte(usage), []byte(`{"data":[{"store":"store-a"}]}`), nil))
		result, err := server.client.Snapshot(context.Background(), "backups", "store-a")
		if err != nil {
			t.Fatal(err)
		}
		item := result.Items[0]
		if item.Summary != tc.summary || item.Severity != tc.severity || result.Partial != tc.partial {
			t.Errorf("%s: summary %q severity %s partial %t", tc.mount, item.Summary, item.Severity, result.Partial)
		}
	}
}

// TestSnapshotOfflineMaintenanceIsNotAnError uses the error row that the server
// sends when a maintenance mode blocks the usage read.
func TestSnapshotOfflineMaintenanceIsNotAnError(t *testing.T) {
	usage := `{"data":[{"store":"store-a","mount-status":"nonremovable","error":"offline maintenance mode: private text"}]}`
	admin := `{"data":[{"store":"store-a","maintenance":"offline,message=private text"}]}`
	server := newTestServer(t, fixtureHandler(t, []byte(usage), []byte(admin), nil))
	result, err := server.client.Snapshot(context.Background(), "backups", "store-a")
	if err != nil {
		t.Fatal(err)
	}
	item := result.Items[0]
	if item.Severity != evidence.SeverityWarning || item.Summary != "proxmox_backup datastore maintenance offline" || !result.Partial {
		t.Fatalf("severity %s summary %q partial %t", item.Severity, item.Summary, result.Partial)
	}
	if strings.Contains(decodeItem(t, item), "private") {
		t.Fatalf("the item shows the maintenance text: %+v", item)
	}
}

func TestErrorsNeverShowTheResponseBody(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError} {
		server := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			_, _ = w.Write([]byte("body " + fakeCredential))
		})
		_, err := server.client.Snapshot(context.Background(), "backups", "store-a")
		if err == nil || strings.Contains(err.Error(), fakeCredential) || !strings.Contains(err.Error(), fmt.Sprint(code)) {
			t.Errorf("HTTP %d: error %v, want the status without the body", code, err)
		}
	}
}

func TestTaskIDDoesNotShowUpstreamID(t *testing.T) {
	usage := fixture(t, "datastore-usage-4.2.15-1.json")
	admin := fixture(t, "datastore-admin-4.2.15-1.json")
	upid := "UPID:node-a:1:0:" + fmt.Sprint(fixtureT0) + ":backup:store-a:101:reader@pbs!audit:"
	tasks := fmt.Sprintf(`{"data":[{"upid":%q,"node":"localhost","starttime":%d,"worker_type":"backup","status":"OK"}]}`, upid, fixtureT0)
	server := newTestServer(t, fixtureHandler(t, usage, admin, []byte(tasks)))
	result, err := server.client.Window(context.Background(), "backups", "store-a", "node-a", time.Unix(fixtureT0-3600, 0).UTC(), time.Unix(fixtureT0+3600, 0).UTC(), 100, 100, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	item := result.Items[0]
	if strings.Contains(item.SourceID, "UPID") || strings.Contains(item.SourceID, "reader") || len(item.SourceID) != len("task_")+32 {
		t.Fatalf("source id %q", item.SourceID)
	}
}

// pbsTask renders one datastore task. An empty end means the task is running,
// which is the upstream shape of a task with no endtime member.
func pbsTask(upid string, start int64, end int64, status string) string {
	if end == 0 {
		return fmt.Sprintf(`{"upid":%q,"node":"localhost","starttime":%d,"worker_type":"backup","status":%q}`, upid, start, status)
	}
	return fmt.Sprintf(`{"upid":%q,"node":"localhost","starttime":%d,"worker_type":"backup","endtime":%d,"status":%q}`, upid, start, end, status)
}

// TestTaskWindowKeepsTasksThatOverlapTheStart covers issue #261 for the
// Proxmox Backup Server kind: a task enters the window when its run interval
// overlaps it, the request asks before the window start, and a task that
// starts before the window says so. A task that failed in the window is a
// failure of failed_crons.
func TestTaskWindowKeepsTasksThatOverlapTheStart(t *testing.T) {
	usage := fixture(t, "datastore-usage-4.2.15-1.json")
	admin := fixture(t, "datastore-admin-4.2.15-1.json")
	start := time.Unix(fixtureT0, 0).UTC()
	end := start.Add(time.Hour)
	body := `{"data":[` +
		pbsTask("UPID:node-a:01:01:01:backup:store-a:101:reader@pbs!audit:", start.Add(-2*time.Hour).Unix(), start.Add(-115*time.Minute).Unix(), "OK") + `,` +
		pbsTask("UPID:node-a:02:02:02:backup:store-a:101:reader@pbs!audit:", start.Add(-30*time.Minute).Unix(), start.Add(10*time.Minute).Unix(), "OK") + `,` +
		pbsTask("UPID:node-a:03:03:03:backup:store-a:101:reader@pbs!audit:", start.Add(-40*time.Minute).Unix(), start.Add(15*time.Minute).Unix(), "fixture failure") + `,` +
		pbsTask("UPID:node-a:04:04:04:backup:store-a:101:reader@pbs!audit:", start.Add(-10*time.Minute).Unix(), 0, "") + `,` +
		pbsTask("UPID:node-a:05:05:05:backup:store-a:101:reader@pbs!audit:", start.Add(20*time.Minute).Unix(), start.Add(30*time.Minute).Unix(), "OK") + `,` +
		pbsTask("UPID:node-a:06:06:06:backup:store-a:101:reader@pbs!audit:", start.Add(90*time.Minute).Unix(), start.Add(95*time.Minute).Unix(), "OK") +
		`]}`
	server := newTestServer(t, fixtureHandler(t, usage, admin, []byte(body)))

	result, err := server.client.Window(context.Background(), "backups", "store-a", "node-a", start, end, 100, 100, 720*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 4 {
		t.Fatalf("window items = %d, want the 4 tasks that overlap it", len(result.Items))
	}
	flagged := 0
	for _, item := range result.Items {
		if flag, present := item.Attributes["started_before_window"]; present {
			if flag != true || !item.ObservedAt.Before(start) {
				t.Fatalf("item %s attributes %+v", item.ObservedAt, item.Attributes)
			}
			flagged++
		}
	}
	if flagged != 3 {
		t.Fatalf("started_before_window on %d items, want 3", flagged)
	}
	server.mu.Lock()
	line := server.lines[0]
	server.mu.Unlock()
	parsed, err := url.ParseRequestURI(strings.TrimPrefix(line, "GET "))
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	if query.Get("since") != fmt.Sprint(start.Add(-24*time.Hour).Unix()) || query.Get("until") != fmt.Sprint(end.Unix()) {
		t.Fatalf("query %v from %s, want the lookback start and the window end", query, line)
	}

	// A task that failed in the window is a failure of the failed-cron read.
	crons, err := server.client.Crons(context.Background(), "backups", "store-a", "node-a", start, end, 100, 100, 720*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(crons.Items) != 1 || crons.Items[0].Attributes["started_before_window"] != true {
		t.Fatalf("failed_crons items %+v, want the failure that started before the window", crons.Items)
	}
}

// TestClampedWindowWithoutATaskIsTruncated covers the adapter half of issue
// #270: a clamped window is a cut of the read, also when it holds no task.
func TestClampedWindowWithoutATaskIsTruncated(t *testing.T) {
	usage := fixture(t, "datastore-usage-4.2.15-1.json")
	admin := fixture(t, "datastore-admin-4.2.15-1.json")
	server := newTestServer(t, fixtureHandler(t, usage, admin, []byte(`{"data":[]}`)))
	end := time.Unix(fixtureT0, 0).UTC()
	start := end.Add(-48 * time.Hour)
	result, err := server.client.Window(context.Background(), "backups", "store-a", "node-a", start, end, 100, 100, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !result.WindowClamped || len(result.Items) != 0 {
		t.Fatalf("clamped=%t items=%d", result.WindowClamped, len(result.Items))
	}
}

// TestTaskPageFullOfLookbackTasksIsTruncated covers FIX1 item 4 for this kind:
// a page that is full because the lookback holds tasks stays truncated, because
// a long task can be behind the cut.
func TestTaskPageFullOfLookbackTasksIsTruncated(t *testing.T) {
	usage := fixture(t, "datastore-usage-4.2.15-1.json")
	admin := fixture(t, "datastore-admin-4.2.15-1.json")
	end := time.Unix(fixtureT0, 0).UTC()
	start := end.Add(-time.Hour)
	body := `{"data":[` +
		pbsTask("UPID:node-a:0000B11:00000011:00000000:backup:store-a:root@pam:", start.Add(-5*time.Hour).Unix(), start.Add(-4*time.Hour).Unix(), "OK") + `,` +
		pbsTask("UPID:node-a:0000B22:00000012:00000000:backup:store-a:root@pam:", start.Add(-4*time.Hour).Unix(), start.Add(-3*time.Hour).Unix(), "OK") + `,` +
		pbsTask("UPID:node-a:0000B33:00000013:00000000:backup:store-a:root@pam:", start.Add(-3*time.Hour).Unix(), start.Add(-2*time.Hour).Unix(), "OK") +
		`]}`
	srv := newTestServer(t, fixtureHandler(t, usage, admin, []byte(body)))
	result, err := srv.client.Window(context.Background(), "backups", "store-a", "node-a", start, end, 2, 2, 720*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 0 {
		t.Fatalf("items = %d, want no task in the window", len(result.Items))
	}
	if !result.Truncated {
		t.Fatal("a full page that holds tasks of the lookback only is not truncated")
	}
}

// TestTaskEndBeforeStartKeepsTheFinalState covers FIX1 item 5 for this kind: a
// row whose endtime is before its starttime keeps the state of its status text,
// or stays unknown, and never claims to be current.
func TestTaskEndBeforeStartKeepsTheFinalState(t *testing.T) {
	usage := fixture(t, "datastore-usage-4.2.15-1.json")
	admin := fixture(t, "datastore-admin-4.2.15-1.json")
	end := time.Unix(fixtureT0, 0).UTC()
	start := end.Add(-time.Hour)
	body := `{"data":[` +
		pbsTask("UPID:node-a:0000C11:00000011:00000000:backup:store-a:root@pam:", start.Add(10*time.Minute).Unix(), start.Add(-20*time.Minute).Unix(), "OK") + `,` +
		pbsTask("UPID:node-a:0000C22:00000012:00000000:backup:store-a:root@pam:", start.Add(20*time.Minute).Unix(), start.Add(-10*time.Minute).Unix(), "") +
		`]}`
	srv := newTestServer(t, fixtureHandler(t, usage, admin, []byte(body)))
	result, err := srv.client.Window(context.Background(), "backups", "store-a", "node-a", start, end, 100, 100, 720*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 {
		t.Fatalf("items = %d, want the two tasks with a broken end time", len(result.Items))
	}
	states := map[string]int{}
	for _, item := range result.Items {
		state, _ := item.Attributes["state"].(string)
		states[state]++
		if current, ok := item.Attributes["current"].(bool); ok && current {
			t.Fatalf("an ended task is marked current: %+v", item.Attributes)
		}
	}
	if states["ok"] != 1 || states["unknown"] != 1 {
		t.Fatalf("states = %v, want one final status and one unknown", states)
	}
}

// TestTaskUnknownStateOmitsCurrent checks that an unknown task state does not
// state current=false as a fact. A known state keeps the attribute.
func TestTaskUnknownStateOmitsCurrent(t *testing.T) {
	usage := fixture(t, "datastore-usage-4.2.15-1.json")
	admin := fixture(t, "datastore-admin-4.2.15-1.json")
	end := time.Unix(fixtureT0, 0).UTC()
	start := end.Add(-time.Hour)
	body := `{"data":[` +
		pbsTask("UPID:node-a:0000C31:00000021:00000000:backup:store-a:root@pam:", start.Add(10*time.Minute).Unix(), start.Add(20*time.Minute).Unix(), "unknown") + `,` +
		pbsTask("UPID:node-a:0000C32:00000022:00000000:backup:store-a:root@pam:", start.Add(10*time.Minute).Unix(), start.Add(20*time.Minute).Unix(), "OK") +
		`]}`
	srv := newTestServer(t, fixtureHandler(t, usage, admin, []byte(body)))
	result, err := srv.client.Window(context.Background(), "backups", "store-a", "node-a", start, end, 100, 100, 720*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(result.Items))
	}
	for _, item := range result.Items {
		state, _ := item.Attributes["state"].(string)
		value, ok := item.Attributes["current"]
		if state == "unknown" {
			if ok {
				t.Fatalf("an unknown task states current=%v", value)
			}
			continue
		}
		if !ok || value != false {
			t.Fatalf("known ok task current = %v, present = %t", value, ok)
		}
	}
}
