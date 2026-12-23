package grafana

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

var (
	testStart = time.Date(2026, 12, 20, 8, 20, 0, 0, time.UTC)
	testEnd   = time.Date(2026, 12, 20, 11, 20, 0, 0, time.UTC)
)

func testClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	httpClient := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second})
	if err := httpClient.RegisterDestination("upstream", server.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New([]redaction.Rule{{Exact: "svc" + "secret123"}})
	if err != nil {
		t.Fatal(err)
	}
	return &Client{
		HTTP:     httpClient,
		DestName: "upstream",
		Headers:  map[string]string{"Authorization": "Bearer " + strings.Repeat("gr", 6)},
		Redact:   engine,
		Now:      func() time.Time { return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC) },
		MaxItems: 200,
	}
}

func ms(t time.Time) int64 { return t.UnixMilli() }

func record(fields map[string]any) string {
	raw, _ := json.Marshal(fields)
	return string(raw)
}

func body(records ...string) string { return "[" + strings.Join(records, ",") + "]" }

func baseBinding() Binding {
	return Binding{Tags: []string{"env:prod"}, Limit: 100}
}

func TestWindowRequiresScope(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	_, err := client.Window(context.Background(), "app", Binding{Limit: 10}, testStart, testEnd, 100)
	if err == nil || !strings.Contains(err.Error(), "scope") {
		t.Fatalf("a binding without tags or dashboard_uid must fail with a scope error: %v", err)
	}
}

func TestWindowQueriesScopeAndBuildsEvent(t *testing.T) {
	var gotQuery string
	var gotPath, gotMethod, gotAuth string
	payload := body(record(map[string]any{
		"id": 7, "time": ms(testStart.Add(40 * time.Minute)), "timeEnd": ms(testStart.Add(40 * time.Minute)),
		"text": "deploy api v2.14.0", "tags": []string{"env:prod", "deploy"},
		"dashboardUID": "dash-1", "panelId": 3, "userId": 9, "userUID": "u-1",
		"login": "ops-bot", "email": "ops-bot@example.invalid",
		"avatarUrl": "https://gravatar.example.invalid/a", "data": map[string]any{"source": "ci"},
		"created": ms(testStart), "updated": ms(testStart),
	}))
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotQuery, gotAuth = r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization")
		_, _ = w.Write([]byte(payload))
	})
	windowStart := testStart
	windowEnd := testEnd
	result, err := client.Window(context.Background(), "app", Binding{
		Tags: []string{"env:prod"}, Type: "annotation", Limit: 25,
	}, windowStart, windowEnd, 100)
	if err != nil {
		t.Fatalf("window: %v", err)
	}
	if gotMethod != http.MethodGet || gotPath != AnnotationsPath {
		t.Fatalf("request %s %s", gotMethod, gotPath)
	}
	if gotAuth == "" {
		t.Fatal("request has no credential header")
	}
	values := strings.Split(gotQuery, "&")
	for _, want := range []string{
		"from=" + fmt.Sprint(windowStart.UnixMilli()),
		"to=" + fmt.Sprint(windowEnd.UnixMilli()),
		"limit=25",
		"type=annotation",
		"tags=env%3Aprod",
	} {
		if !strings.Contains(gotQuery, want) {
			t.Fatalf("query %q misses %q (all %v)", gotQuery, want, values)
		}
	}
	if strings.Contains(gotQuery, "matchAny") {
		t.Fatalf("query %q must keep the default all-tags filter", gotQuery)
	}
	if len(result.Items) != 1 {
		t.Fatalf("items %d", len(result.Items))
	}
	item := result.Items[0]
	if item.Kind != evidence.KindEvent || item.Severity != evidence.SeverityInfo {
		t.Fatalf("item kind %q severity %q", item.Kind, item.Severity)
	}
	if !item.ObservedAt.Equal(testStart.Add(40 * time.Minute)) {
		t.Fatalf("observed_at %s", item.ObservedAt)
	}
	if quality, _ := evidence.ItemTimeQuality(item); quality != evidence.TimeQualityExact {
		t.Fatalf("time quality %q", quality)
	}
	if item.Attributes["source_time_known"] != true || item.Attributes["source_zone_known"] != true {
		t.Fatalf("time attributes %v", item.Attributes)
	}
	if _, ok := item.Attributes["text"]; ok {
		t.Fatal("text must stay out without include_text")
	}
	tags, _ := item.Attributes["tags"].([]string)
	if len(tags) != 1 || tags[0] != "env:prod" {
		t.Fatalf("tags %v", item.Attributes["tags"])
	}
	for _, dropped := range []string{"login", "email", "avatarUrl", "avatar_url", "data", "dashboardUID", "dashboard_uid", "panelId", "panel_id", "userId", "userUID", "user_name", "user"} {
		if _, ok := item.Attributes[dropped]; ok {
			t.Fatalf("attribute %q leaks from the source record: %v", dropped, item.Attributes)
		}
	}
	encoded, _ := json.Marshal(item)
	for _, forbidden := range []string{"ops-bot", "example.invalid", "gravatar", "dash-1", "deploy\"", `"panelId"`, "userUID"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("item JSON shows %q: %s", forbidden, encoded)
		}
	}
	if item.Order != 0 {
		t.Fatalf("order %d", item.Order)
	}
	if strings.Contains(item.Summary, "history") || strings.Contains(item.Summary, "current state") {
		t.Fatalf("summary %q of a plain annotation claims alert state history", item.Summary)
	}
}

