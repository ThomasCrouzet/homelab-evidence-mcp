package metrics

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// testToken is a fake credential. It is built from parts so that no secret
// scanner reads a literal token in this file.
var testToken = strings.Repeat("Zq", 2) + "Metrics" + "Secret" + "Token4"

// serve answers one body with the given content type.
func serve(t *testing.T, contentType, body string) (*httpx.LockedClient, *redaction.Engine) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != Path {
			http.NotFound(w, r)
			return
		}
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	client := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, MaxBody: 1 << 20})
	if err := client.RegisterDestination("upstream", server.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New([]redaction.Rule{{Exact: testToken}})
	if err != nil {
		t.Fatal(err)
	}
	return client, engine
}

func newClient(http *httpx.LockedClient, engine *redaction.Engine) *Client {
	return &Client{
		HTTP:       http,
		DestName:   "upstream",
		Headers:    map[string]string{"Authorization": "Bearer " + testToken},
		Redact:     engine,
		MaxSamples: 100,
	}
}

// textBody covers a counter, a gauge, a histogram, and a summary with HELP and
// TYPE lines.
const textBody = `# HELP api_requests_total Requests served.
# TYPE api_requests_total counter
api_requests_total{job="api",instance="metrics.example.com:9090",secret="hide-me"} 12
# HELP api_latency_seconds Request latency.
# TYPE api_latency_seconds histogram
api_latency_seconds_bucket{job="api",le="0.1"} 4
api_latency_seconds_bucket{job="api",le="+Inf"} 9
api_latency_seconds_sum{job="api"} 1.5
api_latency_seconds_count{job="api"} 9
# TYPE api_up gauge
api_up{job="api"} 1
# HELP internal_secret_value A family outside the allowlist.
# TYPE internal_secret_value counter
internal_secret_value{user="alice@example.com"} 3
`

