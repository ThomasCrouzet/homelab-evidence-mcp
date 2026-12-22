package metrics

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func parseOne(t *testing.T, body, format string, families, labels []string, limit int) (parseStats, error) {
	t.Helper()
	allow := make(map[string]bool, len(families))
	for _, family := range families {
		allow[family] = true
	}
	kept := make(map[string]bool, len(labels))
	for _, label := range labels {
		kept[label] = true
	}
	return parseBody([]byte(body), parseOptions{
		Format:   format,
		Families: allow,
		Labels:   kept,
		Limit:    limit,
	})
}

func TestParseRejectsGrammarFaults(t *testing.T) {
	cases := map[string]string{
		"bad metric name":          "1api 1\n",
		"bad label name":           "api{a-b=\"c\"} 1\n",
		"unquoted label":           "api{a=b} 1\n",
		"unclosed quote":           "api{a=\"b} 1\n",
		"unknown escape":           "api{a=\"b\\tc\"} 1\n",
		"missing value":            "api\n",
		"value is not number":      "api yes\n",
		"text after value":         "api 1 extra\n",
		"broken timestamp":         "api 1 later\n",
		"unclosed brace":           "api{a=\"b\" 1\n",
		"bad metadata name":        "# TYPE 9x gauge\n",
		"unknown type":             "# TYPE api nonsense\napi 1\n",
		"openmetrics type in text": "# TYPE api info\napi_info 1\n",
		"exemplar in text":         "api 1 # {a=\"b\"} 1\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			// A valid line keeps the body a body, so the fault is a discarded
			// line and not a read error.
			body = "# TYPE ok gauge\nok 1\n" + body
			stats, err := parseOne(t, body, FormatText004, []string{"api", "ok"}, []string{"a"}, 0)
			if err != nil {
				t.Fatalf("the body is a read error, not a discarded line: %v", err)
			}
			if stats.Discarded == 0 {
				t.Fatalf("samples=%+v discarded=0", stats.Samples)
			}
		})
	}
}

