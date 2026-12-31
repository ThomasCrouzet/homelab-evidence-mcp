package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// This file detects cursor forgery, expiry, binding confusion, page bound
// violations, and non-deterministic pagination order.

// checkPageOrderDetails asserts that the order fields of one cursor page
// describe the items of that page. It recomputes them with the same public
// function the server uses, so a wiring omission, a wrong origin, or a stale
// list after a trim fails here. It also asserts that every reference stays
// inside the page items, because the positions are page-local.
func checkPageOrderDetails(t *testing.T, page string, confidence string, pairs int, refs []evidence.UncertainOrderRef, truncated bool, items []evidence.Item) {
	t.Helper()
	wantConfidence, wantPairs, wantRefs, wantTruncated := evidence.OrderDetails(items)
	if confidence != wantConfidence || pairs != wantPairs || truncated != wantTruncated || !slices.Equal(refs, wantRefs) {
		t.Fatalf("%s order fields=%s/%d/%v/%v, want %s/%d/%v/%v for %d items",
			page, confidence, pairs, refs, truncated, wantConfidence, wantPairs, wantRefs, wantTruncated, len(items))
	}
	for _, ref := range refs {
		if ref.Earlier < 0 || ref.Earlier >= ref.Later || ref.Later >= len(items) {
			t.Fatalf("%s ref=%+v outside the page items of %d items", page, ref, len(items))
		}
	}
}

func TestCursorStore_RoundTrip(t *testing.T) {
	store := newCursorStore(nil)
	payload := cursorPayload{
		Tool:      "incident_context",
		Scope:     "service:media",
		ConfigRev: "abc123",
		StoreID:   "cur_1_x",
		Offset:    10,
		Page:      2,
	}
	cursor := store.sign(payload)
	if cursor == "" {
		t.Fatal("empty cursor")
	}
	got, err := store.verify(cursor)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if got.Tool != payload.Tool || got.Scope != payload.Scope ||
		got.StoreID != payload.StoreID || got.Offset != payload.Offset ||
		got.Page != payload.Page || got.ConfigRev != payload.ConfigRev {
		t.Fatalf("payload mismatch: %+v", got)
	}
}

func TestCursorStore_ForgedCursorFails(t *testing.T) {
	store := newCursorStore(nil)
	cursor := store.sign(cursorPayload{Tool: "incident_context", StoreID: "cur_1_x"})
	// Flip one character in the payload segment.
	for i := 0; i < len(cursor); i++ {
		if cursor[i] == '.' {
			replacement := byte('A')
			if cursor[0] == 'A' {
				replacement = 'B'
			}
			forged := string(replacement) + cursor[1:]
			if _, err := store.verify(forged); err == nil {
				t.Fatal("forged cursor accepted")
			}
			break
		}
	}
	// Garbage input.
	if _, err := store.verify("not-a-cursor"); err == nil {
		t.Fatal("garbage cursor accepted")
	}
	if _, err := store.verify(""); err == nil {
		t.Fatal("empty cursor accepted")
	}
	// Valid signature from a different store (different key).
	other := newCursorStore(nil)
	foreign := other.sign(cursorPayload{Tool: "incident_context", StoreID: "cur_1_x"})
	if _, err := store.verify(foreign); err == nil {
		t.Fatal("foreign-key cursor accepted")
	}
}

func TestCursorStore_ExpiredCursorFails(t *testing.T) {
	now := time.Date(2026, 7, 25, 2, 0, 0, 0, time.UTC)
	clock := now
	store := newCursorStore(func() time.Time { return clock })
	cursor := store.sign(cursorPayload{Tool: "incident_context", StoreID: "cur_1_x"})
	// Advance beyond the TTL.
	clock = now.Add(cursorTTL + time.Second)
	if _, err := store.verify(cursor); !errors.Is(err, errCursorExpired) {
		t.Fatalf("expired cursor error = %v, want %v", err, errCursorExpired)
	}
}

func TestCursorStore_EntryExpiryAndEviction(t *testing.T) {
	now := time.Date(2026, 7, 25, 2, 0, 0, 0, time.UTC)
	clock := now
	store := newCursorStore(func() time.Time { return clock })

	id := store.put(&pageEntry{items: []evidence.Item{{ID: "a"}}})
	if _, ok := store.get(id); !ok {
		t.Fatal("fresh entry missing")
	}
	// Advance beyond the TTL: the entry expires.
	clock = now.Add(cursorTTL + time.Second)
	if _, ok := store.get(id); ok {
		t.Fatal("expired entry returned")
	}

	// Fill the store beyond capacity: the oldest entry is evicted.
	clock = now
	for i := 0; i < cursorMaxEntries+8; i++ {
		store.put(&pageEntry{items: []evidence.Item{{ID: "x"}}})
	}
	store.mu.Lock()
	n := len(store.entries)
	store.mu.Unlock()
	if n > cursorMaxEntries {
		t.Fatalf("entries=%d, want <= %d", n, cursorMaxEntries)
	}
}

// TestCursorPagination_DeterministicOrderEqualTimestamps checks that items
// with equal observed_at paginate in the documented deterministic order:
// source, service, stable position, source id, id. The test pins the order of
// evidence.SortItems, then drains a cursor chain that serves one item per
// page, so the page sequence must reproduce that order.
func TestCursorPagination_DeterministicOrderEqualTimestamps(t *testing.T) {
	base := time.Date(2026, 7, 25, 2, 0, 0, 0, time.UTC)
	items := []evidence.Item{
		{ID: "z", Source: evidence.SourceLoki, ObservedAt: base, Order: 1},
		{ID: "a", Source: evidence.SourceGatus, ObservedAt: base, Order: 0},
		{ID: "m", Source: evidence.SourceGatus, ObservedAt: base, Order: 2},
		{ID: "b", Source: evidence.SourceDocker, ObservedAt: base, Order: 0},
	}
	evidence.SortItems(items)
	// Source kinds sort as strings: docker, gatus, loki. Within one source,
	// the stable Order field decides.
	wantOrder := []string{"b", "a", "m", "z"}
	for i, want := range wantOrder {
		if items[i].ID != want {
			t.Fatalf("position %d: got %s, want %s (full: %+v)", i, items[i].ID, want, items)
		}
	}

	// Store the sorted items like an original call stores its omitted items,
	// and drain the chain one item per page.
	app := newTestApp(t, false)
	app.Cfg.Limits.MaxEvidenceItems = 1
	entry := &pageEntry{
		binding: cursorPayload{Tool: "service_status", Scope: "service:media", ConfigRev: app.configRev},
		items:   items,
		meta:    &serviceStatusPageMeta{ServiceID: "media", Status: "ok"},
	}
	storeID := app.cursors.put(entry)
	if storeID == "" {
		t.Fatal("store refused the entry")
	}
	binding := entry.binding
	binding.StoreID = storeID
	binding.Offset = 0
	binding.Page = 1
	cursor := app.cursors.sign(binding)

	ctx := context.Background()
	var drained []string
	for page := 1; cursor != ""; page++ {
		if page > len(wantOrder)+1 {
			t.Fatal("drain did not terminate")
		}
		res, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if res.IsError {
			t.Fatalf("page %d error: %+v", page, res.Content)
		}
		pg := out.(ServiceStatusOut)
		if len(pg.Items) != 1 {
			t.Fatalf("page %d items=%d, want 1", page, len(pg.Items))
		}
		if pg.HasMore == nil {
			t.Fatalf("page %d states no has_more", page)
		}
		drained = append(drained, pg.Items[0].ID)
		cursor = pg.NextCursor
	}
	if !slices.Equal(drained, wantOrder) {
		t.Fatalf("drained order %v, want %v", drained, wantOrder)
	}
}

func TestCursorStore_PageBoundEnforced(t *testing.T) {
	app := newTestApp(t, false)
	entry := &pageEntry{
		binding: cursorPayload{Tool: "service_status", Scope: "service:media", ConfigRev: app.configRev},
		items:   make([]evidence.Item, 3),
		meta:    &serviceStatusPageMeta{ServiceID: "media"},
	}
	for i := range entry.items {
		entry.items[i].ID = fmt.Sprintf("id-%d", i)
	}
	id := app.cursors.put(entry)
	sign := func(page, offset int) string {
		binding := entry.binding
		binding.StoreID = id
		binding.Page = page
		binding.Offset = offset
		return app.cursors.sign(binding)
	}
	// A page within the retained item count passes the handler check.
	if _, err := app.validateCursor(sign(3, 0), "service_status", "service:media"); err != nil {
		t.Fatalf("page 3 of 3 items rejected: %v", err)
	}
	// A page beyond the retained item count fails with the page limit.
	if _, err := app.validateCursor(sign(4, 0), "service_status", "service:media"); !errors.Is(err, errCursorPageLimit) {
		t.Fatalf("page 4 of 3 items error = %v, want %v", err, errCursorPageLimit)
	}
	// A page below 1 is invalid.
	if _, err := app.validateCursor(sign(0, 0), "service_status", "service:media"); !errors.Is(err, errInvalidCursor) {
		t.Fatalf("page 0 error = %v, want %v", err, errInvalidCursor)
	}
	// An offset beyond the retained item count is invalid.
	if _, err := app.validateCursor(sign(1, 4), "service_status", "service:media"); !errors.Is(err, errInvalidCursor) {
		t.Fatalf("offset 4 of 3 items error = %v, want %v", err, errInvalidCursor)
	}
}

