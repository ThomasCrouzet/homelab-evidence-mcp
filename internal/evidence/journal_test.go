package evidence

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// This test detects a journal that records history before its start, that
// invents a transition for a period the process did not observe, or that
// grows without a bound.

func journalTestClock(start time.Time) (func() time.Time, *time.Time) {
	current := start
	return func() time.Time { return current }, &current
}

func testObservation(serviceID, sourceID string, severity Severity, state map[string]string, at time.Time) Observation {
	return Observation{
		ObjectKey:  serviceID + "\x00" + sourceID,
		ServiceID:  serviceID,
		Source:     SourceDocker,
		SourceID:   sourceID,
		Kind:       KindContainer,
		Severity:   severity,
		State:      state,
		Summary:    "docker container app state=running",
		Untrusted:  true,
		ObservedAt: at,
	}
}

func TestJournalDisabledByDefault(t *testing.T) {
	j := NewJournal(0, 0, nil)
	if j != nil {
		t.Fatal("NewJournal(0, 0) returns a journal, want nil (disabled)")
	}
	// A nil journal stays safe for every caller.
	j.Observe(testObservation("svc", "app", SeverityInfo, nil, time.Now()))
	if got := j.Entries(""); len(got) != 0 {
		t.Fatalf("nil journal entries=%d, want 0", len(got))
	}
	if !j.StartedAt().IsZero() {
		t.Fatalf("nil journal started_at=%v, want zero", j.StartedAt())
	}
	_ = j.Stats()
}

func TestJournalRepeatedStateKeepsOneEntry(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	j := NewJournal(16, 1<<20, now)
	if j == nil {
		t.Fatal("NewJournal returns nil for a positive bound")
	}
	state := map[string]string{"state": "running"}
	j.Observe(testObservation("svc", "app", SeverityInfo, state, start))
	j.Observe(testObservation("svc", "app", SeverityInfo, state, start.Add(time.Minute)))
	j.Observe(testObservation("svc", "app", SeverityInfo, state, start.Add(2*time.Minute)))

	entries := j.Entries("svc")
	if len(entries) != 1 {
		t.Fatalf("entries=%d, want 1 for a repeated state", len(entries))
	}
	entry := entries[0]
	if !entry.FirstObservedAt.Equal(start) {
		t.Fatalf("first_observed_at=%v, want %v", entry.FirstObservedAt, start)
	}
	if !entry.LastObservedAt.Equal(start.Add(2 * time.Minute)) {
		t.Fatalf("last_observed_at=%v, want %v", entry.LastObservedAt, start.Add(2*time.Minute))
	}
	if entry.Severity != SeverityInfo || entry.State["state"] != "running" {
		t.Fatalf("entry state=%v severity=%v", entry.State, entry.Severity)
	}
	if !entry.Untrusted {
		t.Fatal("entry lost the untrusted marker")
	}
}

func TestJournalActualChangeOpensNewEntry(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	j := NewJournal(16, 1<<20, now)
	running := map[string]string{"state": "running"}
	exited := map[string]string{"state": "exited"}

	j.Observe(testObservation("svc", "app", SeverityInfo, running, start))
	j.Observe(testObservation("svc", "app", SeverityError, exited, start.Add(time.Minute)))
	j.Observe(testObservation("svc", "app", SeverityInfo, running, start.Add(2*time.Minute)))

	entries := j.Entries("svc")
	if len(entries) != 3 {
		t.Fatalf("entries=%d, want 3 (running, exited, running)", len(entries))
	}
	// The closed entry keeps its last actual observation. The journal must
	// not stretch it to the time of the later change.
	if !entries[0].LastObservedAt.Equal(start) {
		t.Fatalf("closed entry last_observed_at=%v, want %v (no inferred transition)", entries[0].LastObservedAt, start)
	}
	if !entries[1].FirstObservedAt.Equal(start.Add(time.Minute)) || !entries[1].LastObservedAt.Equal(start.Add(time.Minute)) {
		t.Fatalf("exited entry times=%v..%v", entries[1].FirstObservedAt, entries[1].LastObservedAt)
	}
	if entries[1].Severity != SeverityError || entries[1].State["state"] != "exited" {
		t.Fatalf("exited entry state=%v severity=%v", entries[1].State, entries[1].Severity)
	}
	if !entries[2].FirstObservedAt.Equal(start.Add(2 * time.Minute)) {
		t.Fatalf("reopened entry first_observed_at=%v", entries[2].FirstObservedAt)
	}
}

