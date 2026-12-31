package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// This file checks that the trust metadata of an evidence item survives
// every store and trim boundary: the evidence cache read, the cache eviction
// boundary, the compaction, the response byte budget trim, and the cursor
// pages. The markers are untrusted and redactions_applied. A boundary that
// drops a marker makes hostile text look trusted, so each test fails then.
//
// Each item fixture starts from a text that carries a canary in a password
// field and passes it through the production redaction engine. The engine
// must redact the canary, so a fixture that loses the canary fails the test.
// Every output path must stay free of the canary, like the canary tests
// require.

const trustCanary = "canary-trust-kilo-not-real"

// trustFixture passes a text that carries the canary in a password field
// through the production redaction engine. It gives the redacted text and
// the redaction count. The count must stay above zero and the redacted text
// must stay free of the canary, so a fixture that stops carrying the canary
// fails here. The canary assertions of this file then guard a real secret
// position instead of an empty fixture.
func trustFixture(t *testing.T) (clean string, count int) {
	t.Helper()
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	raw := "line password=" + trustCanary + " tail"
	clean, count, _ = redaction.ApplyAndTruncate(engine, raw, 256)
	if count == 0 {
		t.Fatal("the redaction engine removed no region from the trust fixture, so the canary assertions prove nothing")
	}
	if strings.Contains(clean, trustCanary) {
		t.Fatal("the redacted trust fixture still contains the canary")
	}
	// The canary itself must sit inside a redacted region, so a fixture that
	// stops carrying the canary fails here.
	mask := engine.Mask(raw)
	start := strings.Index(raw, trustCanary)
	if start < 0 {
		t.Fatal("the trust fixture raw text lost the canary")
	}
	for i := start; i < start+len(trustCanary); i++ {
		if !mask[i] {
			t.Fatal("the trust canary sits outside a redacted region, so the canary assertions prove nothing")
		}
	}
	return clean, count
}

// trustItem builds one evidence item with the trust markers set. The summary
// and the line attribute hold the redacted form of the trust fixture, like an
// adapter emits it.
func trustItem(t *testing.T, id string, source evidence.SourceKind, at time.Time) evidence.Item {
	t.Helper()
	clean, count := trustFixture(t)
	return evidence.Item{
		ID:                id,
		ServiceID:         "media",
		Source:            source,
		SourceID:          "src-" + id,
		Kind:              evidence.KindLogLine,
		ObservedAt:        at,
		RetrievedAt:       at,
		Summary:           clean,
		Severity:          evidence.SeverityWarning,
		Attributes:        map[string]any{"line": clean},
		Truncated:         false,
		RedactionsApplied: count,
		Freshness:         evidence.FreshnessLive,
		Untrusted:         true,
	}
}

// wireMarkPattern gives the pattern of one trust marker key with one value
// on the wire. A marshaled item is compact JSON and the tool text is indented
// JSON, so the pattern allows the space after the colon. The word boundary
// keeps the value exact: the pattern of 2 does not match 20.
func wireMarkPattern(key, value string) *regexp.Regexp {
	return regexp.MustCompile(`"` + key + `":\s*` + value + `\b`)
}