// TestCursorPagination_ServiceStatus covers the full pagination flow for
// service_status: page 1 omits items, the cursor retrieves them without an
// upstream request, and every page states has_more.
func TestCursorPagination_ServiceStatus(t *testing.T) {
	app := newTestApp(t, false)
	// Lower the item limit so the fixture truncates.
	app.Cfg.Limits.MaxEvidenceItems = 1
	ctx := context.Background()

	// Page 1: the fixture has gatus (2 results), docker (1), loki (2), hc (1).
	res, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media"})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("page 1 error: %+v", res.Content)
	}
	statusOut, ok := out.(ServiceStatusOut)
	if !ok {
		t.Fatalf("out type %T", out)
	}
	if statusOut.HasMore == nil || !*statusOut.HasMore {
		t.Fatal("page 1 has_more=false, want true (items were omitted)")
	}
	if statusOut.NextCursor == "" {
		t.Fatal("page 1 next_cursor is empty")
	}
	if statusOut.OmittedItems == 0 {
		t.Fatal("page 1 omitted_items=0, want > 0")
	}
	checkPageOrderDetails(t, "page 1", statusOut.OrderConfidence, statusOut.ApproximateOrderPairs,
		statusOut.UncertainOrderRefs, statusOut.UncertainOrderRefsTruncated, statusOut.Items)
	page1IDs := map[string]bool{}
	for _, item := range statusOut.Items {
		page1IDs[item.ID] = true
	}

	// Page 2: follow the cursor. No upstream request may occur.
	res2, out2, err := app.toolServiceStatus(ctx, nil, serviceIDIn{
		ServiceID: "media",
		Cursor:    statusOut.NextCursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.IsError {
		t.Fatalf("page 2 error: %+v", res2.Content)
	}
	statusOut2, ok := out2.(ServiceStatusOut)
	if !ok {
		t.Fatalf("out2 type %T", out2)
	}
	if len(statusOut2.Items) == 0 {
		t.Fatal("page 2 has no items")
	}
	for _, item := range statusOut2.Items {
		if page1IDs[item.ID] {
			t.Fatalf("page 2 repeats page 1 item %s", item.ID)
		}
		page1IDs[item.ID] = true
	}
	// Sources and coverage flags stay visible on page 2.
	if len(statusOut2.Sources) == 0 {
		t.Fatal("page 2 lost sources")
	}
	if statusOut2.ServiceID != "media" {
		t.Fatalf("page 2 service_id=%s", statusOut2.ServiceID)
	}
	checkPageOrderDetails(t, "page 2", statusOut2.OrderConfidence, statusOut2.ApproximateOrderPairs,
		statusOut2.UncertainOrderRefs, statusOut2.UncertainOrderRefsTruncated, statusOut2.Items)

	// Drain every remaining page. The union of the cursor pages must equal
	// the omitted_items of page 1, and the last page states has_more: false.
	cursor := statusOut2.NextCursor
	drained := len(statusOut2.Items)
	for page := 3; cursor != ""; page++ {
		if page > statusOut.OmittedItems+2 {
			t.Fatalf("drain did not terminate after %d pages", page)
		}
		resN, outN, err := app.toolServiceStatus(ctx, nil, serviceIDIn{
			ServiceID: "media",
			Cursor:    cursor,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resN.IsError {
			t.Fatalf("page %d error: %+v", page, resN.Content)
		}
		statusOutN := outN.(ServiceStatusOut)
		if statusOutN.HasMore == nil {
			t.Fatalf("page %d states no has_more", page)
		}
		checkPageOrderDetails(t, fmt.Sprintf("page %d", page), statusOutN.OrderConfidence, statusOutN.ApproximateOrderPairs,
			statusOutN.UncertainOrderRefs, statusOutN.UncertainOrderRefsTruncated, statusOutN.Items)
		for _, item := range statusOutN.Items {
			if page1IDs[item.ID] {
				t.Fatalf("page %d repeats item %s", page, item.ID)
			}
			page1IDs[item.ID] = true
		}
		drained += len(statusOutN.Items)
		if !*statusOutN.HasMore {
			if statusOutN.NextCursor != "" {
				t.Fatalf("page %d has_more=false but next_cursor set", page)
			}
			break
		}
		cursor = statusOutN.NextCursor
	}
	if drained != statusOut.OmittedItems {
		t.Fatalf("drained %d items, want omitted_items=%d", drained, statusOut.OmittedItems)
	}
}

// TestCursorPagination_ForgedAndExpiredFailWithoutUpstream checks that a
// forged, cross-tool, or expired cursor fails before any source read. The
// fixture counts the gatus GET requests, and service_status and
// incident_context always read gatus for the media service, so an unchanged
// counter proves that no upstream request happened.
func TestCursorPagination_ForgedAndExpiredFailWithoutUpstream(t *testing.T) {
	app, gets := newTestAppWithGets(t)
	ctx := context.Background()

	// A garbage cursor must fail with invalid_cursor and no upstream read.
	before := gets.Load()
	res, _, err := app.toolServiceStatus(ctx, nil, serviceIDIn{
		ServiceID: "media",
		Cursor:    "forged-garbage",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("forged cursor accepted")
	}
	raw, _ := json.Marshal(res.Content)
	if !strings.Contains(string(raw), reasonInvalidCursor) {
		t.Fatalf("reason missing: %s", raw)
	}
	if gets.Load() != before {
		t.Fatal("forged cursor caused an upstream read")
	}

	// A real cursor of another tool must fail with invalid_cursor and no
	// upstream read.
	app.Cfg.Limits.MaxEvidenceItems = 1
	_, outIncident, err := app.toolIncidentContext(ctx, nil, incidentIn{
		ServiceID: "media",
		Start:     "2026-07-25T02:00:00Z",
		End:       "2026-07-25T03:00:00Z",
		MaxItems:  1,
	})
	if err != nil {
		t.Fatal(err)
	}
	incOut := outIncident.(IncidentContextOut)
	if incOut.NextCursor == "" {
		t.Fatal("incident_context produced no cursor")
	}
	before = gets.Load()
	res3, _, err := app.toolServiceStatus(ctx, nil, serviceIDIn{
		ServiceID: "media",
		Cursor:    incOut.NextCursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res3.IsError {
		t.Fatal("cross-tool cursor accepted")
	}
	raw3, _ := json.Marshal(res3.Content)
	if !strings.Contains(string(raw3), reasonInvalidCursor) {
		t.Fatalf("reason missing: %s", raw3)
	}
	if gets.Load() != before {
		t.Fatal("cross-tool cursor caused an upstream read")
	}

	// A cursor whose page store entry expired must fail with cursor_expired
	// and no upstream read.
	expireStoreEntries(app)
	before = gets.Load()
	res4, _, err := app.toolIncidentContext(ctx, nil, incidentIn{
		ServiceID: "media",
		Cursor:    incOut.NextCursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res4.IsError {
		t.Fatal("expired cursor accepted")
	}
	raw4, _ := json.Marshal(res4.Content)
	if !strings.Contains(string(raw4), reasonCursorExpired) {
		t.Fatalf("reason missing: %s", raw4)
	}
	if gets.Load() != before {
		t.Fatal("expired cursor caused an upstream read")
	}
}

// TestCursorPagination_SearchLogs covers search_logs pagination with the
// byte budget forcing truncation of the retained log lines.
func TestCursorPagination_SearchLogs(t *testing.T) {
	app := newTestApp(t, false)
	// Force byte-budget truncation: the fixture returns two log lines and the
	// budget fits the source metadata and one line, not both.
	app.Cfg.Limits.MaxIncidentBytes = 5000
	ctx := context.Background()

	res, out, err := app.toolSearchLogs(ctx, nil, searchLogsIn{
		ServiceID: "media",
		Start:     "2026-07-25T02:00:00Z",
		End:       "2026-07-25T03:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("page 1 error: %+v", res.Content)
	}
	logsOut := out.(SearchLogsOut)
	if logsOut.HasMore == nil || !*logsOut.HasMore {
		t.Fatal("page 1 has_more=false, want true (byte budget omitted a line)")
	}
	if logsOut.NextCursor == "" {
		t.Fatal("page 1 next_cursor empty")
	}

	// Page 2 via cursor.
	res2, out2, err := app.toolSearchLogs(ctx, nil, searchLogsIn{
		ServiceID: "media",
		Cursor:    logsOut.NextCursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.IsError {
		t.Fatalf("page 2 error: %+v", res2.Content)
	}
	logsOut2 := out2.(SearchLogsOut)
	if len(logsOut2.Items) == 0 {
		t.Fatal("page 2 empty")
	}
	for _, item := range logsOut2.Items {
		for _, first := range logsOut.Items {
			if item.ID == first.ID {
				t.Fatalf("page 2 repeats item %s", item.ID)
			}
		}
	}
	// The window fields stay visible on page 2.
	if logsOut2.EffectiveStart != logsOut.EffectiveStart {
		t.Fatalf("page 2 start=%s, want %s", logsOut2.EffectiveStart, logsOut.EffectiveStart)
	}
	// The timestamp quality fields survive on the page.
	for _, item := range logsOut2.Items {
		if item.ObservedAtQuality == "" {
			t.Fatalf("page 2 item %s lost observed_at_quality", item.ID)
		}
	}
	// The coverage flags of the original call survive on the page.
	if logsOut2.ByteBudgetTruncated != logsOut.ByteBudgetTruncated {
		t.Fatalf("page 2 byte_budget_truncated=%v, want %v",
			logsOut2.ByteBudgetTruncated, logsOut.ByteBudgetTruncated)
	}
	// A single-source service keeps the first response shape: the outcome
	// stays in source, and no sources array appears on the page.
	if len(logsOut2.Sources) != 0 {
		t.Fatalf("page 2 carries %d sources for a single-source service", len(logsOut2.Sources))
	}
	if logsOut2.Source.Kind == "" {
		t.Fatal("page 2 lost the source outcome")
	}
}

// TestCursorPagination_FailedCrons covers failed_crons pagination. The
// fixture holds two failed checks, so the item limit omits one and the cursor
// must retrieve it.
func TestCursorPagination_FailedCrons(t *testing.T) {
	app := newTwoCheckCronApp(t, io.Discard)
	app.Cfg.Limits.MaxEvidenceItems = 1
	ctx := context.Background()

	res, out, err := app.toolFailedCrons(ctx, nil, failedCronsIn{
		ServiceID: "media",
		Duration:  "24h",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("page 1 error: %+v", res.Content)
	}
	cronsOut := out.(FailedCronsOut)
	if cronsOut.HasMore == nil || !*cronsOut.HasMore {
		t.Fatal("page 1 has_more=false, want true (one of two checks omitted)")
	}
	if cronsOut.NextCursor == "" {
		t.Fatal("page 1 next_cursor empty")
	}
	if cronsOut.OmittedItems != 1 {
		t.Fatalf("page 1 omitted_items=%d, want 1", cronsOut.OmittedItems)
	}
	page1IDs := map[string]bool{}
	for _, item := range cronsOut.Items {
		page1IDs[item.ID] = true
	}

	// Page 2 via cursor: the omitted check arrives, and the last page states
	// has_more: false with no next_cursor.
	res2, out2, err := app.toolFailedCrons(ctx, nil, failedCronsIn{
		ServiceID: "media",
		Cursor:    cronsOut.NextCursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.IsError {
		t.Fatalf("page 2 error: %+v", res2.Content)
	}
	cronsOut2 := out2.(FailedCronsOut)
	if len(cronsOut2.Items) != 1 {
		t.Fatalf("page 2 items=%d, want 1", len(cronsOut2.Items))
	}
	if page1IDs[cronsOut2.Items[0].ID] {
		t.Fatalf("page 2 repeats page 1 item %s", cronsOut2.Items[0].ID)
	}
	if cronsOut2.HasMore == nil || *cronsOut2.HasMore {
		t.Fatal("page 2 has_more=true, want false (last page)")
	}
	if cronsOut2.NextCursor != "" {
		t.Fatal("page 2 carries next_cursor on the last page")
	}
	if len(cronsOut2.Sources) == 0 {
		t.Fatal("page 2 lost sources")
	}
}

// TestCursorPagination_IncidentContext covers incident_context pagination.
func TestCursorPagination_IncidentContext(t *testing.T) {
	app := newTestApp(t, false)
	ctx := context.Background()

	res, out, err := app.toolIncidentContext(ctx, nil, incidentIn{
		ServiceID: "media",
		Start:     "2026-07-25T02:00:00Z",
		End:       "2026-07-25T03:00:00Z",
		MaxItems:  1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("page 1 error: %+v", res.Content)
	}
	incOut := out.(IncidentContextOut)
	if incOut.HasMore == nil || !*incOut.HasMore {
		t.Fatal("page 1 has_more=false, want true (max_items=1 with more items)")
	}
	if incOut.NextCursor == "" {
		t.Fatal("page 1 next_cursor empty")
	}

	// Page 2 via cursor: same tool, same scope.
	res2, out2, err := app.toolIncidentContext(ctx, nil, incidentIn{
		ServiceID: "media",
		Cursor:    incOut.NextCursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.IsError {
		t.Fatalf("page 2 error: %+v", res2.Content)
	}
	incOut2 := out2.(IncidentContextOut)
	if len(incOut2.Items) == 0 {
		t.Fatal("page 2 empty")
	}
	for _, item := range incOut2.Items {
		for _, first := range incOut.Items {
			if item.ID == first.ID {
				t.Fatalf("page 2 repeats item %s", item.ID)
			}
		}
	}
	// Sources stay visible.
	if len(incOut2.Sources) == 0 {
		t.Fatal("page 2 lost sources")
	}

	// The timestamp quality fields and the coverage flags of the original
	// call survive on every page.
	check := func(page int, o IncidentContextOut) {
		t.Helper()
		for _, item := range o.Items {
			if item.ObservedAtQuality == "" {
				t.Fatalf("page %d item %s lost observed_at_quality", page, item.ID)
			}
		}
		if o.SelectionTruncated != incOut.SelectionTruncated {
			t.Fatalf("page %d selection_truncated=%v, want %v",
				page, o.SelectionTruncated, incOut.SelectionTruncated)
		}
		if o.ByteBudgetTruncated != incOut.ByteBudgetTruncated {
			t.Fatalf("page %d byte_budget_truncated=%v, want %v",
				page, o.ByteBudgetTruncated, incOut.ByteBudgetTruncated)
		}
		checkPageOrderDetails(t, fmt.Sprintf("page %d", page), o.OrderConfidence, o.ApproximateOrderPairs,
			o.UncertainOrderRefs, o.UncertainOrderRefsTruncated, o.Items)
	}
	check(2, incOut2)
	cursor := incOut2.NextCursor
	for page := 3; cursor != ""; page++ {
		if page > incOut.OmittedItems+2 {
			t.Fatalf("drain did not terminate after %d pages", page)
		}
		resN, outN, err := app.toolIncidentContext(ctx, nil, incidentIn{
			ServiceID: "media",
			Cursor:    cursor,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resN.IsError {
			t.Fatalf("page %d error: %+v", page, resN.Content)
		}
		incOutN := outN.(IncidentContextOut)
		check(page, incOutN)
		cursor = incOutN.NextCursor
	}
}

// TestCursorPagination_ReplayStaysBounded checks that replaying a cursor
// returns the same page and cannot widen the query.
func TestCursorPagination_ReplayStaysBounded(t *testing.T) {
	app := newTestApp(t, false)
	app.Cfg.Limits.MaxEvidenceItems = 1
	ctx := context.Background()

	_, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media"})
	if err != nil {
		t.Fatal(err)
	}
	statusOut := out.(ServiceStatusOut)
	if statusOut.NextCursor == "" {
		t.Fatal("no cursor")
	}

	// Replay the same cursor twice: identical page both times.
	_, outA, err := app.toolServiceStatus(ctx, nil, serviceIDIn{
		ServiceID: "media", Cursor: statusOut.NextCursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, outB, err := app.toolServiceStatus(ctx, nil, serviceIDIn{
		ServiceID: "media", Cursor: statusOut.NextCursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	a := outA.(ServiceStatusOut)
	b := outB.(ServiceStatusOut)
	if len(a.Items) != len(b.Items) {
		t.Fatalf("replay changed item count: %d vs %d", len(a.Items), len(b.Items))
	}
	for i := range a.Items {
		if a.Items[i].ID != b.Items[i].ID {
			t.Fatalf("replay changed item %d: %s vs %s", i, a.Items[i].ID, b.Items[i].ID)
		}
	}
}

// TestCursorPagination_CursorCannotChangeScope checks that a cursor bound to
// one service cannot read another service.
func TestCursorPagination_CursorCannotChangeScope(t *testing.T) {
	app := newTestApp(t, false)
	app.Cfg.Limits.MaxEvidenceItems = 1
	ctx := context.Background()

	_, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media"})
	if err != nil {
		t.Fatal(err)
	}
	statusOut := out.(ServiceStatusOut)
	if statusOut.NextCursor == "" {
		t.Fatal("no cursor")
	}

	// Try the media cursor on a different service id.
	res, _, err := app.toolServiceStatus(ctx, nil, serviceIDIn{
		ServiceID: "other-service",
		Cursor:    statusOut.NextCursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("cross-scope cursor accepted")
	}
}

// TestCursorPagination_TextAndStructuredMatch checks that the text content
// and the structured content expose the same pagination facts.
func TestCursorPagination_TextAndStructuredMatch(t *testing.T) {
	app := newTestApp(t, false)
	app.Cfg.Limits.MaxEvidenceItems = 1
	ctx := context.Background()

	res, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media"})
	if err != nil {
		t.Fatal(err)
	}
	statusOut := out.(ServiceStatusOut)

	// The text content carries the same has_more and next_cursor.
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content type %T", res.Content[0])
	}
	var textFacts struct {
		HasMore    *bool  `json:"has_more"`
		NextCursor string `json:"next_cursor"`
	}
	if err := json.Unmarshal([]byte(text.Text), &textFacts); err != nil {
		t.Fatal(err)
	}
	if (textFacts.HasMore == nil) != (statusOut.HasMore == nil) ||
		(textFacts.HasMore != nil && statusOut.HasMore != nil && *textFacts.HasMore != *statusOut.HasMore) {
		t.Fatalf("text has_more=%v, structured=%v", textFacts.HasMore, statusOut.HasMore)
	}
	if textFacts.NextCursor != statusOut.NextCursor {
		t.Fatal("text next_cursor differs from structured")
	}
}

// TestCursorPagination_Cancellation checks that a canceled context fails a
// cursor call cleanly.
func TestCursorPagination_Cancellation(t *testing.T) {
	app := newTestApp(t, false)
	app.Cfg.Limits.MaxEvidenceItems = 1

	_, out, err := app.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "media"})
	if err != nil {
		t.Fatal(err)
	}
	statusOut := out.(ServiceStatusOut)
	if statusOut.NextCursor == "" {
		t.Fatal("no cursor")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, _, err := app.toolServiceStatus(ctx, nil, serviceIDIn{
		ServiceID: "media", Cursor: statusOut.NextCursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("canceled cursor call succeeded")
	}

	// The page handler itself refuses a canceled context, not only the call
	// gate in front of it.
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	res2, _, err := app.serveServiceStatusCursorPage(cctx, "media", statusOut.NextCursor, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !res2.IsError {
		t.Fatal("canceled page call succeeded")
	}
	text, ok := res2.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content type %T", res2.Content[0])
	}
	var failure struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(text.Text), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Reason != "canceled" {
		t.Fatalf("reason=%q, want canceled", failure.Reason)
	}
}

// signStoreCursor stores the entry and signs the cursor of one of its pages.
// The binding takes the configuration revision of the app, so the cursor
// passes the configuration binding check.
func signStoreCursor(t *testing.T, app *App, entry *pageEntry, page, offset int) string {
	t.Helper()
	entry.binding.ConfigRev = app.configRev
	id := app.cursors.put(entry)
	binding := entry.binding
	binding.StoreID = id
	binding.Page = page
	binding.Offset = offset
	cursor := app.cursors.sign(binding)
	if cursor == "" {
		t.Fatal("empty cursor")
	}
	return cursor
}

// expireStoreEntries moves the expiry of every stored entry into the past.
func expireStoreEntries(app *App) {
	app.cursors.mu.Lock()
	defer app.cursors.mu.Unlock()
	for _, entry := range app.cursors.entries {
		entry.expiresAt = time.Now().Add(-time.Hour)
	}
}

// newTestAppWithGets builds a test app and keeps the gatus GET counter of the
// fixture, so a test can prove that a call read no upstream source.
func newTestAppWithGets(t *testing.T) (*App, *atomic.Int64) {
	t.Helper()
	g, d, l, h, gets := fixtureServers(t, false)
	p := writeConfig(t, g, d, l, h)
	cfg, err := config.LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	return app, gets
}

// newTestAppWithAudit builds a test app whose audit log writes to auditOut.
func newTestAppWithAudit(t *testing.T, auditOut io.Writer) *App {
	t.Helper()
	g, d, l, h, _ := fixtureServers(t, false)
	p := writeConfig(t, g, d, l, h)
	cfg, err := config.LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(auditOut))
	if err != nil {
		t.Fatal(err)
	}
	return app
}

// newTwoCheckCronApp builds an app whose healthchecks fixture holds two down
// checks, so failed_crons omits one check under an item limit of 1. The other
// sources answer empty readings; failed_crons of the media service reads the
// healthchecks binding only.
func newTwoCheckCronApp(t *testing.T, auditOut io.Writer) *App {
	t.Helper()
	t0 := time.Date(2026, 7, 25, 2, 12, 0, 0, time.UTC)
	gs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{})
	}))
	t.Cleanup(gs.Close)
	ds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{})
	}))
	t.Cleanup(ds.Close)
	ls := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"result": []map[string]any{}}})
	}))
	t.Cleanup(ls.Close)
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"checks": []map[string]any{
				{"name": "cron-a", "slug": "cron-a", "tags": "media", "status": "down", "grace": 300,
					"last_ping": t0.Add(3 * time.Minute).Format(time.RFC3339), "ping_url": "https://hc.example/ping/AAAA"},
				{"name": "cron-b", "slug": "cron-b", "tags": "media", "status": "down", "grace": 300,
					"last_ping": t0.Add(4 * time.Minute).Format(time.RFC3339), "ping_url": "https://hc.example/ping/BBBB"},
			},
		})
	}))
	t.Cleanup(hs.Close)
	p := writeConfig(t, gs.URL, ds.URL, ls.URL, hs.URL)
	cfg, err := config.LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(auditOut))
	if err != nil {
		t.Fatal(err)
	}
	return app
}

// newDelayedGatusApp builds an app whose gatus source answers slowly, so the
// loki collector always appends its items first. The collect order then
// differs from the deterministic evidence order, which makes an unsorted page
// store visible. The gatus endpoint holds two results inside the test window.
func newDelayedGatusApp(t *testing.T) *App {
	t.Helper()
	t0 := time.Date(2026, 7, 25, 2, 12, 0, 0, time.UTC)
	gs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The delay forces the completion order of the collectors. It is a
		// fixture property, not a retry.
		time.Sleep(250 * time.Millisecond)
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"name": "app", "group": "media", "key": "media_app",
			"results": []map[string]any{
				{"success": false, "status": 503, "timestamp": t0.Add(-time.Hour).Format(time.RFC3339)},
				{"success": false, "status": 503, "timestamp": t0.Add(2 * time.Minute).Format(time.RFC3339)},
			},
		}})
	}))
	t.Cleanup(gs.Close)
	ds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{})
	}))
	t.Cleanup(ds.Close)
	ls := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": map[string]any{
				"result": []map[string]any{{
					"stream": map[string]string{"container": "media"},
					"values": [][]string{
						// The first line shares its timestamp with the first
						// gatus result, so the pages exercise the equal-time
						// tie-break between sources.
						{nano(t0.Add(-time.Hour)), "line one"},
						{nano(t0.Add(time.Minute)), "line two"},
					},
				}},
			},
		})
	}))
	t.Cleanup(ls.Close)
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"checks": []map[string]any{}})
	}))
	t.Cleanup(hs.Close)
	p := writeConfig(t, gs.URL, ds.URL, ls.URL, hs.URL)
	cfg, err := config.LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	return app
}

