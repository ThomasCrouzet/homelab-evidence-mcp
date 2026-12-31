package homeassistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

const fixtureEntity = "sensor.boiler_room_temperature"

var testNow = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

// testToken is built from parts so a secret scan does not read the test
// source as one credential.
var testToken = strings.Repeat("ha", 2) + "_" + "test" + "tok"

type recordedRequest struct {
	method string
	uri    string
	auth   string
}

type testServer struct {
	client *Client
	serve  http.HandlerFunc
	mu     sync.Mutex
	reqs   []recordedRequest
	nonGET int
}

func newTestServer(t *testing.T, handler http.HandlerFunc) *testServer {
	t.Helper()
	ts := &testServer{}
	ts.serve = func(w http.ResponseWriter, r *http.Request) {
		ts.mu.Lock()
		ts.reqs = append(ts.reqs, recordedRequest{method: r.Method, uri: r.RequestURI, auth: r.Header.Get("Authorization")})
		if r.Method != http.MethodGet {
			ts.nonGET++
		}
		ts.mu.Unlock()
		handler(w, r)
	}
	srv := httptest.NewServer(http.HandlerFunc(ts.serve))
	t.Cleanup(srv.Close)
	hc := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, Now: func() time.Time { return testNow }})
	if err := hc.RegisterDestination("ha", srv.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New([]redaction.Rule{{Exact: testToken}})
	if err != nil {
		t.Fatal(err)
	}
	ts.client = &Client{
		HTTP:     hc,
		DestName: "ha",
		Headers:  map[string]string{"Authorization": "Bearer " + testToken},
		Redact:   engine,
		Now:      func() time.Time { return testNow },
		MaxItems: 200,
	}
	return ts
}

func (s *testServer) snapshot(t *testing.T) []recordedRequest {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nonGET != 0 {
		t.Fatalf("server saw %d non-GET requests", s.nonGET)
	}
	return append([]recordedRequest(nil), s.reqs...)
}

func (s *testServer) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = nil
}

func stateBody(entity, state string) string {
	return `{"entity_id":"` + entity + `","state":` + jsonString(state) + `,"attributes":{"friendly_name":"Boiler Room","unit_of_measurement":"C","device_class":"temperature","secret_attribute":"` + testToken + `"},"last_changed":"2026-12-22T11:00:00.123456+00:00","last_reported":"2026-12-22T11:30:00.000001+00:00","last_updated":"2026-12-22T11:30:00.000001+00:00","context":{"id":"01J9Z7K1M3S8TQ0Y6E4H2B5N7C","parent_id":null,"user_id":null}}`
}

func jsonString(s string) string {
	raw, _ := json.Marshal(s)
	return string(raw)
}

func TestSnapshotReadsOnlyTheEntityStateRoute(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/states/" + fixtureEntity:
			_, _ = w.Write([]byte(stateBody(fixtureEntity, "21.5")))
		case "/api/states/binary_sensor.gate":
			_, _ = w.Write([]byte(stateBody("binary_sensor.gate", "unavailable")))
		case "/api/states/sensor.garden":
			_, _ = w.Write([]byte(stateBody("sensor.garden", "unknown")))
		default:
			http.NotFound(w, r)
		}
	})
	binding := Binding{Entities: []string{fixtureEntity, "binary_sensor.gate", "sensor.garden", "sensor.absent"}}
	result, err := srv.client.Snapshot(context.Background(), "boiler", binding, 50)
	if err != nil {
		t.Fatal(err)
	}
	reqs := srv.snapshot(t)
	if len(reqs) != 4 {
		t.Fatalf("requests = %d, want 4", len(reqs))
	}
	for _, req := range reqs {
		if req.method != http.MethodGet || !strings.HasPrefix(req.uri, "/api/states/") {
			t.Fatalf("unexpected request %s %s", req.method, req.uri)
		}
		if req.uri == "/api/states" || req.uri == "/api/states/" {
			t.Fatalf("adapter called the entity list route: %s", req.uri)
		}
		if req.auth != "Bearer "+testToken {
			t.Fatalf("authorization header = %q", req.auth)
		}
	}
	if len(result.Items) != 4 || !result.Partial {
		t.Fatalf("items=%d partial=%v, want 4 items and a partial read", len(result.Items), result.Partial)
	}
	byEntity := map[string]evidence.Item{}
	for _, item := range result.Items {
		byEntity[item.Attributes["entity"].(string)] = item
	}
	temperature := byEntity[fixtureEntity]
	if temperature.Severity != evidence.SeverityInfo || temperature.Kind != evidence.KindResourceState {
		t.Fatalf("temperature item = %+v", temperature)
	}
	if temperature.Attributes["state"] != "21.5" || temperature.Attributes["unit_of_measurement"] != "C" || temperature.Attributes["device_class"] != "temperature" {
		t.Fatalf("temperature attributes = %#v", temperature.Attributes)
	}
	if _, ok := temperature.Attributes["friendly_name"]; ok {
		t.Fatal("adapter emitted friendly_name")
	}
	if _, ok := temperature.Attributes["secret_attribute"]; ok {
		t.Fatal("adapter emitted an allowlist-excluded attribute")
	}
	if byEntity["binary_sensor.gate"].Severity != evidence.SeverityError {
		t.Fatalf("unavailable severity = %q", byEntity["binary_sensor.gate"].Severity)
	}
	if byEntity["sensor.garden"].Severity != evidence.SeverityUnknown {
		t.Fatalf("unknown severity = %q", byEntity["sensor.garden"].Severity)
	}
	missing := byEntity["sensor.absent"]
	if missing.Freshness != evidence.FreshnessMissing || missing.Severity != evidence.SeverityUnknown {
		t.Fatalf("missing item = %+v", missing)
	}
	if missing.ObservedAt.IsZero() || missing.RetrievedAt.IsZero() {
		t.Fatalf("missing item times are zero: %+v", missing)
	}
	raw, _ := json.Marshal(result.Items)
	if strings.Contains(string(raw), testToken) {
		t.Fatal("adapter leaked an attribute value")
	}
}

// A bound that cuts a snapshot keeps the unavailable entity and drops a healthy one.
func TestSnapshotBoundKeepsAFailedEntity(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/states/" + fixtureEntity:
			_, _ = w.Write([]byte(stateBody(fixtureEntity, "21.5")))
		case "/api/states/binary_sensor.gate":
			_, _ = w.Write([]byte(stateBody("binary_sensor.gate", "unavailable")))
		default:
			http.NotFound(w, r)
		}
	})
	binding := Binding{Entities: []string{fixtureEntity, "binary_sensor.gate"}}
	result, err := srv.client.Snapshot(context.Background(), "boiler", binding, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || !result.Truncated {
		t.Fatalf("items=%d truncated=%t", len(result.Items), result.Truncated)
	}
	item := result.Items[0]
	if item.Attributes["entity"] != "binary_sensor.gate" || item.Severity != evidence.SeverityError {
		t.Fatalf("the bound cut the unavailable entity: %+v", item)
	}
}

