package scrutiny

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

func fixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "upstream", "testdata", "scrutiny", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

type testServer struct {
	mu       sync.Mutex
	requests []string
	summary  func() (int, string)
	health   func() (int, string)
}

func (s *testServer) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests = append(s.requests, r.Method+" "+r.URL.RequestURI())
		s.mu.Unlock()
		if r.Method != http.MethodGet || r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case SummaryPath:
			code, body := s.summary()
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		case HealthPath:
			code, body := s.health()
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
		default:
			http.NotFound(w, r)
		}
	}
}

// readTime is the clock of each test client. The fixtures hold fixed dates, so a
// real clock would make them stale.
var readTime = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

func newTestClient(t *testing.T, server *testServer) *Client {
	t.Helper()
	httpServer := httptest.NewServer(server.handler(t))
	t.Cleanup(httpServer.Close)
	clock := func() time.Time { return readTime }
	locked := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, Now: clock})
	if err := locked.RegisterDestination("upstream", httpServer.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &Client{
		HTTP:     locked,
		DestName: "upstream",
		Redact:   engine,
		Now:      clock,
		MaxItems: 200,
	}
}

func disk(id, label string) Disk {
	return Disk{ScrutinyUUID: "00000000-0000-4000-8000-000000000" + id, Label: label}
}

func itemsByDisk(items []evidence.Item) map[string]evidence.Item {
	out := map[string]evidence.Item{}
	for _, item := range items {
		if label, _ := item.Attributes["disk"].(string); label != "" {
			out[label] = item
		}
	}
	return out
}

