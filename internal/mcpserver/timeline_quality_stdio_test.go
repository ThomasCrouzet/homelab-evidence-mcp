package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// timelineItem is the wire shape of one item in the evidence timeline.
type timelineItem struct {
	ID                 string `json:"id"`
	Source             string `json:"source"`
	Summary            string `json:"summary"`
	SourceID           string `json:"source_id"`
	ObservedAt         string `json:"observed_at"`
	RetrievedAt        string `json:"retrieved_at"`
	ObservedAtQuality  string `json:"observed_at_quality"`
	ObservedAtFuture   bool   `json:"observed_at_future"`
	ClockSkewSeconds   int64  `json:"clock_skew_seconds"`
	UncertaintySeconds int64  `json:"time_uncertainty_seconds"`
}

// timelineOutcome is the wire shape of one source outcome.
type timelineOutcome struct {
	SourceName                  string `json:"source_name"`
	Kind                        string `json:"kind"`
	Status                      string `json:"status"`
	TimestampQuality            string `json:"timestamp_quality"`
	ExactTimestamps             int    `json:"exact_timestamps"`
	LowConfidenceTimestamps     int    `json:"low_confidence_timestamps"`
	CollectionDerivedTimestamps int    `json:"collection_derived_timestamps"`
	MissingTimestamps           int    `json:"missing_timestamps"`
	ClockOffsetSeconds          int64  `json:"clock_offset_seconds"`
	ClockOffsetResolutionSecs   int    `json:"clock_offset_resolution_seconds"`
}

// timelineRef is the wire shape of one uncertain order reference.
type timelineRef struct {
	Earlier int `json:"earlier"`
	Later   int `json:"later"`
}

// timelineBundle is the incident_context wire shape for the timing fields.
type timelineBundle struct {
	Items                       []timelineItem    `json:"items"`
	Sources                     []timelineOutcome `json:"sources"`
	OrderConfidence             string            `json:"order_confidence"`
	ApproximateOrderPairs       int               `json:"approximate_order_pairs"`
	UncertainOrderRefs          []timelineRef     `json:"uncertain_order_refs"`
	UncertainOrderRefsTruncated bool              `json:"uncertain_order_refs_truncated"`
	Complete                    bool              `json:"complete"`
}

// timelineStatus is the service_status wire shape for the timing fields.
type timelineStatus struct {
	Items                       []timelineItem    `json:"items"`
	Sources                     []timelineOutcome `json:"sources"`
	OrderConfidence             string            `json:"order_confidence"`
	ApproximateOrderPairs       int               `json:"approximate_order_pairs"`
	UncertainOrderRefs          []timelineRef     `json:"uncertain_order_refs"`
	UncertainOrderRefsTruncated bool              `json:"uncertain_order_refs_truncated"`
}

// checkWireRefs asserts that the references of one wire response name valid
// positions inside its items array and agree with its pair count.
func checkWireRefs(t *testing.T, what string, refs []timelineRef, truncated bool, pairs, itemCount int) {
	t.Helper()
	for _, ref := range refs {
		if ref.Earlier < 0 || ref.Earlier >= ref.Later || ref.Later >= itemCount {
			t.Fatalf("%s ref=%+v outside the %d items", what, ref, itemCount)
		}
	}
	if pairs == 0 && len(refs) != 0 {
		t.Fatalf("%s pairs=0 but refs=%v", what, refs)
	}
	if pairs > 0 && len(refs) == 0 {
		t.Fatalf("%s pairs=%d but refs is empty", what, pairs)
	}
	if truncated && len(refs) < evidence.MaxUncertainOrderRefs {
		t.Fatalf("%s truncated=true with only %d refs", what, len(refs))
	}
}