// TestCursorPagination_PageBoundFitsRetainedItems checks that the page bound
// derives from the stored entry: 60 retained items under an item limit of 1
// need 60 pages, and every item must stay reachable. A fixed page count would
// strand the tail.
func TestCursorPagination_PageBoundFitsRetainedItems(t *testing.T) {
	app := newTestApp(t, false)
	app.Cfg.Limits.MaxEvidenceItems = 1
	ctx := context.Background()
	base := time.Date(2026, 7, 25, 2, 0, 0, 0, time.UTC)
	items := make([]evidence.Item, 60)
	for i := range items {
		items[i] = evidence.Item{
			ID:          fmt.Sprintf("item-%02d", i),
			Source:      evidence.SourceGatus,
			Kind:        evidence.KindEndpointCheck,
			ObservedAt:  base.Add(time.Duration(i) * time.Minute),
			RetrievedAt: base,
			Summary:     "item",
			Severity:    evidence.SeverityWarning,
		}
	}
	entry := &pageEntry{
		binding: cursorPayload{Tool: "service_status", Scope: "service:media"},
		items:   items,
		sources: []evidence.SourceOutcome{{
			SourceName: "gatus", Kind: evidence.SourceGatus, Status: "ok",
			ItemCount: len(items), Complete: true,
		}},
		meta: &serviceStatusPageMeta{ServiceID: "media", DisplayName: "Media", Complete: true, SourceComplete: true},
	}
	cursor := signStoreCursor(t, app, entry, 1, 0)
	var got []string
	for page := 1; ; page++ {
		if page > len(items)+1 {
			t.Fatalf("drain did not terminate after %d pages", page)
		}
		res, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if res.IsError {
			t.Fatalf("page %d error: %+v", page, res.Content)
		}
		o := out.(ServiceStatusOut)
		for _, item := range o.Items {
			got = append(got, item.ID)
		}
		if o.HasMore == nil || !*o.HasMore {
			if o.NextCursor != "" {
				t.Fatalf("page %d has_more=false but next_cursor set", page)
			}
			break
		}
		cursor = o.NextCursor
	}
	if len(got) != len(items) {
		t.Fatalf("drained %d items, want %d", len(got), len(items))
	}
	for i, id := range got {
		if id != items[i].ID {
			t.Fatalf("position %d: got %s, want %s", i, id, items[i].ID)
		}
	}
}

// TestCursorPagination_SearchLogsPageDoesNotMutateStore checks that a
// search_logs cursor page never writes into the stored page entry. The stored
// source outcomes carry a sentinel count, and concurrent replays of one cursor
// must return the same page without a data race.
func TestCursorPagination_SearchLogsPageDoesNotMutateStore(t *testing.T) {
	app := newTestApp(t, false)
	ctx := context.Background()
	base := time.Date(2026, 7, 25, 2, 0, 0, 0, time.UTC)
	kinds := []evidence.SourceKind{evidence.SourceLoki, evidence.SourceKind("opensearch")}
	items := make([]evidence.Item, 4)
	for i := range items {
		items[i] = evidence.Item{
			ID:          fmt.Sprintf("log-%d", i),
			Source:      kinds[i%2],
			Kind:        evidence.KindLogLine,
			ObservedAt:  base.Add(time.Duration(i) * time.Minute),
			RetrievedAt: base,
			Summary:     "line",
		}
	}
	entry := &pageEntry{
		binding: cursorPayload{Tool: "search_logs", Scope: "service:media"},
		items:   items,
		sources: []evidence.SourceOutcome{
			{SourceName: "loki", Kind: evidence.SourceLoki, Status: "ok", ItemCount: 99, Complete: true},
			{SourceName: "opensearch", Kind: evidence.SourceKind("opensearch"), Status: "ok", ItemCount: 99, Complete: true},
		},
		meta: &searchLogsPageMeta{ServiceID: "media", Complete: true, SourceComplete: true},
	}
	cursor := signStoreCursor(t, app, entry, 1, 0)
	checkStore := func() {
		t.Helper()
		app.cursors.mu.Lock()
		defer app.cursors.mu.Unlock()
		for i, source := range entry.sources {
			if source.ItemCount != 99 {
				t.Errorf("stored source %d mutated: item_count=%d, want 99", i, source.ItemCount)
			}
		}
	}

	// A single serve must not mutate the stored entry.
	res, out, err := app.toolSearchLogs(ctx, nil, searchLogsIn{ServiceID: "media", Cursor: cursor})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("page error: %+v", res.Content)
	}
	first := out.(SearchLogsOut)
	checkStore()

	// Concurrent replays of the same cursor return the same page.
	const replays = 4
	outs := make([]SearchLogsOut, replays)
	errs := make([]error, replays)
	var wg sync.WaitGroup
	for i := 0; i < replays; i++ {
		wg.Go(func() {
			res, o, err := app.toolSearchLogs(ctx, nil, searchLogsIn{ServiceID: "media", Cursor: cursor})
			if err != nil {
				errs[i] = err
				return
			}
			if res.IsError {
				errs[i] = fmt.Errorf("replay error: %+v", res.Content)
				return
			}
			outs[i] = o.(SearchLogsOut)
		})
	}
	wg.Wait()
	for i := 0; i < replays; i++ {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if len(outs[i].Items) != len(first.Items) {
			t.Fatalf("replay %d returned %d items, want %d", i, len(outs[i].Items), len(first.Items))
		}
		for j := range first.Items {
			if outs[i].Items[j].ID != first.Items[j].ID {
				t.Fatalf("replay %d item %d = %s, want %s", i, j, outs[i].Items[j].ID, first.Items[j].ID)
			}
		}
	}
	checkStore()
}

