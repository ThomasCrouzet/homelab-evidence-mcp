package uptimekuma

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

const (
	pagePath      = "/api/status-page/public-status"
	heartbeatPath = "/api/status-page/heartbeat/public-status"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "upstream", "testdata", "uptimekuma", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func testClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	hc := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second})
	if err := hc.RegisterDestination("uptime", server.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	return &Client{
		HTTP:     hc,
		DestName: "uptime",
		Redact:   engine,
		Now:      func() time.Time { return now },
		MaxItems: 200,
	}
}

func fixtureServer(t *testing.T, page, heart string) (*Client, *[]string) {
	t.Helper()
	var requests []string
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		switch r.URL.RequestURI() {
		case pagePath:
			_, _ = w.Write([]byte(page))
		case heartbeatPath:
			_, _ = w.Write([]byte(heart))
		default:
			http.NotFound(w, r)
		}
	})
	return client, &requests
}

func TestSnapshotMapsEveryStatusAndDropsUpstreamText(t *testing.T) {
	client, requests := fixtureServer(t, fixture(t, "status-page-2.5.13.json"), fixture(t, "heartbeat-2.5.13.json"))
	result, err := client.Snapshot(context.Background(), "app", Binding{
		Slug:     "public-status",
		Monitors: []string{"api", "backup", "cron", "maint"},
	}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 4 || result.Discarded != 0 || result.Truncated || result.MissingExpected || result.Partial {
		t.Fatalf("result %+v", result)
	}
	wantState := []string{"up", "down", "pending", "maintenance"}
	wantSeverity := []evidence.Severity{evidence.SeverityInfo, evidence.SeverityError, evidence.SeverityWarning, evidence.SeverityInfo}
	for index, item := range result.Items {
		if item.Attributes["state"] != wantState[index] || item.Severity != wantSeverity[index] {
			t.Fatalf("item %d state=%v severity=%s", index, item.Attributes["state"], item.Severity)
		}
		if item.Kind != evidence.KindEndpointCheck || item.Source != Kind || item.ServiceID != "app" {
			t.Fatalf("item %d header %+v", index, item)
		}
		if item.Attributes["source_time_known"] != true || item.Attributes["source_zone_known"] != true {
			t.Fatalf("item %d time attributes %v", index, item.Attributes)
		}
		if quality, _ := evidence.ItemTimeQuality(item); quality != evidence.TimeQualityExact {
			t.Fatalf("item %d time quality %s", index, quality)
		}
		if item.ObservedAt.Location() != time.UTC {
			t.Fatalf("item %d observed_at zone %s", index, item.ObservedAt.Location())
		}
		text := item.Summary + " " + strings.TrimSpace(item.SourceID)
		for _, forbidden := range []string{"example.invalid", "private-tag", "Synthetic incident", "http"} {
			if strings.Contains(text, forbidden) {
				t.Fatalf("item %d discloses %q: %q", index, forbidden, text)
			}
		}
		if item.SourceID == "1" || strings.Contains(item.SourceID, "api") {
			t.Fatalf("item %d source id is not opaque: %q", index, item.SourceID)
		}
	}
	if got := result.Items[0].ObservedAt; !got.Equal(time.Date(2026, 10, 20, 10, 5, 0, 0, time.UTC)) {
		t.Fatalf("observed_at %s", got)
	}
	if got := result.Items[0].Attributes["ping_ms"]; got != float64(15) {
		t.Fatalf("ping_ms %v", got)
	}
	if len(*requests) != 2 || (*requests)[0] != "GET "+pagePath || (*requests)[1] != "GET "+heartbeatPath {
		t.Fatalf("requests %v", *requests)
	}
}

func TestSnapshotKeepsEmptyAndMissingMonitorsExplicit(t *testing.T) {
	client, _ := fixtureServer(t, fixture(t, "status-page-2.5.13.json"), fixture(t, "heartbeat-2.5.13.json"))
	result, err := client.Snapshot(context.Background(), "app", Binding{
		Slug:     "public-status",
		Monitors: []string{"1", "quiet", "absent"},
	}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 3 || !result.EmptyResult || !result.MissingExpected {
		t.Fatalf("result %+v", result)
	}
	if result.Items[1].Attributes["state"] != "no_heartbeat" || result.Items[1].Severity != evidence.SeverityUnknown {
		t.Fatalf("empty item %+v", result.Items[1])
	}
	if result.Items[2].Attributes["found"] != false || result.Items[2].Freshness != evidence.FreshnessMissing {
		t.Fatalf("missing item %+v", result.Items[2])
	}
}

func TestWindowReportsHeartbeatsAndChanges(t *testing.T) {
	client, _ := fixtureServer(t, fixture(t, "status-page-2.5.13.json"), fixture(t, "heartbeat-2.5.13.json"))
	start := time.Date(2026, 10, 20, 8, 5, 0, 0, time.UTC)
	end := time.Date(2026, 10, 20, 11, 5, 0, 0, time.UTC)
	result, err := client.Window(context.Background(), "app", Binding{Slug: "public-status", Monitors: []string{"api"}}, start, end, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 3 || result.RetentionLimited || result.Truncated || result.Discarded != 0 {
		t.Fatalf("result %+v", result)
	}
	// The monitor was down at 08:00, before the window start.
	want := []bool{true, true, true}
	for index, item := range result.Items {
		if item.Attributes["change"] != want[index] {
			t.Fatalf("item %d change %v", index, item.Attributes["change"])
		}
		if item.WindowStart == nil || item.WindowEnd == nil {
			t.Fatalf("item %d has no window", index)
		}
	}
}

func TestWindowMarksRetentionLimitedWhenOldestBeatIsAfterStart(t *testing.T) {
	client, _ := fixtureServer(t, fixture(t, "status-page-2.5.13.json"), fixture(t, "heartbeat-2.5.13.json"))
	start := time.Date(2026, 10, 20, 9, 0, 0, 0, time.UTC)
	end := time.Date(2026, 10, 20, 11, 0, 0, 0, time.UTC)
	result, err := client.Window(context.Background(), "app", Binding{Slug: "public-status", Monitors: []string{"backup"}}, start, end, 200)
	if err != nil {
		t.Fatal(err)
	}
	if !result.RetentionLimited || len(result.Items) != 1 || result.Items[0].Attributes["state"] != "down" {
		t.Fatalf("result %+v", result)
	}
}

func TestHeartbeatRouteFailureKeepsStatusPageItemsPartial(t *testing.T) {
	page := fixture(t, "status-page-2.5.13.json")
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() == pagePath {
			_, _ = w.Write([]byte(page))
			return
		}
		http.Error(w, "upstream failure", http.StatusInternalServerError)
	})
	result, err := client.Snapshot(context.Background(), "app", Binding{Slug: "public-status", Monitors: []string{"api"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Partial || len(result.Items) != 1 || result.Items[0].Severity != evidence.SeverityUnknown ||
		result.Items[0].Attributes["route_failed"] != true {
		t.Fatalf("result %+v", result)
	}
}

func TestInvalidBeatIsDiscardedBesideAValidBeat(t *testing.T) {
	page := fixture(t, "status-page-2.5.13.json")
	heart := `{"heartbeatList":{"1":[` +
		`{"status":1,"time":"2026-10-20 10:00:00.000","msg":"","ping":12},` +
		`{"status":"up","time":"2026-10-20 10:05:00.000","msg":"","ping":12}` +
		`]},"uptimeList":{}}`
	client, _ := fixtureServer(t, page, heart)
	result, err := client.Snapshot(context.Background(), "app", Binding{Slug: "public-status", Monitors: []string{"1"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Partial || result.Discarded != 1 || len(result.Items) != 1 {
		t.Fatalf("result %+v", result)
	}
	if got := result.Items[0].ObservedAt; !got.Equal(time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("observed_at %s", got)
	}
}

func TestUnknownStatusNumberIsUnknown(t *testing.T) {
	page := fixture(t, "status-page-2.5.13.json")
	heart := `{"heartbeatList":{"1":[{"status":9,"time":"2026-10-20 10:00:00.000","msg":"","ping":null}]},"uptimeList":{}}`
	client, _ := fixtureServer(t, page, heart)
	result, err := client.Snapshot(context.Background(), "app", Binding{Slug: "public-status", Monitors: []string{"1"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0].Severity != evidence.SeverityUnknown || result.Items[0].Attributes["state"] != "unknown" {
		t.Fatalf("result %+v", result)
	}
}

func TestTruncatedBodyIsAnError(t *testing.T) {
	page := fixture(t, "status-page-2.5.13.json")
	client, _ := fixtureServer(t, page, `{"heartbeatList":{"1":[{"status":1,"time":"2026-10-20 10:00:00.000"`)
	if _, err := client.Snapshot(context.Background(), "app", Binding{Slug: "public-status", Monitors: []string{"1"}}, 200); err == nil {
		t.Fatal("truncated body accepted")
	}
}

// A ping monitor stores the decimal result of the ping library, and a MariaDB
// DATETIME column gives a time without milliseconds.
func TestBeatFormatsOfTheServerAreKept(t *testing.T) {
	for name, tc := range map[string]struct {
		beat string
		ping any
	}{
		"decimal ping":  {`{"status":0,"time":"2026-10-20 10:00:00.000","msg":"","ping":12.345}`, 12.345},
		"unusable ping": {`{"status":0,"time":"2026-10-20 10:00:00.000","msg":"","ping":"slow"}`, nil},
		"mariadb time":  {`{"status":0,"time":"2026-10-20 10:00:00","msg":"","ping":null}`, nil},
	} {
		client, _ := fixtureServer(t, fixture(t, "status-page-2.5.13.json"), `{"heartbeatList":{"1":[`+tc.beat+`]},"uptimeList":{}}`)
		result, err := client.Snapshot(context.Background(), "app", Binding{Slug: "public-status", Monitors: []string{"api"}}, 200)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Items) != 1 || result.Items[0].Attributes["state"] != "down" || result.Discarded != 0 ||
			result.Items[0].Attributes["ping_ms"] != tc.ping {
			t.Errorf("%s: result %+v", name, result)
		}
	}
}

func TestMonitorIdentityStaysCorrect(t *testing.T) {
	page := `{"publicGroupList":[{"monitorList":[{"id":1,"name":"api"},{"id":2,"name":"api"},{"id":3,"name":"a"},{"id":4,"name":"b"}]}]}`
	client, _ := fixtureServer(t, page, `{"heartbeatList":{"1":[],"2":[],"3":[],"4":[]},"uptimeList":{}}`)
	result, err := client.Snapshot(context.Background(), "app", Binding{Slug: "public-status", Monitors: []string{"a", "b"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 || result.Items[0].SourceID == result.Items[1].SourceID {
		t.Errorf("two monitors share one source id: %+v", result.Items)
	}
	// Two monitors can have one name. The configured name is then not absent.
	result, err = client.Snapshot(context.Background(), "app", Binding{Slug: "public-status", Monitors: []string{"api"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if result.MissingExpected || !result.Partial || len(result.Items) != 1 || result.Items[0].Attributes["state"] != "ambiguous" {
		t.Errorf("ambiguous name: %+v", result)
	}
}

func TestAmbiguousMonitorNameIsNotReportedFound(t *testing.T) {
	// Two monitors share the configured name, so the name identifies no
	// monitor. The item must not report that the monitor was found.
	page := `{"publicGroupList":[{"monitorList":[{"id":1,"name":"api"},{"id":2,"name":"api"},{"id":3,"name":"web"}]}]}`
	client, _ := fixtureServer(t, page, `{"heartbeatList":{"1":[],"2":[],"3":[]},"uptimeList":{}}`)
	result, err := client.Snapshot(context.Background(), "app", Binding{Slug: "public-status", Monitors: []string{"api", "web"}}, 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 || !result.Partial || result.MissingExpected {
		t.Fatalf("result %+v", result)
	}
	if result.Items[0].Attributes["state"] != "ambiguous" {
		t.Fatalf("ambiguous item %+v", result.Items[0])
	}
	if found, ok := result.Items[0].Attributes["found"].(bool); !ok || found {
		t.Errorf("ambiguous monitor reports found=%v, want false", result.Items[0].Attributes["found"])
	}
	if result.Items[1].Attributes["found"] != true {
		t.Errorf("matched monitor reports found=%v, want true", result.Items[1].Attributes["found"])
	}
}

func TestSnapshotBoundKeepsTheWorstMonitor(t *testing.T) {
	// A snapshot cut must not drop a failing monitor while a healthy monitor
	// stays. The kept monitors then return to the published order.
	var page, heart strings.Builder
	page.WriteString(`{"publicGroupList":[{"monitorList":[`)
	heart.WriteString(`{"heartbeatList":{`)
	monitors := make([]string, 0, 101)
	for i := 1; i <= 101; i++ {
		if i > 1 {
			page.WriteString(",")
			heart.WriteString(",")
		}
		name := fmt.Sprintf("monitor-%03d", i)
		status := 1
		if i == 101 {
			status = 0
		}
		fmt.Fprintf(&page, `{"id":%d,"name":%q}`, i, name)
		fmt.Fprintf(&heart, `%q:[{"status":%d,"time":"2026-10-20 08:00:00.000","msg":"","ping":10}]`, strconv.Itoa(i), status)
		monitors = append(monitors, name)
	}
	page.WriteString(`]}]}`)
	heart.WriteString(`},"uptimeList":{}}`)
	client, _ := fixtureServer(t, page.String(), heart.String())
	result, err := client.Snapshot(context.Background(), "app", Binding{Slug: "public-status", Monitors: monitors}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 10 || !result.Truncated {
		t.Fatalf("result %+v", result)
	}
	want := []string{"monitor-001", "monitor-002", "monitor-003", "monitor-004", "monitor-005",
		"monitor-006", "monitor-007", "monitor-008", "monitor-009", "monitor-101"}
	for index, item := range result.Items {
		if item.Attributes["monitor"] != want[index] {
			t.Errorf("item %d is %v, want %s", index, item.Attributes["monitor"], want[index])
		}
		if item.Order != index {
			t.Errorf("item %d has order %d", index, item.Order)
		}
	}
	failed := result.Items[len(result.Items)-1]
	if failed.Severity != evidence.SeverityError || failed.Attributes["state"] != "down" {
		t.Errorf("failing monitor was not kept: %+v", failed)
	}
}

func TestWindowBoundKeepsTheNewestHeartbeats(t *testing.T) {
	client, _ := fixtureServer(t, fixture(t, "status-page-2.5.13.json"), fixture(t, "heartbeat-2.5.13.json"))
	start := time.Date(2026, 10, 20, 8, 5, 0, 0, time.UTC)
	end := time.Date(2026, 10, 20, 11, 5, 0, 0, time.UTC)
	result, err := client.Window(context.Background(), "app", Binding{Slug: "public-status", Monitors: []string{"api"}}, start, end, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || !result.Truncated || !result.Items[0].ObservedAt.Equal(time.Date(2026, 10, 20, 10, 5, 0, 0, time.UTC)) {
		t.Fatalf("result %+v", result)
	}
}