func TestWindowBoundsAndClampsWindow(t *testing.T) {
	records := make([]string, 3)
	for index := range records {
		records[index] = record(map[string]any{
			"id": index + 1, "time": ms(testStart.Add(time.Duration(index+1) * time.Minute)),
			"timeEnd": ms(testStart.Add(time.Duration(index+1) * time.Minute)),
			"tags":    []string{"env:prod"}, "text": "note",
		})
	}
	var gotQuery string
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		// The server applies the limit, so a full page is the only sign of more.
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		_, _ = w.Write([]byte(body(records[:min(limit, len(records))]...)))
	})
	result, err := client.Window(context.Background(), "app", Binding{Tags: []string{"env:prod"}, Limit: 2}, testStart, testEnd, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 || !result.Truncated {
		t.Fatalf("items %d truncated %t", len(result.Items), result.Truncated)
	}
	if !strings.Contains(gotQuery, "limit=2") {
		t.Fatalf("limit query %q", gotQuery)
	}
	// A window above the 168h bound is clamped and reported.
	wideStart := testEnd.Add(-169 * time.Hour)
	gotQuery = ""
	clamped, err := client.Window(context.Background(), "app", baseBinding(), wideStart, testEnd, 100)
	if err != nil {
		t.Fatal(err)
	}
	if !clamped.WindowClamped || !strings.Contains(gotQuery, "from="+fmt.Sprint(testEnd.Add(-168*time.Hour).UnixMilli())) {
		t.Fatalf("clamped %t query %q", clamped.WindowClamped, gotQuery)
	}
	exact, err := client.Window(context.Background(), "app", baseBinding(), testEnd.Add(-168*time.Hour), testEnd, 100)
	if err != nil {
		t.Fatal(err)
	}
	if exact.WindowClamped {
		t.Fatal("a window at the bound must not clamp")
	}
}

func TestWindowTimeEndAndTimeEdgeCases(t *testing.T) {
	inside := testStart.Add(30 * time.Minute)
	payload := body(
		record(map[string]any{"id": 1, "time": ms(inside), "tags": []string{"env:prod"}}),
		record(map[string]any{"id": 2, "time": ms(inside), "timeEnd": 0, "tags": []string{"env:prod"}}),
		record(map[string]any{"id": 3, "time": ms(inside), "timeEnd": ms(inside.Add(-time.Minute)), "tags": []string{"env:prod"}}),
		record(map[string]any{"id": 4, "time": 0, "tags": []string{"env:prod"}}),
		record(map[string]any{"id": 5, "tags": []string{"env:prod"}}),
		record(map[string]any{"id": 6, "time": ms(testStart.Add(-2 * time.Hour)), "timeEnd": ms(testStart.Add(-1 * time.Hour)), "tags": []string{"env:prod"}}),
		// A region that starts before the window and ends inside it.
		record(map[string]any{"id": 7, "time": ms(testStart.Add(-10 * time.Minute)), "timeEnd": ms(testStart.Add(5 * time.Minute)), "tags": []string{"env:prod"}}),
	)
	client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(payload))
	})
	result, err := client.Window(context.Background(), "app", baseBinding(), testStart, testEnd, 100)
	if err != nil {
		t.Fatal(err)
	}
	if result.Discarded != 2 {
		t.Fatalf("discarded %d, want the two records without time", result.Discarded)
	}
	if len(result.Items) != 4 {
		t.Fatalf("items %d, want four valid records inside the window", len(result.Items))
	}
	if result.Discarded != 2 {
		t.Fatalf("loss not reported: %+v", result)
	}
	// The record with a timeEnd before time keeps its time and flags the value.
	invalid := 0
	withEnd := 0
	for _, item := range result.Items {
		if item.Attributes["time_end_invalid"] == true {
			invalid++
		}
		if _, ok := item.Attributes["time_end"]; ok {
			withEnd++
		}
	}
	if invalid != 1 || withEnd != 1 {
		t.Fatalf("invalid timeEnd %d, time_end present %d: %v", invalid, withEnd, result.Items)
	}
}