// TestCursorPagination_IncidentContextDeterministicOrder checks that the
// omitted items of incident_context paginate in the deterministic evidence
// order, not in the completion order of the collectors. The fixture delays
// the gatus source, so the collect order puts the gatus items last, and one
// gatus result shares its timestamp with a loki line, so the pages also
// exercise the equal-time tie-break between sources.
func TestCursorPagination_IncidentContextDeterministicOrder(t *testing.T) {
	app := newDelayedGatusApp(t)
	ctx := context.Background()

	_, out, err := app.toolIncidentContext(ctx, nil, incidentIn{
		ServiceID: "media",
		Start:     "2026-07-25T01:00:00Z",
		End:       "2026-07-25T03:00:00Z",
		MaxItems:  2,
	})
	if err != nil {
		t.Fatal(err)
	}
	incOut := out.(IncidentContextOut)
	if incOut.NextCursor == "" {
		t.Fatal("no cursor")
	}
	if incOut.OmittedItems != 2 {
		t.Fatalf("omitted_items=%d, want 2", incOut.OmittedItems)
	}
	var seq []evidence.Item
	cursor := incOut.NextCursor
	for page := 2; cursor != ""; page++ {
		if page > incOut.OmittedItems+2 {
			t.Fatalf("drain did not terminate after %d pages", page)
		}
		res, o, err := app.toolIncidentContext(ctx, nil, incidentIn{ServiceID: "media", Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if res.IsError {
			t.Fatalf("page %d error: %+v", page, res.Content)
		}
		pg := o.(IncidentContextOut)
		seq = append(seq, pg.Items...)
		cursor = pg.NextCursor
	}
	if len(seq) != 2 {
		t.Fatalf("drained %d items, want 2", len(seq))
	}
	// The omitted items span two sources, so the order check is not vacuous.
	seen := map[evidence.SourceKind]bool{}
	for _, item := range seq {
		seen[item.Source] = true
	}
	if len(seen) < 2 {
		t.Fatal("omitted items come from one source; the order check is vacuous")
	}
	// The two omitted items share one timestamp, so the sequence proves the
	// equal-time tie-break between sources.
	if !seq[0].ObservedAt.Equal(seq[1].ObservedAt) {
		t.Fatalf("omitted items hold different timestamps: %s vs %s",
			seq[0].ObservedAt.Format(time.RFC3339), seq[1].ObservedAt.Format(time.RFC3339))
	}
	// The page sequence equals the deterministic evidence order of the same
	// items.
	sorted := slices.Clone(seq)
	evidence.SortItems(sorted)
	for i := range seq {
		if seq[i].ID != sorted[i].ID {
			t.Fatalf("page order at %d: got %s (%s %s), want %s (%s %s)",
				i, seq[i].ID, seq[i].Source, seq[i].ObservedAt.Format(time.RFC3339),
				sorted[i].ID, sorted[i].Source, sorted[i].ObservedAt.Format(time.RFC3339))
		}
	}
}

// TestCursorPagination_AuditStatusOnPages checks that a cursor page records
// the audit status of the original call, not an unconditional ok. Both
// fixtures make the original call partial: the gatus window read cannot prove
// full retention, and a healthchecks check without a unique key is
// identity_unverified.
func TestCursorPagination_AuditStatusOnPages(t *testing.T) {
	ctx := context.Background()
	statuses := func(t *testing.T, buf *bytes.Buffer, tool string) (first, page string) {
		t.Helper()
		for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			if line == "" {
				continue
			}
			var event audit.Event
			if err := json.Unmarshal([]byte(line), &event); err != nil {
				t.Fatalf("audit line: %v", err)
			}
			if event.Tool != tool || event.Status == "error" {
				continue
			}
			if strings.Contains(event.Detail, "cursor_page") {
				page = event.Status
			} else {
				first = event.Status
			}
		}
		return first, page
	}

	// incident_context.
	var bufIncident bytes.Buffer
	app := newTestAppWithAudit(t, &bufIncident)
	_, out, err := app.toolIncidentContext(ctx, nil, incidentIn{
		ServiceID: "media",
		Start:     "2026-07-25T02:00:00Z",
		End:       "2026-07-25T03:00:00Z",
		MaxItems:  1,
	})
	if err != nil {
		t.Fatal(err)
	}
	incOut := out.(IncidentContextOut)
	if incOut.NextCursor == "" {
		t.Fatal("incident_context produced no cursor")
	}
	if _, _, err := app.toolIncidentContext(ctx, nil, incidentIn{ServiceID: "media", Cursor: incOut.NextCursor}); err != nil {
		t.Fatal(err)
	}
	first, page := statuses(t, &bufIncident, "incident_context")
	if first != "partial" {
		t.Fatalf("incident_context first call status=%q, want partial", first)
	}
	if page != first {
		t.Fatalf("incident_context page status=%q, want %q", page, first)
	}

	// failed_crons.
	var bufCrons bytes.Buffer
	app2 := newTwoCheckCronApp(t, &bufCrons)
	app2.Cfg.Limits.MaxEvidenceItems = 1
	_, out2, err := app2.toolFailedCrons(ctx, nil, failedCronsIn{ServiceID: "media", Duration: "24h"})
	if err != nil {
		t.Fatal(err)
	}
	cronsOut := out2.(FailedCronsOut)
	if cronsOut.NextCursor == "" {
		t.Fatal("failed_crons produced no cursor")
	}
	if _, _, err := app2.toolFailedCrons(ctx, nil, failedCronsIn{ServiceID: "media", Cursor: cronsOut.NextCursor}); err != nil {
		t.Fatal(err)
	}
	first, page = statuses(t, &bufCrons, "failed_crons")
	if first != "partial" {
		t.Fatalf("failed_crons first call status=%q, want partial", first)
	}
	if page != first {
		t.Fatalf("failed_crons page status=%q, want %q", page, first)
	}
}

// onlyStoreEntry returns the single entry of the page store.
func onlyStoreEntry(t *testing.T, app *App) *pageEntry {
	t.Helper()
	app.cursors.mu.Lock()
	defer app.cursors.mu.Unlock()
	if len(app.cursors.entries) != 1 {
		t.Fatalf("store entries=%d, want 1", len(app.cursors.entries))
	}
	for _, entry := range app.cursors.entries {
		return entry
	}
	return nil
}

// TestCursorPagination_SearchLogsPageSizeFollowsLimit checks that a
// search_logs page holds at most the line limit of the original call. The
// cursor binds that limit, so a page must not serve more lines than the
// client asked for.
func TestCursorPagination_SearchLogsPageSizeFollowsLimit(t *testing.T) {
	ctx := context.Background()

	// The stored metadata carries the effective limit of the original call.
	app := newTestApp(t, false)
	app.Cfg.Limits.MaxIncidentBytes = 5000
	_, out, err := app.toolSearchLogs(ctx, nil, searchLogsIn{
		ServiceID: "media",
		Start:     "2026-07-25T02:00:00Z",
		End:       "2026-07-25T03:00:00Z",
		Limit:     2,
	})
	if err != nil {
		t.Fatal(err)
	}
	logsOut := out.(SearchLogsOut)
	if logsOut.NextCursor == "" {
		t.Fatal("no cursor")
	}
	meta, ok := onlyStoreEntry(t, app).meta.(*searchLogsPageMeta)
	if !ok {
		t.Fatal("stored meta is not searchLogsPageMeta")
	}
	if meta.Limit != 2 {
		t.Fatalf("stored limit=%d, want 2", meta.Limit)
	}

	// A page holds at most the stored limit, however many items remain.
	app2 := newTestApp(t, false)
	base := time.Date(2026, 7, 25, 2, 0, 0, 0, time.UTC)
	items := make([]evidence.Item, 5)
	for i := range items {
		items[i] = evidence.Item{
			ID:          fmt.Sprintf("log-%d", i),
			Source:      evidence.SourceLoki,
			Kind:        evidence.KindLogLine,
			ObservedAt:  base.Add(time.Duration(i) * time.Minute),
			RetrievedAt: base,
			Summary:     "line",
		}
	}
	entry := &pageEntry{
		binding: cursorPayload{Tool: "search_logs", Scope: "service:media"},
		items:   items,
		sources: []evidence.SourceOutcome{{
			SourceName: "loki", Kind: evidence.SourceLoki, Status: "ok",
			ItemCount: len(items), Complete: true,
		}},
		meta: &searchLogsPageMeta{ServiceID: "media", Complete: true, SourceComplete: true, Limit: 2},
	}
	cursor := signStoreCursor(t, app2, entry, 1, 0)
	drained := 0
	for page := 1; ; page++ {
		if page > 4 {
			t.Fatalf("drain did not terminate after %d pages", page)
		}
		res, o, err := app2.toolSearchLogs(ctx, nil, searchLogsIn{ServiceID: "media", Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if res.IsError {
			t.Fatalf("page %d error: %+v", page, res.Content)
		}
		pg := o.(SearchLogsOut)
		if len(pg.Items) > 2 {
			t.Fatalf("page %d holds %d items, want at most the limit 2", page, len(pg.Items))
		}
		drained += len(pg.Items)
		if pg.HasMore == nil || !*pg.HasMore {
			break
		}
		cursor = pg.NextCursor
	}
	if drained != len(items) {
		t.Fatalf("drained %d items, want %d", drained, len(items))
	}
}

// writeScopedConfig gives the fixture configuration plus one host that holds
// the media service, so the server registers the scoped incident_context
// handler.
func writeScopedConfig(t *testing.T, gatusURL, dockerURL, lokiURL, hcURL string) string {
	t.Helper()
	p := writeConfig(t, gatusURL, dockerURL, lokiURL, hcURL)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	// Disable the source response cache, so the GET counter of the fixture
	// detects every upstream read.
	raw = bytes.Replace(raw, []byte("limits:\n"), []byte("limits:\n  source_cache_ttl: 0s\n"), 1)
	raw = append(raw, []byte("\nhosts:\n  - id: host-main\n    display_name: Main host\n    members: [media]\n")...)
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// newScopedTestAppWithGets builds a test app whose configuration declares a
// host, and keeps the gatus GET counter of the fixture, so a test can prove
// that a call read no upstream source.
func newScopedTestAppWithGets(t *testing.T) (*App, *atomic.Int64) {
	t.Helper()
	g, d, l, h, gets := fixtureServers(t, false)
	p := writeScopedConfig(t, g, d, l, h)
	cfg, err := config.LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	return app, gets
}

// TestCursorPagination_ScopedServiceCursor checks that a configuration with a
// host keeps cursor pagination for a service call of incident_context. The
// scoped handler must pass the cursor through, serve the page from the page
// store without an upstream read, and refuse a forged cursor. A host call
// refuses the cursor argument before any upstream read, because a host scope
// does not paginate.
func TestCursorPagination_ScopedServiceCursor(t *testing.T) {
	app, gets := newScopedTestAppWithGets(t)
	if !app.Registry.HasScopes() {
		t.Fatal("fixture configuration declares no host")
	}
	app.Cfg.Limits.MaxEvidenceItems = 1
	ctx := context.Background()

	// Page 1 of a service call goes through the scoped handler.
	res, out, err := app.toolScopedIncidentContext(ctx, nil, scopedIncidentIn{
		ServiceID: "media",
		Start:     "2026-07-25T02:00:00Z",
		End:       "2026-07-25T03:00:00Z",
		MaxItems:  1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("page 1 error: %+v", res.Content)
	}
	incOut, ok := out.(IncidentContextOut)
	if !ok {
		t.Fatalf("out type %T", out)
	}
	if incOut.NextCursor == "" {
		t.Fatal("page 1 produced no cursor")
	}

	// Page 2 follows the cursor through the scoped handler. It is served
	// from the page store and reads no upstream source.
	before := gets.Load()
	res2, out2, err := app.toolScopedIncidentContext(ctx, nil, scopedIncidentIn{
		ServiceID: "media",
		Cursor:    incOut.NextCursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.IsError {
		t.Fatalf("page 2 error: %+v", res2.Content)
	}
	if gets.Load() != before {
		t.Fatal("page 2 caused an upstream read")
	}
	page2, ok := out2.(IncidentContextOut)
	if !ok {
		t.Fatalf("out2 type %T", out2)
	}
	if len(page2.Items) == 0 {
		t.Fatal("page 2 has no items")
	}

	// A forged cursor fails with invalid_cursor and no upstream read.
	before = gets.Load()
	res3, _, err := app.toolScopedIncidentContext(ctx, nil, scopedIncidentIn{
		ServiceID: "media",
		Cursor:    "forged-garbage",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res3.IsError {
		t.Fatal("forged cursor accepted")
	}
	raw3, _ := json.Marshal(res3.Content)
	if !strings.Contains(string(raw3), reasonInvalidCursor) {
		t.Fatalf("reason missing: %s", raw3)
	}
	if gets.Load() != before {
		t.Fatal("forged cursor caused an upstream read")
	}

	// A host call refuses the cursor argument with invalid_arguments and no
	// upstream read.
	before = gets.Load()
	res4, _, err := app.toolScopedIncidentContext(ctx, nil, scopedIncidentIn{
		HostID: "host-main",
		Cursor: incOut.NextCursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res4.IsError {
		t.Fatal("host call accepted a cursor")
	}
	raw4, _ := json.Marshal(res4.Content)
	if !strings.Contains(string(raw4), "invalid_arguments") {
		t.Fatalf("reason missing: %s", raw4)
	}
	if gets.Load() != before {
		t.Fatal("host cursor call caused an upstream read")
	}
}

// pageFacts holds the pagination facts of one response for the byte budget
// test.
type pageFacts struct {
	wire                int
	byteSize            int
	byteBudget          int
	byteBudgetTruncated bool
	hasMore             bool
	nextCursor          string
}

// toolErrorReason extracts the reason of a tool error result.
func toolErrorReason(res *mcp.CallToolResult) string {
	for _, content := range res.Content {
		text, ok := content.(*mcp.TextContent)
		if !ok {
			continue
		}
		var payload map[string]string
		if json.Unmarshal([]byte(text.Text), &payload) == nil {
			return payload["reason"]
		}
	}
	return ""
}

// drainPages follows the cursor chain of one tool and checks the byte budget
// invariants on every successful page: the measured wire size must not exceed
// the byte budget, byte_size must equal the measured wire size, and every page
// keeps the byte budget flag of the first response. A page trim defers items
// to a later page, so it must not raise the flag. A page that cannot hold one
// more item fails with response_budget_exceeded, which docs/tools.md states as
// the limit of pagination; any other error reason fails the test.
func drainPages(t *testing.T, tool string, budget int, call func(cursor string) (pageFacts, string, error)) {
	t.Helper()
	facts, reason, err := call("")
	if err != nil {
		t.Fatal(err)
	}
	if reason != "" {
		if reason != "response_budget_exceeded" {
			t.Errorf("budget=%d %s page 1: unexpected error reason %q", budget, tool, reason)
		}
		return
	}
	firstFlag := facts.byteBudgetTruncated
	for page := 1; ; page++ {
		if page > 64 {
			t.Fatalf("budget=%d %s: drain did not terminate", budget, tool)
		}
		if facts.wire > facts.byteBudget {
			t.Errorf("budget=%d %s page %d: wire size %d exceeds byte budget %d",
				budget, tool, page, facts.wire, facts.byteBudget)
		}
		if facts.byteSize != facts.wire {
			t.Errorf("budget=%d %s page %d: byte_size=%d but the wire size is %d",
				budget, tool, page, facts.byteSize, facts.wire)
		}
		if facts.byteBudgetTruncated != firstFlag {
			t.Errorf("budget=%d %s page %d: byte_budget_truncated=%v, want the first response value %v",
				budget, tool, page, facts.byteBudgetTruncated, firstFlag)
		}
		if !facts.hasMore {
			return
		}
		facts, reason, err = call(facts.nextCursor)
		if err != nil {
			t.Fatal(err)
		}
		if reason != "" {
			if reason != "response_budget_exceeded" {
				t.Errorf("budget=%d %s page %d: unexpected error reason %q", budget, tool, page+1, reason)
			}
			return
		}
	}
}

// TestCursorPagination_PageByteBudgetHolds drains every page of the four
// paginated tools at byte budgets close to the item size. No successful page
// may exceed its byte budget or report a stale byte_size.
func TestCursorPagination_PageByteBudgetHolds(t *testing.T) {
	ctx := context.Background()
	for budget := 6000; budget <= 24000; budget += 750 {
		app := newTestApp(t, false)
		app.Cfg.Limits.MaxEvidenceItems = 1
		app.Cfg.Limits.MaxIncidentBytes = budget

		drainPages(t, "service_status", budget, func(cursor string) (pageFacts, string, error) {
			res, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: cursor})
			if err != nil {
				return pageFacts{}, "", err
			}
			if res.IsError {
				return pageFacts{}, toolErrorReason(res), nil
			}
			o := out.(ServiceStatusOut)
			return pageFacts{
				wire:                wireSize(o),
				byteSize:            o.ByteSize,
				byteBudget:          o.ByteBudget,
				byteBudgetTruncated: o.ByteBudgetTruncated,
				hasMore:             o.HasMore != nil && *o.HasMore,
				nextCursor:          o.NextCursor,
			}, "", nil
		})

		drainPages(t, "search_logs", budget, func(cursor string) (pageFacts, string, error) {
			res, out, err := app.toolSearchLogs(ctx, nil, searchLogsIn{
				ServiceID: "media",
				Start:     "2026-07-25T02:00:00Z",
				End:       "2026-07-25T03:00:00Z",
				Limit:     1,
				Cursor:    cursor,
			})
			if err != nil {
				return pageFacts{}, "", err
			}
			if res.IsError {
				return pageFacts{}, toolErrorReason(res), nil
			}
			o := out.(SearchLogsOut)
			return pageFacts{
				wire:                wireSize(o),
				byteSize:            o.ByteSize,
				byteBudget:          o.ByteBudget,
				byteBudgetTruncated: o.ByteBudgetTruncated,
				hasMore:             o.HasMore != nil && *o.HasMore,
				nextCursor:          o.NextCursor,
			}, "", nil
		})

		drainPages(t, "incident_context", budget, func(cursor string) (pageFacts, string, error) {
			res, out, err := app.toolIncidentContext(ctx, nil, incidentIn{
				ServiceID: "media",
				Start:     "2026-07-25T02:00:00Z",
				End:       "2026-07-25T03:00:00Z",
				MaxItems:  1,
				Cursor:    cursor,
			})
			if err != nil {
				return pageFacts{}, "", err
			}
			if res.IsError {
				return pageFacts{}, toolErrorReason(res), nil
			}
			o := out.(IncidentContextOut)
			return pageFacts{
				wire:                wireSize(o),
				byteSize:            o.ByteSize,
				byteBudget:          o.ByteBudget,
				byteBudgetTruncated: o.ByteBudgetTruncated,
				hasMore:             o.HasMore != nil && *o.HasMore,
				nextCursor:          o.NextCursor,
			}, "", nil
		})

		// A stored search_logs entry with several lines drains middle pages
		// that carry a next_cursor. A single-source service omits lines only
		// through the byte budget, so the fixture flow rarely produces them.
		{
			base := time.Date(2026, 7, 25, 2, 0, 0, 0, time.UTC)
			items := make([]evidence.Item, 6)
			for i := range items {
				items[i] = evidence.Item{
					ID:          fmt.Sprintf("log-%d", i),
					Source:      evidence.SourceLoki,
					Kind:        evidence.KindLogLine,
					ObservedAt:  base.Add(time.Duration(i) * time.Minute),
					RetrievedAt: base,
					Summary:     "line",
				}
			}
			entry := &pageEntry{
				binding: cursorPayload{Tool: "search_logs", Scope: "service:media"},
				items:   items,
				sources: []evidence.SourceOutcome{{
					SourceName: "loki", Kind: evidence.SourceLoki, Status: "ok",
					ItemCount: len(items), Complete: true,
				}},
				meta: &searchLogsPageMeta{ServiceID: "media", Complete: true, SourceComplete: true, Limit: 2},
			}
			storeCursor := signStoreCursor(t, app, entry, 1, 0)
			drainPages(t, "search_logs_store", budget, func(cursor string) (pageFacts, string, error) {
				use := cursor
				if use == "" {
					use = storeCursor
				}
				res, out, err := app.toolSearchLogs(ctx, nil, searchLogsIn{ServiceID: "media", Cursor: use})
				if err != nil {
					return pageFacts{}, "", err
				}
				if res.IsError {
					return pageFacts{}, toolErrorReason(res), nil
				}
				o := out.(SearchLogsOut)
				return pageFacts{
					wire:                wireSize(o),
					byteSize:            o.ByteSize,
					byteBudget:          o.ByteBudget,
					byteBudgetTruncated: o.ByteBudgetTruncated,
					hasMore:             o.HasMore != nil && *o.HasMore,
					nextCursor:          o.NextCursor,
				}, "", nil
			})
		}

		// failed_crons needs two failed checks so that the item limit omits
		// one, so it uses its own fixture app.
		cronApp := newTwoCheckCronApp(t, io.Discard)
		cronApp.Cfg.Limits.MaxEvidenceItems = 1
		cronApp.Cfg.Limits.MaxIncidentBytes = budget
		drainPages(t, "failed_crons", budget, func(cursor string) (pageFacts, string, error) {
			res, out, err := cronApp.toolFailedCrons(ctx, nil, failedCronsIn{ServiceID: "media", Duration: "24h", Cursor: cursor})
			if err != nil {
				return pageFacts{}, "", err
			}
			if res.IsError {
				return pageFacts{}, toolErrorReason(res), nil
			}
			o := out.(FailedCronsOut)
			return pageFacts{
				wire:                wireSize(o),
				byteSize:            o.ByteSize,
				byteBudget:          o.ByteBudget,
				byteBudgetTruncated: o.ByteBudgetTruncated,
				hasMore:             o.HasMore != nil && *o.HasMore,
				nextCursor:          o.NextCursor,
			}, "", nil
		})
	}
}

// TestCursorPagination_IncidentOmittedItemsCounter checks that the
// omitted_items counter of incident_context states the whole loss that an
// issued cursor can deliver: whenever the response carries a next_cursor,
// omitted_items equals the number of items in the page store entry. The
// byte-budget fixpoint must count every item it drops.
func TestCursorPagination_IncidentOmittedItemsCounter(t *testing.T) {
	ctx := context.Background()
	for _, compact := range []bool{false, true} {
		app := newTestApp(t, false)
		app.Cfg.Limits.MaxEvidenceItems = 1
		for budget := 3000; budget <= 24000; budget += 100 {
			app.Cfg.Limits.MaxIncidentBytes = budget
			// Isolate the page store of this budget step. The byte total
			// resets with the entries, so the byte bound of a later put
			// evicts by the entries of this step alone.
			app.cursors.mu.Lock()
			app.cursors.entries = map[string]*pageEntry{}
			app.cursors.bytes = 0
			app.cursors.mu.Unlock()
			res, out, err := app.toolIncidentContext(ctx, nil, incidentIn{
				ServiceID: "media",
				Start:     "2026-07-25T02:00:00Z",
				End:       "2026-07-25T03:00:00Z",
				MaxItems:  1,
				Compact:   compact,
			})
			if err != nil {
				t.Fatal(err)
			}
			if res.IsError {
				continue // The budget cannot hold the source metadata.
			}
			incOut := out.(IncidentContextOut)
			if incOut.NextCursor == "" {
				continue
			}
			entry := onlyStoreEntry(t, app)
			if incOut.OmittedItems != len(entry.items) {
				t.Fatalf("compact=%v budget=%d: omitted_items=%d but the page store holds %d items",
					compact, budget, incOut.OmittedItems, len(entry.items))
			}
		}
	}
}

// newTwoLogSourceApp builds an app whose media service binds two log sources,
// loki and opensearch, with four lines each inside the test window. The line
// limit of a call then makes the fair share omit lines of both sources.
func newTwoLogSourceApp(t *testing.T) *App {
	t.Helper()
	// The fake credential comes from parts, so no high-entropy literal reaches
	// the secret scan.
	token := strings.Join([]string{"demo", "readonly", "token", "not", "real"}, "-")
	t.Setenv("CURSOR_OS_TOKEN", token)
	t0 := time.Date(2026, 7, 25, 2, 0, 0, 0, time.UTC)
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := 0
		if value := r.URL.Query().Get("limit"); value != "" {
			limit, _ = strconv.Atoi(value)
		}
		values := make([][]string, 0, 4)
		for index := 0; index < 4; index++ {
			at := t0.Add(time.Duration(index) * time.Minute)
			values = append(values, []string{nano(at), fmt.Sprintf("loki line %d", index)})
		}
		if limit > 0 && len(values) > limit {
			values = values[:limit]
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "streams",
				"result": []map[string]any{{
					"stream": map[string]string{"container": "media"},
					"values": values,
				}},
			},
		})
	}))
	t.Cleanup(loki.Close)
	search := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`{"name":"node-1","cluster_name":"example-cluster","version":{"distribution":"opensearch","number":"3.10.1"}}`))
		case "/app-logs/_search":
			size := 0
			if value := r.URL.Query().Get("size"); value != "" {
				size, _ = strconv.Atoi(value)
			}
			hits := make([]map[string]any, 0, 4)
			for index := 0; index < 4; index++ {
				at := t0.Add(time.Duration(index+10) * time.Minute).Format("2006-01-02T15:04:05.000Z")
				hits = append(hits, map[string]any{
					"_index": "app-logs", "_id": fmt.Sprintf("doc-%d", index),
					"_source": map[string]any{
						"@timestamp": at, "message": fmt.Sprintf("search line %d", index),
						"level": "info", "service": "api",
					},
				})
			}
			if size > 0 && len(hits) > size {
				hits = hits[:size]
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"took": 4, "timed_out": false,
				"_shards": map[string]any{"total": 1, "successful": 1, "skipped": 0, "failed": 0},
				"hits": map[string]any{
					"total": map[string]any{"value": len(hits), "relation": "eq"},
					"hits":  hits,
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(search.Close)
	raw := fmt.Sprintf(`version: 1
limits:
  default_window: 1h
  max_incident_window: 24h
  max_log_lines: 50
  max_evidence_items: 100
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  loki:
    kind: loki
    base_url: %s
  search:
    kind: opensearch
    base_url: %s
    auth:
      scheme: bearer
      token_env: CURSOR_OS_TOKEN
services:
  - id: media
    sources:
      loki: { source: loki, selector: '{container="media"}', retention: 24h }
      opensearch: { source: search, indices: [app-logs], query: "level:ERROR AND service:api", time_field: "@timestamp", message_field: message, fields: ["@timestamp", message, level, service] }
`, loki.URL, search.URL)
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	return app
}

// TestCursorPagination_SearchLogsOmittedItemsCounter checks that the
// omitted_items counter of a search_logs first response counts every retained
// line that the response does not deliver, including the lines that the fair
// share of two log sources omits. Whenever the response carries a next_cursor,
// omitted_items equals the number of items in the page store entry, and a
// drain retrieves each omitted line exactly once.
func TestCursorPagination_SearchLogsOmittedItemsCounter(t *testing.T) {
	app := newTwoLogSourceApp(t)
	ctx := context.Background()
	// The line limit stays below the collected total, so the share omits
	// lines. The byte budget stays generous, so no byte trim occurs: every
	// omitted line comes from the share alone.
	res, out, err := app.toolSearchLogs(ctx, nil, searchLogsIn{
		ServiceID: "media",
		Start:     "2026-07-25T02:00:00Z",
		End:       "2026-07-25T03:00:00Z",
		Limit:     3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("first call error: %+v", res.Content)
	}
	logsOut := out.(SearchLogsOut)
	if logsOut.NextCursor == "" {
		t.Fatal("no cursor: the share omitted no line")
	}
	if logsOut.ByteBudgetTruncated {
		t.Fatal("the byte budget trimmed lines; the test wants share drops only")
	}
	entry := onlyStoreEntry(t, app)
	if logsOut.OmittedItems != len(entry.items) {
		t.Fatalf("omitted_items=%d but the page store holds %d items",
			logsOut.OmittedItems, len(entry.items))
	}
	if logsOut.OmittedItems == 0 {
		t.Fatal("omitted_items=0 while the share omitted retained lines")
	}
	// Drain every page. The union of the first response and the pages must
	// hold each collected line exactly once.
	seen := map[string]bool{}
	for _, item := range logsOut.Items {
		seen[item.ID] = true
	}
	drained := 0
	cursor := logsOut.NextCursor
	for page := 2; cursor != ""; page++ {
		if page > logsOut.OmittedItems+2 {
			t.Fatalf("drain did not terminate after %d pages", page)
		}
		resN, outN, err := app.toolSearchLogs(ctx, nil, searchLogsIn{ServiceID: "media", Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if resN.IsError {
			t.Fatalf("page %d error: %+v", page, resN.Content)
		}
		pg := outN.(SearchLogsOut)
		for _, item := range pg.Items {
			if seen[item.ID] {
				t.Fatalf("page %d repeats item %s", page, item.ID)
			}
			seen[item.ID] = true
			drained++
		}
		cursor = pg.NextCursor
	}
	if drained != logsOut.OmittedItems {
		t.Fatalf("drained %d items, want omitted_items=%d", drained, logsOut.OmittedItems)
	}
}

// TestCursorPagination_ErrorReasonsAreDocumented checks that the three cursor
// error reasons belong to the documented closed set that
// docs/tool-output-schemas.md advertises, so a client never has to parse
// English text to learn why a cursor call failed.
func TestCursorPagination_ErrorReasonsAreDocumented(t *testing.T) {
	app := newTestApp(t, false)
	app.Cfg.Limits.MaxEvidenceItems = 1
	ctx := context.Background()

	// A forged cursor fails with invalid_cursor.
	res, _, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: "forged-garbage"})
	if err != nil {
		t.Fatal(err)
	}
	assertToolErrorReason(t, res, reasonInvalidCursor)

	// A cursor whose page store entry expired fails with cursor_expired.
	_, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media"})
	if err != nil {
		t.Fatal(err)
	}
	statusOut := out.(ServiceStatusOut)
	if statusOut.NextCursor == "" {
		t.Fatal("no cursor")
	}
	expireStoreEntries(app)
	res, _, err = app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: statusOut.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	assertToolErrorReason(t, res, reasonCursorExpired)

	// A cursor that names a page beyond the retained items fails with
	// cursor_page_limit.
	entry := &pageEntry{
		binding: cursorPayload{Tool: "service_status", Scope: "service:media"},
		items:   []evidence.Item{{ID: "a"}, {ID: "b"}},
		sources: []evidence.SourceOutcome{{
			SourceName: "gatus", Kind: evidence.SourceGatus, Status: "ok",
			ItemCount: 2, Complete: true,
		}},
		meta: &serviceStatusPageMeta{ServiceID: "media"},
	}
	cursor := signStoreCursor(t, app, entry, 3, 0)
	res, _, err = app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: cursor})
	if err != nil {
		t.Fatal(err)
	}
	assertToolErrorReason(t, res, reasonCursorPageLimit)
}

// TestCursorPagination_PageTrimDefersNewestItems pins the documented page trim
// policy. A page delivers a prefix of the remaining omitted items in the
// deterministic evidence order. When the page exceeds the byte budget, the
// server defers the newest items of that prefix to a later page instead of
// dropping them: the deferred items stay in the page store, omitted_items and
// has_more keep them visible, and the next page delivers them. No retained
// item is lost to a page trim.
func TestCursorPagination_PageTrimDefersNewestItems(t *testing.T) {
	app := newTestApp(t, false)
	app.Cfg.Limits.MaxEvidenceItems = 2
	ctx := context.Background()
	base := time.Date(2026, 7, 25, 2, 0, 0, 0, time.UTC)
	oldInfo := evidence.Item{
		ID: "old-info", Source: evidence.SourceGatus, Kind: evidence.KindEndpointCheck,
		ObservedAt: base, RetrievedAt: base, Summary: "old info item", Severity: evidence.SeverityInfo,
	}
	newCritical := evidence.Item{
		ID: "new-critical", Source: evidence.SourceGatus, Kind: evidence.KindEndpointCheck,
		ObservedAt: base.Add(time.Minute), RetrievedAt: base,
		Summary:  "new critical item " + strings.Repeat("x", 2000),
		Severity: evidence.SeverityCritical,
	}
	entry := &pageEntry{
		binding: cursorPayload{Tool: "service_status", Scope: "service:media"},
		items:   []evidence.Item{oldInfo, newCritical},
		sources: []evidence.SourceOutcome{{
			SourceName: "gatus", Kind: evidence.SourceGatus, Status: "ok",
			ItemCount: 2, Complete: true,
		}},
		meta: &serviceStatusPageMeta{ServiceID: "media", DisplayName: "Media", Complete: true, SourceComplete: true},
	}
	cursor := signStoreCursor(t, app, entry, 1, 0)

	// Measure the two-item page and the page that holds the newest item
	// alone, at a generous budget.
	app.Cfg.Limits.MaxIncidentBytes = 1 << 20
	_, outBoth, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: cursor})
	if err != nil {
		t.Fatal(err)
	}
	both := outBoth.(ServiceStatusOut)
	if len(both.Items) != 2 {
		t.Fatalf("measurement page holds %d items, want 2", len(both.Items))
	}
	sizeBoth := wireSize(both)
	tailCursor := signStoreCursor(t, app, entry, 2, 1)
	_, outTail, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: tailCursor})
	if err != nil {
		t.Fatal(err)
	}
	tail := outTail.(ServiceStatusOut)
	if len(tail.Items) != 1 || tail.Items[0].ID != "new-critical" {
		t.Fatalf("measurement tail page holds %+v, want the new-critical item", tail.Items)
	}
	sizeTail := wireSize(tail)
	// The budget fits the newest item alone, but not both items. The older
	// item alone stays below it, because the newest item is much larger.
	if sizeBoth <= sizeTail+64 {
		t.Fatalf("cannot separate the pages: both=%d tail=%d", sizeBoth, sizeTail)
	}
	app.Cfg.Limits.MaxIncidentBytes = sizeTail + 64

	// Page 1 trims the newest item of its prefix and defers it.
	res, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: cursor})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("page 1 error: %+v", res.Content)
	}
	page1 := out.(ServiceStatusOut)
	if len(page1.Items) != 1 || page1.Items[0].ID != "old-info" {
		t.Fatalf("page 1 holds %+v, want the old-info item", page1.Items)
	}
	if page1.HasMore == nil || !*page1.HasMore {
		t.Fatal("page 1 has_more=false, want true (the deferred item remains)")
	}
	if page1.OmittedItems != 1 {
		t.Fatalf("page 1 omitted_items=%d, want 1 (the deferred item)", page1.OmittedItems)
	}
	// The page trim defers the newest item, so it drops nothing. The page
	// keeps the byte budget flag of the original call, which this entry
	// stores as false, and states the deferral through has_more and
	// omitted_items instead of a loss flag.
	if page1.ByteBudgetTruncated {
		t.Fatal("page 1 byte_budget_truncated=true, want false (the trim defers, it drops nothing)")
	}
	if page1.NextCursor == "" {
		t.Fatal("page 1 carries no next_cursor for the deferred item")
	}

	// Page 2 delivers the deferred newest item. Nothing is lost.
	res2, out2, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: page1.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if res2.IsError {
		t.Fatalf("page 2 error: %+v", res2.Content)
	}
	page2 := out2.(ServiceStatusOut)
	if len(page2.Items) != 1 || page2.Items[0].ID != "new-critical" {
		t.Fatalf("page 2 holds %+v, want the deferred new-critical item", page2.Items)
	}
	if page2.HasMore == nil || *page2.HasMore {
		t.Fatal("page 2 has_more=true, want false (last page)")
	}
	if page2.NextCursor != "" {
		t.Fatal("page 2 carries a next_cursor on the last page")
	}
	if page2.ByteBudgetTruncated != page1.ByteBudgetTruncated {
		t.Fatalf("page 2 byte_budget_truncated=%v, want the page 1 value %v",
			page2.ByteBudgetTruncated, page1.ByteBudgetTruncated)
	}
}

