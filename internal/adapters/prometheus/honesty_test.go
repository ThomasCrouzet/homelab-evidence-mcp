package prometheus

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
)

// TestSnapshotAnnotationStaysOut detects annotation text in the evidence. The
// text is free text of the rule author and no configuration key permits it.
func TestSnapshotAnnotationStaysOut(t *testing.T) {
	alerts := `{"status":"success","data":{"alerts":[{"labels":{"alertname":"ApiDown"},` +
		`"annotations":{"summary":"call the operator","runbook_url":"https://wiki.example.invalid/x"},` +
		`"state":"firing","activeAt":"2026-11-19T11:55:00Z","value":"0"}]}}`
	res, err := snapshotClient(t, vectorBody(), emptyRules(), alerts).Snapshot(context.Background(), testServiceID, testRef())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items %+v", res.Items)
	}
	raw := mustJSON(res.Items)
	if strings.Contains(raw, "operator") || strings.Contains(raw, "wiki.example") || strings.Contains(raw, "annotation") {
		t.Fatalf("an annotation reached the evidence: %s", raw)
	}
}

// TestWindowRetentionUsesTheAgeOfTheWindow detects a short window that lies
// before the retention. The server answers it with an empty matrix and no
// error, so a complete result would state that nothing occurred.
func TestWindowRetentionUsesTheAgeOfTheWindow(t *testing.T) {
	cli := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[]}}`))
	})
	ref := testRef()
	ref.Retention = 24 * time.Hour
	for age, want := range map[time.Duration]bool{48 * time.Hour: true, 2 * time.Hour: false} {
		start := testNow.Add(-age)
		res, err := cli.Window(context.Background(), testServiceID, ref, start, start.Add(time.Hour), 100)
		if err != nil {
			t.Fatal(err)
		}
		if res.RetentionLimited != want {
			t.Errorf("a window that starts %s ago: retention_limited %t, want %t", age, res.RetentionLimited, want)
		}
	}
}

// TestSourceCacheHitKeepsTheCollectionTime detects a cache hit that moves the
// time of a rule state. The time of the current read is retrieved_at.
func TestSourceCacheHitKeepsTheCollectionTime(t *testing.T) {
	now := testNow
	clock := func() time.Time { return now }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/query":
			_, _ = w.Write([]byte(vectorBody(sampleRecord(`{"__name__":"up"}`, "1", testNow))))
		case "/api/v1/rules":
			_, _ = w.Write([]byte(`{"status":"success","data":{"groups":[{"rules":[{"name":"ApiDown","type":"alerting","health":"err"}]}]}}`))
		default:
			_, _ = w.Write([]byte(`{"status":"success","data":{"alerts":[{"labels":{"alertname":"ApiDown"},"state":"firing","activeAt":"2026-11-19T11:55:00Z","value":"0"}]}}`))
		}
	}))
	defer server.Close()
	hc := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, CacheTTL: time.Minute, Now: clock})
	if err := hc.RegisterDestination(testDest, server.URL); err != nil {
		t.Fatal(err)
	}
	cli := &Client{HTTP: hc, DestName: testDest, Now: clock}
	for range 2 {
		res, err := cli.Snapshot(context.Background(), testServiceID, testRef())
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Items) != 3 {
			t.Fatalf("items %+v", res.Items)
		}
		for _, item := range res.Items {
			if !item.RetrievedAt.Equal(now) {
				t.Errorf("%s: retrieved_at %s, want the time of the current read %s", item.SourceID, item.RetrievedAt, now)
			}
			if item.SourceID == "rules" && !item.ObservedAt.Equal(testNow) {
				t.Errorf("rule: observed_at %s, want the time of the upstream read", item.ObservedAt)
			}
		}
		now = now.Add(30 * time.Second)
	}
}

// TestSampleTimeIsAnEvaluationTime detects a query time that is presented as
// the age of a sample. Prometheus stamps a result with the evaluation time, and
// the sample below it can be older by the lookback delta.
func TestSampleTimeIsAnEvaluationTime(t *testing.T) {
	body := vectorBody(sampleRecord(`{"__name__":"up"}`, "1", testNow))
	res, err := snapshotClient(t, body, emptyRules(), emptyAlerts()).Snapshot(context.Background(), testServiceID, testRef())
	if err != nil {
		t.Fatal(err)
	}
	attributes := res.Items[0].Attributes
	if _, ok := attributes["sample_age_seconds"]; ok || attributes["time_basis"] != "evaluation" {
		t.Fatalf("attributes %+v", attributes)
	}
}

// TestUnusableTimeIsDiscarded detects a source time outside the RFC 3339 year
// range. One such item makes the complete tool response unencodable.
func TestUnusableTimeIsDiscarded(t *testing.T) {
	body := vectorBody(`{"metric":{"__name__":"up"},"value":[999999999999999,"1"]}`)
	alerts := `{"status":"success","data":{"alerts":[{"labels":{"alertname":"ApiDown"},"state":"firing","activeAt":"9999-12-31T23:59:59-01:00","value":"0"}]}}`
	res, err := snapshotClient(t, body, emptyRules(), alerts).Snapshot(context.Background(), testServiceID, testRef())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := json.Marshal(res.Items); err != nil {
		t.Errorf("the evidence is not encodable: %v", err)
	}
	if res.Discarded != 2 || len(res.Items) != 0 {
		t.Errorf("discarded %d items %d", res.Discarded, len(res.Items))
	}
}

// TestMissingListIsNotAnEmptyList detects a response without its list that
// looks like a server without alerts or unhealthy rules.
func TestMissingListIsNotAnEmptyList(t *testing.T) {
	const empty = `{"status":"success","data":{}}`
	for name, cli := range map[string]*Client{
		"alerts": snapshotClient(t, vectorBody(), emptyRules(), empty),
		"rules":  snapshotClient(t, vectorBody(), empty, emptyAlerts()),
		"result": snapshotClient(t, `{"status":"success","data":{"resultType":"vector"}}`, emptyRules(), emptyAlerts()),
	} {
		if _, err := cli.Snapshot(context.Background(), testServiceID, testRef()); err == nil {
			t.Errorf("a response without %s is a successful read", name)
		}
	}
}

// TestHistogramSamplesAreCounted detects a native histogram that disappears
// without a trace. The adapter does not read this value type.
func TestHistogramSamplesAreCounted(t *testing.T) {
	at := testNow.Add(-time.Minute).Unix()
	cli := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"__name__":"up"},`+
			`"values":[[%d,"1"]],"histograms":[[%d,{"count":"1"}]]}]}}`, at, at+30)
	})
	res, err := cli.Window(context.Background(), testServiceID, testRef(), testNow.Add(-time.Hour), testNow, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 || res.Discarded != 1 {
		t.Fatalf("items %d discarded %d, want 1 and 1", len(res.Items), res.Discarded)
	}
}