func TestSnapshotAllMissingIsAnExplicitError(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"Entity not found."}`))
	})
	_, err := srv.client.Snapshot(context.Background(), "boiler", Binding{Entities: []string{"sensor.absent"}}, 50)
	if err == nil {
		t.Fatal("expected an error when the only configured entity is missing")
	}
	var coded interface{ Reason() string }
	if !errors.As(err, &coded) || coded.Reason() != "unmatched_binding" {
		t.Fatalf("error = %v, want reason unmatched_binding", err)
	}
}

func TestSnapshotBoundsItemsAndText(t *testing.T) {
	long := testToken + "\x00" + strings.Repeat("x", 600)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(stateBody(strings.TrimPrefix(r.URL.Path, "/api/states/"), long)))
	})
	binding := Binding{Entities: []string{"sensor.a", "sensor.b", "sensor.c"}}
	result, err := srv.client.Snapshot(context.Background(), "boiler", binding, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 || !result.Truncated {
		t.Fatalf("items=%d truncated=%v, want 2 and truncated", len(result.Items), result.Truncated)
	}
	item := result.Items[0]
	state := item.Attributes["state"].(string)
	if len(state) > maxStateRunes || !strings.Contains(state, "[REDACTED]") {
		t.Fatalf("state = %q", state)
	}
	if strings.ContainsAny(state, "\x00\r\n") {
		t.Fatalf("state kept a control character: %q", state)
	}
	if item.RedactionsApplied == 0 || !item.Truncated {
		t.Fatalf("item = %+v, want redactions and truncation", item)
	}
}

func TestSnapshotMalformedStateCountsAsDiscarded(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/states/sensor.a":
			_, _ = w.Write([]byte(`{"entity_id":"sensor.a","state":42,"attributes":{},"last_changed":"2026-12-22T11:00:00+00:00"}`))
		case "/api/states/sensor.b":
			_, _ = w.Write([]byte(stateBody("sensor.b", "on")))
		default:
			http.NotFound(w, r)
		}
	})
	result, err := srv.client.Snapshot(context.Background(), "boiler", Binding{Entities: []string{"sensor.a", "sensor.b"}}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Discarded != 1 || !result.Partial {
		t.Fatalf("result = %+v, want one item, one discarded record and partial", result)
	}
}

func historyBody(anchor time.Time, baselineState string, rows ...string) string {
	baseline := anchor.UTC().Truncate(time.Minute).Add(-3 * time.Hour)
	first := `{"entity_id":"` + fixtureEntity + `","state":` + jsonString(baselineState) + `,"attributes":{},"last_changed":` + jsonString(baseline.Format(time.RFC3339Nano)) + `,"last_updated":` + jsonString(baseline.Format(time.RFC3339Nano)) + `}`
	return `[[` + strings.Join(append([]string{first}, rows...), ",") + `]]`
}

func reducedRow(state string, at time.Time) string {
	return `{"state":` + jsonString(state) + `,"last_changed":` + jsonString(at.Format(time.RFC3339Nano)) + `}`
}

func TestWindowUsesEscapedHistoryPathAndLogbookNeverLeaksText(t *testing.T) {
	anchor := testNow.Add(-5 * time.Minute)
	history := historyBody(anchor, "off",
		reducedRow("on", anchor.Add(-40*time.Minute)),
		reducedRow("unavailable", anchor))
	logbook := `[{"when":` + jsonString(anchor.Add(-1*time.Minute).Format(time.RFC3339Nano)) + `,"state":"on","entity_id":"` + fixtureEntity + `","name":"Boiler Room","message":"logbook text ` + testToken + `","domain":"automation","context_user_id":"u1"}]`
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/history/period/"):
			_, _ = w.Write([]byte(history))
		case strings.HasPrefix(r.URL.Path, "/api/logbook/"):
			_, _ = w.Write([]byte(logbook))
		default:
			http.NotFound(w, r)
		}
	})
	binding := Binding{
		Entities:         []string{fixtureEntity},
		History:          true,
		Logbook:          true,
		HistoryRetention: 24 * time.Hour,
		MaxWindow:        24 * time.Hour,
		LogbookLimit:     100,
	}
	start := anchor.Add(-2 * time.Hour)
	result, err := srv.client.Window(context.Background(), "boiler", binding, start, anchor.Add(time.Hour), 50)
	if err != nil {
		t.Fatal(err)
	}
	reqs := srv.snapshot(t)
	if len(reqs) != 2 {
		t.Fatalf("requests = %d, want 2", len(reqs))
	}
	historyReq, err := url.ParseRequestURI(reqs[0].uri)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(historyReq.Path, "/api/history/period/") {
		t.Fatalf("history path = %q", historyReq.Path)
	}
	historyPathText := reqs[0].uri
	if index := strings.IndexByte(historyPathText, '?'); index >= 0 {
		historyPathText = historyPathText[:index]
	}
	rawTime := strings.TrimPrefix(historyPathText, "/api/history/period/")
	escapedTime, err := url.PathUnescape(rawTime)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := time.Parse(time.RFC3339, escapedTime); err != nil {
		t.Fatalf("history path time = %q: %v", escapedTime, err)
	}
	if strings.Contains(escapedTime, "/") {
		t.Fatalf("history path time is not one path segment: %q", escapedTime)
	}
	query := historyReq.Query()
	if query.Get("filter_entity_id") != fixtureEntity || query.Get("significant_changes_only") != "0" {
		t.Fatalf("history query = %v", query)
	}
	if !strings.Contains(query.Get("end_time"), "+00:00") || strings.Contains(query.Get("end_time"), "Z") {
		t.Fatalf("end_time has no explicit numeric offset: %q", query.Get("end_time"))
	}
	if _, ok := query["minimal_response"]; !ok {
		t.Fatalf("history query lacks minimal_response: %v", query)
	}
	// Without this flag, the first row is the state at the window start.
	if _, ok := query["skip_initial_state"]; !ok {
		t.Fatalf("history query lacks skip_initial_state: %v", query)
	}
	if _, ok := query["no_attributes"]; !ok {
		t.Fatalf("history query lacks no_attributes: %v", query)
	}
	logReq, err := url.ParseRequestURI(reqs[1].uri)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(logReq.Path, "/api/logbook/") {
		t.Fatalf("logbook path = %q", logReq.Path)
	}
	if logReq.Query().Get("entity") != fixtureEntity || !strings.Contains(logReq.Query().Get("end_time"), "+00:00") {
		t.Fatalf("logbook query = %v", logReq.Query())
	}
	if len(result.Items) != 3 || result.Partial || result.Truncated {
		t.Fatalf("result = %+v, want 3 complete items", result)
	}
	raw, _ := json.Marshal(result.Items)
	if strings.Contains(string(raw), "logbook text") || strings.Contains(string(raw), "Boiler Room") || strings.Contains(string(raw), testToken) {
		t.Fatalf("logbook text reached the evidence: %s", raw)
	}
	logItem := result.Items[2]
	if logItem.Kind != evidence.KindEvent || logItem.Severity != evidence.SeverityInfo {
		t.Fatalf("logbook item = %+v", logItem)
	}
	if logItem.Attributes["domain"] != "sensor" || logItem.Attributes["entity"] != fixtureEntity {
		t.Fatalf("logbook attributes = %#v", logItem.Attributes)
	}
	if _, ok := logItem.Attributes["state"]; ok {
		t.Fatal("logbook item carries a state value")
	}
	if history := result.Items[1]; history.Kind != evidence.KindEvent || history.Severity != evidence.SeverityError {
		t.Fatalf("history unavailable item = %+v", history)
	}
}

func TestWindowEmptyHistoryIsIncomplete(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/history/period/"):
			_, _ = w.Write([]byte(`[]`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	})
	binding := Binding{Entities: []string{fixtureEntity}, History: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour}
	result, err := srv.client.Window(context.Background(), "boiler", binding, testNow.Add(-time.Hour), testNow, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 0 || !result.UnknownCoverage || result.Partial {
		t.Fatalf("result = %+v, want no items and unknown coverage only", result)
	}
}

func TestWindowAppliesRetentionAndWindowClamp(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/history/period/") {
			_, _ = w.Write([]byte(historyBody(testNow, "off")))
			return
		}
		http.NotFound(w, r)
	})
	binding := Binding{Entities: []string{fixtureEntity}, History: true, HistoryRetention: 2 * time.Hour, MaxWindow: 3 * time.Hour}
	result, err := srv.client.Window(context.Background(), "boiler", binding, testNow.Add(-6*time.Hour), testNow, 50)
	if err != nil {
		t.Fatal(err)
	}
	if !result.RetentionLimited || !result.WindowClamped || !result.Truncated {
		t.Fatalf("result = %+v, want retention limited, window clamped and truncated", result)
	}
	reqs := srv.snapshot(t)
	parsed, err := url.ParseRequestURI(reqs[0].uri)
	if err != nil {
		t.Fatal(err)
	}
	startText := strings.TrimPrefix(parsed.Path, "/api/history/period/")
	decoded, err := url.PathUnescape(startText)
	if err != nil {
		t.Fatal(err)
	}
	gotStart, err := time.Parse(time.RFC3339, decoded)
	if err != nil {
		t.Fatal(err)
	}
	if !gotStart.Equal(testNow.Add(-3 * time.Hour)) {
		t.Fatalf("clamped start = %s, want %s", gotStart, testNow.Add(-3*time.Hour))
	}
}

func TestWindowBoundsLogbookLimitAndTotal(t *testing.T) {
	anchor := testNow.Add(-5 * time.Minute)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/history/period/"):
			rows := make([]string, 0, 10)
			for index := 0; index < 10; index++ {
				rows = append(rows, reducedRow("on", anchor.Add(-time.Duration(10-index)*time.Minute)))
			}
			_, _ = w.Write([]byte(historyBody(anchor, "off", rows...)))
		default:
			entries := make([]string, 0, 10)
			for index := 0; index < 10; index++ {
				entries = append(entries, `{"when":`+jsonString(anchor.Add(-time.Duration(10-index)*time.Minute).Format(time.RFC3339Nano))+`,"state":"on","entity_id":"`+fixtureEntity+`","name":"n"}`)
			}
			_, _ = w.Write([]byte(`[` + strings.Join(entries, ",") + `]`))
		}
	})
	binding := Binding{Entities: []string{fixtureEntity}, History: true, Logbook: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour, LogbookLimit: 3}
	result, err := srv.client.Window(context.Background(), "boiler", binding, anchor.Add(-time.Hour), anchor.Add(time.Hour), 8)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 8 || !result.Truncated {
		t.Fatalf("items=%d truncated=%v, want 8 and truncated", len(result.Items), result.Truncated)
	}
	logCount := 0
	for _, item := range result.Items {
		if item.ID != "" && item.Attributes["entity"] == fixtureEntity && item.Attributes["state"] == nil {
			logCount++
		}
	}
	if logCount > binding.LogbookLimit {
		t.Fatalf("logbook items = %d, want <= %d", logCount, binding.LogbookLimit)
	}
	srv.reset()
	binding.Logbook = false
	result, err = srv.client.Window(context.Background(), "boiler", binding, anchor.Add(-time.Hour), anchor.Add(time.Hour), 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 4 || !result.Truncated {
		t.Fatalf("history only items=%d truncated=%v, want 4 and truncated", len(result.Items), result.Truncated)
	}
	if len(srv.snapshot(t)) != 1 {
		t.Fatal("logbook disabled still made a request")
	}
}

// TestWindowLogbookLimitKeepsNewest checks the exact logbook limit without a
// total bound that hides the count.
func TestWindowLogbookLimitKeepsNewest(t *testing.T) {
	anchor := testNow.Add(-5 * time.Minute)
	srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		entries := make([]string, 0, 10)
		for index := 0; index < 10; index++ {
			entries = append(entries, `{"when":`+jsonString(anchor.Add(-time.Duration(10-index)*time.Minute).Format(time.RFC3339Nano))+`,"state":"on","entity_id":"`+fixtureEntity+`","name":"n"}`)
		}
		_, _ = w.Write([]byte(`[` + strings.Join(entries, ",") + `]`))
	})
	binding := Binding{Entities: []string{fixtureEntity}, Logbook: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour, LogbookLimit: 3}
	result, err := srv.client.Window(context.Background(), "boiler", binding, anchor.Add(-time.Hour), anchor.Add(time.Hour), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 3 || !result.Truncated {
		t.Fatalf("items=%d truncated=%v, want 3 and truncated", len(result.Items), result.Truncated)
	}
}

// TestWindowRejectsZonelessAndYearZeroTimes checks the time parser default
// branches for history and logbook rows.
func TestWindowRejectsZonelessAndYearZeroTimes(t *testing.T) {
	anchor := testNow.Add(-5 * time.Minute)
	history := `[[` +
		`{"entity_id":"` + fixtureEntity + `","state":"on","last_changed":"` + anchor.Format("2006-01-02T15:04:05") + `"},` +
		`{"entity_id":"` + fixtureEntity + `","state":"off","last_changed":"0000-01-01T00:00:00Z"}` +
		`]]`
	logbook := `[{"when":"` + anchor.Format("2006-01-02T15:04:05") + `"},{"when":"0000-01-01T00:00:00Z"}]`
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/history/period/") {
			_, _ = w.Write([]byte(history))
			return
		}
		_, _ = w.Write([]byte(logbook))
	})
	binding := Binding{Entities: []string{fixtureEntity}, History: true, Logbook: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour, LogbookLimit: 100}
	result, err := srv.client.Window(context.Background(), "boiler", binding, anchor.Add(-time.Hour), anchor.Add(time.Hour), 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 0 || result.Discarded != 4 || !result.UnknownCoverage {
		t.Fatalf("items=%d discarded=%d unknown=%v, want 0, 4, true", len(result.Items), result.Discarded, result.UnknownCoverage)
	}
}

func TestWindowAuthFailureIsNotPartial(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	binding := Binding{Entities: []string{fixtureEntity}, History: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour}
	_, err := srv.client.Window(context.Background(), "boiler", binding, testNow.Add(-time.Hour), testNow, 50)
	if err == nil {
		t.Fatal("expected an authentication error")
	}
	var coded interface{ Reason() string }
	if !errors.As(err, &coded) || coded.Reason() != "authentication_failed" {
		t.Fatalf("error = %v, want authentication_failed", err)
	}
}

func TestWindowRouteFailureKeepsOtherResults(t *testing.T) {
	anchor := testNow.Add(-5 * time.Minute)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/history/period/") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`[{"when":` + jsonString(anchor.Format(time.RFC3339Nano)) + `,"state":"on","entity_id":"` + fixtureEntity + `","name":"n"}]`))
	})
	binding := Binding{Entities: []string{fixtureEntity}, History: true, Logbook: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour, LogbookLimit: 100}
	result, err := srv.client.Window(context.Background(), "boiler", binding, anchor.Add(-time.Hour), anchor.Add(time.Hour), 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || !result.Partial {
		t.Fatalf("result = %+v, want the logbook item and a partial read", result)
	}
}

func historyBinding(logbook bool) Binding {
	return Binding{Entities: []string{fixtureEntity}, History: true, Logbook: logbook, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour, LogbookLimit: 100}
}

// The state at the window start has the window start as its time. It is not a
// change. A climate entity also repeats a full row for each attribute change.
func TestWindowReportsStateChangesOnly(t *testing.T) {
	start := testNow.Add(-time.Hour)
	full := func(state string, changed, updated time.Time) string {
		return `{"entity_id":"` + fixtureEntity + `","state":` + jsonString(state) + `,"attributes":{},"last_changed":` + jsonString(changed.Format(time.RFC3339Nano)) + `,"last_updated":` + jsonString(updated.Format(time.RFC3339Nano)) + `}`
	}
	changed := start.Add(10 * time.Minute)
	srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[[` + full("off", start, start) + `,` + full("heat", changed, changed) + `,` + full("heat", changed, changed.Add(time.Minute)) + `]]`))
	})
	result, err := srv.client.Window(context.Background(), "boiler", historyBinding(false), start, testNow, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0].Attributes["state"] != "heat" || result.Discarded != 0 {
		t.Fatalf("want one change to heat: %+v", result)
	}
}