func TestScrutinySnapshotStates(t *testing.T) {
	stateBody := fixture(t, "summary-states-v0.11.0.json")
	server := &testServer{
		summary: func() (int, string) { return http.StatusOK, stateBody },
		health:  func() (int, string) { return http.StatusOK, fixture(t, "health-ok-v0.11.0.json") },
	}
	client := newTestClient(t, server)
	disks := []Disk{
		disk("101", "disk-101"), disk("102", "disk-102"), disk("103", "disk-103"),
		disk("104", "disk-104"), disk("105", "disk-105"), disk("106", "disk-106"),
		disk("107", "disk-107"), disk("108", "disk-108"), disk("109", "disk-109"),
		disk("110", "disk-110"), disk("111", "disk-111"),
	}
	result, err := client.Read(context.Background(), "nas", Options{Disks: disks, StaleAfter: 24 * time.Hour})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if result.Partial || result.Discarded != 0 || result.Truncated || result.MissingExpected {
		t.Fatalf("coverage flags: %+v", result)
	}
	if len(result.Items) != len(disks) {
		t.Fatalf("items %d", len(result.Items))
	}
	byDisk := itemsByDisk(result.Items)
	type want struct {
		state       string
		severity    evidence.Severity
		status      float64
		failedSmart bool
		failedScrut bool
		override    bool
		unknownBits bool
		temp        float64
		hours       float64
		archived    bool
		observed    time.Time
		timeKnown   bool
	}
	source := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	wants := map[string]want{
		"disk-101": {"healthy", evidence.SeverityInfo, 0, false, false, false, false, 34, 1200, false, source, true},
		"disk-102": {"failed", evidence.SeverityError, 1, true, false, false, false, 35, 1300, false, source, true},
		"disk-103": {"failed", evidence.SeverityError, 2, false, true, false, false, 36, 1400, false, source, true},
		"disk-104": {"failed", evidence.SeverityError, 3, true, true, false, false, 37, 1500, false, source, true},
		"disk-105": {"unknown", evidence.SeverityUnknown, 4, false, false, false, true, 38, 1600, false, source, true},
		"disk-106": {"stale", evidence.SeverityWarning, 0, false, false, false, false, 39, 1700, false, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), true},
		"disk-107": {"unknown", evidence.SeverityUnknown, 0, false, false, false, false, 0, 0, false, time.Time{}, false},
		"disk-108": {"unknown", evidence.SeverityUnknown, 0, false, false, false, false, 0, 0, false, time.Time{}, false},
		"disk-109": {"archived", evidence.SeverityInfo, 0, false, false, false, false, 40, 1800, true, source, true},
		"disk-110": {"unknown", evidence.SeverityWarning, 0, false, false, false, false, 41, 1900, false, time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), true},
		"disk-111": {"override", evidence.SeverityWarning, 8, false, false, true, false, 42, 2000, false, source, true},
	}
	for label, expected := range wants {
		item, ok := byDisk[label]
		if !ok {
			t.Fatalf("missing item for %s", label)
		}
		if item.Kind != evidence.KindResourceState || item.Source != Kind {
			t.Fatalf("%s kind/source %s %s", label, item.Kind, item.Source)
		}
		if item.SourceID != label {
			t.Fatalf("%s source_id %q", label, item.SourceID)
		}
		if got, _ := item.Attributes["state"].(string); got != expected.state {
			t.Fatalf("%s state %q want %q", label, got, expected.state)
		}
		if item.Severity != expected.severity {
			t.Fatalf("%s severity %q want %q", label, item.Severity, expected.severity)
		}
		if got := number(t, item, "device_status"); got != expected.status {
			t.Fatalf("%s device_status %v", label, got)
		}
		if got, _ := item.Attributes["failed_smart"].(bool); got != expected.failedSmart {
			t.Fatalf("%s failed_smart %v", label, got)
		}
		if got, _ := item.Attributes["failed_scrutiny"].(bool); got != expected.failedScrut {
			t.Fatalf("%s failed_scrutiny %v", label, got)
		}
		if got, _ := item.Attributes["passed_override"].(bool); got != expected.override {
			t.Fatalf("%s passed_override %v", label, got)
		}
		if got, _ := item.Attributes["unknown_status_bits"].(bool); got != expected.unknownBits {
			t.Fatalf("%s unknown_status_bits %v", label, got)
		}
		if _, ok := item.Attributes["temperature_c"]; ok {
			if expected.temp == 0 || number(t, item, "temperature_c") != expected.temp {
				t.Fatalf("%s temperature_c %v", label, item.Attributes["temperature_c"])
			}
		} else if expected.temp != 0 {
			t.Fatalf("%s has no temperature_c", label)
		}
		if _, ok := item.Attributes["power_on_hours"]; ok {
			if expected.hours == 0 || number(t, item, "power_on_hours") != expected.hours {
				t.Fatalf("%s power_on_hours %v", label, item.Attributes["power_on_hours"])
			}
		} else if expected.hours != 0 {
			t.Fatalf("%s has no power_on_hours", label)
		}
		if got, _ := item.Attributes["archived"].(bool); got != expected.archived {
			t.Fatalf("%s archived %v", label, got)
		}
		if expected.observed.IsZero() {
			if !item.ObservedAt.Equal(readTime) {
				t.Fatalf("%s observed_at %s is not the read time", label, item.ObservedAt)
			}
		} else if !item.ObservedAt.Equal(expected.observed) {
			t.Fatalf("%s observed_at %s want %s", label, item.ObservedAt, expected.observed)
		}
		if got, _ := item.Attributes["source_time_known"].(bool); got != expected.timeKnown {
			t.Fatalf("%s source_time_known %v", label, got)
		}
		if item.RetrievedAt.Before(item.ObservedAt) && expected.timeKnown == false {
			t.Fatalf("%s retrieved_at before collection time", label)
		}
		if !item.Untrusted {
			t.Fatalf("%s not untrusted", label)
		}
	}
	raw, _ := json.Marshal([]any{result, result.Items})
	for _, forbidden := range []string{
		"EXAMPLE-SERIAL", "/dev/sd", "example-host", "5000000000000", "example-device-uuid",
		"example-device-label", "Example Disk", "example-label-", "00000000-0000-4000-8000-000000000",
	} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("evidence shows %q", forbidden)
		}
	}
}

func number(t *testing.T, item evidence.Item, key string) float64 {
	t.Helper()
	raw, ok := item.Attributes[key]
	if !ok {
		t.Fatalf("no attribute %s", key)
	}
	switch value := raw.(type) {
	case float64:
		return value
	case int:
		return float64(value)
	case int64:
		return float64(value)
	case uint8:
		return float64(value)
	default:
		t.Fatalf("%s type %T", key, raw)
		return 0
	}
}