func TestJournalInfersNothingBeforeStart(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	j := NewJournal(16, 1<<20, now)
	if !j.StartedAt().Equal(start) {
		t.Fatalf("started_at=%v, want %v", j.StartedAt(), start)
	}
	if got := j.Entries(""); len(got) != 0 {
		t.Fatalf("fresh journal entries=%d, want 0: no history before start", len(got))
	}
	// One observation at start+5m must not claim any state before it.
	j.Observe(testObservation("svc", "app", SeverityInfo, map[string]string{"state": "running"}, start.Add(5*time.Minute)))
	entries := j.Entries("svc")
	if len(entries) != 1 {
		t.Fatalf("entries=%d, want 1", len(entries))
	}
	if !entries[0].FirstObservedAt.Equal(start.Add(5 * time.Minute)) {
		t.Fatalf("first_observed_at=%v, want the actual observation time", entries[0].FirstObservedAt)
	}
}

func TestJournalRestartClearsEntriesAndMovesStart(t *testing.T) {
	first := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(first)
	j1 := NewJournal(16, 1<<20, now)
	j1.Observe(testObservation("svc", "app", SeverityInfo, map[string]string{"state": "running"}, first))

	// A restart builds a new journal at a later time.
	second := first.Add(time.Hour)
	now2, _ := journalTestClock(second)
	j2 := NewJournal(16, 1<<20, now2)
	if j2.StartedAt().Equal(j1.StartedAt()) {
		t.Fatalf("restart kept started_at=%v", j2.StartedAt())
	}
	if got := j2.Entries(""); len(got) != 0 {
		t.Fatalf("restart kept %d entries, want 0", len(got))
	}
	if got := j1.Entries(""); len(got) != 1 {
		t.Fatalf("first journal entries=%d, want 1", len(got))
	}
}

func TestJournalEvictsOldestOnEntryBound(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	j := NewJournal(2, 1<<20, now)
	running := map[string]string{"state": "running"}
	exited := map[string]string{"state": "exited"}

	j.Observe(testObservation("svc", "a", SeverityInfo, running, start))
	j.Observe(testObservation("svc", "b", SeverityInfo, running, start.Add(time.Minute)))
	j.Observe(testObservation("svc", "a", SeverityError, exited, start.Add(2*time.Minute)))

	entries := j.Entries("svc")
	if len(entries) != 2 {
		t.Fatalf("entries=%d, want the bound 2", len(entries))
	}
	// The oldest entry (a running) is evicted first.
	if entries[0].SourceID != "b" {
		t.Fatalf("oldest retained entry source_id=%q, want b", entries[0].SourceID)
	}
	stats := j.Stats()
	if stats.Evictions != 1 {
		t.Fatalf("evictions=%d, want 1", stats.Evictions)
	}
	if stats.Bytes > stats.MaxBytes {
		t.Fatalf("bytes=%d exceed max_bytes=%d", stats.Bytes, stats.MaxBytes)
	}
}

func TestJournalEvictedOpenEntryStartsFreshPeriod(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	// A bound of one entry evicts the open entry of an object when another
	// object is observed.
	j := NewJournal(1, 1<<20, now)
	running := map[string]string{"state": "running"}
	exited := map[string]string{"state": "exited"}

	j.Observe(testObservation("svc", "a", SeverityInfo, running, start))
	j.Observe(testObservation("svc", "a", SeverityError, exited, start.Add(time.Minute)))
	j.Observe(testObservation("svc", "b", SeverityInfo, running, start.Add(2*time.Minute)))
	// The open exited entry of a is evicted here.
	j.Observe(testObservation("svc", "a", SeverityError, exited, start.Add(3*time.Minute)))

	entries := j.Entries("svc")
	if len(entries) != 1 {
		t.Fatalf("entries=%d, want the bound 1", len(entries))
	}
	// The retained entry of a starts a fresh period at the new observation.
	// The journal must not extend an evicted entry.
	if entries[0].SourceID != "a" {
		t.Fatalf("retained entry source_id=%q, want a", entries[0].SourceID)
	}
	if !entries[0].FirstObservedAt.Equal(start.Add(3 * time.Minute)) {
		t.Fatalf("first_observed_at=%v, want a fresh period at the new observation", entries[0].FirstObservedAt)
	}
	if j.Stats().Evictions < 2 {
		t.Fatalf("evictions=%d, want at least 2", j.Stats().Evictions)
	}
}