func TestWindowAbsentBodyIsNotAnEmptyRead(t *testing.T) {
	for _, body := range []string{"null", "", `[[{"state":null,"last_changed":"2026-12-22T11:30:00+00:00"}]]`} {
		srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/logbook/") {
				_, _ = w.Write([]byte("null"))
				return
			}
			_, _ = w.Write([]byte(body))
		})
		_, err := srv.client.Window(context.Background(), "boiler", historyBinding(true), testNow.Add(-time.Hour), testNow, 50)
		if err == nil {
			t.Errorf("history body %q and a null logbook must fail the read, not read as an empty history", body)
		}
	}
}

// A history body that is not an array of entity lists is a failed route, not
// an empty history. Without an item from another route, the read fails.
func TestWindowHistoryBodyOutsideTheDocumentedShapeFailsTheRead(t *testing.T) {
	bodies := []string{
		"",
		"null",
		"<html>login</html>",
		"NaN",
		`{"error":"x"}`,
		`{}`,
		`"text"`,
		`0`,
		`true`,
		`[null]`,
		`[{}]`,
		`[[{"entity_id":"sensor.boiler_room_temperature"`,
	}
	for _, body := range bodies {
		srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		})
		binding := Binding{Entities: []string{fixtureEntity}, History: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour}
		_, err := srv.client.Window(context.Background(), "boiler", binding, testNow.Add(-time.Hour), testNow, 50)
		if err == nil {
			t.Errorf("history body %q must fail the read, not read as an empty history", body)
			continue
		}
		if !strings.Contains(err.Error(), "history decode") {
			t.Errorf("history body %q gives error %q, want a history decode error", body, err.Error())
		}
	}
}