// TestWindowItemCapKeepsTheNewestSamples detects a cap that keeps the first
// query only and drops the samples nearest to the end of the window.
func TestWindowItemCapKeepsTheNewestSamples(t *testing.T) {
	cli := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"__name__":"up"},"values":[[%d,"0"],[%d,"1"]]}]}}`,
			testNow.Add(-time.Hour).Unix(), testNow.Unix())
	})
	res, err := cli.Window(context.Background(), testServiceID, testRef(), testNow.Add(-time.Hour), testNow, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 || !res.Truncated || !res.Items[0].ObservedAt.Equal(testNow) {
		t.Fatalf("truncated %t items %+v", res.Truncated, res.Items)
	}
}

// TestSnapshotReadsOnlyTheConfiguredRules detects a rule or an alert of another
// service that the evidence attributes to this service.
func TestSnapshotReadsOnlyTheConfiguredRules(t *testing.T) {
	rules := `{"status":"success","data":{"groups":[{"rules":[{"name":"ApiDown","type":"alerting","health":"ok"},{"name":"OtherRule","type":"recording","health":"err"}]}]}}`
	alerts := `{"status":"success","data":{"alerts":[
		{"labels":{"alertname":"ApiDown"},"state":"firing","activeAt":"2026-11-19T11:55:00Z","value":"0"},
		{"labels":{"alertname":"OtherDown"},"state":"firing","activeAt":"2026-11-19T11:55:00Z","value":"0"}]}}`
	var requests []string
	cli := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path)
		switch r.URL.Path {
		case "/api/v1/query":
			_, _ = w.Write([]byte(vectorBody()))
		case "/api/v1/rules":
			if got := r.URL.Query()["rule_name[]"]; len(got) != 2 {
				t.Errorf("rule_name[] %v, want the two configured rules", got)
			}
			_, _ = w.Write([]byte(rules))
		default:
			_, _ = w.Write([]byte(alerts))
		}
	})
	ref := testRef()
	res, err := cli.Snapshot(context.Background(), testServiceID, ref)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 || res.Items[0].Attributes["name"] != "ApiDown" || res.Discarded != 0 {
		t.Fatalf("items %+v discarded %d", res.Items, res.Discarded)
	}
	if res.MissingRules != 1 {
		t.Errorf("missing rules %d, want 1, because the server has no ApiSlow", res.MissingRules)
	}
	requests, ref.Rules = nil, nil
	if res, err = cli.Snapshot(context.Background(), testServiceID, ref); err != nil || len(res.Items) != 0 || len(requests) != 1 {
		t.Errorf("no configured rule: err %v items %+v requests %v", err, res.Items, requests)
	}
}

// TestWindowKeepsAFractionalStep detects a step that loses its fraction. The
// samples would then not match the configured step.
func TestWindowKeepsAFractionalStep(t *testing.T) {
	cli := newClient(t, func(w http.ResponseWriter, r *http.Request) {
		if step := r.URL.Query().Get("step"); step != "1.5" {
			t.Errorf("step %q, want 1.5", step)
		}
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[]}}`))
	})
	ref := testRef()
	ref.Step = 1500 * time.Millisecond
	if _, err := cli.Window(context.Background(), testServiceID, ref, testNow.Add(-time.Hour), testNow, 10); err != nil {
		t.Fatal(err)
	}
}

// TestSnapshotUnsupportedResultTypeIsAnError covers the default branch of the
// result decoder. An unknown result type must not look like an empty read.
func TestSnapshotUnsupportedResultTypeIsAnError(t *testing.T) {
	body := `{"status":"success","data":{"resultType":"histogram","result":[]}}`
	_, err := snapshotClient(t, body, emptyRules(), emptyAlerts()).Snapshot(context.Background(), testServiceID, testRef())
	if err == nil || !strings.Contains(err.Error(), "unsupported result type") {
		t.Fatalf("err %v, want an unsupported result type error", err)
	}
}

// TestErrorEnvelopeWithDataIsAnError detects an error response that counts as a
// read. The API permits data next to an error.
func TestErrorEnvelopeWithDataIsAnError(t *testing.T) {
	body := `{"status":"error","errorType":"execution","error":"x","data":{"resultType":"vector","result":[]}}`
	if _, err := snapshotClient(t, body, emptyRules(), emptyAlerts()).Snapshot(context.Background(), testServiceID, testRef()); err == nil {
		t.Fatal("an error response is a successful read")
	}
}