// wireTrustMarks asserts that the text the host reads carries the trust
// marker keys with the wanted values. The struct checks prove the markers in
// memory; this check proves them in the bytes the client receives, so a wire
// tag that drops a key fails here.
func wireTrustMarks(t *testing.T, where string, res *mcp.CallToolResult, wantRedactions int) {
	t.Helper()
	var text strings.Builder
	for _, content := range res.Content {
		if tc, ok := content.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	if !wireMarkPattern("untrusted", "true").MatchString(text.String()) {
		t.Fatalf("%s: the wire text omits \"untrusted\": true", where)
	}
	if !wireMarkPattern("redactions_applied", strconv.Itoa(wantRedactions)).MatchString(text.String()) {
		t.Fatalf("%s: the wire text omits \"redactions_applied\": %d", where, wantRedactions)
	}
}

// checkTrustMarks asserts that one item keeps its trust markers and leaks no
// canary. It searches the trust canary and the canaries of the fixture
// configuration, so the check also covers items that a real adapter collected.
func checkTrustMarks(t *testing.T, where string, item evidence.Item, wantRedactions int) {
	t.Helper()
	if !item.Untrusted {
		t.Fatalf("%s: item %s lost its untrusted marker", where, item.ID)
	}
	if item.RedactionsApplied != wantRedactions {
		t.Fatalf("%s: item %s has redactions_applied=%d, want %d",
			where, item.ID, item.RedactionsApplied, wantRedactions)
	}
	raw, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	// The marshaled item is the wire representation of the item. Both marker
	// keys and their values must survive the wire tags.
	if !wireMarkPattern("untrusted", "true").MatchString(string(raw)) {
		t.Fatalf("%s: item %s omits \"untrusted\": true on the wire", where, item.ID)
	}
	if !wireMarkPattern("redactions_applied", strconv.Itoa(wantRedactions)).MatchString(string(raw)) {
		t.Fatalf("%s: item %s omits \"redactions_applied\": %d on the wire", where, item.ID, wantRedactions)
	}
	assertNoCanary(t, where+" item "+item.ID, string(raw), append(canaryValues(), trustCanary))
}

// TestTrustMarksSurviveCacheRead collects items through service_status and
// reads one back through get_evidence. The cache read must keep the
// untrusted marker and the redaction count, and it must mark the freshness
// as cached.
func TestTrustMarksSurviveCacheRead(t *testing.T) {
	app, auditBuf, logBuf := newCanaryApp(t)
	ctx := context.Background()

	res, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media"})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("service_status error: %+v", res.Content)
	}
	statusOut := out.(ServiceStatusOut)
	if len(statusOut.Items) == 0 {
		t.Fatal("service_status holds no item, so the check proves nothing")
	}

	for _, item := range statusOut.Items {
		resGet, outGet, err := app.toolGetEvidence(ctx, nil, getEvidenceIn{ID: item.ID})
		if err != nil {
			t.Fatal(err)
		}
		if resGet.IsError {
			t.Fatalf("get_evidence %s error: %+v", item.ID, resGet.Content)
		}
		got := outGet.(GetEvidenceOut).Item
		// The cache read keeps the trust markers of the collected item.
		if !got.Untrusted {
			t.Fatalf("get_evidence %s lost the untrusted marker", item.ID)
		}
		if got.RedactionsApplied != item.RedactionsApplied {
			t.Fatalf("get_evidence %s has redactions_applied=%d, want %d",
				item.ID, got.RedactionsApplied, item.RedactionsApplied)
		}
		if got.Freshness != evidence.FreshnessCached {
			t.Fatalf("get_evidence %s has freshness=%q, want cached", item.ID, got.Freshness)
		}
		// The text the host reads carries the same marker keys and values.
		wireTrustMarks(t, "get_evidence "+item.ID, resGet, item.RedactionsApplied)
		// The text and the structured content of the read stay canary-free.
		content, err := json.Marshal(resGet.Content)
		if err != nil {
			t.Fatal(err)
		}
		assertNoCanary(t, "get_evidence text content", string(content), canaryValues())
		structured, err := json.Marshal(outGet)
		if err != nil {
			t.Fatal(err)
		}
		assertNoCanary(t, "get_evidence structured content", string(structured), canaryValues())
	}
	assertNoCanary(t, "cache read audit records", auditBuf.String(), canaryValues())
	assertNoCanary(t, "cache read log output", logBuf.String(), canaryValues())
}

// TestTrustMarksSurviveCacheEviction fills the evidence cache beyond its
// item bound. The items that survive the eviction keep their trust markers.
// An evicted id returns evidence_not_found, so an evicted item cannot look
// healthy.
func TestTrustMarksSurviveCacheEviction(t *testing.T) {
	g, d, l, h := canaryFixtureServers(t)
	p := canaryWriteConfig(t, g, d, l, h)
	rawConfig, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	// Bound the evidence cache to one item, so the first collection evicts.
	raw := strings.Replace(string(rawConfig), "limits:\n", "limits:\n  evidence_cache_max: 1\n", 1)
	cfg, err := config.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	res, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media"})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("service_status error: %+v", res.Content)
	}
	statusOut := out.(ServiceStatusOut)
	if len(statusOut.Items) < 2 {
		t.Fatalf("service_status holds %d items, want at least 2 for the eviction", len(statusOut.Items))
	}

	// Exactly one item survives the bound of one. The survivor keeps its
	// trust markers. Every evicted id returns evidence_not_found.
	survivors := 0
	for _, item := range statusOut.Items {
		resGet, outGet, err := app.toolGetEvidence(ctx, nil, getEvidenceIn{ID: item.ID})
		if err != nil {
			t.Fatal(err)
		}
		if resGet.IsError {
			content, err := json.Marshal(resGet.Content)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(content), "evidence_not_found") {
				t.Fatalf("evicted item %s errors with %s", item.ID, content)
			}
			continue
		}
		survivors++
		got := outGet.(GetEvidenceOut).Item
		checkTrustMarks(t, "cache eviction survivor", got, item.RedactionsApplied)
	}
	if survivors != 1 {
		t.Fatalf("survivors=%d, want exactly 1 under evidence_cache_max 1", survivors)
	}
}