// A logbook body that is not an array of entry objects is a failed route, not
// an empty logbook. Without an item from another route, the read fails.
func TestWindowLogbookBodyOutsideTheDocumentedShapeFailsTheRead(t *testing.T) {
	bodies := []string{
		"",
		"null",
		"<html>login</html>",
		"NaN",
		`{"error":"x"}`,
		`{}`,
		`"text"`,
		`0`,
		`true`,
		`[null]`,
		`[[]]`,
		`[{"when":`,
	}
	for _, body := range bodies {
		srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		})
		binding := Binding{Entities: []string{fixtureEntity}, Logbook: true, LogbookLimit: 100}
		_, err := srv.client.Window(context.Background(), "boiler", binding, testNow.Add(-time.Hour), testNow, 50)
		if err == nil {
			t.Errorf("logbook body %q must fail the read, not read as an empty logbook", body)
			continue
		}
		if !strings.Contains(err.Error(), "logbook decode") {
			t.Errorf("logbook body %q gives error %q, want a logbook decode error", body, err.Error())
		}
	}
}

// A history route that answers a body outside the documented shape fails like
// an HTTP route error: the item of the other route stays, and the read is
// partial.
func TestWindowInvalidHistoryBodyNextToLogbookItemIsPartial(t *testing.T) {
	anchor := testNow.Add(-5 * time.Minute)
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/history/period/") {
			_, _ = w.Write([]byte("<html>login</html>"))
			return
		}
		_, _ = w.Write([]byte(`[{"when":` + jsonString(anchor.Format(time.RFC3339Nano)) + `,"state":"on","entity_id":"` + fixtureEntity + `","name":"n"}]`))
	})
	result, err := srv.client.Window(context.Background(), "boiler", historyBinding(true), anchor.Add(-time.Hour), anchor.Add(time.Hour), 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || !result.Partial {
		t.Fatalf("result = %+v, want the logbook item and a partial read", result)
	}
}

// One damaged element next to a good one keeps the good rows. The read counts
// the damaged element and reports it.
func TestWindowKeepsGoodRowsNextToADamagedElement(t *testing.T) {
	anchor := testNow.Add(-5 * time.Minute)
	entry := `{"when":` + jsonString(anchor.Format(time.RFC3339Nano)) + `,"state":"on","entity_id":"` + fixtureEntity + `","name":"n"}`
	binding := Binding{Entities: []string{fixtureEntity}, Logbook: true, LogbookLimit: 100}
	for _, damaged := range []string{"null", "[]", `"text"`} {
		srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("[" + damaged + "," + entry + "]"))
		})
		result, err := srv.client.Window(context.Background(), "boiler", binding, anchor.Add(-time.Hour), anchor.Add(time.Hour), 50)
		if err != nil {
			t.Fatalf("logbook with %s: %v", damaged, err)
		}
		if len(result.Items) != 1 || result.Discarded != 1 {
			t.Fatalf("logbook with %s gives %d items and %d discarded, want 1 and 1", damaged, len(result.Items), result.Discarded)
		}
	}
	row := `[{"entity_id":"` + fixtureEntity + `","state":"on","last_changed":` + jsonString(anchor.Format(time.RFC3339Nano)) + `}]`
	for _, damaged := range []string{"null", "{}", `"text"`} {
		rows, empty, discarded, err := decodeHistory([]byte("["+damaged+","+row+"]"), []string{fixtureEntity}, anchor.Add(-time.Hour), anchor.Add(time.Hour))
		if err != nil || empty || discarded != 1 || len(rows[fixtureEntity]) != 1 {
			t.Fatalf("history with %s gives rows %v, empty %v, discarded %d, error %v", damaged, rows, empty, discarded, err)
		}
	}
}

// Each body holds personal data, so no read goes in the source response cache.
func TestReadsStayOutOfTheSourceCache(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/states/") {
			_, _ = w.Write([]byte(stateBody(fixtureEntity, "on")))
			return
		}
		_, _ = w.Write([]byte("[]"))
	})
	srv.client.HTTP = httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, CacheTTL: time.Minute})
	upstream := httptest.NewServer(http.HandlerFunc(srv.serve))
	t.Cleanup(upstream.Close)
	if err := srv.client.HTTP.RegisterDestination("ha", upstream.URL); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := srv.client.Snapshot(context.Background(), "boiler", historyBinding(true), 50); err != nil {
			t.Fatal(err)
		}
		if _, err := srv.client.Window(context.Background(), "boiler", historyBinding(true), testNow.Add(-time.Hour), testNow, 50); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(srv.snapshot(t)); got != 6 {
		t.Fatalf("two reads of three routes send %d requests, want 6", got)
	}
}

// Home Assistant answers HTTP 401 for an entity that the user cannot read. The
// token stays valid, so the entity gets an explicit outcome and the read
// continues with the next entity.
func TestSnapshotDeniedEntityKeepsOtherItems(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/states/sensor.denied" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/api/" {
			_, _ = w.Write([]byte(`{"message":"API running."}`))
			return
		}
		_, _ = w.Write([]byte(stateBody(strings.TrimPrefix(r.URL.Path, "/api/states/"), "on")))
	})
	result, err := srv.client.Snapshot(context.Background(), "boiler", Binding{Entities: []string{"sensor.a", "sensor.denied", "sensor.b"}}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 3 || !result.Partial {
		t.Fatalf("items=%d partial=%t, want three items and a partial read", len(result.Items), result.Partial)
	}
	denied := result.Items[1]
	if denied.Attributes["entity"] != "sensor.denied" || denied.Attributes["denied"] != true ||
		denied.Attributes["found"] != false || denied.Severity != evidence.SeverityUnknown {
		t.Fatalf("denied item = %+v", denied)
	}
	if result.Items[2].Attributes["entity"] != "sensor.b" || result.Items[2].Attributes["state"] != "on" {
		t.Fatalf("the entity after the denied one is absent: %+v", result.Items[2].Attributes)
	}
	// One state request, the token probe, and the state request of the last
	// entity. The probe answers HTTP 200, so it is not a failed login.
	reqs := srv.snapshot(t)
	if len(reqs) != 4 || reqs[2].uri != "/api/" {
		t.Fatalf("requests = %+v", reqs)
	}
}

// A revoked token answers HTTP 401 on every route, also on GET /api/. The read
// fails, and no item reports a denied entity.
func TestSnapshotRevokedTokenFailsTheRead(t *testing.T) {
	unauthorized := 0
	srv := newTestServer(t, func(w http.ResponseWriter, _ *http.Request) {
		unauthorized++
		w.WriteHeader(http.StatusUnauthorized)
	})
	_, err := srv.client.Snapshot(context.Background(), "boiler", Binding{Entities: []string{"sensor.a", "sensor.b", "sensor.c"}}, 50)
	if err == nil {
		t.Fatal("expected an authentication error")
	}
	var coded interface{ Reason() string }
	if !errors.As(err, &coded) || coded.Reason() != "authentication_failed" {
		t.Fatalf("error = %v, want authentication_failed", err)
	}
	if unauthorized != 2 {
		t.Fatalf("HTTP 401 answers = %d, want 2", unauthorized)
	}
	if len(srv.snapshot(t)) != 2 {
		t.Fatalf("requests = %+v, want the state route and the token probe", srv.snapshot(t))
	}
}