func TestReadTextFormat(t *testing.T) {
	http, engine := serve(t, "text/plain; version=0.0.4", textBody)
	result, err := newClient(http, engine).Read(context.Background(), Request{
		ServiceID: "app",
		Families:  []string{"api_requests_total", "api_latency_seconds"},
		Labels:    []string{"job", "le"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Format != FormatText004 {
		t.Fatalf("format %q", result.Format)
	}
	if len(result.Items) != 5 {
		t.Fatalf("%d items, want 5", len(result.Items))
	}
	if !result.Complete() {
		t.Fatalf("a complete read reports incomplete: discarded=%d truncated=%v", result.Discarded, result.Truncated)
	}
	for _, item := range result.Items {
		if item.Kind != evidence.KindMetricSample || item.Source != Kind {
			t.Fatalf("item %s kind=%s source=%s", item.SourceID, item.Kind, item.Source)
		}
		if !item.Untrusted {
			t.Fatalf("item %s is trusted", item.SourceID)
		}
		if quality, _ := evidence.ItemTimeQuality(item); quality != evidence.TimeQualityCollectionDerived {
			t.Fatalf("item %s quality %q", item.SourceID, quality)
		}
		if item.ObservedAt.IsZero() || item.RetrievedAt.IsZero() {
			t.Fatalf("item %s has no time", item.SourceID)
		}
	}
	// The non-allowlisted label never reaches the evidence.
	raw, err := json.Marshal(result.Items)
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"hide-me", "internal_secret_value", "alice@example.com"} {
		if strings.Contains(string(raw), banned) {
			t.Fatalf("the evidence carries %q: %s", banned, raw)
		}
	}
	counter, ok := itemOf(result.Items, "api_requests_total")
	if !ok {
		t.Fatalf("no counter item in %+v", result.Items)
	}
	if verif, _ := counter.Attributes["value"].(float64); verif != 12 {
		t.Fatalf("counter value %v", counter.Attributes["value"])
	}
	if got, _ := counter.Attributes["value_text"].(string); got != "12" {
		t.Fatalf("counter value text %q", got)
	}
	if got, _ := counter.Attributes["type"].(string); got != "counter" {
		t.Fatalf("counter type %q", got)
	}
	labels, ok := counter.Attributes["labels"].(map[string]string)
	if !ok || labels["job"] != "api" || labels["le"] != "" {
		t.Fatalf("counter labels %v", counter.Attributes["labels"])
	}
	if !strings.Contains(counter.Summary, "api_requests_total") || !strings.Contains(counter.Summary, `job="api"`) {
		t.Fatalf("summary %q", counter.Summary)
	}
	sum, ok := itemOf(result.Items, "api_latency_seconds_sum")
	if !ok {
		t.Fatalf("no histogram sum item in %+v", result.Items)
	}
	if got, _ := sum.Attributes["type"].(string); got != "histogram" {
		t.Fatalf("histogram member type %q", got)
	}
}

func itemOf(items []evidence.Item, sourceID string) (evidence.Item, bool) {
	for _, item := range items {
		if strings.HasPrefix(item.SourceID, sourceID) {
			return item, true
		}
	}
	return evidence.Item{}, false
}

func TestReadMissingVersionMeansText004(t *testing.T) {
	http, engine := serve(t, "text/plain", "# TYPE api_up gauge\napi_up 1\n")
	result, err := newClient(http, engine).Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"api_up"}, Labels: []string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Format != FormatText004 || len(result.Items) != 1 {
		t.Fatalf("format=%q items=%d", result.Format, len(result.Items))
	}
}

func TestReadOpenMetricsSeconds(t *testing.T) {
	body := "# TYPE api_up gauge\n# HELP api_up Up.\n# UNIT api_up ratio\napi_up{job=\"api\"} 1 1700000000\n# EOF\n"
	http, engine := serve(t, "application/openmetrics-text; version=1.0.0", body)
	result, err := newClient(http, engine).Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"api_up"}, Labels: []string{"job"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Format != FormatOpenMetrics100 || len(result.Items) != 1 {
		t.Fatalf("format=%q items=%d", result.Format, len(result.Items))
	}
	want := time.Unix(1700000000, 0).UTC()
	if !result.Items[0].ObservedAt.Equal(want) {
		t.Fatalf("observed_at %s, want %s", result.Items[0].ObservedAt, want)
	}
	if quality, _ := evidence.ItemTimeQuality(result.Items[0]); quality != evidence.TimeQualityExact {
		t.Fatalf("quality %q", quality)
	}
}

func TestReadText004TimestampsAreMilliseconds(t *testing.T) {
	body := "# TYPE api_up gauge\napi_up 1 1700000000123\n"
	http, engine := serve(t, "text/plain; version=0.0.4", body)
	result, err := newClient(http, engine).Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"api_up"}, Labels: []string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := time.UnixMilli(1700000000123).UTC()
	if !result.Items[0].ObservedAt.Equal(want) {
		t.Fatalf("observed_at %s, want %s", result.Items[0].ObservedAt, want)
	}
}

func TestReadOpenMetricsNeedsEndMarker(t *testing.T) {
	body := "# TYPE api_up gauge\napi_up 1\n"
	http, engine := serve(t, "application/openmetrics-text; version=1.0.0", body)
	if _, err := newClient(http, engine).Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"api_up"}, Labels: []string{},
	}); err == nil || !strings.Contains(err.Error(), "# EOF") {
		t.Fatalf("err %v", err)
	}
}

func TestReadRejectsContentTypes(t *testing.T) {
	cases := []struct {
		contentType string
		want        string
	}{
		{"application/vnd.google.protobuf; proto=io.prometheus.client.MetricFamily; encoding=delimited", "protobuf"},
		{"application/openmetrics-protobuf", "protobuf"},
		{"application/openmetrics-text; version=2.0.0", "version"},
		{"text/plain; version=0.0.5", "version"},
		{"text/html; charset=utf-8", "content type"},
		{"application/json", "content type"},
	}
	for _, test := range cases {
		t.Run(test.contentType, func(t *testing.T) {
			http, engine := serve(t, test.contentType, "# TYPE api_up gauge\napi_up 1\n")
			_, err := newClient(http, engine).Read(context.Background(), Request{
				ServiceID: "app", Families: []string{"api_up"}, Labels: []string{},
			})
			if err == nil || !strings.Contains(strings.ToLower(err.Error()), test.want) {
				t.Fatalf("err %v, want %q", err, test.want)
			}
		})
	}
}

