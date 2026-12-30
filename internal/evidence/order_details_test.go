package evidence

import (
	"slices"
	"testing"
	"time"
)

// checkOrderDetails asserts the whole order detail result of one timeline.
func checkOrderDetails(t *testing.T, items []Item, wantConfidence string, wantPairs int, wantRefs []UncertainOrderRef, wantTruncated bool) {
	t.Helper()
	confidence, pairs, refs, truncated := OrderDetails(items)
	if confidence != wantConfidence || pairs != wantPairs || truncated != wantTruncated || !slices.Equal(refs, wantRefs) {
		t.Fatalf("OrderDetails=%s/%d/%v/%v, want %s/%d/%v/%v",
			confidence, pairs, refs, truncated, wantConfidence, wantPairs, wantRefs, wantTruncated)
	}
	// The pre-existing count API must agree with the combined pass.
	label, count := OrderConfidence(items)
	if label != confidence || count != pairs {
		t.Fatalf("OrderConfidence=%s/%d, OrderDetails=%s/%d", label, count, confidence, pairs)
	}
	for _, ref := range refs {
		if ref.Earlier < 0 || ref.Earlier >= ref.Later || ref.Later >= len(items) {
			t.Fatalf("ref=%+v outside the items array of %d items", ref, len(items))
		}
	}
}