func TestParseAcceptsQuotedNameForm(t *testing.T) {
	body := "{\"my.metric\",\"error.message\"=\"Not Found\"} 1\n# EOF\n"
	stats, err := parseOne(t, body, FormatOpenMetrics100, []string{"my.metric"}, []string{"error.message"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Samples) != 1 {
		t.Fatalf("samples %+v discarded %d", stats.Samples, stats.Discarded)
	}
	if got := stats.Samples[0].Labels; len(got) != 1 || got[0].Value != "Not Found" {
		t.Fatalf("labels %v", got)
	}
}

func TestParseAcceptsSpecialValues(t *testing.T) {
	body := "# TYPE api gauge\napi{a=\"1\"} NaN\napi{a=\"2\"} +Inf\napi{a=\"3\"} -Inf\napi{a=\"4\"} 1.5e-9\n"
	stats, err := parseOne(t, body, FormatText004, []string{"api"}, []string{"a"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Samples) != 4 {
		t.Fatalf("samples %+v discarded %d", stats.Samples, stats.Discarded)
	}
	for index, want := range []bool{true, true, true, false} {
		sample := stats.Samples[index]
		got := sample.Value != sample.Value || sample.Value > 1e300 || sample.Value < -1e300
		if got != want {
			t.Fatalf("sample %d value %v", index, sample.Value)
		}
	}
}

func TestParseExemplarIsDropped(t *testing.T) {
	body := "# TYPE api_bucket counter\napi_bucket{a=\"1\"} 3 # {trace_id=\"abc\"} 0.5 1700000000\n# EOF\n"
	stats, err := parseOne(t, body, FormatOpenMetrics100, []string{"api_bucket"}, []string{"a"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Samples) != 1 || stats.Samples[0].Value != 3 {
		t.Fatalf("samples %+v discarded %d", stats.Samples, stats.Discarded)
	}
	if strings.Contains(fmt.Sprint(stats.Samples), "trace_id") {
		t.Fatal("the exemplar reached the sample")
	}
}

func TestParseDuplicateTypeIsDiscarded(t *testing.T) {
	body := "# TYPE api gauge\n# TYPE api counter\napi 1\n"
	stats, err := parseOne(t, body, FormatText004, []string{"api"}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Discarded != 1 || stats.Samples[0].Type != "gauge" {
		t.Fatalf("discarded=%d type=%q", stats.Discarded, stats.Samples[0].Type)
	}
}

func TestParseMetadataAfterSampleSetsType(t *testing.T) {
	body := "api 1\n# TYPE api counter\n"
	stats, err := parseOne(t, body, FormatText004, []string{"api"}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Samples[0].Type != "counter" {
		t.Fatalf("type %q", stats.Samples[0].Type)
	}
}

func TestParseEscapeSequences(t *testing.T) {
	body := "# TYPE api gauge\napi{a=\"line\\nquote\\\"slash\\\\\"} 1\n"
	stats, err := parseOne(t, body, FormatText004, []string{"api"}, []string{"a"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := "line\nquote\"slash\\"
	if got := stats.Samples[0].Labels[0].Value; got != want {
		t.Fatalf("value %q, want %q", got, want)
	}
}

func TestParseFamilySuffixes(t *testing.T) {
	body := "# TYPE api_latency histogram\napi_latency_bucket{le=\"1\"} 1\napi_latency_sum 2\napi_latency_count 3\napi_latency_created 4\n"
	stats, err := parseOne(t, body, FormatText004, []string{"api_latency"}, []string{"le"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(stats.Samples) != 3 || stats.Selected != 3 {
		t.Fatalf("samples %d selected %d", len(stats.Samples), stats.Selected)
	}
	for _, sample := range stats.Samples {
		if sample.Family != "api_latency" || sample.Type != "histogram" {
			t.Fatalf("sample %+v", sample)
		}
	}
}

func TestParseFamilyBound(t *testing.T) {
	var body strings.Builder
	for index := range maxFamilies + 5 {
		fmt.Fprintf(&body, "# TYPE f%d gauge\nf%d 1\n", index, index)
	}
	stats, err := parseOne(t, body.String(), FormatText004, []string{"f1"}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !stats.Truncated || len(stats.Families) > maxFamilies {
		t.Fatalf("truncated=%v families=%d", stats.Truncated, len(stats.Families))
	}
}

func TestParseRequiresFinalLineFeed(t *testing.T) {
	if _, err := parseOne(t, "# TYPE api gauge\napi 1", FormatText004, []string{"api"}, nil, 0); err == nil {
		t.Fatal("a body without a final newline was accepted")
	}
}

func TestParseRequiresEndMarkerInOpenMetrics(t *testing.T) {
	if _, err := parseOne(t, "# TYPE api gauge\napi 1\n", FormatOpenMetrics100, []string{"api"}, nil, 0); err == nil {
		t.Fatal("an OpenMetrics body without # EOF was accepted")
	}
	if _, err := parseOne(t, "# TYPE api gauge\napi 1\n# EOF\napi 2\n", FormatOpenMetrics100, []string{"api"}, nil, 0); err == nil {
		t.Fatal("an OpenMetrics body with content after # EOF was accepted")
	}
}

func TestParseTimestampBounds(t *testing.T) {
	for name, stamp := range map[string]string{
		"year zero":   "-62135596800001",
		"year ten k":  "253402300800000",
		"not integer": "1.5",
	} {
		t.Run(name, func(t *testing.T) {
			body := "# TYPE api gauge\napi 1 " + stamp + "\n"
			stats, err := parseOne(t, body, FormatText004, []string{"api"}, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			if len(stats.Samples) != 0 || stats.Discarded != 1 {
				t.Fatalf("samples=%d discarded=%d", len(stats.Samples), stats.Discarded)
			}
		})
	}
}

func TestParseTextTimestampIsMilliseconds(t *testing.T) {
	stats, err := parseOne(t, "# TYPE api gauge\napi 1 1700000000123\n", FormatText004, []string{"api"}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !stats.Samples[0].Time.Equal(time.UnixMilli(1700000000123).UTC()) {
		t.Fatalf("time %s", stats.Samples[0].Time)
	}
}

func TestParseOpenMetricsTimestampIsSeconds(t *testing.T) {
	stats, err := parseOne(t, "# TYPE api gauge\napi 1 1700000000.25\n# EOF\n", FormatOpenMetrics100, []string{"api"}, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := time.Unix(1700000000, 250000000).UTC()
	if !stats.Samples[0].Time.Equal(want) {
		t.Fatalf("time %s, want %s", stats.Samples[0].Time, want)
	}
}

func TestParseEmptyBodyIsEmpty(t *testing.T) {
	stats, err := parseOne(t, "", FormatText004, []string{"api"}, nil, 0)
	if err != nil || len(stats.Samples) != 0 {
		t.Fatalf("stats=%+v err=%v", stats, err)
	}
}

func TestParseCommentOnlyBodyIsAnError(t *testing.T) {
	if _, err := parseOne(t, "# a comment\n\n", FormatText004, []string{"api"}, nil, 0); err == nil {
		t.Fatal("a body without a metrics line was accepted")
	}
}