// Each HTTP 401 answer counts as a failed login for the client address, so one
// read accepts a small number of them. The entities after the bound stay
// unread.
func TestSnapshotBoundedUnauthorizedAnswers(t *testing.T) {
	unauthorized := 0
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/" {
			_, _ = w.Write([]byte(`{"message":"API running."}`))
			return
		}
		unauthorized++
		w.WriteHeader(http.StatusUnauthorized)
	})
	binding := Binding{Entities: []string{"sensor.d1", "sensor.d2", "sensor.d3"}}
	result, err := srv.client.Snapshot(context.Background(), "boiler", binding, 50)
	if err != nil {
		t.Fatal(err)
	}
	if unauthorized != 2 {
		t.Fatalf("HTTP 401 answers = %d, want 2", unauthorized)
	}
	if len(result.Items) != 2 || !result.Partial {
		t.Fatalf("items=%d partial=%t, want two denied items and a partial read", len(result.Items), result.Partial)
	}
	reqs := srv.snapshot(t)
	if len(reqs) != 3 {
		t.Fatalf("requests = %+v, want the first two state routes and the probe", reqs)
	}
	for _, req := range reqs {
		if strings.HasSuffix(req.uri, "sensor.d3") {
			t.Fatal("the read passed the 401 bound and requested a third entity")
		}
	}
}

// One history request carries a bounded chunk of entities. Home Assistant
// removes an entity that the user cannot read and an entity without rows from
// the response, so the adapter matches each list by the entity id of its first
// row and never by its position.
func TestWindowBatchesHistoryByEntityID(t *testing.T) {
	start := testNow.Add(-time.Hour)
	anchor := testNow.Add(-5 * time.Minute)
	first, second, third := "sensor.first_tank", "sensor.second_tank", "sensor.third_tank"
	list := func(entity, state string, at time.Time) string {
		baseline := at.Add(-3 * time.Hour)
		full := `{"entity_id":"` + entity + `","state":"off","attributes":{},"last_changed":` +
			jsonString(baseline.Format(time.RFC3339Nano)) + `,"last_updated":` + jsonString(baseline.Format(time.RFC3339Nano)) + `}`
		return `[` + full + `,` + reducedRow(state, at) + `]`
	}
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/history/period/") {
			http.NotFound(w, r)
			return
		}
		// The third list arrives first, and the second entity has no list.
		_, _ = w.Write([]byte(`[` + list(third, "on", anchor) + `,` + list(first, "off", anchor.Add(-time.Minute)) + `]`))
	})
	binding := Binding{
		Entities:         []string{first, second, third},
		History:          true,
		HistoryRetention: 24 * time.Hour,
		MaxWindow:        24 * time.Hour,
	}
	result, err := srv.client.Window(context.Background(), "boiler", binding, start, testNow, 50)
	if err != nil {
		t.Fatal(err)
	}
	reqs := srv.snapshot(t)
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want one history request for three entities", len(reqs))
	}
	parsed, err := url.ParseRequestURI(reqs[0].uri)
	if err != nil {
		t.Fatal(err)
	}
	if got := parsed.Query().Get("filter_entity_id"); got != first+","+second+","+third {
		t.Fatalf("filter_entity_id = %q", got)
	}
	if len(result.Items) != 2 {
		t.Fatalf("items = %d, want two", len(result.Items))
	}
	seen := make(map[string]time.Time, len(result.Items))
	for _, item := range result.Items {
		name, _ := item.Attributes["entity"].(string)
		seen[name] = item.ObservedAt
	}
	if !seen[third].Equal(anchor) || !seen[first].Equal(anchor.Add(-time.Minute)) {
		t.Fatalf("a list reached the wrong entity: %v", seen)
	}
	if _, ok := seen[second]; ok {
		t.Fatal("an entity without a list received an item")
	}
	// An entity without a list is not proof that nothing changed.
	if !result.UnknownCoverage || result.Partial {
		t.Fatalf("unknown coverage=%t partial=%t", result.UnknownCoverage, result.Partial)
	}
}

// newBodyLimitedServer builds the test server with a small response body limit.
func newBodyLimitedServer(t *testing.T, maxBody int64, handler http.HandlerFunc) *testServer {
	t.Helper()
	ts := &testServer{}
	ts.serve = func(w http.ResponseWriter, r *http.Request) {
		ts.mu.Lock()
		ts.reqs = append(ts.reqs, recordedRequest{method: r.Method, uri: r.RequestURI, auth: r.Header.Get("Authorization")})
		if r.Method != http.MethodGet {
			ts.nonGET++
		}
		ts.mu.Unlock()
		handler(w, r)
	}
	srv := httptest.NewServer(http.HandlerFunc(ts.serve))
	t.Cleanup(srv.Close)
	hc := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, Now: func() time.Time { return testNow }, MaxBody: maxBody})
	if err := hc.RegisterDestination("ha", srv.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New([]redaction.Rule{{Exact: testToken}})
	if err != nil {
		t.Fatal(err)
	}
	ts.client = &Client{
		HTTP:     hc,
		DestName: "ha",
		Headers:  map[string]string{"Authorization": "Bearer " + testToken},
		Redact:   engine,
		Now:      func() time.Time { return testNow },
		MaxItems: 200,
	}
	return ts
}

// One entity with a body above the byte limit no longer hides the other
// entities of its group. The read splits the group and reads each half.
func TestWindowSplitsHistoryGroupOnBodyLimit(t *testing.T) {
	start := testNow.Add(-time.Hour)
	anchor := testNow.Add(-5 * time.Minute)
	entities := []string{"sensor.e01", "sensor.e02", "sensor.e03", "sensor.e04", "sensor.e05", "sensor.e06", "sensor.e07", "sensor.e08"}
	lists := func(filter string, large bool) string {
		var out []string
		for _, entity := range strings.Split(filter, ",") {
			state := "on"
			if large && entity == "sensor.e04" {
				state = strings.Repeat("x", 2048)
			}
			baseline := anchor.Add(-3 * time.Hour)
			out = append(out, `[{"entity_id":"`+entity+`","state":"off","attributes":{},"last_changed":`+
				jsonString(baseline.Format(time.RFC3339Nano))+`,"last_updated":`+jsonString(baseline.Format(time.RFC3339Nano))+`},`+
				reducedRow(state, anchor)+`]`)
		}
		return `[` + strings.Join(out, ",") + `]`
	}
	srv := newBodyLimitedServer(t, 1024, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/history/period/") {
			http.NotFound(w, r)
			return
		}
		filter := r.URL.Query().Get("filter_entity_id")
		_, _ = w.Write([]byte(lists(filter, strings.Contains(filter, "sensor.e04"))))
	})
	binding := Binding{Entities: entities, History: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour}
	result, err := srv.client.Window(context.Background(), "boiler", binding, start, testNow, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 7 || !result.Partial {
		t.Fatalf("items=%d partial=%t, want seven items and a partial read", len(result.Items), result.Partial)
	}
	for _, item := range result.Items {
		if item.Attributes["entity"] == "sensor.e04" {
			t.Fatal("the entity above the byte limit reported history")
		}
	}
	if result.Omitted != 1 {
		t.Fatalf("omitted = %d, want the one entity that stays unread", result.Omitted)
	}
}

// After the 401 bound, Snapshot counts the entities that stay unread.
func TestSnapshotCountsUnreadEntitiesAfterTheBound(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/":
			_, _ = w.Write([]byte(`{"message":"API running."}`))
		case "/api/states/sensor.a":
			_, _ = w.Write([]byte(stateBody("sensor.a", "on")))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	})
	result, err := srv.client.Snapshot(context.Background(), "boiler", Binding{
		Entities: []string{"sensor.a", "sensor.denied1", "sensor.denied2", "sensor.after"},
	}, 50)
	if err != nil || len(result.Items) != 3 || !result.Partial {
		t.Fatalf("items=%d partial=%t err=%v", len(result.Items), result.Partial, err)
	}
	if result.Omitted != 1 {
		t.Fatalf("omitted=%d, want the one entity after the bound", result.Omitted)
	}
}