// This executable test detects a timeline that hides clock skew, a collection
// time that passes as a source time, and an unstable order for equal times.
func TestStdioTimelineTimeQuality(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	now := time.Now().UTC().Truncate(time.Second)
	sameSecond := now.Add(-5 * time.Minute)
	aheadTime := now.Add(20 * time.Second)

	gatusUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"key": "same-second", "name": "same-second",
				"results": []map[string]any{{
					"success": true, "status": 200, "timestamp": sameSecond.Format(time.RFC3339),
				}},
			},
			{
				"key": "ahead-clock", "name": "ahead-clock",
				"results": []map[string]any{{
					"success": true, "status": 200, "timestamp": aheadTime.Format(time.RFC3339),
				}},
			},
			{
				"key": "undated", "name": "undated",
				"results": []map[string]any{{
					"success": true, "status": 200,
				}},
			},
		})
	}))
	defer gatusUpstream.Close()

	lokiUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "streams",
				"result": []map[string]any{{
					"stream": map[string]string{"container": "timeline-app"},
					"values": [][]string{
						{strconv.FormatInt(sameSecond.UnixNano(), 10), "level=info first same time"},
						{strconv.FormatInt(sameSecond.UnixNano(), 10), "level=info second same time"},
					},
				}},
			},
		})
	}))
	defer lokiUpstream.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := fmt.Sprintf(`version: 1
limits:
  default_window: 30m
  max_evidence_items: 50
sources:
  gatus:
    kind: gatus
    base_url: %s
  loki:
    kind: loki
    base_url: %s
services:
  - id: timeline
    sources:
      gatus: { source: gatus, endpoint_key: same-second }
      loki: { source: loki, selector: '{container="timeline-app"}', retention: 24h }
  - id: ahead
    sources:
      gatus: { source: gatus, endpoint_key: ahead-clock }
  - id: undated
    sources:
      gatus: { source: gatus, endpoint_key: undated }
`, gatusUpstream.URL, lokiUpstream.URL)
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "timeline-quality-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v\nstderr:\n%s", err, stderr.String())
	}
	defer func() { _ = session.Close() }()

	call := func(name string, arguments map[string]any) []byte {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: arguments})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if result.IsError {
			t.Fatalf("%s returned an error: %s", name, mustJSON(t, result))
		}
		return structuredBytes(t, result)
	}

	t.Run("equal cross-source times are approximate and stable", func(t *testing.T) {
		var order [][]string
		for attempt := 0; attempt < 2; attempt++ {
			raw := call("incident_context", map[string]any{"service_id": "timeline", "duration": "30m"})
			var body timelineBundle
			executableE2EDecode(t, raw, &body)
			if body.OrderConfidence != "approximate" {
				t.Fatalf("order_confidence=%q for equal timestamps: %s", body.OrderConfidence, raw)
			}
			if body.ApproximateOrderPairs < 1 {
				t.Fatalf("approximate pairs=%d for equal timestamps", body.ApproximateOrderPairs)
			}
			// The gatus item and each loki line share one instant, so both
			// cross-source comparisons are uncertain. The two loki lines
			// share one read, so their mutual order stays certain.
			wantRefs := []timelineRef{{Earlier: 0, Later: 1}, {Earlier: 0, Later: 2}}
			if !slices.Equal(body.UncertainOrderRefs, wantRefs) || body.UncertainOrderRefsTruncated {
				t.Fatalf("refs=%v truncated=%v, want %v and false: %s",
					body.UncertainOrderRefs, body.UncertainOrderRefsTruncated, wantRefs, raw)
			}
			checkWireRefs(t, "incident_context", body.UncertainOrderRefs, body.UncertainOrderRefsTruncated,
				body.ApproximateOrderPairs, len(body.Items))
			if len(body.Items) < 2 {
				t.Fatalf("timeline has %d item(s), want at least 2", len(body.Items))
			}
			ids := make([]string, len(body.Items))
			for index, item := range body.Items {
				// The two Loki lines share one source_id, so the text shows a swap.
				ids[index] = item.Source + "/" + item.Summary
			}
			if len(ids) != 3 || !strings.HasPrefix(ids[0], "gatus/") ||
				!strings.Contains(ids[1], "first same time") || !strings.Contains(ids[2], "second same time") {
				t.Fatalf("equal-time order=%v, want gatus, first line, second line", ids)
			}
			order = append(order, ids)
		}
		for index := range order[0] {
			if order[0][index] != order[1][index] {
				t.Fatalf("order changed between calls: %v then %v", order[0], order[1])
			}
		}
	})

	t.Run("a source time stays distinct from the read time", func(t *testing.T) {
		raw := call("incident_context", map[string]any{"service_id": "timeline", "duration": "30m"})
		var body timelineBundle
		executableE2EDecode(t, raw, &body)
		var loki *timelineItem
		for index := range body.Items {
			if body.Items[index].Source == "loki" {
				loki = &body.Items[index]
			}
		}
		if loki == nil {
			t.Fatalf("no loki item in the timeline: %s", raw)
		}
		if loki.ObservedAtQuality != "exact" {
			t.Fatalf("loki quality=%q, want exact", loki.ObservedAtQuality)
		}
		if loki.ObservedAt != sameSecond.Format(time.RFC3339Nano) {
			t.Fatalf("loki observed_at=%q, want the line time", loki.ObservedAt)
		}
		if loki.RetrievedAt == loki.ObservedAt {
			t.Fatalf("retrieved_at repeats observed_at: %s", raw)
		}
	})

	t.Run("an ahead clock and a missing source time are marked", func(t *testing.T) {
		raw := call("service_status", map[string]any{"service_id": "ahead"})
		var ahead timelineStatus
		executableE2EDecode(t, raw, &ahead)
		if len(ahead.Items) != 1 {
			t.Fatalf("ahead items=%d, want 1: %s", len(ahead.Items), raw)
		}
		item := ahead.Items[0]
		if !item.ObservedAtFuture || item.ClockSkewSeconds < 15 {
			t.Fatalf("future=%v skew=%d, want a future mark: %s", item.ObservedAtFuture, item.ClockSkewSeconds, raw)
		}
		if len(ahead.Sources) == 0 {
			t.Fatalf("ahead response has no source outcome: %s", raw)
		}
		var gatusOutcome *timelineOutcome
		for index := range ahead.Sources {
			if ahead.Sources[index].Kind == "gatus" {
				gatusOutcome = &ahead.Sources[index]
			}
		}
		if gatusOutcome == nil {
			t.Fatalf("ahead response has no gatus outcome: %s", raw)
		}
		if gatusOutcome.ClockOffsetSeconds < 15 {
			t.Fatalf("outcome clock offset=%d, want at least 15: %s", gatusOutcome.ClockOffsetSeconds, raw)
		}
		if gatusOutcome.ClockOffsetResolutionSecs != 1 {
			t.Fatalf("clock offset resolution=%d, want 1", gatusOutcome.ClockOffsetResolutionSecs)
		}
		if gatusOutcome.TimestampQuality != "exact" || gatusOutcome.ExactTimestamps != 1 {
			t.Fatalf("outcome quality=%q exact=%d: %s",
				gatusOutcome.TimestampQuality, gatusOutcome.ExactTimestamps, raw)
		}
		if ahead.OrderConfidence != "exact" {
			t.Fatalf("single cross-source timeline order=%q, want exact", ahead.OrderConfidence)
		}
		checkWireRefs(t, "service_status ahead", ahead.UncertainOrderRefs, ahead.UncertainOrderRefsTruncated,
			ahead.ApproximateOrderPairs, len(ahead.Items))

		undatedRaw := call("service_status", map[string]any{"service_id": "undated"})
		var undated timelineStatus
		executableE2EDecode(t, undatedRaw, &undated)
		if len(undated.Items) != 1 {
			t.Fatalf("undated items=%d, want 1: %s", len(undated.Items), undatedRaw)
		}
		if undated.Items[0].ObservedAtQuality != "collection_derived" {
			t.Fatalf("undated quality=%q, want collection_derived: %s",
				undated.Items[0].ObservedAtQuality, undatedRaw)
		}
		var derived int
		for _, outcome := range undated.Sources {
			if outcome.Kind == "gatus" {
				derived = outcome.CollectionDerivedTimestamps
				if outcome.TimestampQuality != "collection_derived" {
					t.Fatalf("undated outcome quality=%q: %s", outcome.TimestampQuality, undatedRaw)
				}
			}
		}
		if derived != 1 {
			t.Fatalf("undated outcome derived=%d: %s", derived, undatedRaw)
		}
		checkWireRefs(t, "service_status undated", undated.UncertainOrderRefs, undated.UncertainOrderRefsTruncated,
			undated.ApproximateOrderPairs, len(undated.Items))
	})
}

