package evidence

import (
	"slices"
	"testing"
	"time"
)

// This test fixes the timestamp quality vocabulary per source. A wrong class
// makes a collection time look like a source event time.
func TestItemTimeQuality(t *testing.T) {
	read := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	lastPing := read.Add(-5 * time.Minute).Format(time.RFC3339)

	cases := []struct {
		name        string
		item        Item
		quality     TimeQuality
		uncertainty int64
	}{
		{
			name:    "gatus keeps the source time",
			item:    Item{Source: SourceGatus, Attributes: map[string]any{"source_time_known": true}},
			quality: TimeQualityExact,
		},
		{
			name:    "loki keeps the nanosecond line time",
			item:    Item{Source: SourceLoki},
			quality: TimeQualityExact,
		},
		{
			name:    "ntfy keeps the message time",
			item:    Item{Source: SourceNtfy},
			quality: TimeQualityExact,
		},
		{
			name:    "healthchecks transition keeps the transition time",
			item:    Item{Source: SourceHealthchecks, Attributes: map[string]any{"current": false}},
			quality: TimeQualityExact,
		},
		{
			name: "healthchecks snapshot is the read time, and last ping does not bound it",
			item: Item{Source: SourceHealthchecks, Attributes: map[string]any{
				"current": true, "last_ping": lastPing,
			}},
			quality:     TimeQualityCollectionDerived,
			uncertainty: TimeUncertaintyUnbounded,
		},
		{
			name:        "gatus missing endpoint has no source time",
			item:        Item{Source: SourceGatus, Attributes: map[string]any{"found": false}},
			quality:     TimeQualityCollectionDerived,
			uncertainty: TimeUncertaintyUnbounded,
		},
		{
			name: "gatus time without a zone is bounded by the zone range",
			item: Item{Source: SourceGatus, Attributes: map[string]any{
				"source_time_known": true, "source_zone_known": false,
			}},
			quality:     TimeQualityLowConfidence,
			uncertainty: 14 * 60 * 60,
		},
		{
			name:        "an unknown source family does not claim an exact time",
			item:        Item{Source: SourceKind("future-adapter")},
			quality:     TimeQualityCollectionDerived,
			uncertainty: TimeUncertaintyUnbounded,
		},
		{
			name:    "a new source family states its source time",
			item:    Item{Source: SourceKind("future-adapter"), Attributes: map[string]any{"source_time_known": true}},
			quality: TimeQualityExact,
		},
		{
			name: "a new source family states a source time without a zone",
			item: Item{Source: SourceKind("future-adapter"), Attributes: map[string]any{
				"source_time_known": true, "source_zone_known": false,
			}},
			quality:     TimeQualityLowConfidence,
			uncertainty: 14 * 60 * 60,
		},
		{
			name:        "docker observed at is the read time",
			item:        Item{Source: SourceDocker},
			quality:     TimeQualityCollectionDerived,
			uncertainty: TimeUncertaintyUnbounded,
		},
		{
			name:        "beszel observed at is the read time",
			item:        Item{Source: SourceBeszel},
			quality:     TimeQualityCollectionDerived,
			uncertainty: TimeUncertaintyUnbounded,
		},
		{
			name: "gatus fallback marks the collection time",
			item: Item{Source: SourceGatus, Attributes: map[string]any{
				"source_time_known": false, "collection_time_derived": true,
			}},
			quality:     TimeQualityCollectionDerived,
			uncertainty: TimeUncertaintyUnbounded,
		},
		{
			name:        "zero time is missing",
			item:        Item{Source: SourceLoki},
			quality:     TimeQualityMissing,
			uncertainty: TimeUncertaintyUnbounded,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			item := test.item
			if item.ObservedAt.IsZero() && test.quality != TimeQualityMissing {
				item.ObservedAt = read
			}
			item.RetrievedAt = read
			quality, uncertainty := ItemTimeQuality(item)
			if quality != test.quality {
				t.Fatalf("quality=%s, want %s", quality, test.quality)
			}
			if uncertainty != test.uncertainty {
				t.Fatalf("uncertainty=%d, want %d", uncertainty, test.uncertainty)
			}
		})
	}
}