// A probe that fails for another reason than 401 does not mean a revoked token.
// The items that the read already has stay.
func TestSnapshotProbeErrorKeepsItems(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/":
			w.WriteHeader(http.StatusInternalServerError)
		case "/api/states/sensor.denied":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			_, _ = w.Write([]byte(stateBody(strings.TrimPrefix(r.URL.Path, "/api/states/"), "on")))
		}
	})
	result, err := srv.client.Snapshot(context.Background(), "boiler", Binding{Entities: []string{"sensor.a", "sensor.denied", "sensor.b"}}, 50)
	if err != nil {
		t.Fatalf("a failed probe lost the read: %v", err)
	}
	if len(result.Items) != 1 || !result.Partial {
		t.Fatalf("items=%d partial=%t, want the first item and a partial read", len(result.Items), result.Partial)
	}
	if result.Items[0].Attributes["entity"] != "sensor.a" {
		t.Fatalf("item = %+v", result.Items[0].Attributes)
	}
}

// Without an item, a failed probe fails the read, and the error is not
// authentication_failed.
func TestSnapshotProbeErrorWithoutItemsFails(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	})
	_, err := srv.client.Snapshot(context.Background(), "boiler", Binding{Entities: []string{"sensor.denied"}}, 50)
	if err == nil {
		t.Fatal("expected an error")
	}
	var coded interface{ Reason() string }
	if errors.As(err, &coded) && coded.Reason() == "authentication_failed" {
		t.Fatalf("a failed probe is reported as a revoked token: %v", err)
	}
}

// The 401 bound ends the reads that can answer 401. It keeps the items that
// the read already has, and the entities after the bound stay unread.
func TestWindowBoundKeepsItemsAndCountsOmitted(t *testing.T) {
	start := testNow.Add(-time.Hour)
	anchor := testNow.Add(-5 * time.Minute)
	entities := make([]string, 0, 33)
	for index := 0; index < 33; index++ {
		entities = append(entities, fmt.Sprintf("sensor.g%02d", index))
	}
	unauthorized := 0
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/" {
			_, _ = w.Write([]byte(`{"message":"API running."}`))
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/history/period/") {
			http.NotFound(w, r)
			return
		}
		filter := r.URL.Query().Get("filter_entity_id")
		if strings.Contains(filter, "sensor.g00") {
			var lists []string
			for _, entity := range strings.Split(filter, ",") {
				baseline := anchor.Add(-3 * time.Hour)
				lists = append(lists, `[{"entity_id":"`+entity+`","state":"off","attributes":{},"last_changed":`+
					jsonString(baseline.Format(time.RFC3339Nano))+`,"last_updated":`+jsonString(baseline.Format(time.RFC3339Nano))+`},`+
					reducedRow("on", anchor)+`]`)
			}
			_, _ = w.Write([]byte(`[` + strings.Join(lists, ",") + `]`))
			return
		}
		unauthorized++
		w.WriteHeader(http.StatusUnauthorized)
	})
	binding := Binding{Entities: entities, History: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour}
	result, err := srv.client.Window(context.Background(), "boiler", binding, start, testNow, 100)
	if err != nil {
		t.Fatalf("the bound lost the read: %v", err)
	}
	if len(result.Items) != 8 || !result.Partial {
		t.Fatalf("items=%d partial=%t, want eight items and a partial read", len(result.Items), result.Partial)
	}
	if unauthorized != 2 {
		t.Fatalf("HTTP 401 answers = %d, want 2", unauthorized)
	}
	// The two refused groups got an answer and stay uncounted. The bound leaves
	// the last two groups unread, 8 + 1.
	if result.Omitted != 9 {
		t.Fatalf("omitted = %d, want the nine entities that the bound left unread", result.Omitted)
	}
}

// A read without an item and with at least one failed request returns the first
// error. A read with items keeps them and is partial. The rule holds for the
// logbook route, the history route and each level of a split.
func TestWindowWithoutItemsReturnsTheFirstError(t *testing.T) {
	start := testNow.Add(-time.Hour)
	type testCase struct {
		name     string
		entities []string
		binding  Binding
		maxBody  int64
		probe    int
		want     string
		handler  func(chunk []string) (status int, body string)
	}
	cases := []testCase{
		{
			name:     "logbook returns HTTP 500 for each entity",
			entities: []string{"sensor.l1", "sensor.l2"},
			binding:  Binding{Logbook: true},
			want:     "logbook route returned HTTP 500",
			handler: func([]string) (int, string) {
				return http.StatusInternalServerError, ""
			},
		},
		{
			name:     "history route returns HTTP 401 and the token probe HTTP 200",
			entities: []string{"sensor.h1", "sensor.h2"},
			binding:  Binding{History: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour},
			want:     "HTTP 401",
			handler: func([]string) (int, string) {
				return http.StatusUnauthorized, ""
			},
		},
		{
			name:     "one entity above the byte limit",
			entities: []string{"sensor.big"},
			binding:  Binding{History: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour},
			want:     "exceeds configured limit",
			maxBody:  64,
			handler: func([]string) (int, string) {
				return http.StatusOK, `[{"entity_id":"sensor.big","state":"` + strings.Repeat("x", 2048) + `"}]`
			},
		},
		{
			name:     "split group, first half HTTP 500 and second half empty",
			entities: []string{"sensor.s1", "sensor.s2"},
			binding:  Binding{History: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour},
			maxBody:  1024,
			want:     "history route returned HTTP 500",
			handler: func(chunk []string) (int, string) {
				if len(chunk) > 1 {
					return http.StatusOK, `[{"entity_id":"` + chunk[0] + `","state":"` + strings.Repeat("x", 2048) + `"}]`
				}
				if chunk[0] == "sensor.s1" {
					return http.StatusInternalServerError, ""
				}
				return http.StatusOK, `[]`
			},
		},
		{
			name:     "split group, first half empty and second half HTTP 500",
			entities: []string{"sensor.s1", "sensor.s2"},
			binding:  Binding{History: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour},
			maxBody:  1024,
			want:     "history route returned HTTP 500",
			handler: func(chunk []string) (int, string) {
				if len(chunk) > 1 {
					return http.StatusOK, `[{"entity_id":"` + chunk[0] + `","state":"` + strings.Repeat("x", 2048) + `"}]`
				}
				if chunk[0] == "sensor.s2" {
					return http.StatusInternalServerError, ""
				}
				return http.StatusOK, `[]`
			},
		},
		{
			name:     "history route returns HTTP 401 and the token probe HTTP 503",
			entities: []string{"sensor.h1"},
			binding:  Binding{History: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour},
			probe:    http.StatusServiceUnavailable,
			want:     "api status route returned HTTP 503",
			handler: func([]string) (int, string) {
				return http.StatusUnauthorized, ""
			},
		},
		{
			name:     "logbook route returns HTTP 401 and the token probe HTTP 503",
			entities: []string{"sensor.l1"},
			binding:  Binding{Logbook: true},
			probe:    http.StatusServiceUnavailable,
			want:     "api status route returned HTTP 503",
			handler: func([]string) (int, string) {
				return http.StatusUnauthorized, ""
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			handler := func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/" {
					if c.probe != 0 {
						w.WriteHeader(c.probe)
						return
					}
					_, _ = w.Write([]byte(`{"message":"API running."}`))
					return
				}
				chunk := []string{"none"}
				if strings.HasPrefix(r.URL.Path, "/api/history/period/") {
					chunk = strings.Split(r.URL.Query().Get("filter_entity_id"), ",")
				}
				status, body := c.handler(chunk)
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
			}
			srv := newTestServer(t, handler)
			if c.maxBody > 0 {
				srv = newBodyLimitedServer(t, c.maxBody, handler)
			}
			c.binding.Entities = c.entities
			result, err := srv.client.Window(context.Background(), "boiler", c.binding, start, testNow, 100)
			if err == nil {
				t.Fatalf("a read without an item reported success: items=%d partial=%t", len(result.Items), result.Partial)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error=%v, want the first failure %q", err, c.want)
			}
		})
	}
}