// This test detects an uncertain-order reference list that names the wrong
// items, misses an uncertain comparison, or invents one for a certain pair.
// The references use positions in the sorted items array, never random ids.
func TestOrderDetails(t *testing.T) {
	read := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	at := read.Add(-time.Minute)

	t.Run("no items gives no refs", func(t *testing.T) {
		checkOrderDetails(t, nil, OrderConfidenceExact, 0, nil, false)
	})

	t.Run("one item gives no refs", func(t *testing.T) {
		items := []Item{
			{ID: "a", Source: SourceLoki, ObservedAt: at, RetrievedAt: read},
		}
		checkOrderDetails(t, items, OrderConfidenceExact, 0, nil, false)
	})

	t.Run("exact times far apart give no refs", func(t *testing.T) {
		items := []Item{
			{ID: "l1", Source: SourceLoki, ObservedAt: at, RetrievedAt: read},
			{ID: "g1", Source: SourceGatus, ObservedAt: at.Add(time.Minute), RetrievedAt: read,
				Attributes: map[string]any{"source_time_known": true}},
		}
		checkOrderDetails(t, items, OrderConfidenceExact, 0, nil, false)
	})

	t.Run("exact times within tolerance give one ref", func(t *testing.T) {
		items := []Item{
			{ID: "l1", Source: SourceLoki, ObservedAt: at, RetrievedAt: read},
			{ID: "g1", Source: SourceGatus, ObservedAt: at.Add(3 * time.Second), RetrievedAt: read,
				Attributes: map[string]any{"source_time_known": true}},
		}
		checkOrderDetails(t, items, OrderConfidenceApproximate, 1,
			[]UncertainOrderRef{{Earlier: 0, Later: 1}}, false)
	})

	t.Run("equal cross-source times give one ref", func(t *testing.T) {
		items := []Item{
			{ID: "g1", Source: SourceGatus, ObservedAt: at, RetrievedAt: read,
				Attributes: map[string]any{"source_time_known": true}},
			{ID: "l1", Source: SourceLoki, ObservedAt: at, RetrievedAt: read},
		}
		SortItems(items)
		checkOrderDetails(t, items, OrderConfidenceApproximate, 1,
			[]UncertainOrderRef{{Earlier: 0, Later: 1}}, false)
	})

	// Clock skew: a future-dated exact time has no usable bound, so its order
	// against every earlier item of another source is uncertain. The list
	// names each of those comparisons, not only the earliest one.
	t.Run("clock skew names every uncertain comparison", func(t *testing.T) {
		items := []Item{
			{ID: "g1", Source: SourceGatus, ObservedAt: read.Add(30 * time.Second), RetrievedAt: read,
				Attributes: map[string]any{"source_time_known": true}},
			{ID: "l1", Source: SourceLoki, ObservedAt: at, RetrievedAt: read},
			{ID: "l2", Source: SourceLoki, ObservedAt: at.Add(10 * time.Second), RetrievedAt: read},
		}
		SortItems(items)
		// After sorting: l1 (at), l2 (at+10s), g1 (read+30s, future-dated).
		// l1 and l2 share one read, so their mutual order is certain. g1 is
		// uncertain relative to both, so the list names both comparisons.
		checkOrderDetails(t, items, OrderConfidenceApproximate, 1,
			[]UncertainOrderRef{{Earlier: 0, Later: 2}, {Earlier: 1, Later: 2}}, false)
	})

	// Missing zone: a low-confidence time has a 14-hour uncertainty bound.
	t.Run("missing zone widens the uncertainty reach", func(t *testing.T) {
		items := []Item{
			{ID: "l1", Source: SourceLoki, ObservedAt: at, RetrievedAt: read},
			{ID: "g1", Source: SourceGatus, ObservedAt: at.Add(20 * time.Second), RetrievedAt: read,
				Attributes: map[string]any{"source_time_known": true}},
			{ID: "g2", Source: SourceGatus, ObservedAt: at.Add(40 * time.Second), RetrievedAt: read,
				Attributes: map[string]any{"source_time_known": true, "source_zone_known": false}},
		}
		// g2 has a 14h uncertainty, so its low bound reaches back past l1.
		// g2 is uncertain relative to l1 (different source). g1 is exact and
		// 20s after l1, which is above FutureTolerance, so g1 is certain
		// relative to l1. g1 and g2 share one read.
		checkOrderDetails(t, items, OrderConfidenceApproximate, 1,
			[]UncertainOrderRef{{Earlier: 0, Later: 2}}, false)
	})

	// Collection-derived times have no bound, so they reach every later item.
	t.Run("collection-derived time reaches later sources", func(t *testing.T) {
		items := []Item{
			{ID: "d1", Source: SourceDocker, ObservedAt: at, RetrievedAt: read},
			{ID: "l1", Source: SourceLoki, ObservedAt: at.Add(10 * time.Second), RetrievedAt: read},
			{ID: "l2", Source: SourceLoki, ObservedAt: at.Add(20 * time.Second), RetrievedAt: read},
		}
		// d1 is collection-derived (unbounded). l1 and l2 are each uncertain
		// relative to d1. l1 and l2 share the same source and clock, so their
		// order is certain.
		checkOrderDetails(t, items, OrderConfidenceApproximate, 2,
			[]UncertainOrderRef{{Earlier: 0, Later: 1}, {Earlier: 0, Later: 2}}, false)
	})

	// The clock-skew gallery shape: two zone-less check times against two
	// exact log lines. Each log line is uncertain against each check time,
	// so the list names four comparisons. A list that keeps only one earlier
	// item per later item drops the comparison of the first log line against
	// the second check time.
	t.Run("zone-less checks name every uncertain comparison", func(t *testing.T) {
		day := time.Date(2026, 7, 25, 3, 0, 0, 0, time.UTC)
		stamp := func(hour, minute int) time.Time {
			return time.Date(2026, 7, 25, hour, minute, 0, 0, time.UTC)
		}
		zoneLess := map[string]any{"source_time_known": true, "source_zone_known": false}
		items := []Item{
			{ID: "g1", Source: SourceGatus, ObservedAt: stamp(2, 5), RetrievedAt: day, Attributes: zoneLess},
			{ID: "l1", Source: SourceLoki, ObservedAt: stamp(2, 11), RetrievedAt: day},
			{ID: "l2", Source: SourceLoki, ObservedAt: stamp(2, 13), RetrievedAt: day},
			{ID: "g2", Source: SourceGatus, ObservedAt: stamp(2, 14), RetrievedAt: day, Attributes: zoneLess},
		}
		SortItems(items)
		checkOrderDetails(t, items, OrderConfidenceApproximate, 3,
			[]UncertainOrderRef{
				{Earlier: 0, Later: 1},
				{Earlier: 0, Later: 2},
				{Earlier: 1, Later: 3},
				{Earlier: 2, Later: 3},
			}, false)
	})

	// A cache hit keeps the original observed_at and retrieved_at and only
	// marks freshness and the cache read time. The time quality model reads
	// neither mark, so the refs stay the same as for the stored items. The
	// test round-trips the items through the real cache, so a cache that
	// advanced retrieved_at would change the refs of the future-dated item
	// and fail here.
	t.Run("cache hit keeps the same refs", func(t *testing.T) {
		direct := []Item{
			{ID: "l1", Source: SourceLoki, ObservedAt: at, RetrievedAt: read},
			{ID: "g1", Source: SourceGatus, ObservedAt: read.Add(30 * time.Second), RetrievedAt: read,
				Attributes: map[string]any{"source_time_known": true}},
		}
		SortItems(direct)
		cache := NewCache(time.Minute, 8, 1<<20)
		cache.PutAll(direct)
		cached := make([]Item, 0, len(direct))
		for _, item := range direct {
			got, ok := cache.Get(item.ID)
			if !ok {
				t.Fatalf("cache Get(%q) missed a stored item", item.ID)
			}
			if got.Freshness != FreshnessCached || got.CacheReadAt == nil {
				t.Fatalf("cache Get(%q) did not mark the hit: %+v", item.ID, got)
			}
			if !got.ObservedAt.Equal(item.ObservedAt) || !got.RetrievedAt.Equal(item.RetrievedAt) {
				t.Fatalf("cache Get(%q) changed the times: %+v", item.ID, got)
			}
			cached = append(cached, got)
		}
		SortItems(cached)
		wantConfidence, wantPairs, wantRefs, wantTruncated := OrderDetails(direct)
		checkOrderDetails(t, cached, wantConfidence, wantPairs, wantRefs, wantTruncated)
	})

	// Random opaque IDs must not decide the published order or the refs.
	t.Run("random ids do not change the refs", func(t *testing.T) {
		base := []Item{
			{Source: SourceDocker, ObservedAt: at, RetrievedAt: read},
			{Source: SourceLoki, ObservedAt: at.Add(10 * time.Second), RetrievedAt: read},
		}
		first := make([]Item, len(base))
		second := make([]Item, len(base))
		for i := range base {
			first[i] = base[i]
			first[i].ID = NewOpaqueID("ev")
			second[i] = base[i]
			second[i].ID = NewOpaqueID("ev")
		}
		SortItems(first)
		SortItems(second)
		confidenceA, pairsA, refsA, truncatedA := OrderDetails(first)
		confidenceB, pairsB, refsB, truncatedB := OrderDetails(second)
		if confidenceA != confidenceB || pairsA != pairsB || truncatedA != truncatedB || !slices.Equal(refsA, refsB) {
			t.Fatalf("first=%s/%d/%v/%v second=%s/%d/%v/%v, want equal",
				confidenceA, pairsA, refsA, truncatedA, confidenceB, pairsB, refsB, truncatedB)
		}
	})

	// The ref list is bounded. More uncertain comparisons than the bound
	// produce exactly the bound in timeline order and mark the truncation, so
	// a client can tell a complete list from a cut one.
	t.Run("refs stay within the bound and flag the truncation", func(t *testing.T) {
		items := make([]Item, 0, MaxUncertainOrderRefs+11)
		// One collection-derived item followed by many exact items of another
		// source. Every exact item is uncertain relative to the first.
		items = append(items, Item{ID: "d0", Source: SourceDocker, ObservedAt: at, RetrievedAt: read})
		for i := 0; i < MaxUncertainOrderRefs+10; i++ {
			items = append(items, Item{
				ID:          NewOpaqueID("ev"),
				Source:      SourceLoki,
				ObservedAt:  at.Add(time.Duration(i+1) * time.Second),
				RetrievedAt: read,
			})
		}
		confidence, pairs, refs, truncated := OrderDetails(items)
		if confidence != OrderConfidenceApproximate {
			t.Fatalf("confidence=%s, want approximate", confidence)
		}
		if pairs != MaxUncertainOrderRefs+10 {
			t.Fatalf("pairs=%d, want %d", pairs, MaxUncertainOrderRefs+10)
		}
		if !truncated {
			t.Fatal("truncated=false, want true (more comparisons than the bound)")
		}
		if len(refs) != MaxUncertainOrderRefs {
			t.Fatalf("len(refs)=%d, want %d", len(refs), MaxUncertainOrderRefs)
		}
		for index, ref := range refs {
			if ref.Earlier != 0 || ref.Later != index+1 {
				t.Fatalf("refs[%d]=%+v, want {Earlier:0 Later:%d}", index, ref, index+1)
			}
		}
		// A bound of zero returns no reference and no truncation mark, but it
		// keeps the pair count.
		_, zeroPairs, zeroRefs, zeroTruncated := OrderDetailsBy(items, func(item Item) OrderOrigin {
			return OrderOrigin{Read: string(item.Source), Clock: string(item.Source)}
		}, 0)
		if zeroPairs != pairs || zeroRefs != nil || zeroTruncated {
			t.Fatalf("bound zero gave pairs=%d refs=%v truncated=%v", zeroPairs, zeroRefs, zeroTruncated)
		}
	})

	// Same-source items keep a certain order even when their times are equal.
	t.Run("same source equal times give no refs", func(t *testing.T) {
		items := []Item{
			{ID: "l1", Source: SourceLoki, ObservedAt: at, RetrievedAt: read, Order: 1},
			{ID: "l2", Source: SourceLoki, ObservedAt: at, RetrievedAt: read, Order: 2},
		}
		SortItems(items)
		checkOrderDetails(t, items, OrderConfidenceExact, 0, nil, false)
	})
}