func TestWindowAlertStateHistoryAndSeverity(t *testing.T) {
	at := testStart.Add(20 * time.Minute)
	payload := body(
		record(map[string]any{"id": 1, "time": ms(at), "timeEnd": ms(at), "tags": []string{"env:prod"}, "alertId": 4, "alertUID": "rule-1", "newState": "Alerting", "prevState": "Normal", "text": "alert"}),
		record(map[string]any{"id": 2, "time": ms(at.Add(time.Minute)), "tags": []string{"env:prod"}, "alertId": 4, "alertUID": "rule-1", "newState": "NoData (NoData)", "prevState": "Alerting", "text": "alert"}),
		record(map[string]any{"id": 3, "time": ms(at.Add(2 * time.Minute)), "tags": []string{"env:prod"}, "alertId": 4, "alertUID": "rule-1", "newState": "Mystery", "prevState": "Alerting", "text": "alert"}),
		record(map[string]any{"id": 4, "time": ms(at.Add(3 * time.Minute)), "tags": []string{"env:prod"}, "alertId": 4, "alertUID": "rule-1", "text": "alert"}),
	)
	client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(payload))
	})
	result, err := client.Window(context.Background(), "app", baseBinding(), testStart, testEnd, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 4 {
		t.Fatalf("items %d", len(result.Items))
	}
	item := result.Items[0]
	if item.Attributes["new_state"] != "Alerting" || item.Attributes["prev_state"] != "Normal" {
		t.Fatalf("state attributes %v", item.Attributes)
	}
	if item.Attributes["history_only"] != true || item.Severity != evidence.SeverityWarning {
		t.Fatalf("history %v severity %q", item.Attributes["history_only"], item.Severity)
	}
	if !strings.Contains(item.Summary, "not current state") {
		t.Fatalf("summary %q does not mark history", item.Summary)
	}
	sevs := []evidence.Severity{result.Items[1].Severity, result.Items[2].Severity, result.Items[3].Severity}
	if sevs[0] != evidence.SeverityUnknown || sevs[1] != evidence.SeverityUnknown || sevs[2] != evidence.SeverityUnknown {
		t.Fatalf("severities %v, unknown word and missing state must not be healthy", sevs)
	}
	if result.Items[1].Attributes["new_state"] != "NoData (NoData)" {
		t.Fatalf("exact source words changed: %v", result.Items[1].Attributes["new_state"])
	}
	if result.Items[2].Attributes["alert_state_known"] != false {
		t.Fatalf("unknown word must say so: %v", result.Items[2].Attributes)
	}
}