// The same failures next to one good item keep the item and report a partial
// read. The good item comes first, so the failure reaches a read with an item.
func TestWindowFailureNextToOneGoodItemIsPartial(t *testing.T) {
	start := testNow.Add(-time.Hour)
	anchor := testNow.Add(-5 * time.Minute)
	list := func(entity string) string {
		baseline := anchor.Add(-3 * time.Hour)
		return `[{"entity_id":"` + entity + `","state":"off","attributes":{},"last_changed":` +
			jsonString(baseline.Format(time.RFC3339Nano)) + `,"last_updated":` + jsonString(baseline.Format(time.RFC3339Nano)) + `},` +
			reducedRow("on", anchor) + `]`
	}
	t.Run("logbook 500 after one entry", func(t *testing.T) {
		srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("entity") == "sensor.good" {
				_, _ = w.Write([]byte(`[{"when":"` + anchor.Format(time.RFC3339Nano) + `","domain":"sensor","entity_id":"sensor.good"}]`))
				return
			}
			w.WriteHeader(http.StatusInternalServerError)
		})
		result, err := srv.client.Window(context.Background(), "boiler", Binding{
			Entities: []string{"sensor.good", "sensor.bad"}, Logbook: true,
		}, start, testNow, 100)
		if err != nil || len(result.Items) != 1 || !result.Partial {
			t.Fatalf("items=%d partial=%t err=%v", len(result.Items), result.Partial, err)
		}
		if result.Omitted != 0 {
			t.Fatalf("omitted=%d, want 0: a failed route is not a local bound", result.Omitted)
		}
	})

	t.Run("history 401 on the second group", func(t *testing.T) {
		entities := make([]string, 0, 9)
		for index := 0; index < 9; index++ {
			entities = append(entities, fmt.Sprintf("sensor.h%02d", index))
		}
		srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/" {
				_, _ = w.Write([]byte(`{"message":"API running."}`))
				return
			}
			chunk := strings.Split(r.URL.Query().Get("filter_entity_id"), ",")
			if chunk[0] != "sensor.h00" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			var lists []string
			for _, entity := range chunk {
				lists = append(lists, list(entity))
			}
			_, _ = w.Write([]byte(`[` + strings.Join(lists, ",") + `]`))
		})
		result, err := srv.client.Window(context.Background(), "boiler", Binding{
			Entities: entities, History: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour,
		}, start, testNow, 100)
		if err != nil || len(result.Items) != 8 || !result.Partial {
			t.Fatalf("items=%d partial=%t err=%v", len(result.Items), result.Partial, err)
		}
		if result.Omitted != 0 {
			t.Fatalf("omitted=%d, want 0: a refused route is not a local bound", result.Omitted)
		}
	})

	t.Run("byte limit splits and keeps the other entity", func(t *testing.T) {
		srv := newBodyLimitedServer(t, 512, func(w http.ResponseWriter, r *http.Request) {
			chunk := strings.Split(r.URL.Query().Get("filter_entity_id"), ",")
			for _, entity := range chunk {
				if entity == "sensor.big" {
					_, _ = w.Write([]byte(`[{"entity_id":"sensor.big","state":"` + strings.Repeat("x", 2048) + `"}]`))
					return
				}
			}
			var lists []string
			for _, entity := range chunk {
				lists = append(lists, list(entity))
			}
			_, _ = w.Write([]byte(`[` + strings.Join(lists, ",") + `]`))
		})
		result, err := srv.client.Window(context.Background(), "boiler", Binding{
			Entities: []string{"sensor.small", "sensor.big"}, History: true,
			HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour,
		}, start, testNow, 100)
		if err != nil || len(result.Items) != 1 || !result.Partial {
			t.Fatalf("items=%d partial=%t err=%v", len(result.Items), result.Partial, err)
		}
		if !result.UnknownCoverage || result.Omitted != 1 {
			t.Fatalf("unknown coverage=%t omitted=%d", result.UnknownCoverage, result.Omitted)
		}
	})

	t.Run("logbook byte limit counts the unread entity", func(t *testing.T) {
		srv := newBodyLimitedServer(t, 512, func(w http.ResponseWriter, r *http.Request) {
			entity := r.URL.Query().Get("entity")
			domain := "sensor"
			if entity == "sensor.big" {
				domain = strings.Repeat("x", 2048)
			}
			_, _ = w.Write([]byte(`[{"when":"` + anchor.Format(time.RFC3339Nano) + `","domain":"` + domain + `","entity_id":"` + entity + `"}]`))
		})
		result, err := srv.client.Window(context.Background(), "boiler", Binding{
			Entities: []string{"sensor.big", "sensor.small"}, Logbook: true,
		}, start, testNow, 100)
		if err != nil || len(result.Items) != 1 || !result.Partial {
			t.Fatalf("items=%d partial=%t err=%v", len(result.Items), result.Partial, err)
		}
		if !result.UnknownCoverage || result.Omitted != 1 {
			t.Fatalf("unknown coverage=%t omitted=%d", result.UnknownCoverage, result.Omitted)
		}
	})

	t.Run("split keeps the error of the first half", func(t *testing.T) {
		srv := newBodyLimitedServer(t, 512, func(w http.ResponseWriter, r *http.Request) {
			chunk := strings.Split(r.URL.Query().Get("filter_entity_id"), ",")
			if len(chunk) > 1 {
				w.Header().Set("Connection", "close")
				_, _ = w.Write([]byte(`[{"entity_id":"` + chunk[0] + `","state":"` + strings.Repeat("x", 2048) + `"}]`))
				return
			}
			if chunk[0] == "sensor.f1" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`[` + list(chunk[0]) + `]`))
		})
		result, err := srv.client.Window(context.Background(), "boiler", Binding{
			Entities: []string{"sensor.f1", "sensor.good"}, History: true,
			HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour,
		}, start, testNow, 100)
		if err != nil || len(result.Items) != 1 || !result.Partial {
			t.Fatalf("items=%d partial=%t err=%v reqs=%+v", len(result.Items), result.Partial, err, srv.snapshot(t))
		}
		if result.Omitted != 0 {
			t.Fatalf("omitted=%d, want 0", result.Omitted)
		}
	})
}

// historyRows gives the history rows of one entity with one change.
func historyRows(entity string) string {
	anchor := testNow.Add(-5 * time.Minute)
	baseline := jsonString(anchor.Add(-3 * time.Hour).Format(time.RFC3339Nano))
	return `[{"entity_id":"` + entity + `","state":"off","attributes":{},"last_changed":` + baseline +
		`,"last_updated":` + baseline + `},` + reducedRow("on", anchor) + `]`
}