// This test detects a future source time that stays unmarked, which lets a
// skewed clock pass as a recent event. The lead is a lower bound, so it rounds
// down.
func TestAnnotateItemTimesFuture(t *testing.T) {
	read := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	items := []Item{
		{ID: "ahead", Source: SourceGatus, ObservedAt: read.Add(25*time.Second + 900*time.Millisecond), RetrievedAt: read,
			Attributes: map[string]any{"source_time_known": true}},
		{ID: "jitter", Source: SourceGatus, ObservedAt: read.Add(2 * time.Second), RetrievedAt: read},
		{ID: "behind", Source: SourceGatus, ObservedAt: read.Add(-time.Minute), RetrievedAt: read},
	}
	AnnotateItemTimes(items)
	if !items[0].ObservedAtFuture || items[0].ClockSkewSeconds != 25 {
		t.Fatalf("ahead future=%v skew=%d, want true/25", items[0].ObservedAtFuture, items[0].ClockSkewSeconds)
	}
	if items[0].ObservedAtQuality != TimeQualityExact {
		t.Fatalf("ahead quality=%s, want exact", items[0].ObservedAtQuality)
	}
	if items[1].ObservedAtFuture || items[1].ClockSkewSeconds != 0 {
		t.Fatalf("jitter future=%v skew=%d, want false/0", items[1].ObservedAtFuture, items[1].ClockSkewSeconds)
	}
	if items[2].ObservedAtFuture || items[2].ClockSkewSeconds != 0 {
		t.Fatalf("behind future=%v skew=%d, want false/0", items[2].ObservedAtFuture, items[2].ClockSkewSeconds)
	}
}

// This test detects an outcome summary that hides a collection time.
func TestAnnotateOutcomeTimes(t *testing.T) {
	read := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	items := []Item{
		{ID: "g1", ServiceID: "svc", Source: SourceGatus, ObservedAt: read.Add(-time.Minute), RetrievedAt: read,
			Attributes: map[string]any{"source_time_known": true}},
		{ID: "g2", ServiceID: "svc", Source: SourceGatus, ObservedAt: read.Add(20 * time.Second), RetrievedAt: read,
			Attributes: map[string]any{"source_time_known": true}},
		{ID: "d1", ServiceID: "svc", Source: SourceDocker, ObservedAt: read, RetrievedAt: read},
	}
	outcomes := []SourceOutcome{
		{SourceName: "gatus-main", ServiceID: "svc", Kind: SourceGatus, Status: "ok", ItemCount: 2},
		{SourceName: "docker-main", ServiceID: "svc", Kind: SourceDocker, Status: "ok", ItemCount: 1},
		{SourceName: "loki-main", ServiceID: "svc", Kind: SourceLoki, Status: "ok", ItemCount: 0},
		{SourceName: "gatus-unbound", Kind: SourceGatus, Status: "skipped"},
	}
	AnnotateOutcomeTimes(outcomes, items)
	gatus := outcomes[0]
	if gatus.TimestampQuality != string(TimeQualityExact) || gatus.ExactTimestamps != 2 {
		t.Fatalf("gatus quality=%q exact=%d", gatus.TimestampQuality, gatus.ExactTimestamps)
	}
	if gatus.ClockOffsetSeconds != 20 || gatus.ClockOffsetResolutionSeconds != 1 {
		t.Fatalf("gatus offset=%d resolution=%d, want 20/1",
			gatus.ClockOffsetSeconds, gatus.ClockOffsetResolutionSeconds)
	}
	docker := outcomes[1]
	if docker.TimestampQuality != string(TimeQualityCollectionDerived) || docker.CollectionDerivedTimestamps != 1 {
		t.Fatalf("docker quality=%q derived=%d", docker.TimestampQuality, docker.CollectionDerivedTimestamps)
	}
	if docker.ClockOffsetSeconds != 0 {
		t.Fatalf("docker offset=%d, want 0", docker.ClockOffsetSeconds)
	}
	if outcomes[2].TimestampQuality != "" {
		t.Fatalf("empty outcome quality=%q, want none", outcomes[2].TimestampQuality)
	}
	if outcomes[3].TimestampQuality != "" || outcomes[3].ClockOffsetSeconds != 0 {
		t.Fatalf("a skipped source claims the times of another source: %+v", outcomes[3])
	}
}