func TestScrutinyHealthFailureKeepsItemsAndHidesBody(t *testing.T) {
	token := "health" + strings.Repeat("ab", 8)
	server := &testServer{
		summary: func() (int, string) { return http.StatusOK, fixture(t, "summary-v0.11.0.json") },
		health: func() (int, string) {
			return http.StatusInternalServerError, `{"success":false,"error":"` + token + ` driver failed"}`
		},
	}
	client := newTestClient(t, server)
	result, err := client.Read(context.Background(), "nas", Options{Disks: []Disk{disk("001", "disk-a")}})
	if err != nil {
		t.Fatalf("health failure must be partial, not error: %v", err)
	}
	if !result.Partial || len(result.Items) != 1 {
		t.Fatalf("result %+v", result)
	}
	raw, _ := json.Marshal([]any{result, result.Items})
	if strings.Contains(string(raw), token) || strings.Contains(string(raw), "driver failed") {
		t.Fatalf("health error text reached the result: %s", raw)
	}

	badBody := `{"success":false,"error":"` + token + `"}`
	failing := &testServer{
		summary: func() (int, string) { return http.StatusInternalServerError, badBody },
		health:  func() (int, string) { return http.StatusOK, fixture(t, "health-ok-v0.11.0.json") },
	}
	client = newTestClient(t, failing)
	_, err = client.Read(context.Background(), "nas", Options{Disks: []Disk{disk("001", "disk-a")}})
	if err == nil {
		t.Fatal("summary HTTP 500 must be an error")
	}
	if strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "success") {
		t.Fatalf("error shows the response body: %v", err)
	}
}

func TestScrutinyMissingInvalidAndBudget(t *testing.T) {
	server := &testServer{
		summary: func() (int, string) { return http.StatusOK, fixture(t, "summary-missing-v0.11.0.json") },
		health:  func() (int, string) { return http.StatusOK, fixture(t, "health-ok-v0.11.0.json") },
	}
	client := newTestClient(t, server)
	result, err := client.Read(context.Background(), "nas", Options{Disks: []Disk{disk("001", "disk-a")}})
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !result.MissingExpected || len(result.Items) != 1 || result.Items[0].Freshness != evidence.FreshnessMissing {
		t.Fatalf("missing result %+v", result)
	}
	if result.Items[0].Attributes["state"] != "missing" || result.Items[0].Attributes["found"] != false {
		t.Fatalf("missing item %+v", result.Items[0].Attributes)
	}

	empty := &testServer{
		summary: func() (int, string) { return http.StatusOK, `{"success":true,"data":{"summary":{}}}` },
		health:  func() (int, string) { return http.StatusOK, fixture(t, "health-ok-v0.11.0.json") },
	}
	client = newTestClient(t, empty)
	result, err = client.Read(context.Background(), "nas", Options{Disks: []Disk{disk("001", "disk-a")}})
	if err != nil || len(result.Items) != 1 || result.Items[0].Attributes["state"] != "missing" || !result.MissingExpected {
		t.Fatalf("empty map must yield explicit missing: %+v err=%v", result, err)
	}

	partialBody := `{"success":true,"data":{"summary":{` +
		`"00000000-0000-4000-8000-000000000001":{"device":{"archived":false,"device_status":0},"smart":{"collector_date":"2026-12-21T10:00:00Z","temp":34}},` +
		`"00000000-0000-4000-8000-000000000009":{"device":{"archived":false,"device_status":"many"}}}}}`
	partial := &testServer{
		summary: func() (int, string) { return http.StatusOK, partialBody },
		health:  func() (int, string) { return http.StatusOK, fixture(t, "health-ok-v0.11.0.json") },
	}
	client = newTestClient(t, partial)
	result, err = client.Read(context.Background(), "nas", Options{Disks: []Disk{disk("001", "disk-a")}})
	if err != nil {
		t.Fatalf("partial read: %v", err)
	}
	if !result.Partial || result.Discarded != 1 || len(result.Items) != 1 {
		t.Fatalf("partial result %+v", result)
	}

	states := &testServer{
		summary: func() (int, string) { return http.StatusOK, fixture(t, "summary-states-v0.11.0.json") },
		health:  func() (int, string) { return http.StatusOK, fixture(t, "health-ok-v0.11.0.json") },
	}
	client = newTestClient(t, states)
	client.MaxItems = 1
	result, err = client.Read(context.Background(), "nas", Options{
		Disks: []Disk{disk("102", "first"), disk("101", "second")}, StaleAfter: 24 * time.Hour,
	})
	if err != nil {
		t.Fatalf("bounded read: %v", err)
	}
	if !result.Truncated || len(result.Items) != 1 || result.Items[0].SourceID != "first" {
		t.Fatalf("bounded result %+v", result)
	}
}