// TestCursorPagination_PageSummaryDescribesPageItems checks that the
// factual_summary of a cursor page describes the items of that page, not the
// collected set. A page that holds only info items while the store entry
// holds a critical item must not claim that the collected set has no
// error-severity items.
func TestCursorPagination_PageSummaryDescribesPageItems(t *testing.T) {
	app := newTestApp(t, false)
	ctx := context.Background()
	base := time.Date(2026, 7, 25, 2, 0, 0, 0, time.UTC)
	info := evidence.Item{
		ID: "page-info", Source: evidence.SourceGatus, Kind: evidence.KindEndpointCheck,
		ObservedAt: base, RetrievedAt: base, Summary: "info item", Severity: evidence.SeverityInfo,
	}
	critical := evidence.Item{
		ID: "page-critical", Source: evidence.SourceGatus, Kind: evidence.KindEndpointCheck,
		ObservedAt: base.Add(time.Minute), RetrievedAt: base, Summary: "critical item", Severity: evidence.SeverityCritical,
	}
	entry := &pageEntry{
		binding: cursorPayload{Tool: "incident_context", Scope: "service:media"},
		items:   []evidence.Item{info, critical},
		sources: []evidence.SourceOutcome{{
			SourceName: "gatus", Kind: evidence.SourceGatus, Status: "ok",
			ItemCount: 2, Complete: true,
		}},
		meta: &incidentContextPageMeta{
			ServiceID:      "media",
			RequestedStart: base, RequestedEnd: base.Add(time.Hour),
			EffectiveStart: base, EffectiveEnd: base.Add(time.Hour),
			Complete: true, SourceComplete: true, MaxItems: 1, Status: "ok",
		},
	}
	cursor := signStoreCursor(t, app, entry, 1, 0)

	// Page 1 holds the info item only; the critical item stays in the store.
	res, out, err := app.toolIncidentContext(ctx, nil, incidentIn{ServiceID: "media", Cursor: cursor})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("page 1 error: %+v", res.Content)
	}
	page1 := out.(IncidentContextOut)
	if len(page1.Items) != 1 || page1.Items[0].ID != "page-info" {
		t.Fatalf("page 1 holds %+v, want the page-info item", page1.Items)
	}
	if page1.HasMore == nil || !*page1.HasMore {
		t.Fatal("page 1 has_more=false, want true")
	}
	if strings.Contains(page1.FactualSummary, "collected set") {
		t.Fatalf("page summary claims facts about the collected set: %s", page1.FactualSummary)
	}
	if !strings.Contains(page1.FactualSummary, "no error-severity items") {
		t.Fatalf("page summary lost the response-level severity statement: %s", page1.FactualSummary)
	}

	// Page 2 delivers the critical item that the store entry held.
	res2, out2, err := app.toolIncidentContext(ctx, nil, incidentIn{ServiceID: "media", Cursor: page1.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if res2.IsError {
		t.Fatalf("page 2 error: %+v", res2.Content)
	}
	page2 := out2.(IncidentContextOut)
	if len(page2.Items) != 1 || page2.Items[0].ID != "page-critical" {
		t.Fatalf("page 2 holds %+v, want the page-critical item", page2.Items)
	}
	if page2.HasMore == nil || *page2.HasMore {
		t.Fatal("page 2 has_more=true, want false (last page)")
	}
}

// TestCursorPagination_CapacityEvictionThroughToolCall checks that a cursor
// whose page store entry was evicted by later calls fails with cursor_expired
// through a tool call, without an upstream request, while a newer cursor
// still serves its page. The store-level bound test cannot see this path.
func TestCursorPagination_CapacityEvictionThroughToolCall(t *testing.T) {
	app, gets := newTestAppWithGets(t)
	app.Cfg.Limits.MaxEvidenceItems = 1
	ctx := context.Background()
	var first, last string
	for call := 0; call < cursorMaxEntries+1; call++ {
		res, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media"})
		if err != nil {
			t.Fatal(err)
		}
		if res.IsError {
			t.Fatalf("call %d error: %+v", call, res.Content)
		}
		statusOut := out.(ServiceStatusOut)
		if statusOut.NextCursor == "" {
			t.Fatalf("call %d produced no cursor", call)
		}
		if call == 0 {
			first = statusOut.NextCursor
		}
		last = statusOut.NextCursor
	}
	app.cursors.mu.Lock()
	entries := len(app.cursors.entries)
	app.cursors.mu.Unlock()
	if entries != cursorMaxEntries {
		t.Fatalf("store entries=%d, want the bound %d", entries, cursorMaxEntries)
	}

	// The later calls evicted the first entry. Its cursor fails with
	// cursor_expired and reads no upstream source.
	before := gets.Load()
	res, _, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: first})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Fatal("evicted cursor accepted")
	}
	if got := toolErrorReason(res); got != reasonCursorExpired {
		t.Fatalf("reason=%q, want %q", got, reasonCursorExpired)
	}
	if gets.Load() != before {
		t.Fatal("evicted cursor caused an upstream read")
	}

	// The newest cursor still serves its page from the store.
	res, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: last})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("newest cursor error: %+v", res.Content)
	}
	statusOut := out.(ServiceStatusOut)
	if len(statusOut.Items) == 0 {
		t.Fatal("newest cursor served an empty page")
	}
}