// This test detects an approximate-order marker that never appears when a
// cross-source pair shares an instant.
func TestOrderConfidence(t *testing.T) {
	read := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	at := read.Add(-time.Minute)

	// The server does not mark a clock lead up to FutureTolerance, so a smaller
	// gap between two sources does not prove an order.
	for _, test := range []struct {
		name  string
		gap   time.Duration
		label string
		pairs int
	}{
		{"3 seconds apart", 3 * time.Second, OrderConfidenceApproximate, 1},
		{"just below the tolerance", FutureTolerance - time.Nanosecond, OrderConfidenceApproximate, 1},
		{"at the tolerance", FutureTolerance, OrderConfidenceExact, 0},
		{"above the tolerance", FutureTolerance + time.Second, OrderConfidenceExact, 0},
	} {
		t.Run("exact cross-source times "+test.name, func(t *testing.T) {
			items := []Item{
				{ID: "l1", Source: SourceLoki, ObservedAt: at, RetrievedAt: read},
				{ID: "g1", Source: SourceGatus, ObservedAt: at.Add(test.gap), RetrievedAt: read,
					Attributes: map[string]any{"source_time_known": true}},
			}
			label, pairs := OrderConfidence(items)
			if label != test.label || pairs != test.pairs {
				t.Fatalf("label=%s pairs=%d, want %s/%d", label, pairs, test.label, test.pairs)
			}
		})
	}

	t.Run("equal cross-source times are approximate", func(t *testing.T) {
		items := []Item{
			{ID: "g1", Source: SourceGatus, ObservedAt: at, RetrievedAt: read,
				Attributes: map[string]any{"source_time_known": true}},
			{ID: "l1", Source: SourceLoki, ObservedAt: at, RetrievedAt: read},
		}
		SortItems(items)
		label, pairs := OrderConfidence(items)
		if label != OrderConfidenceApproximate || pairs != 1 {
			t.Fatalf("label=%s pairs=%d, want approximate/1", label, pairs)
		}
	})

	t.Run("a bounded uncertainty reaches past a same-source neighbour", func(t *testing.T) {
		items := []Item{
			{ID: "l1", Source: SourceLoki, ObservedAt: at, RetrievedAt: read},
			{ID: "g1", Source: SourceGatus, ObservedAt: at.Add(20 * time.Second), RetrievedAt: read,
				Attributes: map[string]any{"source_time_known": true}},
			{ID: "g2", Source: SourceGatus, ObservedAt: at.Add(40 * time.Second), RetrievedAt: read,
				Attributes: map[string]any{"source_time_known": true, "source_zone_known": false}},
		}
		label, pairs := OrderConfidence(items)
		if label != OrderConfidenceApproximate || pairs != 1 {
			t.Fatalf("label=%s pairs=%d, want approximate/1", label, pairs)
		}
	})

	t.Run("an unbounded early time reaches every later source", func(t *testing.T) {
		items := []Item{
			{ID: "d1", Source: SourceDocker, ObservedAt: at, RetrievedAt: read},
			{ID: "l1", Source: SourceLoki, ObservedAt: at.Add(10 * time.Second), RetrievedAt: read},
			{ID: "l2", Source: SourceLoki, ObservedAt: at.Add(20 * time.Second), RetrievedAt: read},
		}
		label, pairs := OrderConfidence(items)
		if label != OrderConfidenceApproximate || pairs != 2 {
			t.Fatalf("label=%s pairs=%d, want approximate/2", label, pairs)
		}
	})

	t.Run("a collection time makes cross-source order approximate", func(t *testing.T) {
		items := []Item{
			{ID: "d1", Source: SourceDocker, ObservedAt: at.Add(time.Hour), RetrievedAt: read},
			{ID: "l1", Source: SourceLoki, ObservedAt: at, RetrievedAt: read},
		}
		SortItems(items)
		label, pairs := OrderConfidence(items)
		if label != OrderConfidenceApproximate || pairs != 1 {
			t.Fatalf("label=%s pairs=%d, want approximate/1", label, pairs)
		}
	})

	t.Run("a single source keeps its own order", func(t *testing.T) {
		items := []Item{
			{ID: "l1", Source: SourceLoki, ObservedAt: at, RetrievedAt: read},
			{ID: "l2", Source: SourceLoki, ObservedAt: at, RetrievedAt: read},
		}
		SortItems(items)
		label, pairs := OrderConfidence(items)
		if label != OrderConfidenceExact || pairs != 0 {
			t.Fatalf("label=%s pairs=%d, want exact/0", label, pairs)
		}
	})
}

// This test detects ordering that depends on a timestamp quality field. The
// deterministic tie break stays the one from the ordering contract.
func TestSortItemsIgnoresTimeQuality(t *testing.T) {
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	first := []Item{
		{ID: "b", Source: SourceLoki, SourceID: "stream-b", ObservedAt: at, Order: 1},
		{ID: "a", Source: SourceLoki, SourceID: "stream-a", ObservedAt: at, Order: 2},
		{ID: "c", Source: SourceGatus, SourceID: "check-a", ObservedAt: at},
	}
	second := []Item{
		{ID: "c", Source: SourceGatus, SourceID: "check-a", ObservedAt: at, ObservedAtQuality: TimeQualityLowConfidence},
		{ID: "a", Source: SourceLoki, SourceID: "stream-a", ObservedAt: at, Order: 2, ObservedAtFuture: true},
		{ID: "b", Source: SourceLoki, SourceID: "stream-b", ObservedAt: at, Order: 1},
	}
	SortItems(first)
	SortItems(second)
	want := []string{"c", "b", "a"}
	for index := range want {
		if first[index].ID != want[index] {
			t.Fatalf("first order=%v, want %v", ids(first), want)
		}
		if second[index].ID != want[index] {
			t.Fatalf("second order=%v, want %v", ids(second), want)
		}
	}
}