func TestJournalEvictsOldestOnByteBound(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	// The smallest accepted budget holds only a few entries, so repeated
	// changes evict the oldest ones.
	j := NewJournal(100, MinCacheBytes, now)
	for index := 0; index < 16; index++ {
		at := start.Add(time.Duration(index) * time.Minute)
		j.Observe(testObservation("svc", "app", SeverityInfo, map[string]string{"state": "running"}, at))
		j.Observe(testObservation("svc", "app", SeverityError, map[string]string{"state": "exited"}, at.Add(time.Second)))
	}
	stats := j.Stats()
	if stats.Evictions == 0 {
		t.Fatal("byte bound evicted nothing")
	}
	if stats.Bytes > stats.MaxBytes {
		t.Fatalf("bytes=%d exceed max_bytes=%d", stats.Bytes, stats.MaxBytes)
	}
	if len(j.Entries("svc")) == 0 {
		t.Fatal("byte bound evicted every entry")
	}
}

func TestJournalEntriesFilterAndCopies(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	j := NewJournal(16, 1<<20, now)
	j.Observe(testObservation("svc-a", "app", SeverityInfo, map[string]string{"state": "running"}, start))
	j.Observe(testObservation("svc-b", "app", SeverityInfo, map[string]string{"state": "running"}, start))

	if got := j.Entries("svc-a"); len(got) != 1 || got[0].ServiceID != "svc-a" {
		t.Fatalf("Entries(svc-a)=%v", got)
	}
	if got := j.Entries(""); len(got) != 2 {
		t.Fatalf("Entries(\"\")=%d, want 2", len(got))
	}
	// The caller receives copies: a mutation must not change the journal.
	got := j.Entries("svc-a")
	got[0].Summary = "mutated"
	got[0].State["state"] = "mutated"
	again := j.Entries("svc-a")
	if again[0].Summary == "mutated" || again[0].State["state"] == "mutated" {
		t.Fatal("Entries returned shared state")
	}
}

func TestJournalClampsBounds(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	j := NewJournal(100000, 1<<60, now)
	stats := j.Stats()
	if stats.MaxEntries != MaxJournalEntries {
		t.Fatalf("max_entries=%d, want the hard cap %d", stats.MaxEntries, MaxJournalEntries)
	}
	if stats.MaxBytes != MaxCacheBytes {
		t.Fatalf("max_bytes=%d, want the hard cap %d", stats.MaxBytes, MaxCacheBytes)
	}
	// A negative byte budget takes the default.
	j2 := NewJournal(4, -1, now)
	if j2.Stats().MaxBytes != DefaultJournalMaxBytes {
		t.Fatalf("default max_bytes=%d, want %d", j2.Stats().MaxBytes, DefaultJournalMaxBytes)
	}
}

func TestJournalObservationTimeNeverGoesBackwards(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	j := NewJournal(16, 1<<20, now)
	state := map[string]string{"state": "running"}
	j.Observe(testObservation("svc", "app", SeverityInfo, state, start.Add(10*time.Minute)))
	// An out-of-order observation with an earlier time must not move the
	// recorded last observation backwards.
	j.Observe(testObservation("svc", "app", SeverityInfo, state, start.Add(5*time.Minute)))
	entries := j.Entries("svc")
	if len(entries) != 1 {
		t.Fatalf("entries=%d, want 1", len(entries))
	}
	if !entries[0].LastObservedAt.Equal(start.Add(10 * time.Minute)) {
		t.Fatalf("last_observed_at=%v moved backwards", entries[0].LastObservedAt)
	}
}

