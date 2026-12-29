package mcpserver

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

func trimFixture(count int) []evidence.Item {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	sources := []evidence.SourceKind{evidence.SourceNtfy, evidence.SourceNtfy, evidence.SourceLoki, evidence.SourceNtfy, evidence.SourceGatus}
	items := make([]evidence.Item, count)
	for index := range items {
		items[index] = evidence.Item{
			ID: fmt.Sprintf("ev_%04d", index), ServiceID: "app", Source: sources[index%len(sources)],
			Kind: evidence.KindNotification, ObservedAt: at.Add(time.Duration(index) * time.Second), RetrievedAt: at.Add(time.Hour),
			Summary: strings.Repeat(`a "quoted" <line> `, 1+index*7%23), Severity: evidence.SeverityInfo,
			Attributes: map[string]any{"position": index},
		}
	}
	return items
}

func itemIDs(items []evidence.Item) string {
	out := make([]string, len(items))
	for index, item := range items {
		out[index] = item.ID
	}
	return strings.Join(out, ",")
}

// This test detects a trim that keeps fewer or other items than a trim that
// measures the response again after each dropped item.
func TestTrimKeepsTheItemsOfASingleStepTrim(t *testing.T) {
	const count = 40
	for budget := 8 << 10; budget <= 40<<10; budget += 3011 {
		want := SearchLogsOut{Items: trimFixture(count), ByteBudget: budget}
		for finalizeSearchLogsSize(&want) > budget && len(want.Items) > 0 {
			want.Items = want.Items[1:]
			want.OmittedItems++
			want.ByteBudgetTruncated = true
		}
		got := SearchLogsOut{Items: trimFixture(count), ByteBudget: budget}
		for finalizeSearchLogsSize(&got) > budget && len(got.Items) > 0 {
			kept, dropped := dropOldest(got.Items, got.ByteSize-budget)
			got.Items = kept
			got.OmittedItems += dropped
			got.ByteBudgetTruncated = true
		}
		if itemIDs(got.Items) != itemIDs(want.Items) || got.OmittedItems != want.OmittedItems || got.ByteSize != want.ByteSize {
			t.Fatalf("budget %d: kept %d omitted %d size %d, want %d, %d, %d", budget,
				len(got.Items), got.OmittedItems, got.ByteSize, len(want.Items), want.OmittedItems, want.ByteSize)
		}

		newBundle := func() evidence.Bundle {
			return evidence.Bundle{ServiceID: "app", Items: trimFixture(count), ByteBudget: budget, Sources: []evidence.SourceOutcome{
				{Kind: evidence.SourceNtfy, SourceName: "ntfy", Status: "ok", ItemCount: 24},
				{Kind: evidence.SourceLoki, SourceName: "loki", Status: "ok", ItemCount: 8},
				{Kind: evidence.SourceGatus, SourceName: "gatus", Status: "ok", ItemCount: 8},
			}}
		}
		single := newBundle()
		single.DeliveryComplete = true
		RebuildCompactDerived(builtinCatalog(), &single, count)
		for single.ByteSize > budget && len(single.Items) > 0 {
			drop, _ := dropCandidate(single.Items)
			single.Items = append(single.Items[:drop], single.Items[drop+1:]...)
			single.OmittedItems++
			single.ByteBudgetTruncated, single.Truncated, single.DeliveryComplete = true, true, false
			RebuildCompactDerived(builtinCatalog(), &single, count)
		}
		fast := newBundle()
		if err := finalizeIncidentResponse(builtinCatalog(), &fast, count); err != nil {
			t.Fatal(err)
		}
		if itemIDs(fast.Items) != itemIDs(single.Items) || fast.OmittedItems != single.OmittedItems || fast.ByteSize != single.ByteSize {
			t.Fatalf("incident budget %d: kept %d omitted %d size %d, want %d, %d, %d", budget,
				len(fast.Items), fast.OmittedItems, fast.ByteSize, len(single.Items), single.OmittedItems, single.ByteSize)
		}
	}
}