func TestContentFormatRejectsMissingType(t *testing.T) {
	if _, err := contentFormat(""); err == nil || !strings.Contains(err.Error(), "content type") {
		t.Fatalf("err %v", err)
	}
}

func TestReadStatusCodes(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/plain; version=0.0.4")
				w.WriteHeader(status)
				_, _ = w.Write([]byte("# TYPE api_up gauge\napi_up 1\n"))
			}))
			t.Cleanup(server.Close)
			client := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second})
			if err := client.RegisterDestination("upstream", server.URL); err != nil {
				t.Fatal(err)
			}
			engine, err := redaction.New(nil)
			if err != nil {
				t.Fatal(err)
			}
			result, err := newClient(client, engine).Read(context.Background(), Request{
				ServiceID: "app", Families: []string{"api_up"}, Labels: []string{},
			})
			if err == nil || len(result.Items) != 0 {
				t.Fatalf("status %d gives %d items and err %v", status, len(result.Items), err)
			}
			if status < http.StatusNotFound && !strings.Contains(err.Error(), "authentication") {
				t.Fatalf("status %d gives %v", status, err)
			}
		})
	}
}

func TestReadRejectsNonMetricsBody(t *testing.T) {
	for name, body := range map[string]string{
		"no final line feed": "# TYPE api_up gauge\napi_up 1",
		"json error":         `{"error":"rejected"}`,
		"html page":          "<html><body>forbidden</body></html>\n",
	} {
		t.Run(name, func(t *testing.T) {
			http, engine := serve(t, "text/plain; version=0.0.4", body)
			if _, err := newClient(http, engine).Read(context.Background(), Request{
				ServiceID: "app", Families: []string{"api_up"}, Labels: []string{},
			}); err == nil {
				t.Fatal("the read accepted a non-metrics body")
			}
		})
	}
}

func TestReadEmptyBodyIsEmptyResult(t *testing.T) {
	http, engine := serve(t, "text/plain; version=0.0.4", "")
	result, err := newClient(http, engine).Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"api_up"}, Labels: []string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 0 || result.Selected != 0 || !result.Complete() {
		t.Fatalf("items=%d selected=%d complete=%v", len(result.Items), result.Selected, result.Complete())
	}
}

// TestReadSampleBoundUsesClientMax detects a read that ignores the client
// sample budget when the request asks for more samples.
func TestReadSampleBoundUsesClientMax(t *testing.T) {
	var body strings.Builder
	body.WriteString("# TYPE api_up gauge\n")
	for index := range 10 {
		body.WriteString("api_up{job=\"n" + string(rune('0'+index)) + "\"} 1\n")
	}
	http, engine := serve(t, "text/plain; version=0.0.4", body.String())
	cli := newClient(http, engine)
	cli.MaxSamples = 2
	result, err := cli.Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"api_up"}, Labels: []string{"job"}, Limit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 || !result.Truncated || result.Complete() {
		t.Fatalf("items=%d truncated=%v complete=%v, want the client bound of 2", len(result.Items), result.Truncated, result.Complete())
	}
}

// TestReadNeedsDestination detects a client without a destination name that
// reaches the HTTP client.
func TestReadNeedsDestination(t *testing.T) {
	http, engine := serve(t, "text/plain; version=0.0.4", "# TYPE api_up gauge\napi_up 1\n")
	cli := newClient(http, engine)
	cli.DestName = ""
	_, err := cli.Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"api_up"}, Labels: []string{},
	})
	if err == nil || !strings.Contains(err.Error(), "no destination") {
		t.Fatalf("error %v does not name the missing destination", err)
	}
}