func TestJournalEntryKeepsRedactionCount(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	j := NewJournal(16, 1<<20, now)
	obs := testObservation("svc", "app", SeverityInfo, map[string]string{"state": "running"}, start)
	obs.RedactionsApplied = 3
	j.Observe(obs)
	entries := j.Entries("svc")
	if len(entries) != 1 {
		t.Fatalf("entries=%d, want 1", len(entries))
	}
	// The entry reports the redactions of the evidence it derives from, like
	// the item reports its own count.
	if entries[0].RedactionsApplied != 3 {
		t.Fatalf("redactions_applied=%d, want 3", entries[0].RedactionsApplied)
	}
}

func TestJournalEvictionsAreAttributedToTheirService(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	j := NewJournal(2, 1<<20, now)
	running := map[string]string{"state": "running"}
	exited := map[string]string{"state": "exited"}

	// Four observed changes of two services against a bound of two entries.
	// The bounds evict the oldest entries first, whatever their service.
	j.Observe(testObservation("a", "app", SeverityInfo, running, start))
	j.Observe(testObservation("a", "app", SeverityError, exited, start.Add(time.Minute)))
	j.Observe(testObservation("b", "app", SeverityInfo, running, start.Add(2*time.Minute)))
	j.Observe(testObservation("a", "app", SeverityInfo, running, start.Add(3*time.Minute)))

	// The journal holds the two newest entries and evicted the two oldest,
	// which both belong to service a.
	if got := j.EvictedEntries("a"); got != 2 {
		t.Fatalf("evicted_entries(a)=%d, want 2", got)
	}
	if got := j.EvictedEntries("b"); got != 0 {
		t.Fatalf("evicted_entries(b)=%d, want 0", got)
	}
	if got := j.EvictedEntries(""); got != 2 {
		t.Fatalf("evicted_entries(all)=%d, want 2", got)
	}
	if got := j.Stats().Evictions; got != 2 {
		t.Fatalf("stats evictions=%d, want 2", got)
	}
	if got := len(j.Entries("")); got != 2 {
		t.Fatalf("retained entries=%d, want the bound 2", got)
	}
	// A nil journal stays safe for every caller.
	var disabled *Journal
	if got := disabled.EvictedEntries("a"); got != 0 {
		t.Fatalf("nil journal evicted_entries=%d, want 0", got)
	}
}

// TestJournalEvictsEarliestObservedEntryFirst detects a journal that evicts
// by arrival order while it presents entries by first_observed_at. With
// concurrent collectors the two orders can differ, so the eviction must
// follow the same order as the presentation: the entry with the earliest
// first_observed_at leaves first.
func TestJournalEvictsEarliestObservedEntryFirst(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	j := NewJournal(1, 1<<20, now)
	running := map[string]string{"state": "running"}
	// Two objects of one service, observed out of order: the observation
	// with the later time arrives first.
	j.Observe(testObservation("svc", "a", SeverityInfo, running, start.Add(5*time.Minute)))
	j.Observe(testObservation("svc", "b", SeverityInfo, running, start))

	entries := j.Entries("svc")
	if len(entries) != 1 {
		t.Fatalf("entries=%d, want the bound 1", len(entries))
	}
	// The journal evicts the entry with the earliest first_observed_at (b at
	// start), not the entry that arrived first (a).
	if entries[0].SourceID != "a" {
		t.Fatalf("retained entry source_id=%q, want a (b has the earliest first_observed_at)", entries[0].SourceID)
	}
	if got := j.Stats().Evictions; got != 1 {
		t.Fatalf("evictions=%d, want 1", got)
	}
}