func ids(items []Item) []string {
	out := make([]string, len(items))
	for index, item := range items {
		out[index] = item.ID
	}
	return out
}

// TestOrderConfidenceBy detects a wrong order claim for a timeline with several
// reads of one source kind.
func TestOrderConfidenceBy(t *testing.T) {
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
	shared := func(it Item) OrderOrigin { return OrderOrigin{Read: string(it.Source), Clock: string(it.Source)} }
	for _, tc := range []struct {
		name   string
		items  []Item
		origin func(Item) OrderOrigin
		pairs  int
	}{
		{"one clock", []Item{item("a", SourceNtfy, 0), item("b", SourceNtfy, time.Second)}, instance, 0},
		{"two clocks", []Item{item("a", SourceLoki, 0), item("b", SourceLoki, time.Second)}, client, 1},
		{"two clocks far apart", []Item{item("a", SourceLoki, 0), item("b", SourceLoki, time.Minute)}, client, 0},
		{"two snapshots of one instance", []Item{item("a", SourceDocker, 0), item("b", SourceDocker, time.Minute)}, instance, 1},
		{"one shared snapshot", []Item{item("a", SourceDocker, 0), item("b", SourceDocker, 0)}, shared, 0},
		{"exact time after a snapshot of one instance", []Item{
			{ServiceID: "a", Source: SourceHealthchecks, ObservedAt: at, RetrievedAt: at},
			{ServiceID: "b", Source: SourceHealthchecks, ObservedAt: at.Add(time.Minute), RetrievedAt: at.Add(time.Hour),
				Attributes: map[string]any{"current": false}},
		}, instance, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, pairs := OrderConfidenceBy(tc.items, tc.origin); pairs != tc.pairs {
				t.Fatalf("pairs=%d, want %d", pairs, tc.pairs)
			}
		})
	}
}

// This test detects a snapshot order that follows the read that started first.
// Concurrent reads give each snapshot its own read time, so a plain time sort
// changes between runs, and a limit then keeps a different item.
func TestSortItemsSnapshotReadsKeepOneOrder(t *testing.T) {
	read := time.Date(2026, 12, 21, 10, 0, 0, 999_900_000, time.UTC)
	snapshot := func(source SourceKind, service string, at time.Time) Item {
		return Item{ID: NewOpaqueID("ev"), Source: source, ServiceID: service, ObservedAt: at, RetrievedAt: at}
	}
	want := []string{"beszel/app", "docker/app", "healthchecks/app", "healthchecks/cron"}
	for _, offsets := range [][4]int{{0, 1, 2, 3}, {3, 2, 1, 0}, {2, 0, 3, 1}} {
		at := func(index int) time.Time { return read.Add(time.Duration(offsets[index]) * 100 * time.Microsecond) }
		items := []Item{
			snapshot(SourceHealthchecks, "cron", at(3)),
			snapshot(SourceBeszel, "app", at(0)),
			snapshot(SourceHealthchecks, "app", at(2)),
			snapshot(SourceDocker, "app", at(1)),
		}
		SortItems(items)
		got := make([]string, len(items))
		for index, item := range items {
			got[index] = string(item.Source) + "/" + item.ServiceID
		}
		if !slices.Equal(got, want) {
			t.Fatalf("read offsets %v: order=%v, want %v", offsets, got, want)
		}
		if label, _ := OrderConfidence(items); label != OrderConfidenceApproximate {
			t.Fatalf("read offsets %v: the tie-break changed order_confidence to %s", offsets, label)
		}
		if kept, _ := KeepNewest(items, 1); kept[0].Source != SourceHealthchecks || kept[0].ServiceID != "cron" {
			t.Fatalf("read offsets %v: the limit kept %s/%s", offsets, kept[0].Source, kept[0].ServiceID)
		}
	}
}

// This test detects a snapshot tie-break that moves an item across a known
// time: a source event, or a cached snapshot that is one second older or more.
func TestSortItemsSnapshotTieKeepsTimeOrder(t *testing.T) {
	read := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	items := []Item{
		{ID: "after-line", Source: SourceBeszel, ObservedAt: read.Add(2 * time.Millisecond)},
		{ID: "line", Source: SourceLoki, ObservedAt: read.Add(time.Millisecond)},
		{ID: "before-line", Source: SourceDocker, ObservedAt: read},
		{ID: "cached", Source: SourceHealthchecks, ObservedAt: read.Add(-time.Second)},
		{ID: "older", Source: SourceNtfy, ObservedAt: read.Add(-time.Minute)},
	}
	SortItems(items)
	if got, want := ids(items), []string{"older", "cached", "before-line", "line", "after-line"}; !slices.Equal(got, want) {
		t.Fatalf("order=%v, want %v", got, want)
	}
}