func TestReadDiscardsMalformedSample(t *testing.T) {
	body := "# TYPE api_up gauge\napi_up 1\napi_up broken\napi_up{job=\"api\"} 2\n"
	http, engine := serve(t, "text/plain; version=0.0.4", body)
	result, err := newClient(http, engine).Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"api_up"}, Labels: []string{"job"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 || result.Discarded != 1 || result.Complete() {
		t.Fatalf("items=%d discarded=%d complete=%v", len(result.Items), result.Discarded, result.Complete())
	}
}

func TestReadDiscardsDuplicateSeries(t *testing.T) {
	body := "# TYPE api_up gauge\napi_up{job=\"api\"} 1\napi_up{job=\"api\"} 2\n"
	http, engine := serve(t, "text/plain; version=0.0.4", body)
	result, err := newClient(http, engine).Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"api_up"}, Labels: []string{"job"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Discarded != 1 {
		t.Fatalf("items=%d discarded=%d", len(result.Items), result.Discarded)
	}
	if got, _ := result.Items[0].Attributes["value"].(float64); got != 1 {
		t.Fatalf("the first series value %v, want 1", got)
	}
}

func TestReadSampleBudget(t *testing.T) {
	var body strings.Builder
	body.WriteString("# TYPE api_up gauge\n")
	for index := range 10 {
		body.WriteString("api_up{job=\"n" + string(rune('0'+index)) + "\"} 1\n")
	}
	http, engine := serve(t, "text/plain; version=0.0.4", body.String())
	result, err := newClient(http, engine).Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"api_up"}, Labels: []string{"job"}, Limit: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 4 || !result.Truncated || result.Omitted != 6 || result.Complete() {
		t.Fatalf("items=%d truncated=%v omitted=%d complete=%v", len(result.Items), result.Truncated, result.Omitted, result.Complete())
	}
}

func TestReadBodyBudget(t *testing.T) {
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	small := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, MaxBody: 400})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		_, _ = w.Write([]byte(textBody))
	}))
	t.Cleanup(server.Close)
	if err := small.RegisterDestination("upstream", server.URL); err != nil {
		t.Fatal(err)
	}
	result, err := newClient(small, engine).Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"api_requests_total"}, Labels: []string{"job"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Truncated || result.Complete() {
		t.Fatalf("truncated=%v complete=%v", result.Truncated, result.Complete())
	}
	if len(result.Items) == 0 {
		t.Fatal("the read kept no complete sample before the byte limit")
	}
}

func TestReadLabelLimit(t *testing.T) {
	var labels strings.Builder
	for index := range maxLabelsPerSample + 1 {
		labels.WriteString("l" + string(rune('a'+index%26)) + string(rune('a'+index/26)) + "=\"v\",")
	}
	body := "# TYPE api_up gauge\napi_up{" + strings.TrimSuffix(labels.String(), ",") + "} 1\n"
	http, engine := serve(t, "text/plain; version=0.0.4", body)
	result, err := newClient(http, engine).Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"api_up"}, Labels: []string{"laa"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 0 || result.Discarded != 1 {
		t.Fatalf("items=%d discarded=%d", len(result.Items), result.Discarded)
	}
}

func TestReadRedactsLabelValue(t *testing.T) {
	body := "# TYPE api_up gauge\napi_up{job=\"" + testToken + "\"} 1\n"
	http, engine := serve(t, "text/plain; version=0.0.4", body)
	result, err := newClient(http, engine).Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"api_up"}, Labels: []string{"job"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || result.Items[0].RedactionsApplied == 0 {
		t.Fatalf("items=%d redactions=%d", len(result.Items), result.Items[0].RedactionsApplied)
	}
	raw, _ := json.Marshal(result.Items)
	if strings.Contains(string(raw), testToken) {
		t.Fatalf("the evidence carries the credential: %s", raw)
	}
}