func TestWindowTextIsOptInBoundedAndRedacted(t *testing.T) {
	at := testStart.Add(10 * time.Minute)
	long := strings.Repeat("x", 513)
	exact := strings.Repeat("y", 512)
	payload := body(
		record(map[string]any{"id": 1, "time": ms(at), "timeEnd": ms(at), "tags": []string{"env:prod"}, "text": "rejected svcsecret123 ok"}),
		record(map[string]any{"id": 2, "time": ms(at.Add(time.Minute)), "timeEnd": ms(at.Add(time.Minute)), "tags": []string{"env:prod"}, "text": long}),
		record(map[string]any{"id": 3, "time": ms(at.Add(2 * time.Minute)), "timeEnd": ms(at.Add(2 * time.Minute)), "tags": []string{"env:prod"}, "text": exact}),
	)
	client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(payload))
	})
	binding := baseBinding()
	binding.IncludeText = true
	result, err := client.Window(context.Background(), "app", binding, testStart, testEnd, 100)
	if err != nil {
		t.Fatal(err)
	}
	text0, _ := result.Items[0].Attributes["text"].(string)
	if strings.Contains(text0, "svcsecret123") || !strings.Contains(text0, "rejected") {
		t.Fatalf("text %q", text0)
	}
	if result.Items[0].RedactionsApplied == 0 {
		t.Fatalf("redactions %d", result.Items[0].RedactionsApplied)
	}
	text1, _ := result.Items[1].Attributes["text"].(string)
	if len([]rune(text1)) != 512 || !result.Items[1].Truncated {
		t.Fatalf("long text runes %d truncated %t", len([]rune(text1)), result.Items[1].Truncated)
	}
	text2, _ := result.Items[2].Attributes["text"].(string)
	if len([]rune(text2)) != 512 || result.Items[2].Truncated {
		t.Fatalf("exact bound runes %d truncated %t", len([]rune(text2)), result.Items[2].Truncated)
	}
}

func TestWindowErrorHidesResponseBody(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"secret-body svcsecret123"}`))
	})
	_, err := client.Window(context.Background(), "app", baseBinding(), testStart, testEnd, 100)
	if err == nil {
		t.Fatal("HTTP 500 must fail")
	}
	if strings.Contains(err.Error(), "secret-body") || strings.Contains(err.Error(), "svcsecret123") || strings.Contains(err.Error(), "{") {
		t.Fatalf("error shows the response body: %v", err)
	}
	auth := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	_, err = auth.Window(context.Background(), "app", baseBinding(), testStart, testEnd, 100)
	if err == nil || !strings.Contains(err.Error(), "authentication") {
		t.Fatalf("auth error %v", err)
	}
}

func TestWindowEmptyAndMalformed(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	})
	empty, err := client.Window(context.Background(), "app", baseBinding(), testStart, testEnd, 100)
	if err != nil || len(empty.Items) != 0 || empty.Discarded != 0 || empty.Truncated {
		t.Fatalf("empty result %+v err %v", empty, err)
	}
	client = testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"message":"not an array"}`))
	})
	if _, err := client.Window(context.Background(), "app", baseBinding(), testStart, testEnd, 100); err == nil {
		t.Fatal("an object instead of an array must fail")
	}
}

// Grafana answers with the newest annotation first (xorm_store.go 445). Two
// state changes of one time keep the order in which they occurred.
func TestWindowEqualTimesKeepTheStoredOrder(t *testing.T) {
	at := ms(testStart.Add(time.Minute))
	client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body(
			record(map[string]any{"id": 2, "time": at, "newState": "Alerting", "prevState": "Pending"}),
			record(map[string]any{"id": 1, "time": at, "newState": "Pending", "prevState": "Normal"}))))
	})
	result, err := client.Window(context.Background(), "app", baseBinding(), testStart, testEnd, 100)
	if err != nil {
		t.Fatal(err)
	}
	evidence.SortItems(result.Items)
	if len(result.Items) != 2 || result.Items[0].Attributes["new_state"] != "Pending" {
		t.Fatalf("items %+v", result.Items)
	}
}

func TestWindowTimeEndKeepsMilliseconds(t *testing.T) {
	start := testStart.Add(30*time.Minute + 123*time.Millisecond)
	end := testStart.Add(35*time.Minute + 987*time.Millisecond)
	client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body(record(map[string]any{
			"id": 1, "time": ms(start), "timeEnd": ms(end),
			"tags": []string{"env:prod"}, "text": "region marker",
		}))))
	})
	result, err := client.Window(context.Background(), "app", baseBinding(), testStart, testEnd, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 {
		t.Fatalf("items %d", len(result.Items))
	}
	want := end.Format(time.RFC3339Nano)
	if got := result.Items[0].Attributes["time_end"]; got != want {
		t.Fatalf("time_end %v, want %s", got, want)
	}
}