// The local rate limit ends a read, keeps its items, and counts each entity that
// it left unread.
func TestRateLimitCountsUnreadEntities(t *testing.T) {
	limited := func(t *testing.T, requests int, handler http.HandlerFunc) *testServer {
		t.Helper()
		srv := newBodyLimitedServer(t, 4096, handler)
		if err := srv.client.HTTP.SetSourceLimits("ha", httpx.SourceLimits{MaxRequestsPerMinute: requests}); err != nil {
			t.Fatal(err)
		}
		return srv
	}
	check := func(t *testing.T, result Result, err error, items, omitted int) {
		t.Helper()
		if err != nil || len(result.Items) != items || !result.Partial || result.Omitted != omitted {
			t.Fatalf("items=%d partial=%t omitted=%d err=%v, want items=%d partial=true omitted=%d",
				len(result.Items), result.Partial, result.Omitted, err, items, omitted)
		}
	}
	start := testNow.Add(-time.Hour)
	history := func(entities []string) Binding {
		return Binding{Entities: entities, History: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour}
	}
	rows := func(w http.ResponseWriter, chunk []string) {
		lists := make([]string, 0, len(chunk))
		for _, entity := range chunk {
			lists = append(lists, historyRows(entity))
		}
		_, _ = w.Write([]byte(`[` + strings.Join(lists, ",") + `]`))
	}

	t.Run("snapshot", func(t *testing.T) {
		srv := limited(t, 2, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(stateBody(strings.TrimPrefix(r.URL.Path, "/api/states/"), "on")))
		})
		result, err := srv.client.Snapshot(context.Background(), "boiler", Binding{
			Entities: []string{"sensor.a", "sensor.b", "sensor.c", "sensor.d"},
		}, 50)
		check(t, result, err, 2, 2)
	})

	t.Run("history groups", func(t *testing.T) {
		entities := make([]string, 0, 25)
		for index := 0; index < 25; index++ {
			entities = append(entities, fmt.Sprintf("sensor.r%02d", index))
		}
		srv := limited(t, 2, func(w http.ResponseWriter, r *http.Request) {
			rows(w, strings.Split(r.URL.Query().Get("filter_entity_id"), ","))
		})
		result, err := srv.client.Window(context.Background(), "boiler", history(entities), start, testNow, 100)
		check(t, result, err, 16, 9)
	})

	// The limit applies after an earlier failure in the same split, so the first
	// error of the split is not the rate limit.
	t.Run("history split after a failure", func(t *testing.T) {
		srv := limited(t, 4, func(w http.ResponseWriter, r *http.Request) {
			filter := r.URL.Query().Get("filter_entity_id")
			switch filter {
			case "sensor.a,sensor.b":
				rows(w, []string{"sensor.a", "sensor.b"})
			case "sensor.c":
				w.WriteHeader(http.StatusInternalServerError)
			default:
				_, _ = w.Write([]byte(strings.Repeat("x", 8192)))
			}
		})
		result, err := srv.client.Window(context.Background(), "boiler",
			history([]string{"sensor.a", "sensor.b", "sensor.c", "sensor.d"}), start, testNow, 100)
		check(t, result, err, 2, 1)
	})

	t.Run("logbook", func(t *testing.T) {
		srv := limited(t, 2, func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`[{"when":"` + testNow.Add(-5*time.Minute).Format(time.RFC3339Nano) + `"}]`))
		})
		result, err := srv.client.Window(context.Background(), "boiler", Binding{
			Entities: []string{"sensor.a", "sensor.b", "sensor.c", "sensor.d"}, Logbook: true,
		}, start, testNow, 100)
		check(t, result, err, 2, 2)
	})
}

// The bound stops both routes, and every entity after it counts as unread.
func TestWindowStopCountsOmittedForBothRoutes(t *testing.T) {
	start := testNow.Add(-time.Hour)
	anchor := testNow.Add(-5 * time.Minute)
	entities := make([]string, 0, 17)
	for index := 0; index < 17; index++ {
		entities = append(entities, fmt.Sprintf("sensor.t%02d", index))
	}
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/" {
			_, _ = w.Write([]byte(`{"message":"API running."}`))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/logbook/") {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		chunk := strings.Split(r.URL.Query().Get("filter_entity_id"), ",")
		if chunk[0] != "sensor.t00" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var lists []string
		for _, entity := range chunk {
			baseline := anchor.Add(-3 * time.Hour)
			lists = append(lists, `[{"entity_id":"`+entity+`","state":"off","attributes":{},"last_changed":`+
				jsonString(baseline.Format(time.RFC3339Nano))+`,"last_updated":`+jsonString(baseline.Format(time.RFC3339Nano))+`},`+
				reducedRow("on", anchor)+`]`)
		}
		_, _ = w.Write([]byte(`[` + strings.Join(lists, ",") + `]`))
	})
	result, err := srv.client.Window(context.Background(), "boiler", Binding{
		Entities: entities, History: true, HistoryRetention: 24 * time.Hour, MaxWindow: 24 * time.Hour, Logbook: true,
	}, start, testNow, 100)
	if err != nil || len(result.Items) != 8 || !result.Partial {
		t.Fatalf("items=%d partial=%t err=%v", len(result.Items), result.Partial, err)
	}
	if got := srv.snapshot(t); len(got) != 4 {
		t.Fatalf("requests=%d, want three history requests and one probe, and no logbook request", len(got))
	}
	if result.Omitted != 9 {
		t.Fatalf("omitted=%d, want the nine entities that the bound left unread", result.Omitted)
	}
}

// The documented binding size is 64 entities, the maximum of the validation.
// With history and logbook on, the read stays inside the default limit of 100
// source requests each minute.
func TestWindowMaxBindingFitsRequestLimit(t *testing.T) {
	start := testNow.Add(-time.Hour)
	anchor := testNow.Add(-5 * time.Minute)
	entities := make([]string, 0, 64)
	for index := 0; index < 64; index++ {
		entities = append(entities, fmt.Sprintf("sensor.tank_%02d", index))
	}
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/logbook/") {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/history/period/") {
			http.NotFound(w, r)
			return
		}
		lists := make([]string, 0, 8)
		for _, entity := range strings.Split(r.URL.Query().Get("filter_entity_id"), ",") {
			baseline := anchor.Add(-3 * time.Hour)
			lists = append(lists, `[{"entity_id":"`+entity+`","state":"off","attributes":{},"last_changed":`+
				jsonString(baseline.Format(time.RFC3339Nano))+`,"last_updated":`+jsonString(baseline.Format(time.RFC3339Nano))+`},`+
				reducedRow("on", anchor)+`]`)
		}
		_, _ = w.Write([]byte(`[` + strings.Join(lists, ",") + `]`))
	})
	if err := srv.client.HTTP.SetSourceLimits("ha", httpx.SourceLimits{MaxRequestsPerMinute: 100, MaxInFlight: 2}); err != nil {
		t.Fatal(err)
	}
	binding := Binding{
		Entities:         entities,
		History:          true,
		Logbook:          true,
		HistoryRetention: 24 * time.Hour,
		MaxWindow:        24 * time.Hour,
		LogbookLimit:     100,
	}
	result, err := srv.client.Window(context.Background(), "boiler", binding, start, testNow, 200)
	if err != nil {
		t.Fatalf("a full binding did not fit the request limit: %v", err)
	}
	if got := len(srv.snapshot(t)); got != 72 {
		t.Fatalf("requests = %d, want 8 history requests and 64 logbook requests", got)
	}
	if len(result.Items) != 64 {
		t.Fatalf("items = %d, want 64", len(result.Items))
	}
}

// The request budget of a source can end between two entities.
func TestSnapshotBudgetEndIsPartial(t *testing.T) {
	srv := newTestServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(stateBody(strings.TrimPrefix(r.URL.Path, "/api/states/"), "on")))
	})
	if err := srv.client.HTTP.SetSourceLimits("ha", httpx.SourceLimits{MaxRequestsPerMinute: 2}); err != nil {
		t.Fatal(err)
	}
	result, err := srv.client.Snapshot(context.Background(), "boiler", Binding{Entities: []string{"sensor.a", "sensor.b", "sensor.c", "sensor.d"}}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 || !result.Partial || len(srv.snapshot(t)) != 2 {
		t.Fatalf("items=%d partial=%t", len(result.Items), result.Partial)
	}
	for index, item := range result.Items {
		if item.Attributes["found"] == false || item.Order != index {
			t.Fatalf("item %d: order=%d %+v", index, item.Order, item.Attributes)
		}
	}
}

// The request has whole seconds, so the end goes up to the next second.
func TestWindowEndKeepsTheLastSecond(t *testing.T) {
	end := testNow.Add(-500 * time.Millisecond)
	client := &Client{}
	for _, path := range []string{client.historyPath([]string{fixtureEntity}, end.Add(-time.Hour), end), client.logbookPath(fixtureEntity, end.Add(-time.Hour), end)} {
		if !strings.Contains(path, "end_time="+url.QueryEscape("2026-12-22T12:00:00+00:00")) {
			t.Fatalf("the request loses the last second: %s", path)
		}
	}
}