// This test detects an uncertain-order reference list that ignores the read
// and clock origin of a multi-read timeline.
func TestOrderDetailsBy(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	item := func(service string, source SourceKind, offset time.Duration) Item {
		return Item{ServiceID: service, Source: source, ObservedAt: at.Add(offset), RetrievedAt: at.Add(time.Hour)}
	}
	instance := func(it Item) OrderOrigin {
		return OrderOrigin{Read: it.ServiceID + string(it.Source), Clock: string(it.Source)}
	}
	client := func(it Item) OrderOrigin {
		return OrderOrigin{Read: it.ServiceID + string(it.Source), Clock: it.ServiceID + string(it.Source)}
	}

	t.Run("one clock gives no refs", func(t *testing.T) {
		items := []Item{item("a", SourceNtfy, 0), item("b", SourceNtfy, time.Second)}
		confidence, pairs, refs, truncated := OrderDetailsBy(items, instance, MaxUncertainOrderRefs)
		if confidence != OrderConfidenceExact || pairs != 0 || refs != nil || truncated {
			t.Fatalf("got %s/%d/%v/%v, want exact/0/nil/false", confidence, pairs, refs, truncated)
		}
	})

	t.Run("two clocks within tolerance give one ref", func(t *testing.T) {
		items := []Item{item("a", SourceLoki, 0), item("b", SourceLoki, time.Second)}
		confidence, pairs, refs, truncated := OrderDetailsBy(items, client, MaxUncertainOrderRefs)
		if confidence != OrderConfidenceApproximate || pairs != 1 || truncated ||
			!slices.Equal(refs, []UncertainOrderRef{{Earlier: 0, Later: 1}}) {
			t.Fatalf("got %s/%d/%v/%v, want approximate/1/[{0 1}]/false", confidence, pairs, refs, truncated)
		}
	})

	t.Run("two clocks far apart give no refs", func(t *testing.T) {
		items := []Item{item("a", SourceLoki, 0), item("b", SourceLoki, time.Minute)}
		confidence, pairs, refs, truncated := OrderDetailsBy(items, client, MaxUncertainOrderRefs)
		if confidence != OrderConfidenceExact || pairs != 0 || refs != nil || truncated {
			t.Fatalf("got %s/%d/%v/%v, want exact/0/nil/false", confidence, pairs, refs, truncated)
		}
	})

	// One later item can be uncertain against several earlier reads. The list
	// names each comparison, ordered by the earlier position.
	t.Run("one later item names every uncertain earlier read", func(t *testing.T) {
		items := []Item{
			item("a", SourceLoki, 0),
			item("b", SourceLoki, time.Second),
			{ServiceID: "c", Source: SourceGatus, ObservedAt: at.Add(2 * time.Second), RetrievedAt: at.Add(time.Hour),
				Attributes: map[string]any{"source_time_known": true}},
		}
		confidence, pairs, refs, truncated := OrderDetailsBy(items, client, MaxUncertainOrderRefs)
		want := []UncertainOrderRef{{Earlier: 0, Later: 1}, {Earlier: 0, Later: 2}, {Earlier: 1, Later: 2}}
		if confidence != OrderConfidenceApproximate || pairs != 2 || truncated || !slices.Equal(refs, want) {
			t.Fatalf("got %s/%d/%v/%v, want approximate/2/%v/false", confidence, pairs, refs, truncated, want)
		}
	})

	t.Run("bound zero gives no refs but keeps the count", func(t *testing.T) {
		items := []Item{item("a", SourceLoki, 0), item("b", SourceLoki, time.Second)}
		confidence, pairs, refs, truncated := OrderDetailsBy(items, client, 0)
		if confidence != OrderConfidenceApproximate || pairs != 1 || refs != nil || truncated {
			t.Fatalf("got %s/%d/%v/%v, want approximate/1/nil/false", confidence, pairs, refs, truncated)
		}
	})
}