// This executable test detects an exact-time claim without a source time, a
// source summary that describes another source or only the delivered items, and
// a dropped search_logs summary.
func TestStdioTimeQualityClaims(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	now := time.Now().UTC().Truncate(time.Second)
	result := func(stamp string) map[string]any {
		return map[string]any{"success": true, "status": 200, "timestamp": stamp}
	}
	past := func(age time.Duration) string { return now.Add(-age).Format(time.RFC3339) }
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/endpoints/statuses":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"key": "busy", "name": "busy", "results": []map[string]any{
					result(past(3 * time.Minute)), result(past(2 * time.Minute)), result(past(time.Minute)),
				}},
				{"key": "ahead", "name": "ahead", "results": []map[string]any{
					result(now.Add(40 * time.Second).Format(time.RFC3339)),
				}},
				{"key": "empty", "name": "empty", "results": []map[string]any{}},
				{"key": "zoneless", "name": "zoneless", "results": []map[string]any{
					result(now.Add(-time.Minute).Format("2006-01-02 15:04:05")),
				}},
			})
		case "/loki/api/v1/query_range":
			stamp := strconv.FormatInt(now.Add(-4*time.Minute).UnixNano(), 10)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{
				"resultType": "streams", "result": []map[string]any{{
					"stream": map[string]string{"container": "app"},
					"values": [][]string{{stamp, "level=info one"}, {stamp, "level=info two"}},
				}},
			}})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"checks": []map[string]any{{
				"name": "job", "slug": "job", "status": "down", "unique_key": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				"last_ping": past(5 * time.Minute),
			}}})
		}
	}))
	defer upstream.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := fmt.Sprintf(`version: 1
sources:
  gatus: { kind: gatus, base_url: %[1]s }
  loki: { kind: loki, base_url: %[1]s }
  hc: { kind: healthchecks, base_url: %[1]s, token_env: HEM_TIME_QUALITY_TOKEN }
  hc-unbound: { kind: healthchecks, base_url: %[1]s, token_env: HEM_TIME_QUALITY_TOKEN }
services:
  - id: busy
    sources:
      gatus: { source: gatus, endpoint_key: busy }
      loki: { source: loki, selector: '{container="app"}', retention: 24h }
      healthchecks: { source: hc, check_name: job }
  - id: ahead
    sources:
      gatus: { source: gatus, endpoint_key: ahead }
  - id: empty
    sources:
      gatus: { source: gatus, endpoint_key: empty }
  - id: unmatched
    sources:
      gatus: { source: gatus, endpoint_key: not-there }
  - id: zoneless
    sources:
      gatus: { source: gatus, endpoint_key: zoneless }
`, upstream.URL)
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, stdioTestBinary(t, ctx), "--config", configPath)
	command.Env = append(os.Environ(), "HEM_TIME_QUALITY_TOKEN=fixture")
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "time-quality-claims", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v\nstderr:\n%s", err, stderr.String())
	}
	defer func() { _ = session.Close() }()

	call := func(t *testing.T, name string, arguments map[string]any, target any) []byte {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: arguments})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if result.IsError {
			t.Fatalf("%s returned an error: %s", name, mustJSON(t, result))
		}
		raw := structuredBytes(t, result)
		executableE2EDecode(t, raw, target)
		return raw
	}
	outcomeFor := func(t *testing.T, sources []timelineOutcome, name string) timelineOutcome {
		t.Helper()
		for _, outcome := range sources {
			if outcome.SourceName == name {
				return outcome
			}
		}
		t.Fatalf("no outcome for source %q: %+v", name, sources)
		return timelineOutcome{}
	}

	for service, want := range map[string]string{
		"empty": "collection_derived", "unmatched": "collection_derived", "zoneless": "low_confidence",
	} {
		t.Run("gatus "+service+" does not claim an exact time", func(t *testing.T) {
			var body timelineStatus
			raw := call(t, "service_status", map[string]any{"service_id": service}, &body)
			if len(body.Items) != 1 || body.Items[0].ObservedAtQuality != want {
				t.Fatalf("want one %s item: %s", want, raw)
			}
			if got := outcomeFor(t, body.Sources, "gatus"); got.ExactTimestamps != 0 || got.TimestampQuality != want {
				t.Fatalf("outcome=%+v, want %s", got, want)
			}
		})
	}

	t.Run("search_logs reports the source summary", func(t *testing.T) {
		var body struct {
			Source timelineOutcome `json:"source"`
		}
		raw := call(t, "search_logs", map[string]any{"service_id": "busy"}, &body)
		if body.Source.TimestampQuality != "exact" || body.Source.ExactTimestamps != 2 {
			t.Fatalf("source summary is absent: %s", raw)
		}
	})

	for _, compact := range []bool{false, true} {
		t.Run(fmt.Sprintf("a selection limit keeps the source summary compact=%v", compact), func(t *testing.T) {
			var body timelineBundle
			raw := call(t, "incident_context", map[string]any{
				"service_id": "busy", "duration": "30m", "max_items": 1, "compact": compact,
			}, &body)
			if len(body.Items) != 1 {
				t.Fatalf("items=%d, want 1: %s", len(body.Items), raw)
			}
			if got := outcomeFor(t, body.Sources, "loki"); got.ExactTimestamps != 2 {
				t.Fatalf("loki exact=%d, want the 2 collected items: %s", got.ExactTimestamps, raw)
			}
			if body.OrderConfidence != "exact" || body.ApproximateOrderPairs != 0 {
				t.Fatalf("one retained item has no cross-source order: %s", raw)
			}
		})
	}

	t.Run("a skipped source does not claim the times of another source", func(t *testing.T) {
		var body struct {
			Items   []timelineItem    `json:"items"`
			Sources []timelineOutcome `json:"sources"`
		}
		raw := call(t, "failed_crons", map[string]any{}, &body)
		if len(body.Items) != 1 || body.Items[0].ObservedAtQuality != "collection_derived" {
			t.Fatalf("want one collection_derived check: %s", raw)
		}
		if got := outcomeFor(t, body.Sources, "hc"); got.CollectionDerivedTimestamps != 1 {
			t.Fatalf("bound source summary=%+v", got)
		}
		if got := outcomeFor(t, body.Sources, "hc-unbound"); got.TimestampQuality != "" || got.CollectionDerivedTimestamps != 0 {
			t.Fatalf("skipped source summary=%+v, want none", got)
		}
	})

	t.Run("a window drops a record after its end", func(t *testing.T) {
		var body timelineBundle
		raw := call(t, "incident_context", map[string]any{"service_id": "ahead", "duration": "30m"}, &body)
		if len(body.Items) != 0 || outcomeFor(t, body.Sources, "gatus").ClockOffsetSeconds != 0 {
			t.Fatalf("a window that ends now holds a later record: %s", raw)
		}
		body = timelineBundle{}
		raw = call(t, "incident_context", map[string]any{
			"service_id": "ahead", "start": past(10 * time.Minute), "end": now.Add(5 * time.Minute).Format(time.RFC3339),
		}, &body)
		if len(body.Items) != 1 || !body.Items[0].ObservedAtFuture {
			t.Fatalf("a window past the read time hides the future record: %s", raw)
		}
		if got := outcomeFor(t, body.Sources, "gatus").ClockOffsetSeconds; got < 1 || got > 40 {
			t.Fatalf("clock offset=%d, want a lower bound of the 40 second lead", got)
		}
	})
}