// This test detects a trim that encodes the response for each dropped item. The
// number of passes must grow with the logarithm of the excess.
func TestTrimNeedsFewPasses(t *testing.T) {
	out := SearchLogsOut{Items: trimFixture(1000), ByteBudget: 8 << 10}
	passes := 0
	for finalizeSearchLogsSize(&out) > out.ByteBudget && len(out.Items) > 0 {
		out.Items, _ = dropOldest(out.Items, out.ByteSize-out.ByteBudget)
		passes++
	}
	if passes > 20 {
		t.Fatalf("passes=%d, want 20 or fewer", passes)
	}
}

// This test detects a byte budget that fails when the source metadata alone
// exceeds it, instead of dropping full source outcomes first. A complete
// outcome goes first and a failed one goes last, because a failure has the
// most detail.
func TestTrimDropsSourceOutcomesBeforeFailing(t *testing.T) {
	newBundle := func(budget int) evidence.Bundle {
		return evidence.Bundle{
			ServiceID:  "app",
			ByteBudget: budget,
			Sources: []evidence.SourceOutcome{
				{Kind: evidence.SourceNtfy, SourceName: "ntfy", Status: "ok", Complete: true, ItemCount: 1},
				{Kind: evidence.SourceLoki, SourceName: "loki", Status: "ok", Complete: true, ItemCount: 1},
				{Kind: evidence.SourceGatus, SourceName: "gatus", Status: "ok", Complete: false, Reason: "retention_limited", ItemCount: 1},
			},
		}
	}

	// Measure the metadata with all outcomes and with one outcome dropped.
	full := newBundle(1 << 20)
	RebuildCompactDerived(builtinCatalog(), &full, 0)
	fullSize := full.ByteSize

	oneDropped := newBundle(1 << 20)
	oneDropped.Sources = oneDropped.Sources[1:]
	RebuildCompactDerived(builtinCatalog(), &oneDropped, 0)
	droppedSize := oneDropped.ByteSize

	if fullSize <= droppedSize {
		t.Fatalf("a dropped outcome costs no bytes: full=%d dropped=%d", fullSize, droppedSize)
	}

	// A budget between the two sizes must drop an outcome and succeed.
	budget := droppedSize + (fullSize-droppedSize)/2
	bundle := newBundle(budget)
	if err := finalizeIncidentResponse(builtinCatalog(), &bundle, 0); err != nil {
		t.Fatalf("budget %d (full=%d dropped=%d): %v", budget, fullSize, droppedSize, err)
	}
	if bundle.ByteSize > budget {
		t.Fatalf("byte_size=%d exceeds budget=%d", bundle.ByteSize, budget)
	}
	if !bundle.ByteBudgetTruncated {
		t.Fatalf("byte_budget_truncated is false, want true after dropping")
	}
	if len(bundle.Sources) >= 3 {
		t.Fatalf("sources=%d, want fewer than 3 after dropping", len(bundle.Sources))
	}
	// The trim dropped full outcomes and no item, so the warning names the
	// outcomes and does not claim omitted evidence.
	joined := strings.Join(bundle.Warnings, "\n")
	if !strings.Contains(joined, "byte budget omitted source outcomes") {
		t.Fatalf("warnings=%q, want the source outcome warning", joined)
	}
	if strings.Contains(joined, "byte budget omitted retrieved evidence") {
		t.Fatalf("warnings=%q, must not claim omitted evidence when no item was dropped", joined)
	}

	// A budget below the size of one outcome must still fail closed. The
	// function drops every outcome first, so the budget must also fit the
	// empty bundle fields.
	empty := newBundle(1 << 20)
	empty.Sources = nil
	RebuildCompactDerived(builtinCatalog(), &empty, 0)
	tooSmall := newBundle(empty.ByteSize - 1)
	tooSmall.Sources = tooSmall.Sources[:1]
	if err := finalizeIncidentResponse(builtinCatalog(), &tooSmall, 0); err == nil {
		t.Fatalf("budget %d below the empty bundle (%d bytes) must fail", empty.ByteSize-1, empty.ByteSize)
	}
}