// TestCursorPagination_PageAppliesTotalTimeout checks that a cursor page
// applies the total timeout of the call, like the first response does. A zero
// total timeout cancels the context before the page handler runs, so the page
// fails with canceled instead of being served outside the bound.
func TestCursorPagination_PageAppliesTotalTimeout(t *testing.T) {
	ctx := context.Background()
	assertCanceled := func(t *testing.T, res *mcp.CallToolResult, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if !res.IsError {
			t.Fatal("page call ignored a zero total timeout")
		}
		if got := toolErrorReason(res); got != "canceled" {
			t.Fatalf("reason=%q, want canceled", got)
		}
	}

	t.Run("service_status", func(t *testing.T) {
		app := newTestApp(t, false)
		app.Cfg.Limits.MaxEvidenceItems = 1
		_, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media"})
		if err != nil {
			t.Fatal(err)
		}
		statusOut := out.(ServiceStatusOut)
		if statusOut.NextCursor == "" {
			t.Fatal("no cursor")
		}
		app.Cfg.Limits.TotalTimeout = 0
		res, _, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: statusOut.NextCursor})
		assertCanceled(t, res, err)
	})

	t.Run("incident_context", func(t *testing.T) {
		app := newTestApp(t, false)
		_, out, err := app.toolIncidentContext(ctx, nil, incidentIn{
			ServiceID: "media",
			Start:     "2026-07-25T02:00:00Z",
			End:       "2026-07-25T03:00:00Z",
			MaxItems:  1,
		})
		if err != nil {
			t.Fatal(err)
		}
		incOut := out.(IncidentContextOut)
		if incOut.NextCursor == "" {
			t.Fatal("no cursor")
		}
		app.Cfg.Limits.TotalTimeout = 0
		res, _, err := app.toolIncidentContext(ctx, nil, incidentIn{ServiceID: "media", Cursor: incOut.NextCursor})
		assertCanceled(t, res, err)
	})

	t.Run("search_logs", func(t *testing.T) {
		app := newTestApp(t, false)
		app.Cfg.Limits.MaxIncidentBytes = 5000
		_, out, err := app.toolSearchLogs(ctx, nil, searchLogsIn{
			ServiceID: "media",
			Start:     "2026-07-25T02:00:00Z",
			End:       "2026-07-25T03:00:00Z",
		})
		if err != nil {
			t.Fatal(err)
		}
		logsOut := out.(SearchLogsOut)
		if logsOut.NextCursor == "" {
			t.Fatal("no cursor")
		}
		app.Cfg.Limits.TotalTimeout = 0
		res, _, err := app.toolSearchLogs(ctx, nil, searchLogsIn{ServiceID: "media", Cursor: logsOut.NextCursor})
		assertCanceled(t, res, err)
	})

	t.Run("failed_crons", func(t *testing.T) {
		app := newTwoCheckCronApp(t, io.Discard)
		app.Cfg.Limits.MaxEvidenceItems = 1
		_, out, err := app.toolFailedCrons(ctx, nil, failedCronsIn{ServiceID: "media", Duration: "24h"})
		if err != nil {
			t.Fatal(err)
		}
		cronsOut := out.(FailedCronsOut)
		if cronsOut.NextCursor == "" {
			t.Fatal("no cursor")
		}
		app.Cfg.Limits.TotalTimeout = 0
		res, _, err := app.toolFailedCrons(ctx, nil, failedCronsIn{ServiceID: "media", Cursor: cronsOut.NextCursor})
		assertCanceled(t, res, err)
	})

	t.Run("scoped incident_context cursor-only", func(t *testing.T) {
		app, _ := newScopedTestAppWithGets(t)
		app.Cfg.Limits.MaxEvidenceItems = 1
		_, out, err := app.toolScopedIncidentContext(ctx, nil, scopedIncidentIn{
			ServiceID: "media",
			Start:     "2026-07-25T02:00:00Z",
			End:       "2026-07-25T03:00:00Z",
			MaxItems:  1,
		})
		if err != nil {
			t.Fatal(err)
		}
		incOut := out.(IncidentContextOut)
		if incOut.NextCursor == "" {
			t.Fatal("no cursor")
		}
		app.Cfg.Limits.TotalTimeout = 0
		res, _, err := app.toolScopedIncidentContext(ctx, nil, scopedIncidentIn{Cursor: incOut.NextCursor})
		assertCanceled(t, res, err)
	})
}

