package mcpserver

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// This test detects a byte_size fixed point that ignores the decimal digits of
// its own value. The measured size grows by one byte when the written value
// gains a digit, so the loop must cross the digit boundary and settle on a
// value that already counts its own digits.
func TestSettledWireSizeDigitGrowth(t *testing.T) {
	t.Run("settles below the boundary", func(t *testing.T) {
		written := 0
		// 996 fixed bytes plus one byte per digit of the written value.
		measure := func() int { return 996 + len(strconv.Itoa(written)) }
		got := settledWireSize(measure, func(size int) { written = size })
		if got != 999 {
			t.Fatalf("settled size=%d, want 999", got)
		}
		if measured := measure(); measured != got {
			t.Fatalf("final measurement=%d differs from the written value %d", measured, got)
		}
	})
	t.Run("crosses the digit boundary", func(t *testing.T) {
		written := 0
		// 997 fixed bytes plus one byte per digit of the written value. The
		// first candidate 998 gains a digit when it is written, so the fixed
		// point moves past 999 to 1001.
		measure := func() int { return 997 + len(strconv.Itoa(written)) }
		got := settledWireSize(measure, func(size int) { written = size })
		if got != 1001 {
			t.Fatalf("settled size=%d, want 1001", got)
		}
		if measured := measure(); measured != got {
			t.Fatalf("final measurement=%d differs from the written value %d", measured, got)
		}
	})
}

// equalTimeFixture builds a bundle whose items all share one timestamp. The
// order field and the identifiers differ, so the documented timeline order
// decides the selection.
func equalTimeFixture() evidence.Bundle {
	at := time.Unix(1_800_000_000, 0).UTC()
	bundle := evidence.Bundle{ServiceID: "svc"}
	order := 0
	for _, source := range []evidence.SourceKind{evidence.SourceGatus, evidence.SourceLoki} {
		for line := 0; line < 2; line++ {
			bundle.Items = append(bundle.Items, evidence.Item{
				ID:         fmt.Sprintf("%s-%d", source, line),
				ServiceID:  "svc",
				Source:     source,
				SourceID:   "src",
				ObservedAt: at,
				Summary:    "same time",
				Severity:   evidence.SeverityInfo,
				Attributes: map[string]any{"line": strings.Repeat("x", 50)},
				Order:      order,
			})
			order++
		}
	}
	bundle.Sources = []evidence.SourceOutcome{
		{Kind: evidence.SourceGatus, Status: "ok", ItemCount: 2, Complete: true},
		{Kind: evidence.SourceLoki, Status: "ok", ItemCount: 2, Complete: true},
	}
	return bundle
}