// TestJournalAbsenceClosesEntryOfSharedObjectKey detects a journal that keys
// an object on the display identity of the observation. A present item under
// the canonical name and an observed absence under the configured selector
// cover the same bound object when the caller gives them one object key. The
// absence must close the open entry instead of opening an entry under a
// second key that leaves the first entry stretch across the absence.
func TestJournalAbsenceClosesEntryOfSharedObjectKey(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	j := NewJournal(16, 1<<20, now)
	const bindingKey = "docker\x00svc\x00container_state"
	present := testObservation("svc", "app-00", SeverityInfo, map[string]string{"state": "running"}, start)
	present.ObjectKey = bindingKey
	absent := testObservation("svc", "app-alias", SeverityUnknown, map[string]string{"found": "false"}, start.Add(time.Minute))
	absent.ObjectKey = bindingKey
	back := testObservation("svc", "app-00", SeverityInfo, map[string]string{"state": "running"}, start.Add(2*time.Minute))
	back.ObjectKey = bindingKey

	j.Observe(present)
	j.Observe(absent)
	j.Observe(back)

	entries := j.Entries("svc")
	if len(entries) != 3 {
		t.Fatalf("entries=%d, want 3 (running, absent, running)", len(entries))
	}
	// The first entry keeps its last real running observation. The journal
	// must not stretch it across the observed absence.
	if !entries[0].LastObservedAt.Equal(start) {
		t.Fatalf("first entry last_observed_at=%v, want %v (no stretch across the absence)", entries[0].LastObservedAt, start)
	}
	if entries[1].State["found"] != "false" || !entries[1].FirstObservedAt.Equal(start.Add(time.Minute)) {
		t.Fatalf("absence entry=%+v", entries[1])
	}
	if entries[2].State["state"] != "running" || !entries[2].FirstObservedAt.Equal(start.Add(2*time.Minute)) {
		t.Fatalf("third entry=%+v", entries[2])
	}
	// The display identity stays a reported field: the absence entry keeps
	// the selector that the absence item carried.
	if entries[1].SourceID != "app-alias" {
		t.Fatalf("absence entry source_id=%q, want the reported selector app-alias", entries[1].SourceID)
	}
}

// TestJournalRecordsObservationWithoutSourceID detects a journal that drops
// an observation whose display identity is empty. The object key carries the
// identity, so an observation with an empty SourceID still records an entry
// and reports the empty display identity instead of vanishing without a
// marker.
func TestJournalRecordsObservationWithoutSourceID(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	j := NewJournal(16, 1<<20, now)
	obs := testObservation("svc", "", SeverityInfo, map[string]string{"state": "running"}, start)
	obs.ObjectKey = "docker\x00svc\x00container_state"
	j.Observe(obs)

	entries := j.Entries("svc")
	if len(entries) != 1 {
		t.Fatalf("entries=%d, want 1: an empty display identity must not drop the observation", len(entries))
	}
	if entries[0].SourceID != "" {
		t.Fatalf("entry source_id=%q, want the empty reported identity", entries[0].SourceID)
	}
}

// TestJournalViewConsistentSnapshot detects a journal view that reads its
// values under separate locks. The view must give the same start time,
// entries, and eviction count as the individual getters on a quiet journal,
// and its entries must be deep copies.
func TestJournalViewConsistentSnapshot(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	j := NewJournal(2, 1<<20, now)
	running := map[string]string{"state": "running"}
	exited := map[string]string{"state": "exited"}
	j.Observe(testObservation("svc", "app", SeverityInfo, running, start))
	j.Observe(testObservation("svc", "app", SeverityError, exited, start.Add(time.Minute)))
	j.Observe(testObservation("svc", "app", SeverityInfo, running, start.Add(2*time.Minute)))
	// The bound of two entries evicted the oldest one.

	view := j.View("svc")
	if !view.StartedAt.Equal(j.StartedAt()) {
		t.Fatalf("view started_at=%v, want %v", view.StartedAt, j.StartedAt())
	}
	if view.EvictedEntries != j.EvictedEntries("svc") {
		t.Fatalf("view evicted_entries=%d, want %d", view.EvictedEntries, j.EvictedEntries("svc"))
	}
	entries := j.Entries("svc")
	if len(view.Entries) != len(entries) {
		t.Fatalf("view entries=%d, want %d", len(view.Entries), len(entries))
	}
	for index := range entries {
		if view.Entries[index].SourceID != entries[index].SourceID ||
			!view.Entries[index].FirstObservedAt.Equal(entries[index].FirstObservedAt) {
			t.Fatalf("view entry %d=%+v, want %+v", index, view.Entries[index], entries[index])
		}
	}
	// The view gives deep copies, like Entries.
	view.Entries[0].Summary = "mutated"
	view.Entries[0].State["state"] = "mutated"
	again := j.View("svc")
	if again.Entries[0].Summary == "mutated" || again.Entries[0].State["state"] == "mutated" {
		t.Fatal("View returned shared state")
	}
	// A nil journal gives a zero view.
	var disabled *Journal
	if got := disabled.View("svc"); !got.StartedAt.IsZero() || got.Entries != nil || got.EvictedEntries != 0 {
		t.Fatalf("nil journal view=%+v, want zero", got)
	}
}