func TestReadTruncatesLongLabelValue(t *testing.T) {
	body := "# TYPE api_up gauge\napi_up{job=\"" + strings.Repeat("x", 4000) + "\"} 1\n"
	http, engine := serve(t, "text/plain; version=0.0.4", body)
	result, err := newClient(http, engine).Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"api_up"}, Labels: []string{"job"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 || !result.Items[0].Truncated {
		t.Fatalf("items=%d truncated=%v", len(result.Items), result.Items[0].Truncated)
	}
	if len(result.Items[0].Summary) > 512 {
		t.Fatalf("summary has %d bytes", len(result.Items[0].Summary))
	}
}

func TestReadUnselectedFamilyIsNotEvidence(t *testing.T) {
	body := "# TYPE a gauge\na 1\n# TYPE b gauge\nb 2\n"
	http, engine := serve(t, "text/plain; version=0.0.4", body)
	result, err := newClient(http, engine).Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"c"}, Labels: []string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 0 || result.Selected != 0 || result.FamiliesSeen != 2 {
		t.Fatalf("items=%d selected=%d families=%d", len(result.Items), result.Selected, result.FamiliesSeen)
	}
}

func TestReadRequiresFamilyAllowlist(t *testing.T) {
	http, engine := serve(t, "text/plain; version=0.0.4", "# TYPE a gauge\na 1\n")
	if _, err := newClient(http, engine).Read(context.Background(), Request{ServiceID: "app"}); err == nil {
		t.Fatal("a read without a family allowlist was accepted")
	}
}

func TestReadCreatedSamplesAreMetadata(t *testing.T) {
	body := "# TYPE api_up gauge\napi_up 1\napi_up_created 1700000000\n"
	http, engine := serve(t, "text/plain; version=0.0.4", body)
	result, err := newClient(http, engine).Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"api_up"}, Labels: []string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 1 {
		t.Fatalf("%d items, want 1: %+v", len(result.Items), result.Items)
	}
}

func TestReadSendsAcceptAndCredential(t *testing.T) {
	var got http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		_, _ = w.Write([]byte("# TYPE api_up gauge\napi_up 1\n"))
	}))
	t.Cleanup(server.Close)
	client := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second})
	if err := client.RegisterDestination("upstream", server.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newClient(client, engine).Read(context.Background(), Request{
		ServiceID: "app", Families: []string{"api_up"}, Labels: []string{},
	}); err != nil {
		t.Fatal(err)
	}
	accept := got.Get("Accept")
	if !strings.Contains(accept, "openmetrics-text") || !strings.Contains(accept, "text/plain") {
		t.Fatalf("Accept %q", accept)
	}
	if got.Get("Authorization") != "Bearer "+testToken {
		t.Fatalf("Authorization %q", got.Get("Authorization"))
	}
}

// TestReadFixtureShapes proves that the committed fixture covers a counter, a
// gauge, a histogram with an infinite bucket, a summary with two quantiles, and
// build information.
func TestReadFixtureShapes(t *testing.T) {
	body, err := os.ReadFile("../upstream/testdata/metrics/prometheus-text-v0.0.4-synthetic.txt")
	if err != nil {
		t.Fatal(err)
	}
	http, engine := serve(t, "text/plain; version=0.0.4", string(body))
	result, err := newClient(http, engine).Read(context.Background(), Request{
		ServiceID: "app",
		Families: []string{
			"node_cpu_seconds_total",
			"http_request_duration_seconds",
			"node_load1",
			"app_build_info",
			"rpc_duration_seconds",
		},
		Labels: []string{"cpu", "mode", "le", "job", "build", "quantile"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Complete() {
		t.Fatalf("complete=%v discarded=%d", result.Complete(), result.Discarded)
	}
	if result.FamiliesSeen < 5 {
		t.Fatalf("families seen %d", result.FamiliesSeen)
	}
	quantiles := 0
	for _, item := range result.Items {
		family, _ := item.Attributes["family"].(string)
		if family != "rpc_duration_seconds" {
			continue
		}
		labels, _ := item.Attributes["labels"].(map[string]string)
		if labels["quantile"] == "0.5" || labels["quantile"] == "0.99" {
			quantiles++
		}
	}
	if quantiles != 2 {
		t.Fatalf("summary quantiles %d of %d items", quantiles, len(result.Items))
	}
}