// This test detects a compact selection that depends on the input order or on
// a map iteration when items share one timestamp. Equal timestamps must follow
// the documented timeline order, keep the per-source reservation, and repeat
// across calls.
func TestCompactIncidentEqualTimestamps(t *testing.T) {
	first, err := compactIncident(builtinCatalog(), equalTimeFixture(), 3, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	second, err := compactIncident(builtinCatalog(), equalTimeFixture(), 3, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if itemIDs(first.Items) != itemIDs(second.Items) {
		t.Fatalf("selection changed between calls: %s then %s", itemIDs(first.Items), itemIDs(second.Items))
	}

	// A reversed input order must not change the selection.
	reversed := equalTimeFixture()
	for left, right := 0, len(reversed.Items)-1; left < right; left, right = left+1, right-1 {
		reversed.Items[left], reversed.Items[right] = reversed.Items[right], reversed.Items[left]
	}
	third, err := compactIncident(builtinCatalog(), reversed, 3, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if itemIDs(first.Items) != itemIDs(third.Items) {
		t.Fatalf("selection depends on the input order: %s then %s", itemIDs(first.Items), itemIDs(third.Items))
	}

	if len(first.Items) != 3 {
		t.Fatalf("items=%d, want 3", len(first.Items))
	}
	// The per-source reservation keeps one item of each contributing source.
	sources := map[evidence.SourceKind]int{}
	for _, item := range first.Items {
		sources[item.Source]++
	}
	if sources[evidence.SourceGatus] != 1 || sources[evidence.SourceLoki] != 2 {
		t.Fatalf("per-source reservation failed: %+v", sources)
	}
	// The retained items keep the documented timeline order.
	sorted := append([]evidence.Item(nil), first.Items...)
	evidence.SortItems(sorted)
	if itemIDs(sorted) != itemIDs(first.Items) {
		t.Fatalf("retained items are not in timeline order: %s", itemIDs(first.Items))
	}
}

// omittedSourceFixture builds a bundle whose loki lines put the byte-budget
// transitions at or above the documented minimum budget of 8192 bytes. One
// gatus item and six loki items keep the budget scan short.
func omittedSourceFixture() evidence.Bundle {
	t0 := time.Unix(1_800_000_000, 0).UTC()
	items := []evidence.Item{{
		ID: "gatus-1", Source: evidence.SourceGatus, SourceID: "api",
		ObservedAt: t0, Summary: "gatus success", Severity: evidence.SeverityInfo,
		Attributes: map[string]any{"line": strings.Repeat("g", 200)},
	}}
	for index := 0; index < 6; index++ {
		items = append(items, evidence.Item{
			ID: fmt.Sprintf("loki-%02d", index), Source: evidence.SourceLoki,
			SourceID: "container=api", ObservedAt: t0.Add(time.Duration(index+1) * time.Second),
			Summary: "loki line", Severity: evidence.SeverityInfo,
			Attributes: map[string]any{"line": strings.Repeat("é", 1500)},
		})
	}
	return evidence.Bundle{
		ServiceID: "svc",
		Items:     items,
		Sources: []evidence.SourceOutcome{
			{Kind: evidence.SourceGatus, Status: "ok", ItemCount: 1, Complete: true},
			{Kind: evidence.SourceLoki, Status: "ok", ItemCount: 6, Complete: true},
		},
		Complete: true,
	}
}

// This test detects a compact response that hides a source whose items the
// byte budget omitted. Every contributing source without a retained item must
// appear in omitted_sources, and no other source may appear there. The scan
// covers only budgets that the loader accepts, from the documented minimum of
// 8192 bytes to the full response size. It must meet a budget that omits a
// whole source while it keeps another, so the checks cannot pass vacuously.
func TestCompactIncidentOmittedSources(t *testing.T) {
	full, err := compactIncident(builtinCatalog(), omittedSourceFixture(), 100, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	partial := false
	oneItemBudget := 0
	for budget := 8192; budget <= full.ByteSize; budget += 256 {
		bundle := omittedSourceFixture()
		got, err := compactIncident(builtinCatalog(), bundle, 100, budget)
		if err != nil {
			t.Fatalf("budget %d: %v", budget, err)
		}
		retained := map[evidence.SourceKind]bool{}
		for _, item := range got.Items {
			retained[item.Source] = true
		}
		contributed := map[evidence.SourceKind]bool{}
		for _, source := range bundle.Sources {
			if source.ItemCount > 0 {
				contributed[source.Kind] = true
			}
		}
		for _, kind := range got.OmittedSources {
			if retained[evidence.SourceKind(kind)] {
				t.Fatalf("budget %d: omitted source %s keeps a retained item", budget, kind)
			}
			if !contributed[evidence.SourceKind(kind)] {
				t.Fatalf("budget %d: omitted source %s contributed no item", budget, kind)
			}
		}
		for kind := range contributed {
			if !retained[kind] && !slices.Contains(got.OmittedSources, string(kind)) {
				t.Fatalf("budget %d: source %s lost all its items but is not omitted", budget, kind)
			}
		}
		if len(got.OmittedSources) > 0 && len(got.Items) > 0 {
			partial = true
		}
		if len(got.Items) == 1 && oneItemBudget == 0 {
			oneItemBudget = budget
		}
	}
	if !partial {
		t.Fatal("no budget omitted a whole source while it kept another")
	}
	if oneItemBudget == 0 {
		t.Fatal("no loadable budget kept exactly one item")
	}

	// At the searched one-item budget, the drop order removes the oldest
	// source first and keeps the newest item of the other source.
	bundle := omittedSourceFixture()
	got, err := compactIncident(builtinCatalog(), bundle, 100, oneItemBudget)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 1 || got.Items[0].Source != evidence.SourceLoki {
		t.Fatalf("retained items=%v, want one loki item", itemIDs(got.Items))
	}
	if len(got.OmittedSources) != 1 || got.OmittedSources[0] != string(evidence.SourceGatus) {
		t.Fatalf("omitted sources=%v, want [gatus]", got.OmittedSources)
	}
	// The omission report repeats across calls.
	again, err := compactIncident(builtinCatalog(), bundle, 100, oneItemBudget)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.OmittedSources, ",") != strings.Join(again.OmittedSources, ",") {
		t.Fatalf("omitted sources changed between calls: %v then %v", got.OmittedSources, again.OmittedSources)
	}
}