// TestTrustMarksSurviveCompaction runs the incident compaction on a bundle
// whose items carry the trust markers. The retained items keep the markers
// under the item limit and under the byte budget.
func TestTrustMarksSurviveCompaction(t *testing.T) {
	_, wantRedactions := trustFixture(t)
	base := time.Date(2026, 7, 25, 2, 0, 0, 0, time.UTC)
	items := make([]evidence.Item, 12)
	for index := range items {
		items[index] = trustItem(t, fmt.Sprintf("ev-%02d", index), evidence.SourceLoki, base.Add(time.Duration(index)*time.Minute))
	}
	newBundle := func() evidence.Bundle {
		return evidence.Bundle{
			ServiceID: "media",
			Items:     slices.Clone(items),
			Sources: []evidence.SourceOutcome{{
				SourceName: "loki", Kind: evidence.SourceLoki, Status: "ok",
				ItemCount: len(items), Complete: true,
			}},
		}
	}

	// The item limit keeps the newest items. Each keeper keeps its markers.
	bundle := newBundle()
	compacted, err := compactIncident(builtinCatalog(), bundle, 3, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if len(compacted.Items) == 0 {
		t.Fatal("the compaction keeps no item, so the check proves nothing")
	}
	if !compacted.SelectionTruncated {
		t.Fatal("the compaction under an item limit states no selection truncation")
	}
	for _, item := range compacted.Items {
		checkTrustMarks(t, "compaction item limit", item, wantRedactions)
	}

	// The byte budget drops items until the response fits. The floor budget
	// fits the source metadata alone, so the trim keeps no item there. Every
	// budget above the floor keeps at least one item, and each keeper keeps
	// its markers. An error at any budget fails the test, so a future error
	// cannot drop the assertions without a failure.
	const floorBudget = 4000
	for budget := floorBudget; budget <= 16000; budget += 2000 {
		bundle = newBundle()
		compacted, err = compactIncident(builtinCatalog(), bundle, 12, budget)
		if err != nil {
			t.Fatalf("compaction at budget %d errors: %v", budget, err)
		}
		if budget == floorBudget && len(compacted.Items) != 0 {
			t.Fatalf("compaction at the floor budget %d keeps %d items, want none", budget, len(compacted.Items))
		}
		if budget > floorBudget && len(compacted.Items) == 0 {
			t.Fatalf("compaction at budget %d keeps no item, so the marker check proves nothing", budget)
		}
		for _, item := range compacted.Items {
			checkTrustMarks(t, fmt.Sprintf("compaction budget %d", budget), item, wantRedactions)
		}
		raw, err := json.Marshal(compacted)
		if err != nil {
			t.Fatal(err)
		}
		assertNoCanary(t, fmt.Sprintf("compaction budget %d", budget), string(raw), []string{trustCanary})
	}
}

// TestTrustMarksSurviveResponseTrimming trims a search_logs response with
// the byte budget. The retained items keep their trust markers on the wire,
// and each page states its truncation: delivery is incomplete, the omission
// counter accounts for every undelivered item, and has_more agrees with the
// counter.
func TestTrustMarksSurviveResponseTrimming(t *testing.T) {
	_, wantRedactions := trustFixture(t)
	app := newTestApp(t, false)
	ctx := context.Background()
	base := time.Date(2026, 7, 25, 2, 0, 0, 0, time.UTC)
	items := make([]evidence.Item, 32)
	for index := range items {
		items[index] = trustItem(t, fmt.Sprintf("log-%02d", index), evidence.SourceLoki, base.Add(time.Duration(index)*time.Minute))
	}
	entry := &pageEntry{
		binding: cursorPayload{Tool: "search_logs", Scope: "service:media"},
		items:   items,
		sources: []evidence.SourceOutcome{{
			SourceName: "loki", Kind: evidence.SourceLoki, Status: "ok",
			ItemCount: len(items), Complete: true,
		}},
		meta: &searchLogsPageMeta{ServiceID: "media", Complete: true, SourceComplete: true, Limit: 32},
	}
	cursor := signStoreCursor(t, app, entry, 1, 0)

	// Drain every page at a budget that trims each page. The budgets stay
	// inside the validated range of limits.max_incident_response_bytes, from
	// 8192 to 4194304 bytes, so each budget is a value an operator can set.
	// The retained items keep their markers on every page.
	for budget := 8192; budget <= 16384; budget += 2048 {
		app.Cfg.Limits.MaxIncidentBytes = budget
		use := cursor
		pages := 0
		drained := 0
		for page := 1; ; page++ {
			if page > len(items)+1 {
				t.Fatalf("budget %d: drain did not terminate", budget)
			}
			res, out, err := app.toolSearchLogs(ctx, nil, searchLogsIn{ServiceID: "media", Cursor: use})
			if err != nil {
				t.Fatal(err)
			}
			if res.IsError {
				// A page that cannot hold one more item fails with
				// response_budget_exceeded. That is a documented bound.
				if toolErrorReason(res) == "response_budget_exceeded" {
					break
				}
				t.Fatalf("budget %d page %d error: %+v", budget, page, res.Content)
			}
			pages++
			pg := out.(SearchLogsOut)
			for _, item := range pg.Items {
				checkTrustMarks(t, fmt.Sprintf("trim budget %d page %d", budget, page), item, wantRedactions)
			}
			where := fmt.Sprintf("trim budget %d page %d", budget, page)
			wireTrustMarks(t, where, res, wantRedactions)
			// The page states its truncation. A cursor page defers items to a
			// later page, so it never claims complete delivery and never
			// raises the byte budget flag of the original call.
			if pg.DeliveryComplete {
				t.Fatalf("%s claims complete delivery", where)
			}
			if pg.ByteBudgetTruncated {
				t.Fatalf("%s raises the byte budget flag of the original call", where)
			}
			drained += len(pg.Items)
			if pg.OmittedItems != len(items)-drained {
				t.Fatalf("%s omits %d items, want %d", where, pg.OmittedItems, len(items)-drained)
			}
			hasMore := pg.HasMore != nil && *pg.HasMore
			if hasMore != (pg.OmittedItems > 0) {
				t.Fatalf("%s has has_more=%t with omitted_items=%d", where, hasMore, pg.OmittedItems)
			}
			content, err := json.Marshal(res.Content)
			if err != nil {
				t.Fatal(err)
			}
			assertNoCanary(t, fmt.Sprintf("trim budget %d page %d", budget, page), string(content), []string{trustCanary})
			if pg.HasMore == nil || !*pg.HasMore {
				break
			}
			use = pg.NextCursor
		}
		if pages < 2 {
			t.Fatalf("budget %d drained one page, so the trim path was not exercised", budget)
		}
	}
}

// TestTrustMarksSurviveCursorPages stores omitted items with the trust
// markers and drains every cursor page. Each page keeps the markers, leaks
// no canary, and states the same coverage flags as the original call. A
// replayed cursor returns the same redacted page.
func TestTrustMarksSurviveCursorPages(t *testing.T) {
	_, wantRedactions := trustFixture(t)
	app := newTestApp(t, false)
	// Bound the page size to two items, so the drain covers three pages
	// instead of one. Two is a legal max_evidence_items value.
	app.Cfg.Limits.MaxEvidenceItems = 2
	ctx := context.Background()
	base := time.Date(2026, 7, 25, 2, 0, 0, 0, time.UTC)
	items := make([]evidence.Item, 5)
	for index := range items {
		items[index] = trustItem(t, fmt.Sprintf("ev-%02d", index), evidence.SourceGatus, base.Add(time.Duration(index)*time.Minute))
	}
	entry := &pageEntry{
		binding: cursorPayload{Tool: "service_status", Scope: "service:media"},
		items:   items,
		sources: []evidence.SourceOutcome{{
			SourceName: "gatus", Kind: evidence.SourceGatus, Status: "ok",
			ItemCount: len(items), Complete: true,
		}},
		meta: &serviceStatusPageMeta{
			ServiceID: "media", DisplayName: "Media", Complete: true, SourceComplete: true,
			ByteBudgetTruncated: true, Status: "partial",
		},
	}
	cursor := signStoreCursor(t, app, entry, 1, 0)

	// Drain the chain. The page size of two items gives three pages. Every
	// page keeps the trust markers of its items and the coverage flags of the
	// original call.
	drained := map[string]bool{}
	use := cursor
	for page := 1; ; page++ {
		if page > len(items)+1 {
			t.Fatal("drain did not terminate")
		}
		res, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: use})
		if err != nil {
			t.Fatal(err)
		}
		if res.IsError {
			t.Fatalf("page %d error: %+v", page, res.Content)
		}
		pg := out.(ServiceStatusOut)
		if len(pg.Items) == 0 {
			t.Fatalf("page %d holds no item", page)
		}
		for _, item := range pg.Items {
			checkTrustMarks(t, fmt.Sprintf("cursor page %d", page), item, wantRedactions)
			if drained[item.ID] {
				t.Fatalf("page %d repeats item %s", page, item.ID)
			}
			drained[item.ID] = true
		}
		// The text the host reads carries the same marker keys and values.
		wireTrustMarks(t, fmt.Sprintf("cursor page %d", page), res, wantRedactions)
		// The page keeps the coverage flags of the original call.
		if !pg.ByteBudgetTruncated {
			t.Fatalf("page %d lost the byte budget flag of the original call", page)
		}
		if !pg.Truncated {
			t.Fatalf("page %d lost the truncated flag of the original call", page)
		}
		content, err := json.Marshal(res.Content)
		if err != nil {
			t.Fatal(err)
		}
		assertNoCanary(t, fmt.Sprintf("cursor page %d text", page), string(content), []string{trustCanary})
		structured, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		assertNoCanary(t, fmt.Sprintf("cursor page %d structured", page), string(structured), []string{trustCanary})
		if pg.HasMore == nil || !*pg.HasMore {
			if pg.NextCursor != "" {
				t.Fatalf("page %d has_more=false but next_cursor set", page)
			}
			break
		}
		use = pg.NextCursor
	}
	if len(drained) != len(items) {
		t.Fatalf("drained %d items, want %d", len(drained), len(items))
	}

	// A replayed cursor returns the same page, with the same markers and no
	// canary. The page store entry stays intact.
	resA, outA, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: cursor})
	if err != nil {
		t.Fatal(err)
	}
	resB, outB, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: cursor})
	if err != nil {
		t.Fatal(err)
	}
	if resA.IsError || resB.IsError {
		t.Fatalf("replay errors: %+v %+v", resA.Content, resB.Content)
	}
	pageA := outA.(ServiceStatusOut)
	pageB := outB.(ServiceStatusOut)
	if len(pageA.Items) != len(pageB.Items) {
		t.Fatalf("replay changed the item count: %d vs %d", len(pageA.Items), len(pageB.Items))
	}
	for index := range pageA.Items {
		if pageA.Items[index].ID != pageB.Items[index].ID {
			t.Fatalf("replay changed item %d: %s vs %s", index, pageA.Items[index].ID, pageB.Items[index].ID)
		}
		checkTrustMarks(t, "replayed cursor page", pageB.Items[index], wantRedactions)
	}
	wireTrustMarks(t, "replayed cursor page A", resA, wantRedactions)
	wireTrustMarks(t, "replayed cursor page B", resB, wantRedactions)
	rawA, err := json.Marshal(resA.Content)
	if err != nil {
		t.Fatal(err)
	}
	rawB, err := json.Marshal(resB.Content)
	if err != nil {
		t.Fatal(err)
	}
	assertNoCanary(t, "replayed cursor page A", string(rawA), []string{trustCanary})
	assertNoCanary(t, "replayed cursor page B", string(rawB), []string{trustCanary})
}
