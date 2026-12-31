package metrics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
)

// TestReadFromTheSourceCache detects a cache hit that loses the media type.
// The second read of one endpoint inside the cache lifetime then fails.
func TestReadFromTheSourceCache(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.Header().Set("Content-Type", "application/openmetrics-text; version=1.0.0")
		_, _ = w.Write([]byte("# TYPE api gauge\napi 1 1700000000\n# EOF\n"))
	}))
	defer server.Close()
	shared := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, MaxBody: 1 << 20, CacheTTL: time.Minute})
	if err := shared.RegisterDestination("upstream", server.URL); err != nil {
		t.Fatal(err)
	}
	client := newClient(shared, nil)
	for read := range 2 {
		result, err := client.Read(context.Background(), Request{ServiceID: "app", Families: []string{"api"}})
		if err != nil {
			t.Fatalf("read %d: %v", read, err)
		}
		if result.Format != FormatOpenMetrics100 || len(result.Items) != 1 || result.Items[0].ObservedAt.Unix() != 1700000000 {
			t.Fatalf("read %d: %+v", read, result)
		}
	}
	if requests != 1 {
		t.Fatalf("%d requests, want one request and one cache hit", requests)
	}
}

// TestReadSpecialValuesStayEncodable detects a NaN or an infinity that makes
// the complete tool response unencodable.
func TestReadSpecialValuesStayEncodable(t *testing.T) {
	http, engine := serve(t, "text/plain; version=0.0.4", "# TYPE api gauge\napi{a=\"1\"} NaN\napi{a=\"2\"} +Inf\napi{a=\"3\"} -Inf\napi{a=\"4\"} 2\n")
	result, err := newClient(http, engine).Read(context.Background(), Request{ServiceID: "app", Families: []string{"api"}, Labels: []string{"a"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(result.Items)
	if err != nil {
		t.Fatalf("the evidence is not encodable: %v", err)
	}
	var items []struct {
		Attributes map[string]any `json:"attributes"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 {
		t.Fatalf("%d items, want 4", len(items))
	}
	for index, want := range []string{"NaN", "+Inf", "-Inf", "2"} {
		if got := items[index].Attributes["value_text"]; got != want {
			t.Errorf("item %d value_text %v, want %s", index, got, want)
		}
		if _, number := items[index].Attributes["value"]; number != (want == "2") {
			t.Errorf("item %d: value present %v", index, number)
		}
	}
}

// TestParseSuffixNeedsTheFamilyType detects a family outside the allowlist
// that enters the evidence, because its name ends like a histogram sample.
func TestParseSuffixNeedsTheFamilyType(t *testing.T) {
	for name, body := range map[string]string{
		"own declaration": "# TYPE queue gauge\nqueue 1\n# TYPE queue_count gauge\nqueue_count 7\n",
		"no declaration":  "# TYPE queue gauge\nqueue 1\nqueue_total 7\n",
	} {
		stats, err := parseOne(t, body, FormatText004, []string{"queue"}, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(stats.Samples) != 1 || stats.Samples[0].Name != "queue" {
			t.Errorf("%s: samples %+v", name, stats.Samples)
		}
	}
}

// TestParseOpenMetricsTypes detects a type set of the wrong format.
// OpenMetrics 1.0 names an unknown family "unknown", not "untyped".
func TestParseOpenMetricsTypes(t *testing.T) {
	stats, err := parseOne(t, "# TYPE api unknown\napi 1\n# EOF\n", FormatOpenMetrics100, []string{"api"}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Discarded != 0 || len(stats.Samples) != 1 || stats.Samples[0].Type != "unknown" {
		t.Errorf("discarded=%d samples=%+v", stats.Discarded, stats.Samples)
	}
	if validType(FormatOpenMetrics100, "untyped") || validType(FormatText004, "unknown") {
		t.Error("a format accepts a type of the other format")
	}
}

// TestParseOpenMetricsCounterUnitVector replays the committed OpenMetrics
// test vector of the counter_unit parser case. The vector covers the # UNIT
// directive, the _total and _created suffixes of a counter, and the # EOF
// marker. The created marker is metadata, so only the _total sample reaches
// the samples.
func TestParseOpenMetricsCounterUnitVector(t *testing.T) {
	body, err := os.ReadFile("../upstream/testdata/metrics/openmetrics-v1.0.0-counter-unit.txt")
	if err != nil {
		t.Fatal(err)
	}
	stats, err := parseOne(t, string(body), FormatOpenMetrics100, []string{"cc_seconds"}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Discarded != 0 || stats.Truncated {
		t.Fatalf("discarded=%d truncated=%t", stats.Discarded, stats.Truncated)
	}
	if stats.Families["cc_seconds"] != "counter" {
		t.Fatalf("families %+v", stats.Families)
	}
	if len(stats.Samples) != 1 {
		t.Fatalf("samples %+v, want only the _total sample", stats.Samples)
	}
	sample := stats.Samples[0]
	if sample.Name != "cc_seconds_total" || sample.Family != "cc_seconds" ||
		sample.Type != "counter" || sample.Value != 1.0 {
		t.Fatalf("sample %+v", sample)
	}
}

// TestParseRejectsHostileLabelSets detects a label set that the formats do not
// permit and that gives an ambiguous series.
func TestParseRejectsHostileLabelSets(t *testing.T) {
	for name, line := range map[string]string{
		"no separator":    `api{a="1"b="2"} 1`,
		"duplicate label": `api{a="1",a="2"} 1`,
		"invalid UTF-8":   "api{a=\"\xff\xfe\"} 1",
	} {
		stats, err := parseOne(t, "# TYPE ok gauge\nok 1\n"+line+"\n", FormatText004, []string{"api", "ok"}, []string{"a", "b"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		if stats.Discarded != 1 || len(stats.Samples) != 1 {
			t.Errorf("%s: discarded=%d samples=%+v", name, stats.Discarded, stats.Samples)
		}
	}
}

// TestReadCountsDroppedLabels detects two series that look like one series with
// two values, because the allowlist removed the label that separates them.
func TestReadCountsDroppedLabels(t *testing.T) {
	http, engine := serve(t, "text/plain; version=0.0.4", "# TYPE api gauge\napi{job=\"a\",user=\"x\"} 1\napi{job=\"a\",user=\"y\"} 2\n")
	result, err := newClient(http, engine).Read(context.Background(), Request{ServiceID: "app", Families: []string{"api"}, Labels: []string{"job"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 {
		t.Fatalf("items %+v", result.Items)
	}
	for _, item := range result.Items {
		if item.Attributes["labels_dropped"] != 1 {
			t.Errorf("attributes %+v do not state the dropped label", item.Attributes)
		}
	}
}

// TestParseCutBodyWithoutBytesIsTruncated detects a body above the limit that
// looks like an empty scrape. A gzip body above the limit gives no bytes.
func TestParseCutBodyWithoutBytesIsTruncated(t *testing.T) {
	stats, err := parseBody(nil, parseOptions{Format: FormatText004, BodyTruncated: true})
	if err != nil || !stats.Truncated {
		t.Fatalf("truncated=%t err=%v", stats.Truncated, err)
	}
}

// TestParseOpenMetricsTimestampKeepsItsDecimals detects a source time that the
// float conversion moves.
func TestParseOpenMetricsTimestampKeepsItsDecimals(t *testing.T) {
	at, err := parseTimestamp("1700000000.123", FormatOpenMetrics100)
	if err != nil || at.Nanosecond() != 123000000 {
		t.Fatalf("time %s err %v", at.Format(time.RFC3339Nano), err)
	}
}