func TestScrutinyUsesOnlyTwoGetRoutes(t *testing.T) {
	server := &testServer{
		summary: func() (int, string) { return http.StatusOK, fixture(t, "summary-v0.11.0.json") },
		health:  func() (int, string) { return http.StatusOK, fixture(t, "health-ok-v0.11.0.json") },
	}
	client := newTestClient(t, server)
	if _, err := client.Read(context.Background(), "nas", Options{Disks: []Disk{disk("001", "disk-a")}}); err != nil {
		t.Fatalf("read: %v", err)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	want := []string{"GET /api/summary", "GET /api/health"}
	if len(server.requests) != len(want) {
		t.Fatalf("requests %v", server.requests)
	}
	for index, request := range server.requests {
		if request != want[index] {
			t.Fatalf("request %d %q want %q", index, request, want[index])
		}
	}
}

// A snapshot cut keeps the disks that need attention. The kept disks then
// return to the configured order.
func TestScrutinyBoundKeepsTheFailedDisk(t *testing.T) {
	summary := map[string]any{}
	disks := make([]Disk, 0, 101)
	for index := 1; index <= 101; index++ {
		uuid := fmt.Sprintf("00000000-0000-4000-8000-%012d", index)
		status := 0
		if index == 101 {
			status = 1
		}
		summary[uuid] = map[string]any{
			"device": map[string]any{"archived": false, "device_status": status},
			"smart":  map[string]any{"collector_date": "2026-12-21T10:00:00Z", "temp": 34},
		}
		disks = append(disks, Disk{ScrutinyUUID: uuid, Label: fmt.Sprintf("disk-%03d", index)})
	}
	body, err := json.Marshal(map[string]any{"success": true, "data": map[string]any{"summary": summary}})
	if err != nil {
		t.Fatal(err)
	}
	server := &testServer{
		summary: func() (int, string) { return http.StatusOK, string(body) },
		health:  func() (int, string) { return http.StatusOK, fixture(t, "health-ok-v0.11.0.json") },
	}
	client := newTestClient(t, server)
	client.MaxItems = 10
	result, err := client.Read(context.Background(), "nas", Options{Disks: disks, StaleAfter: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 10 || !result.Truncated {
		t.Fatalf("result %+v", result)
	}
	want := []string{"disk-001", "disk-002", "disk-003", "disk-004", "disk-005",
		"disk-006", "disk-007", "disk-008", "disk-009", "disk-101"}
	for index, item := range result.Items {
		if item.Attributes["disk"] != want[index] {
			t.Errorf("item %d is %v, want %s", index, item.Attributes["disk"], want[index])
		}
		if item.Order != index {
			t.Errorf("item %d has order %d", index, item.Order)
		}
	}
	failed := result.Items[len(result.Items)-1]
	if failed.Severity != evidence.SeverityError || failed.Attributes["state"] != "failed" {
		t.Errorf("failed disk was not kept: %+v", failed)
	}
}

// device_status is a stored fact of the server. It stays valid without a SMART
// sample, and beside a status bit that the adapter does not know.
func TestScrutinyFailedDiskStaysFailed(t *testing.T) {
	const smart = `,"smart":{"collector_date":"2026-12-21T10:00:00Z","temp":34}`
	for name, record := range map[string]string{
		"no sample":   `{"device":{"archived":false,"device_status":1}}`,
		"zero date":   `{"device":{"archived":false,"device_status":2},"smart":{"collector_date":"0001-01-01T00:00:00Z"}}`,
		"unknown bit": `{"device":{"archived":false,"device_status":5}` + smart + `}`,
	} {
		server := &testServer{
			summary: func() (int, string) {
				return http.StatusOK, `{"success":true,"data":{"summary":{"00000000-0000-4000-8000-000000000101":` + record + `}}}`
			},
			health: func() (int, string) { return http.StatusOK, fixture(t, "health-ok-v0.11.0.json") },
		}
		result, err := newTestClient(t, server).Read(context.Background(), "nas", Options{Disks: []Disk{disk("101", "disk-101")}})
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Items) != 1 || result.Items[0].Attributes["state"] != "failed" || result.Items[0].Severity != evidence.SeverityError {
			t.Errorf("%s: items %+v", name, result.Items)
		}
	}
}

func TestScrutinyHealthSuccessFalseIsPartial(t *testing.T) {
	server := &testServer{
		summary: func() (int, string) { return http.StatusOK, fixture(t, "summary-v0.11.0.json") },
		health:  func() (int, string) { return http.StatusOK, `{"success":false}` },
	}
	client := newTestClient(t, server)
	result, err := client.Read(context.Background(), "nas", Options{Disks: []Disk{disk("001", "disk-a")}})
	if err != nil {
		t.Fatalf("health success=false must be partial, not error: %v", err)
	}
	if !result.Partial || len(result.Items) != 1 {
		t.Fatalf("result %+v", result)
	}
}