// TestCursorPagination_CursorOnlyFailedCronsPage checks that a failed_crons
// page call without a service_id continues the scope that the verified cursor
// names. The input schema of failed_crons requires no field, and the cursor
// description tells the client that the other arguments are ignored, so a
// cursor-only call must reach the page store. A service_id that differs from
// the cursor scope stays refused.
func TestCursorPagination_CursorOnlyFailedCronsPage(t *testing.T) {
	var buf bytes.Buffer
	app := newTwoCheckCronApp(t, &buf)
	app.Cfg.Limits.MaxEvidenceItems = 1
	ctx := context.Background()

	res, out, err := app.toolFailedCrons(ctx, nil, failedCronsIn{ServiceID: "media", Duration: "24h"})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("page 1 error: %+v", res.Content)
	}
	first := out.(FailedCronsOut)
	if first.NextCursor == "" {
		t.Fatal("page 1 produced no cursor")
	}
	firstIDs := map[string]bool{}
	for _, item := range first.Items {
		firstIDs[item.ID] = true
	}

	// The cursor alone continues the service scope of the original call.
	res2, out2, err := app.toolFailedCrons(ctx, nil, failedCronsIn{Cursor: first.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if res2.IsError {
		t.Fatalf("cursor-only page error: %+v", res2.Content)
	}
	page := out2.(FailedCronsOut)
	if len(page.Items) != 1 {
		t.Fatalf("cursor-only page items=%d, want 1", len(page.Items))
	}
	if firstIDs[page.Items[0].ID] {
		t.Fatalf("cursor-only page repeats item %s", page.Items[0].ID)
	}
	if page.HasMore == nil || *page.HasMore {
		t.Fatal("cursor-only last page has_more=true, want false")
	}
	if page.NextCursor != "" {
		t.Fatal("cursor-only last page carries next_cursor")
	}

	// The audit event of the cursor-only page names the service of the
	// verified cursor scope.
	found := false
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var event audit.Event
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("audit line: %v", err)
		}
		if event.Tool == "failed_crons" && strings.Contains(event.Detail, "cursor_page") {
			found = true
			if event.ServiceID != "media" {
				t.Fatalf("cursor-only page audit service_id=%q, want media", event.ServiceID)
			}
		}
	}
	if !found {
		t.Fatal("no cursor page audit event")
	}

	// A service_id that differs from the cursor scope stays refused.
	res3, _, err := app.toolFailedCrons(ctx, nil, failedCronsIn{ServiceID: "other", Cursor: first.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	assertToolErrorReason(t, res3, reasonInvalidCursor)
}

// TestCursorPagination_CursorOnlyScopedIncidentPage checks that a cursor-only
// incident_context call in a configuration with a host serves the page of the
// service scope that the verified cursor names and reads no upstream source.
// A host call with a cursor stays refused, and a call without a cursor and
// without a scope keeps the scope selection error.
func TestCursorPagination_CursorOnlyScopedIncidentPage(t *testing.T) {
	app, gets := newScopedTestAppWithGets(t)
	if !app.Registry.HasScopes() {
		t.Fatal("fixture configuration declares no host")
	}
	app.Cfg.Limits.MaxEvidenceItems = 1
	ctx := context.Background()

	res, out, err := app.toolScopedIncidentContext(ctx, nil, scopedIncidentIn{
		ServiceID: "media",
		Start:     "2026-07-25T02:00:00Z",
		End:       "2026-07-25T03:00:00Z",
		MaxItems:  1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("page 1 error: %+v", res.Content)
	}
	first := out.(IncidentContextOut)
	if first.NextCursor == "" {
		t.Fatal("page 1 produced no cursor")
	}

	// The cursor alone serves the next page without an upstream read.
	before := gets.Load()
	res2, out2, err := app.toolScopedIncidentContext(ctx, nil, scopedIncidentIn{Cursor: first.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if res2.IsError {
		t.Fatalf("cursor-only page error: %+v", res2.Content)
	}
	if gets.Load() != before {
		t.Fatal("cursor-only page caused an upstream read")
	}
	page := out2.(IncidentContextOut)
	if len(page.Items) == 0 {
		t.Fatal("cursor-only page has no items")
	}
	for _, item := range page.Items {
		for _, firstItem := range first.Items {
			if item.ID == firstItem.ID {
				t.Fatalf("cursor-only page repeats item %s", item.ID)
			}
		}
	}

	// A host call with the cursor stays refused before any upstream read.
	before = gets.Load()
	res3, _, err := app.toolScopedIncidentContext(ctx, nil, scopedIncidentIn{HostID: "host-main", Cursor: first.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	assertToolErrorReason(t, res3, "invalid_arguments")
	if gets.Load() != before {
		t.Fatal("host cursor call caused an upstream read")
	}

	// A call without a cursor and without a scope keeps the scope selection
	// error.
	res4, _, err := app.toolScopedIncidentContext(ctx, nil, scopedIncidentIn{})
	if err != nil {
		t.Fatal(err)
	}
	assertToolErrorReason(t, res4, "invalid_arguments")
	body := toolErrorBody(t, res4)
	message, _ := body["error"].(string)
	if !strings.Contains(message, "set exactly one of service_id, host_id, or group_id") {
		t.Fatalf("scope-less call error = %q", message)
	}
}

// TestCursorPagination_FailedCronsGlobalScope checks that the global scope of
// failed_crons paginates through cursor-only calls and that a service_id
// presented with a global cursor stays refused.
func TestCursorPagination_FailedCronsGlobalScope(t *testing.T) {
	app := newTwoCheckCronApp(t, io.Discard)
	app.Cfg.Limits.MaxEvidenceItems = 1
	ctx := context.Background()

	res, out, err := app.toolFailedCrons(ctx, nil, failedCronsIn{Duration: "24h"})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("page 1 error: %+v", res.Content)
	}
	first := out.(FailedCronsOut)
	if first.HasMore == nil || !*first.HasMore {
		t.Fatal("global page 1 has_more=false, want true (one of two checks omitted)")
	}
	if first.NextCursor == "" {
		t.Fatal("global page 1 produced no cursor")
	}
	if first.OmittedItems != 1 {
		t.Fatalf("global page 1 omitted_items=%d, want 1", first.OmittedItems)
	}

	// Drain the chain with cursor-only calls.
	seen := map[string]bool{}
	for _, item := range first.Items {
		seen[item.ID] = true
	}
	cursor := first.NextCursor
	for page := 2; ; page++ {
		if page > 4 {
			t.Fatal("global drain did not terminate")
		}
		resN, outN, err := app.toolFailedCrons(ctx, nil, failedCronsIn{Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		if resN.IsError {
			t.Fatalf("global page %d error: %+v", page, resN.Content)
		}
		pg := outN.(FailedCronsOut)
		for _, item := range pg.Items {
			if seen[item.ID] {
				t.Fatalf("global page %d repeats item %s", page, item.ID)
			}
			seen[item.ID] = true
		}
		if len(pg.Sources) == 0 {
			t.Fatalf("global page %d lost sources", page)
		}
		if pg.HasMore == nil || !*pg.HasMore {
			if pg.NextCursor != "" {
				t.Fatalf("global page %d carries next_cursor on the last page", page)
			}
			break
		}
		cursor = pg.NextCursor
	}
	if len(seen) != 2 {
		t.Fatalf("global drain delivered %d items, want 2", len(seen))
	}

	// A service_id presented with a global cursor stays refused.
	res2, _, err := app.toolFailedCrons(ctx, nil, failedCronsIn{ServiceID: "media", Cursor: first.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	assertToolErrorReason(t, res2, reasonInvalidCursor)
}

// TestCursorPagination_SearchLogsPageCounterBases pins the two counter bases
// of a search_logs page that docs/tool-output-schemas.md states: item_count
// counts the items of the page, while the timestamp counters keep the counts
// of the original call.
func TestCursorPagination_SearchLogsPageCounterBases(t *testing.T) {
	app := newTestApp(t, false)
	ctx := context.Background()
	base := time.Date(2026, 7, 25, 2, 0, 0, 0, time.UTC)
	entry := &pageEntry{
		binding: cursorPayload{Tool: "search_logs", Scope: "service:media"},
		items: []evidence.Item{
			{ID: "line-1", Source: evidence.SourceLoki, Kind: evidence.KindLogLine, ObservedAt: base, RetrievedAt: base, Summary: "line one"},
			{ID: "line-2", Source: evidence.SourceLoki, Kind: evidence.KindLogLine, ObservedAt: base.Add(time.Minute), RetrievedAt: base, Summary: "line two"},
		},
		sources: []evidence.SourceOutcome{{
			SourceName: "loki", Kind: evidence.SourceLoki, Status: "ok",
			ItemCount: 2, Complete: true,
			TimestampQuality: "exact", ExactTimestamps: 2,
		}},
		meta: &searchLogsPageMeta{
			ServiceID: "media", Complete: true, SourceComplete: true, Limit: 1,
		},
	}
	cursor := signStoreCursor(t, app, entry, 1, 0)

	res, out, err := app.toolSearchLogs(ctx, nil, searchLogsIn{ServiceID: "media", Cursor: cursor})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("page error: %+v", res.Content)
	}
	page := out.(SearchLogsOut)
	if len(page.Items) != 1 {
		t.Fatalf("page items=%d, want 1 (page limit 1)", len(page.Items))
	}
	if page.Source.ItemCount != 1 {
		t.Fatalf("page item_count=%d, want 1 (the items of the page)", page.Source.ItemCount)
	}
	if page.Source.ExactTimestamps != 2 {
		t.Fatalf("page exact_timestamps=%d, want 2 (the original call)", page.Source.ExactTimestamps)
	}
}

// TestCursorPagination_EmptyStoreIDReason checks that a cursor whose signed
// store identifier is empty fails with invalid_cursor, not cursor_expired. No
// call path signs an empty identifier, so only a store-signed cursor reaches
// the check.
func TestCursorPagination_EmptyStoreIDReason(t *testing.T) {
	app := newTestApp(t, false)
	ctx := context.Background()
	cursor := app.cursors.sign(cursorPayload{
		Tool:      "service_status",
		Scope:     "service:media",
		ConfigRev: app.configRev,
		Page:      1,
	})
	if cursor == "" {
		t.Fatal("empty cursor")
	}
	res, _, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media", Cursor: cursor})
	if err != nil {
		t.Fatal(err)
	}
	assertToolErrorReason(t, res, reasonInvalidCursor)
}

// setStoreMaxBytes sets the byte bound of a page store under its mutex.
func setStoreMaxBytes(store *cursorStore, maxBytes int64) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.maxBytes = maxBytes
}

// TestCursorStore_ByteBoundEvictsOldest checks that the page store bounds its
// total serialized size like its entry count: a put that would exceed the
// byte bound evicts the oldest entries, and an entry larger than the whole
// bound is not stored and evicts nothing.
func TestCursorStore_ByteBoundEvictsOldest(t *testing.T) {
	store := newCursorStore(nil)
	mk := func(id string) *pageEntry {
		return &pageEntry{
			binding: cursorPayload{Tool: "service_status", Scope: "service:media"},
			items:   []evidence.Item{{ID: id, Summary: strings.Repeat("x", 500)}},
			sources: []evidence.SourceOutcome{{SourceName: "gatus", Kind: evidence.SourceGatus, Status: "ok", ItemCount: 1}},
			meta:    &serviceStatusPageMeta{ServiceID: "media"},
		}
	}
	id1 := store.put(mk("a"))
	if id1 == "" {
		t.Fatal("first entry refused")
	}
	store.mu.Lock()
	size := store.entries[id1].size
	store.mu.Unlock()
	if size <= 0 {
		t.Fatalf("entry size=%d, want a measured size", size)
	}
	// The bound fits two entries but not three.
	setStoreMaxBytes(store, 2*size+size/2)

	id2 := store.put(mk("b"))
	id3 := store.put(mk("c"))
	if id2 == "" || id3 == "" {
		t.Fatal("entry refused under the byte bound")
	}
	store.mu.Lock()
	_, ok1 := store.entries[id1]
	_, ok2 := store.entries[id2]
	_, ok3 := store.entries[id3]
	total := store.bytes
	n := len(store.entries)
	store.mu.Unlock()
	if ok1 {
		t.Fatal("oldest entry not evicted")
	}
	if !ok2 || !ok3 {
		t.Fatal("newer entries evicted")
	}
	if n != 2 {
		t.Fatalf("entries=%d, want 2", n)
	}
	if total > 2*size+size/2 {
		t.Fatalf("store bytes=%d exceed the bound", total)
	}

	// An entry larger than the whole bound is not stored and evicts nothing.
	huge := store.put(&pageEntry{
		binding: cursorPayload{Tool: "service_status", Scope: "service:media"},
		items:   []evidence.Item{{ID: "h", Summary: strings.Repeat("x", int(4*size))}},
	})
	if huge != "" {
		t.Fatal("oversized entry stored")
	}
	store.mu.Lock()
	_, ok2 = store.entries[id2]
	_, ok3 = store.entries[id3]
	n = len(store.entries)
	store.mu.Unlock()
	if !ok2 || !ok3 || n != 2 {
		t.Fatal("oversized put changed the store")
	}
}

// TestCursorPagination_StoreRefusalDropsCursorFields checks that a truncated
// call whose omitted items exceed the page store byte bound drops the cursor
// fields and keeps the omission counters visible, like the byte budget
// fallback.
func TestCursorPagination_StoreRefusalDropsCursorFields(t *testing.T) {
	app := newTwoCheckCronApp(t, io.Discard)
	app.Cfg.Limits.MaxEvidenceItems = 1
	setStoreMaxBytes(app.cursors, 1)
	ctx := context.Background()

	res, out, err := app.toolFailedCrons(ctx, nil, failedCronsIn{ServiceID: "media", Duration: "24h"})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("call error: %+v", res.Content)
	}
	cronsOut := out.(FailedCronsOut)
	if cronsOut.OmittedItems != 1 {
		t.Fatalf("omitted_items=%d, want 1", cronsOut.OmittedItems)
	}
	if cronsOut.HasMore != nil {
		t.Fatal("has_more present although the store refused the entry")
	}
	if cronsOut.NextCursor != "" {
		t.Fatal("next_cursor present although the store refused the entry")
	}
	if !cronsOut.Truncated || cronsOut.DeliveryComplete {
		t.Fatal("omission flags lost")
	}
	app.cursors.mu.Lock()
	n := len(app.cursors.entries)
	app.cursors.mu.Unlock()
	if n != 0 {
		t.Fatalf("store entries=%d, want 0", n)
	}
}

// TestCursorStore_OversizedCursorFails checks that the store refuses a cursor
// above the length bound before it decodes it, and that the longest
// legitimate cursor stays below the bound.
func TestCursorStore_OversizedCursorFails(t *testing.T) {
	store := newCursorStore(nil)
	if _, err := store.verify(strings.Repeat("A", cursorMaxLength+1)); !errors.Is(err, errInvalidCursor) {
		t.Fatalf("oversized cursor error = %v, want %v", err, errInvalidCursor)
	}

	// The longest legitimate payload binds a 64-character service id, two
	// RFC3339 window strings, three hashes, and a long store identifier.
	payload := cursorPayload{
		Tool:        "incident_context",
		Scope:       "service:" + strings.Repeat("a", 64),
		WindowStart: "2026-07-25T02:00:00.123456789Z",
		WindowEnd:   "2026-07-25T03:00:00.123456789Z",
		FiltersHash: hashStrings("text", "regex"),
		LimitsHash:  hashStrings("limit=100"),
		ConfigRev:   hashStrings("rev"),
		StoreID:     "cur_12345678901234567890_0123456789abcdef",
		Offset:      123456789,
		Page:        123456789,
	}
	cursor := store.sign(payload)
	if cursor == "" {
		t.Fatal("empty cursor")
	}
	if len(cursor) > cursorMaxLength {
		t.Fatalf("legitimate cursor length=%d exceeds the bound %d", len(cursor), cursorMaxLength)
	}
	if _, err := store.verify(cursor); err != nil {
		t.Fatalf("legitimate cursor refused: %v", err)
	}
}

// TestCursorPagination_OversizedCursorFailsWithoutUpstream checks that an
// oversized cursor argument fails with invalid_cursor before any upstream
// request.
func TestCursorPagination_OversizedCursorFailsWithoutUpstream(t *testing.T) {
	app, gets := newTestAppWithGets(t)
	ctx := context.Background()
	before := gets.Load()
	res, _, err := app.toolServiceStatus(ctx, nil, serviceIDIn{
		ServiceID: "media",
		Cursor:    strings.Repeat("A", cursorMaxLength+1),
	})
	if err != nil {
		t.Fatal(err)
	}
	assertToolErrorReason(t, res, reasonInvalidCursor)
	if gets.Load() != before {
		t.Fatal("oversized cursor caused an upstream read")
	}
}

// TestToolDescriptionsMentionPagination checks that the description of each
// paginated tool tells the client about the cursor fields, so a client that
// reads the tool list learns the pagination contract.
func TestToolDescriptionsMentionPagination(t *testing.T) {
	descriptions := map[string]string{
		"service_status":          serviceStatusDescription,
		"incident_context":        incidentContextDescription,
		"scoped incident_context": scopedIncidentContextDescription,
		"search_logs":             searchLogsDescription,
		"failed_crons":            failedCronsDescription,
	}
	for name, description := range descriptions {
		if !strings.Contains(description, "next_cursor") {
			t.Errorf("%s description does not mention next_cursor", name)
		}
	}
}

// TestCursorPagination_CursorOnlyScopeRefusal locks the per-tool rule that
// docs/tools.md states for a cursor call without a scope id: service_status,
// search_logs, and an incident_context of a configuration without hosts or
// dependency groups refuse the call with invalid_arguments before any upstream
// read. failed_crons and a scoped incident_context accept it, which
// TestCursorPagination_CursorOnlyFailedCronsPage and
// TestCursorPagination_CursorOnlyScopedIncidentPage cover.
func TestCursorPagination_CursorOnlyScopeRefusal(t *testing.T) {
	ctx := context.Background()

	t.Run("service_status", func(t *testing.T) {
		app, gets := newTestAppWithGets(t)
		app.Cfg.Limits.MaxEvidenceItems = 1
		_, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "media"})
		if err != nil {
			t.Fatal(err)
		}
		first := out.(ServiceStatusOut)
		if first.NextCursor == "" {
			t.Fatal("page 1 produced no cursor")
		}
		before := gets.Load()
		res, _, err := app.toolServiceStatus(ctx, nil, serviceIDIn{Cursor: first.NextCursor})
		if err != nil {
			t.Fatal(err)
		}
		assertToolErrorReason(t, res, "invalid_arguments")
		if gets.Load() != before {
			t.Fatal("cursor-only call caused an upstream read")
		}
	})

	t.Run("search_logs", func(t *testing.T) {
		app := newTestApp(t, false)
		app.Cfg.Limits.MaxIncidentBytes = 5000
		_, out, err := app.toolSearchLogs(ctx, nil, searchLogsIn{
			ServiceID: "media",
			Start:     "2026-07-25T02:00:00Z",
			End:       "2026-07-25T03:00:00Z",
		})
		if err != nil {
			t.Fatal(err)
		}
		first := out.(SearchLogsOut)
		if first.NextCursor == "" {
			t.Fatal("page 1 produced no cursor")
		}
		res, _, err := app.toolSearchLogs(ctx, nil, searchLogsIn{Cursor: first.NextCursor})
		if err != nil {
			t.Fatal(err)
		}
		assertToolErrorReason(t, res, "invalid_arguments")
	})

	t.Run("incident_context without scopes", func(t *testing.T) {
		app, gets := newTestAppWithGets(t)
		if app.Registry.HasScopes() {
			t.Fatal("fixture configuration declares a scope")
		}
		app.Cfg.Limits.MaxEvidenceItems = 1
		_, out, err := app.toolIncidentContext(ctx, nil, incidentIn{
			ServiceID: "media",
			Start:     "2026-07-25T02:00:00Z",
			End:       "2026-07-25T03:00:00Z",
			MaxItems:  1,
		})
		if err != nil {
			t.Fatal(err)
		}
		first := out.(IncidentContextOut)
		if first.NextCursor == "" {
			t.Fatal("page 1 produced no cursor")
		}
		before := gets.Load()
		res, _, err := app.toolIncidentContext(ctx, nil, incidentIn{Cursor: first.NextCursor})
		if err != nil {
			t.Fatal(err)
		}
		assertToolErrorReason(t, res, "invalid_arguments")
		if gets.Load() != before {
			t.Fatal("cursor-only call caused an upstream read")
		}
	})
}

// TestCursorPagination_IncidentContextPageKeepsOmittedSources checks that
// every incident_context cursor page states the omitted source kinds of the
// original call, like the other coverage flags. A value rebuilt from the items
// of the page would name a source kind whose evidence an earlier page already
// delivered, and that false claim of missing data must not happen.
func TestCursorPagination_IncidentContextPageKeepsOmittedSources(t *testing.T) {
	app := newTestApp(t, false)
	app.Cfg.Limits.MaxEvidenceItems = 2
	app.Cfg.Limits.MaxIncidentBytes = 16384
	ctx := context.Background()

	res, out, err := app.toolIncidentContext(ctx, nil, incidentIn{
		ServiceID: "media",
		Start:     "2026-07-25T02:00:00Z",
		End:       "2026-07-25T03:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("page 1 error: %+v", res.Content)
	}
	first := out.(IncidentContextOut)
	if first.HasMore == nil || !*first.HasMore {
		t.Fatal("page 1 has_more=false, want true (items were omitted)")
	}
	if first.NextCursor == "" {
		t.Fatal("page 1 produced no cursor")
	}

	kindsOf := func(o IncidentContextOut) map[evidence.SourceKind]bool {
		kinds := map[evidence.SourceKind]bool{}
		for _, item := range o.Items {
			kinds[item.Source] = true
		}
		return kinds
	}
	firstKinds := kindsOf(first)
	want := first.OmittedSources

	// Drain the chain. Every page states the omitted source kinds of the
	// original call.
	cursor := first.NextCursor
	diverges := false
	for page := 2; cursor != ""; page++ {
		if page > 8 {
			t.Fatal("drain did not terminate")
		}
		resN, outN, err := app.toolIncidentContext(ctx, nil, incidentIn{
			ServiceID: "media",
			Cursor:    cursor,
		})
		if err != nil {
			t.Fatal(err)
		}
		if resN.IsError {
			t.Fatalf("page %d error: %+v", page, resN.Content)
		}
		pg := outN.(IncidentContextOut)
		if !slices.Equal(pg.OmittedSources, want) {
			t.Fatalf("page %d omitted_sources=%v, want the original call value %v",
				page, pg.OmittedSources, want)
		}
		// A page that holds no item of a source kind the first page
		// delivered is the case that a page-derived value would get wrong.
		pageKinds := kindsOf(pg)
		for kind := range firstKinds {
			if !pageKinds[kind] {
				diverges = true
			}
		}
		cursor = pg.NextCursor
	}
	if !diverges {
		t.Fatal("no cursor page omits a source kind of the first page; the test does not exercise the rule")
	}
}

// TestCursorPagination_IncidentContextPageKeepsLossWarnings checks that every
// incident_context cursor page states the loss warnings of the original call.
// The page rebuilds its warnings, so without the stored omission total a page
// that delivered every remaining item states that source outcomes are missing,
// and a middle page restates the selection loss as a smaller number. The stale
// evidence warnings keep describing the items of the page.
func TestCursorPagination_IncidentContextPageKeepsLossWarnings(t *testing.T) {
	lossSentences := func(o IncidentContextOut) []string {
		var out []string
		for _, w := range o.Warnings {
			if strings.Contains(w, "timeline truncated") ||
				strings.Contains(w, "selection omitted") ||
				strings.Contains(w, "byte budget omitted") {
				out = append(out, w)
			}
		}
		return out
	}
	// checkStale verifies that the stale warnings of a page describe exactly
	// the stale error or critical items of that page, no more and no less.
	checkStale := func(t *testing.T, page int, o IncidentContextOut) {
		t.Helper()
		want := map[string]int{}
		for _, item := range o.Items {
			if item.Freshness == evidence.FreshnessStale &&
				(item.Severity == evidence.SeverityError || item.Severity == evidence.SeverityCritical) {
				want[fmt.Sprintf("stale %s evidence from %s (observed %s)",
					item.Severity, item.Source, item.ObservedAt.Format(time.RFC3339))]++
			}
		}
		got := map[string]int{}
		for _, w := range o.Warnings {
			if strings.HasPrefix(w, "stale ") {
				got[w]++
			}
		}
		for w := range got {
			if want[w] == 0 {
				t.Fatalf("page %d states a stale warning for an item it does not hold: %q", page, w)
			}
		}
		for w := range want {
			if got[w] == 0 {
				t.Fatalf("page %d hides the stale warning of its own item: %q", page, w)
			}
		}
	}
	// drain walks the chain from the first response and checks every page.
	drain := func(t *testing.T, app *App, first IncidentContextOut, check func(t *testing.T, page int, o IncidentContextOut)) IncidentContextOut {
		t.Helper()
		ctx := context.Background()
		check(t, 1, first)
		last := first
		cursor := first.NextCursor
		for page := 2; cursor != ""; page++ {
			if page > 8 {
				t.Fatal("drain did not terminate")
			}
			resN, outN, err := app.toolIncidentContext(ctx, nil, incidentIn{
				ServiceID: "media",
				Cursor:    cursor,
			})
			if err != nil {
				t.Fatal(err)
			}
			if resN.IsError {
				t.Fatalf("page %d error: %+v", page, resN.Content)
			}
			pg := outN.(IncidentContextOut)
			check(t, page, pg)
			last = pg
			cursor = pg.NextCursor
		}
		return last
	}

	t.Run("byte budget chain", func(t *testing.T) {
		app := newTestApp(t, false)
		app.Cfg.Limits.MaxEvidenceItems = 2
		app.Cfg.Limits.MaxIncidentBytes = 11000
		ctx := context.Background()
		res, out, err := app.toolIncidentContext(ctx, nil, incidentIn{
			ServiceID: "media",
			Start:     "2026-07-25T02:00:00Z",
			End:       "2026-07-25T03:00:00Z",
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.IsError {
			t.Fatalf("page 1 error: %+v", res.Content)
		}
		first := out.(IncidentContextOut)
		if !first.ByteBudgetTruncated {
			t.Fatal("page 1 is not byte budget truncated; the test exercises nothing")
		}
		if first.NextCursor == "" {
			t.Fatal("page 1 produced no cursor")
		}
		wantLoss := lossSentences(first)
		if len(wantLoss) == 0 {
			t.Fatal("page 1 states no loss warning; the test exercises nothing")
		}
		last := drain(t, app, first, func(t *testing.T, page int, o IncidentContextOut) {
			t.Helper()
			for _, w := range o.Warnings {
				if strings.Contains(w, "byte budget omitted source outcomes") {
					t.Fatalf("page %d states a source outcome loss that did not happen: %q", page, w)
				}
			}
			if !slices.Equal(lossSentences(o), wantLoss) {
				t.Fatalf("page %d loss warnings %v, want the original call value %v",
					page, lossSentences(o), wantLoss)
			}
			if len(o.Sources) != len(first.Sources) {
				t.Fatalf("page %d states %d sources, want %d", page, len(o.Sources), len(first.Sources))
			}
			checkStale(t, page, o)
		})
		// The last page delivered every remaining item. It still states the
		// loss of the original call, not a loss that did not happen.
		if last.OmittedItems != 0 {
			t.Fatalf("last page omitted_items=%d, want 0", last.OmittedItems)
		}
		if last.HasMore != nil && *last.HasMore {
			t.Fatal("last page has_more=true")
		}
		if !slices.Equal(lossSentences(last), wantLoss) {
			t.Fatalf("last page loss warnings %v, want the original call value %v",
				lossSentences(last), wantLoss)
		}
	})

	t.Run("selection chain", func(t *testing.T) {
		app := newTestApp(t, false)
		app.Cfg.Limits.MaxEvidenceItems = 1
		ctx := context.Background()
		res, out, err := app.toolIncidentContext(ctx, nil, incidentIn{
			ServiceID: "media",
			Start:     "2026-07-25T02:00:00Z",
			End:       "2026-07-25T03:00:00Z",
		})
		if err != nil {
			t.Fatal(err)
		}
		if res.IsError {
			t.Fatalf("page 1 error: %+v", res.Content)
		}
		first := out.(IncidentContextOut)
		if !first.SelectionTruncated {
			t.Fatal("page 1 is not selection truncated; the test exercises nothing")
		}
		if first.NextCursor == "" {
			t.Fatal("page 1 produced no cursor")
		}
		wantLoss := lossSentences(first)
		var wantSelection string
		for _, w := range wantLoss {
			if strings.Contains(w, "selection omitted") {
				wantSelection = w
			}
		}
		if wantSelection == "" {
			t.Fatal("page 1 states no selection loss warning; the test exercises nothing")
		}
		last := drain(t, app, first, func(t *testing.T, page int, o IncidentContextOut) {
			t.Helper()
			// The selection-loss sentence is equal on every page, including
			// the last one, which delivered every remaining item.
			found := false
			for _, w := range o.Warnings {
				if w == wantSelection {
					found = true
				}
				if strings.Contains(w, "selection omitted") && w != wantSelection {
					t.Fatalf("page %d restates the selection loss as %q, want %q", page, w, wantSelection)
				}
			}
			if !found {
				t.Fatalf("page %d lost the selection loss warning %q", page, wantSelection)
			}
			if !slices.Equal(lossSentences(o), wantLoss) {
				t.Fatalf("page %d loss warnings %v, want the original call value %v",
					page, lossSentences(o), wantLoss)
			}
			checkStale(t, page, o)
		})
		if last.OmittedItems != 0 {
			t.Fatalf("last page omitted_items=%d, want 0", last.OmittedItems)
		}
	})
}

// newLargeLogApp builds an app whose media service binds one loki source. The
// fixture returns four large lines and then two short lines inside the test
// window. An item limit of two keeps the two short newest lines on the first
// response and stores the four large lines, so a page that holds two large
// lines exceeds a byte budget that the first response fits.
func newLargeLogApp(t *testing.T) *App {
	t.Helper()
	t0 := time.Date(2026, 7, 25, 2, 12, 0, 0, time.UTC)
	large := strings.Repeat("x", 6000)
	loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("loki method %s", r.Method)
		}
		values := make([][]string, 0, 6)
		for index := 0; index < 4; index++ {
			at := t0.Add(time.Duration(index) * time.Minute)
			values = append(values, []string{nano(at), fmt.Sprintf("large line %d %s", index, large)})
		}
		for index := 0; index < 2; index++ {
			at := t0.Add(time.Duration(4+index) * time.Minute)
			values = append(values, []string{nano(at), fmt.Sprintf("short line %d", index)})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "streams",
				"result": []map[string]any{{
					"stream": map[string]string{"container": "media"},
					"values": values,
				}},
			},
		})
	}))
	t.Cleanup(loki.Close)
	raw := fmt.Sprintf(`version: 1
limits:
  default_window: 1h
  max_incident_window: 24h
  max_log_lines: 10
  max_evidence_items: 2
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  loki:
    kind: loki
    base_url: %s
services:
  - id: media
    sources:
      loki: { source: loki, selector: '{container="media"}', retention: 24h }
`, loki.URL)
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	return app
}

// TestCursorPagination_IncidentContextPageKeepsByteBudgetFlag checks that an
// incident_context cursor page keeps the byte budget flag and the loss warnings
// of the original call when its own payload exceeds the byte budget. The page
// trim defers the newest items of the page to a later page, so it drops
// nothing: it must not raise byte_budget_truncated and must not add the byte
// budget sentence. has_more and omitted_items state the deferral. The chain
// keeps two short lines on the first response and stores four large lines, so
// every middle page trims one large line and defers it.
func TestCursorPagination_IncidentContextPageKeepsByteBudgetFlag(t *testing.T) {
	app := newLargeLogApp(t)
	ctx := context.Background()
	call := func(cursor string) (IncidentContextOut, *mcp.CallToolResult) {
		t.Helper()
		res, out, err := app.toolIncidentContext(ctx, nil, incidentIn{
			ServiceID: "media",
			Start:     "2026-07-25T02:00:00Z",
			End:       "2026-07-25T03:00:00Z",
			Cursor:    cursor,
		})
		if err != nil {
			t.Fatal(err)
		}
		return out.(IncidentContextOut), res
	}
	lossSentences := func(o IncidentContextOut) []string {
		var out []string
		for _, w := range o.Warnings {
			if strings.Contains(w, "timeline truncated") ||
				strings.Contains(w, "selection omitted") ||
				strings.Contains(w, "byte budget omitted") {
				out = append(out, w)
			}
		}
		return out
	}

	// Measure the chain at a generous budget. The first response keeps the two
	// short newest lines and stores the four large lines. A page holds at most
	// two stored lines.
	app.Cfg.Limits.MaxIncidentBytes = 1 << 20
	first, res := call("")
	if res.IsError {
		t.Fatalf("measurement call error: %+v", res.Content)
	}
	if first.ByteBudgetTruncated {
		t.Fatal("the generous budget trimmed the first response")
	}
	if first.HasMore == nil || !*first.HasMore || first.NextCursor == "" {
		t.Fatal("the first response carries no cursor")
	}
	if len(first.Items) != 2 {
		t.Fatalf("first response holds %d items, want 2", len(first.Items))
	}
	entry := onlyStoreEntry(t, app)
	if len(entry.items) != 4 {
		t.Fatalf("store holds %d items, want 4", len(entry.items))
	}
	sizeFirst := wireSize(first)
	page2, res2 := call(first.NextCursor)
	if res2.IsError {
		t.Fatalf("measurement page error: %+v", res2.Content)
	}
	if len(page2.Items) != 2 {
		t.Fatalf("measurement page holds %d items, want 2", len(page2.Items))
	}
	sizeBoth := wireSize(page2)

	// Set the budget so the first response fits, but a page that holds two
	// large lines does not. One large line plus the metadata still fits. The
	// margin absorbs the length jitter of the RFC3339Nano timestamps, and it
	// stays far below the size of one large line.
	const margin = 128
	app.Cfg.Limits.MaxIncidentBytes = sizeBoth - margin
	if sizeFirst+margin > app.Cfg.Limits.MaxIncidentBytes {
		t.Fatalf("cannot separate the responses: first=%d both=%d", sizeFirst, sizeBoth)
	}

	first, res = call("")
	if res.IsError {
		t.Fatalf("first call error: %+v", res.Content)
	}
	if first.ByteBudgetTruncated {
		t.Fatal("the tuned budget trimmed the first response; the test wants a selection-only loss")
	}
	if first.HasMore == nil || !*first.HasMore || first.NextCursor == "" {
		t.Fatal("the first response carries no cursor")
	}
	wantLoss := lossSentences(first)
	if len(wantLoss) == 0 {
		t.Fatal("the first response states no loss warning; the test exercises nothing")
	}
	for _, w := range first.Warnings {
		if strings.Contains(w, "byte budget omitted") {
			t.Fatalf("the first response states a byte budget loss: %q", w)
		}
	}

	// Drain the chain. Every page keeps the byte budget flag and the loss
	// warnings of the first response, and delivers each stored line once.
	seen := map[string]bool{}
	for _, item := range first.Items {
		seen[item.ID] = true
	}
	delivered := len(first.Items)
	stored := len(entry.items)
	paged := 0
	trimmedPages := 0
	cursor := first.NextCursor
	last := first
	for page := 2; cursor != ""; page++ {
		if page > 8 {
			t.Fatal("drain did not terminate")
		}
		pg, resN := call(cursor)
		if resN.IsError {
			t.Fatalf("page %d error: %+v", page, resN.Content)
		}
		if wireSize(pg) > pg.ByteBudget {
			t.Fatalf("page %d wire size %d exceeds the byte budget %d",
				page, wireSize(pg), pg.ByteBudget)
		}
		if pg.ByteBudgetTruncated != first.ByteBudgetTruncated {
			t.Fatalf("page %d byte_budget_truncated=%v, want %v: the page trim defers items, it drops nothing",
				page, pg.ByteBudgetTruncated, first.ByteBudgetTruncated)
		}
		if !slices.Equal(lossSentences(pg), wantLoss) {
			t.Fatalf("page %d loss warnings %v, want the original call value %v",
				page, lossSentences(pg), wantLoss)
		}
		remaining := stored - paged
		if len(pg.Items) < min(2, remaining) {
			trimmedPages++
		}
		for _, item := range pg.Items {
			if seen[item.ID] {
				t.Fatalf("page %d repeats item %s", page, item.ID)
			}
			seen[item.ID] = true
			delivered++
			paged++
		}
		last = pg
		cursor = pg.NextCursor
	}
	if trimmedPages == 0 {
		t.Fatal("no page trimmed its payload; the test exercises nothing")
	}
	if delivered != 2+stored {
		t.Fatalf("the chain delivered %d items, want %d", delivered, 2+stored)
	}
	if last.HasMore != nil && *last.HasMore {
		t.Fatal("last page has_more=true")
	}
	if last.NextCursor != "" {
		t.Fatal("last page carries a next_cursor")
	}
	if last.OmittedItems != 0 {
		t.Fatalf("last page omitted_items=%d, want 0", last.OmittedItems)
	}
}

// TestCursorPagination_PageTrimKeepsByteBudgetFlag checks that a search_logs
// and a failed_crons page keep the byte budget flag of the original call when
// their own payload exceeds the byte budget. The page trim defers the newest
// item of the page to a later page, so it drops nothing: it must not raise the
// flag, and has_more with omitted_items state the deferral. Each subtest
// stores two items whose newest item is much larger, then sets a budget that
// fits the newest item alone but not both items.
func TestCursorPagination_PageTrimKeepsByteBudgetFlag(t *testing.T) {
	base := time.Date(2026, 7, 25, 2, 0, 0, 0, time.UTC)
	small := evidence.Item{
		ID: "small", Source: evidence.SourceLoki, Kind: evidence.KindLogLine,
		ObservedAt: base, RetrievedAt: base, Summary: "small line",
	}
	large := evidence.Item{
		ID: "large", Source: evidence.SourceLoki, Kind: evidence.KindLogLine,
		ObservedAt: base.Add(time.Minute), RetrievedAt: base,
		Summary: "large line " + strings.Repeat("x", 4000),
	}

	t.Run("search_logs", func(t *testing.T) {
		app := newTestApp(t, false)
		ctx := context.Background()
		entry := &pageEntry{
			binding: cursorPayload{Tool: "search_logs", Scope: "service:media"},
			items:   []evidence.Item{small, large},
			sources: []evidence.SourceOutcome{{
				SourceName: "loki", Kind: evidence.SourceLoki, Status: "ok",
				ItemCount: 2, Complete: true,
			}},
			meta: &searchLogsPageMeta{
				ServiceID:      "media",
				EffectiveStart: "2026-07-25T02:00:00Z",
				EffectiveEnd:   "2026-07-25T03:00:00Z",
				Complete:       true,
				SourceComplete: true,
				Limit:          2,
			},
		}
		cursor := signStoreCursor(t, app, entry, 1, 0)
		call := func(cur string) SearchLogsOut {
			t.Helper()
			res, out, err := app.toolSearchLogs(ctx, nil, searchLogsIn{ServiceID: "media", Cursor: cur})
			if err != nil {
				t.Fatal(err)
			}
			if res.IsError {
				t.Fatalf("page error: %+v", res.Content)
			}
			return out.(SearchLogsOut)
		}
		// Measure the two-item page and the tail page at a generous budget.
		app.Cfg.Limits.MaxIncidentBytes = 1 << 20
		both := call(cursor)
		if len(both.Items) != 2 {
			t.Fatalf("measurement page holds %d items, want 2", len(both.Items))
		}
		sizeBoth := wireSize(both)
		tail := call(signStoreCursor(t, app, entry, 2, 1))
		if len(tail.Items) != 1 || tail.Items[0].ID != "large" {
			t.Fatalf("measurement tail holds %+v, want the large item", tail.Items)
		}
		sizeTail := wireSize(tail)
		if sizeBoth <= sizeTail+64 {
			t.Fatalf("cannot separate the pages: both=%d tail=%d", sizeBoth, sizeTail)
		}
		app.Cfg.Limits.MaxIncidentBytes = sizeTail + 64

		// Page 1 trims the large item and defers it. It keeps the flag of the
		// original call, which this entry stores as false.
		page1 := call(cursor)
		if len(page1.Items) != 1 || page1.Items[0].ID != "small" {
			t.Fatalf("page 1 holds %+v, want the small item", page1.Items)
		}
		if page1.HasMore == nil || !*page1.HasMore {
			t.Fatal("page 1 has_more=false, want true (the deferred item remains)")
		}
		if page1.OmittedItems != 1 {
			t.Fatalf("page 1 omitted_items=%d, want 1 (the deferred item)", page1.OmittedItems)
		}
		if page1.ByteBudgetTruncated {
			t.Fatal("page 1 byte_budget_truncated=true, want false (the trim defers, it drops nothing)")
		}
		if page1.NextCursor == "" {
			t.Fatal("page 1 carries no next_cursor for the deferred item")
		}

		// Page 2 delivers the deferred item and keeps the same flag.
		page2 := call(page1.NextCursor)
		if len(page2.Items) != 1 || page2.Items[0].ID != "large" {
			t.Fatalf("page 2 holds %+v, want the deferred large item", page2.Items)
		}
		if page2.HasMore != nil && *page2.HasMore {
			t.Fatal("page 2 has_more=true, want false (last page)")
		}
		if page2.ByteBudgetTruncated != page1.ByteBudgetTruncated {
			t.Fatalf("page 2 byte_budget_truncated=%v, want the page 1 value %v",
				page2.ByteBudgetTruncated, page1.ByteBudgetTruncated)
		}
	})

	t.Run("failed_crons", func(t *testing.T) {
		app := newTestApp(t, false)
		ctx := context.Background()
		cronSmall := small
		cronSmall.Source = evidence.SourceHealthchecks
		cronSmall.Kind = evidence.KindCronCheck
		cronLarge := large
		cronLarge.Source = evidence.SourceHealthchecks
		cronLarge.Kind = evidence.KindCronCheck
		entry := &pageEntry{
			binding: cursorPayload{Tool: "failed_crons", Scope: "service:media"},
			items:   []evidence.Item{cronSmall, cronLarge},
			sources: []evidence.SourceOutcome{{
				SourceName: "healthchecks", Kind: evidence.SourceHealthchecks, Status: "ok",
				ItemCount: 2, Complete: true,
			}},
			meta: &failedCronsPageMeta{
				EffectiveStart: "2026-07-25T02:00:00Z",
				EffectiveEnd:   "2026-07-25T03:00:00Z",
				Complete:       true,
				SourceComplete: true,
				Status:         "ok",
			},
		}
		cursor := signStoreCursor(t, app, entry, 1, 0)
		call := func(cur string) FailedCronsOut {
			t.Helper()
			res, out, err := app.toolFailedCrons(ctx, nil, failedCronsIn{ServiceID: "media", Cursor: cur})
			if err != nil {
				t.Fatal(err)
			}
			if res.IsError {
				t.Fatalf("page error: %+v", res.Content)
			}
			return out.(FailedCronsOut)
		}
		// Measure the two-item page and the tail page at a generous budget.
		app.Cfg.Limits.MaxIncidentBytes = 1 << 20
		both := call(cursor)
		if len(both.Items) != 2 {
			t.Fatalf("measurement page holds %d items, want 2", len(both.Items))
		}
		sizeBoth := wireSize(both)
		tail := call(signStoreCursor(t, app, entry, 2, 1))
		if len(tail.Items) != 1 || tail.Items[0].ID != "large" {
			t.Fatalf("measurement tail holds %+v, want the large item", tail.Items)
		}
		sizeTail := wireSize(tail)
		if sizeBoth <= sizeTail+64 {
			t.Fatalf("cannot separate the pages: both=%d tail=%d", sizeBoth, sizeTail)
		}
		app.Cfg.Limits.MaxIncidentBytes = sizeTail + 64

		// Page 1 trims the large item and defers it. It keeps the flag of the
		// original call, which this entry stores as false.
		page1 := call(cursor)
		if len(page1.Items) != 1 || page1.Items[0].ID != "small" {
			t.Fatalf("page 1 holds %+v, want the small item", page1.Items)
		}
		if page1.HasMore == nil || !*page1.HasMore {
			t.Fatal("page 1 has_more=false, want true (the deferred item remains)")
		}
		if page1.OmittedItems != 1 {
			t.Fatalf("page 1 omitted_items=%d, want 1 (the deferred item)", page1.OmittedItems)
		}
		if page1.ByteBudgetTruncated {
			t.Fatal("page 1 byte_budget_truncated=true, want false (the trim defers, it drops nothing)")
		}
		if page1.NextCursor == "" {
			t.Fatal("page 1 carries no next_cursor for the deferred item")
		}

		// Page 2 delivers the deferred item and keeps the same flag.
		page2 := call(page1.NextCursor)
		if len(page2.Items) != 1 || page2.Items[0].ID != "large" {
			t.Fatalf("page 2 holds %+v, want the deferred large item", page2.Items)
		}
		if page2.HasMore != nil && *page2.HasMore {
			t.Fatal("page 2 has_more=true, want false (last page)")
		}
		if page2.ByteBudgetTruncated != page1.ByteBudgetTruncated {
			t.Fatalf("page 2 byte_budget_truncated=%v, want the page 1 value %v",
				page2.ByteBudgetTruncated, page1.ByteBudgetTruncated)
		}
	})
}