// TestJournalRejectsObservationBeforeStart detects a journal that publishes
// an entry whose first_observed_at precedes the journal start. The journal
// claims no coverage before started_at, so an observation that reports an
// earlier time records nothing, like an observation without an object key.
func TestJournalRejectsObservationBeforeStart(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	j := NewJournal(16, 1<<20, now)
	running := map[string]string{"state": "running"}
	exited := map[string]string{"state": "exited"}

	// An observation that reports a time before the start records nothing.
	j.Observe(testObservation("svc", "app", SeverityInfo, running, start.Add(-time.Hour)))
	if got := j.Entries(""); len(got) != 0 {
		t.Fatalf("entries=%d for an observation before started_at, want 0", len(got))
	}

	// An observation at the start records, so the bound is the start itself.
	j.Observe(testObservation("svc", "app", SeverityInfo, running, start))
	if got := j.Entries("svc"); len(got) != 1 {
		t.Fatalf("entries=%d for an observation at started_at, want 1", len(got))
	}

	// A changed state that reports a time before the start records nothing
	// and leaves the open entry untouched.
	j.Observe(testObservation("svc", "app", SeverityError, exited, start.Add(-time.Minute)))
	entries := j.Entries("svc")
	if len(entries) != 1 {
		t.Fatalf("entries=%d after a before-start change, want 1 (the open entry stays)", len(entries))
	}
	if !entries[0].LastObservedAt.Equal(start) || entries[0].State["state"] != "running" {
		t.Fatalf("open entry=%+v after a before-start change, want the running entry at %v", entries[0], start)
	}
}

// TestJournalConcurrentAccess drives Observe, View, Stats, and EvictedEntries
// from several goroutines under the race detector. Its named failure mode is
// a future change that reads or writes a journal field without the mutex: a
// torn view or a lost entry under concurrent collectors. Sequential tests and
// the stdio E2E runs cannot detect that reliably, because they never mix the
// operations under contention, so this test holds the mutex under load.
func TestJournalConcurrentAccess(t *testing.T) {
	start := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	now, _ := journalTestClock(start)
	j := NewJournal(64, 1<<20, now)
	if j == nil {
		t.Fatal("NewJournal returns nil for a positive bound")
	}
	const goroutines = 8
	const rounds = 200
	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			serviceID := fmt.Sprintf("svc-%d", g%4)
			for r := 0; r < rounds; r++ {
				// The observation times interleave across goroutines, so
				// concurrent collectors insert out of time order.
				at := start.Add(time.Duration(g*rounds+r) * time.Millisecond)
				state := map[string]string{"state": "running"}
				if r%3 == 0 {
					state["state"] = "exited"
				}
				j.Observe(testObservation(serviceID, "app", SeverityInfo, state, at))
				_ = j.View(serviceID)
				_ = j.Stats()
				_ = j.EvictedEntries(serviceID)
			}
		}(g)
	}
	wg.Wait()

	// The counters and the view agree once the concurrent run ends.
	stats := j.Stats()
	view := j.View("")
	if stats.Entries != len(view.Entries) {
		t.Fatalf("stats entries=%d, view entries=%d", stats.Entries, len(view.Entries))
	}
	if stats.Evictions != j.EvictedEntries("") {
		t.Fatalf("stats evictions=%d, counter=%d", stats.Evictions, j.EvictedEntries(""))
	}
	for _, entry := range view.Entries {
		if entry.FirstObservedAt.Before(j.StartedAt()) {
			t.Fatalf("entry first_observed_at=%v before started_at=%v", entry.FirstObservedAt, j.StartedAt())
		}
	}
}