// This test detects a ref list whose comparisons disagree with the existing
// approximate_order_pairs count for the same items. The count names uncertain
// items, the list names uncertain comparisons, so the list is never shorter
// than the count while it is complete.
func TestOrderDetailsMatchPairCount(t *testing.T) {
	read := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	at := read.Add(-time.Minute)
	zoneLess := map[string]any{"source_time_known": true, "source_zone_known": false}

	cases := []struct {
		name  string
		items []Item
	}{
		{
			name: "exact times within tolerance",
			items: []Item{
				{ID: "l1", Source: SourceLoki, ObservedAt: at, RetrievedAt: read},
				{ID: "g1", Source: SourceGatus, ObservedAt: at.Add(3 * time.Second), RetrievedAt: read,
					Attributes: map[string]any{"source_time_known": true}},
			},
		},
		{
			name: "collection-derived reaches later sources",
			items: []Item{
				{ID: "d1", Source: SourceDocker, ObservedAt: at, RetrievedAt: read},
				{ID: "l1", Source: SourceLoki, ObservedAt: at.Add(10 * time.Second), RetrievedAt: read},
				{ID: "l2", Source: SourceLoki, ObservedAt: at.Add(20 * time.Second), RetrievedAt: read},
			},
		},
		{
			name: "missing zone reaches past a neighbour",
			items: []Item{
				{ID: "l1", Source: SourceLoki, ObservedAt: at, RetrievedAt: read},
				{ID: "g1", Source: SourceGatus, ObservedAt: at.Add(20 * time.Second), RetrievedAt: read,
					Attributes: map[string]any{"source_time_known": true}},
				{ID: "g2", Source: SourceGatus, ObservedAt: at.Add(40 * time.Second), RetrievedAt: read,
					Attributes: map[string]any{"source_time_known": true, "source_zone_known": false}},
			},
		},
		{
			name: "exact times far apart",
			items: []Item{
				{ID: "l1", Source: SourceLoki, ObservedAt: at, RetrievedAt: read},
				{ID: "g1", Source: SourceGatus, ObservedAt: at.Add(time.Minute), RetrievedAt: read,
					Attributes: map[string]any{"source_time_known": true}},
			},
		},
		{
			name: "zone-less checks against exact log lines",
			items: []Item{
				{ID: "g1", Source: SourceGatus, ObservedAt: at, RetrievedAt: read, Attributes: zoneLess},
				{ID: "l1", Source: SourceLoki, ObservedAt: at.Add(6 * time.Minute), RetrievedAt: read},
				{ID: "l2", Source: SourceLoki, ObservedAt: at.Add(8 * time.Minute), RetrievedAt: read},
				{ID: "g2", Source: SourceGatus, ObservedAt: at.Add(9 * time.Minute), RetrievedAt: read, Attributes: zoneLess},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			SortItems(tc.items)
			confidence, pairs, refs, truncated := OrderDetails(tc.items)
			if truncated {
				t.Fatalf("truncated=true for %d items, want a complete list", len(tc.items))
			}
			if pairs == 0 && len(refs) != 0 {
				t.Fatalf("pairs=0 but refs=%v", refs)
			}
			if pairs > 0 && len(refs) == 0 {
				t.Fatalf("pairs=%d but refs is empty", pairs)
			}
			if len(refs) < pairs {
				t.Fatalf("len(refs)=%d < pairs=%d, want every uncertain item named", len(refs), pairs)
			}
			if pairs > 0 && confidence != OrderConfidenceApproximate {
				t.Fatalf("confidence=%s with pairs=%d", confidence, pairs)
			}
			if pairs == 0 && confidence != OrderConfidenceExact {
				t.Fatalf("confidence=%s with pairs=0", confidence)
			}
		})
	}
}
