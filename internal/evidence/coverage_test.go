package evidence

import (
	"testing"
	"time"
)

// This test fixes the coverage interval rules of a source outcome. A wrong
// interval can make a partial read look complete, or an empty read look
// healthy.
func TestAnnotateOutcomeCoverage(t *testing.T) {
	windowStart := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	windowEnd := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	t1 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	read := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	exactItem := func(source SourceKind, at time.Time) Item {
		return Item{Source: source, ObservedAt: at, RetrievedAt: read}
	}
	lokiItem := func(at time.Time) Item { return exactItem(SourceLoki, at) }
	// A docker item has no source time: observed_at is the collection time.
	dockerItem := func(at time.Time) Item { return exactItem(SourceDocker, at) }
	// A sourced item carries a source time that the adapter proved.
	sourcedItem := func(source SourceKind, at time.Time) Item {
		return Item{Source: source, ObservedAt: at, RetrievedAt: read, Attributes: map[string]any{"source_time_known": true}}
	}
	missingItem := func(source SourceKind) Item {
		return Item{Source: source, RetrievedAt: read}
	}

	cases := []struct {
		name         string
		outcome      SourceOutcome
		items        []Item
		windowed     bool
		wantStart    *time.Time
		wantEnd      *time.Time
		wantUnknown  bool
		wantReason   string
		wantNoFields bool
	}{
		{
			name:      "complete windowed read covers the requested window",
			outcome:   SourceOutcome{Kind: SourceLoki, Status: "ok", Complete: true, ItemCount: 2},
			items:     []Item{lokiItem(t1), lokiItem(t2)},
			windowed:  true,
			wantStart: &windowStart, wantEnd: &windowEnd,
		},
		{
			name:        "partial retention reports unknown coverage",
			outcome:     SourceOutcome{Kind: SourceNtfy, Status: "ok", Complete: false, RetentionLimited: true, Reason: "retention_limited", ItemCount: 2},
			items:       []Item{exactItem(SourceNtfy, t1), exactItem(SourceNtfy, t2)},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonRetentionLimited,
		},
		{
			name:        "retention limited empty read proves no interval",
			outcome:     SourceOutcome{Kind: SourceNtfy, Status: "ok", Complete: false, RetentionLimited: true, Reason: "retention_limited"},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonRetentionLimited,
		},
		{
			name:        "unknown history coverage empty read proves no interval",
			outcome:     SourceOutcome{Kind: SourceHealthchecks, Status: "ok", Complete: false, Reason: "unknown_history_coverage"},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonUnknownHistory,
		},
		{
			name:        "truncated empty read proves no interval",
			outcome:     SourceOutcome{Kind: SourceLoki, Status: "ok", Complete: false, Truncated: true, LocalTruncated: true, Reason: "truncated"},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonTruncated,
		},
		{
			name:        "empty result never becomes proof of coverage",
			outcome:     SourceOutcome{Kind: SourceLoki, Status: "ok", Complete: true, Reason: "empty_result"},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonEmptyResult,
		},
		{
			name:        "empty result with a placeholder item proves no interval",
			outcome:     SourceOutcome{Kind: SourceGatus, Status: "ok", Complete: true, Reason: "empty_result", ItemCount: 1},
			items:       []Item{exactItem(SourceGatus, read)},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonEmptyResult,
		},
		{
			name:        "status filter no match with a placeholder item proves no interval",
			outcome:     SourceOutcome{Kind: SourceHealthchecks, Status: "ok", Complete: true, Reason: "status_filter_no_match", ItemCount: 1},
			items:       []Item{exactItem(SourceHealthchecks, read)},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonEmptyResult,
		},
		{
			name:        "empty read without a reason reports empty result",
			outcome:     SourceOutcome{Kind: SourceLoki, Status: "ok", Complete: true},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonEmptyResult,
		},
		{
			name:        "status filter no match reports empty result",
			outcome:     SourceOutcome{Kind: SourceHealthchecks, Status: "ok", Complete: true, Reason: "status_filter_no_match"},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonEmptyResult,
		},
		{
			name:        "request budget cut names its cause in the outcome reason",
			outcome:     SourceOutcome{Kind: SourceHealthchecks, Status: "ok", Complete: false, Reason: "request_budget_exceeded"},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonSourcePartial,
		},
		{
			name:        "unmatched binding names its cause in the outcome reason",
			outcome:     SourceOutcome{Kind: SourceGatus, Status: "ok", Complete: false, Reason: "unmatched_binding"},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonSourcePartial,
		},
		{
			name:        "records without a usable time prove no interval",
			outcome:     SourceOutcome{Kind: SourceLoki, Status: "ok", Complete: true, ItemCount: 1},
			items:       []Item{missingItem(SourceLoki)},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonMissingTimestamps,
		},
		{
			name:        "partial read with untimed records reports its retention cause",
			outcome:     SourceOutcome{Kind: SourceNtfy, Status: "ok", Complete: false, RetentionLimited: true, Reason: "retention_limited", ItemCount: 1},
			items:       []Item{missingItem(SourceNtfy)},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonRetentionLimited,
		},
		{
			name:        "partial read with untimed records reports its budget cause",
			outcome:     SourceOutcome{Kind: SourceHealthchecks, Status: "ok", Complete: false, Reason: "request_budget_exceeded", ItemCount: 1},
			items:       []Item{missingItem(SourceHealthchecks)},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonSourcePartial,
		},
		{
			name:      "current snapshot proves its collection instant only",
			outcome:   SourceOutcome{Kind: SourceDocker, Status: "ok", Complete: true, ItemCount: 1},
			items:     []Item{dockerItem(read)},
			windowed:  true,
			wantStart: &read, wantEnd: &read,
		},
		{
			name:      "snapshot window read proves its collection derived instant",
			outcome:   SourceOutcome{Kind: SourceDocker, Status: "ok", Complete: true, ItemCount: 1, SnapshotWindow: true},
			items:     []Item{dockerItem(read)},
			windowed:  true,
			wantStart: &read, wantEnd: &read,
		},
		{
			name:        "snapshot window read with a source dated record proves no interval",
			outcome:     SourceOutcome{Kind: SourceKind("metrics"), Status: "ok", Complete: true, ItemCount: 1, SnapshotWindow: true},
			items:       []Item{sourcedItem(SourceKind("metrics"), t1)},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonRetentionLimited,
		},
		{
			name:        "snapshot window read with a source dated record outside the window proves no interval",
			outcome:     SourceOutcome{Kind: SourceKind("scrutiny"), Status: "ok", Complete: true, ItemCount: 1, SnapshotWindow: true},
			items:       []Item{sourcedItem(SourceKind("scrutiny"), windowStart.Add(-time.Hour))},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonRetentionLimited,
		},
		{
			name:        "snapshot window read with untimed records reports retention limited",
			outcome:     SourceOutcome{Kind: SourceDocker, Status: "ok", Complete: true, ItemCount: 1, SnapshotWindow: true},
			items:       []Item{missingItem(SourceDocker)},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonRetentionLimited,
		},
		{
			name:      "snapshot window read with mixed records proves only the collection derived instant",
			outcome:   SourceOutcome{Kind: SourceDocker, Status: "ok", Complete: true, ItemCount: 2, SnapshotWindow: true},
			items:     []Item{sourcedItem(SourceDocker, t1), dockerItem(read)},
			windowed:  true,
			wantStart: &read, wantEnd: &read,
		},
		{
			name:        "snapshot window read with distinct collection derived instants proves no interval",
			outcome:     SourceOutcome{Kind: SourceDocker, Status: "ok", Complete: true, ItemCount: 2, SnapshotWindow: true},
			items:       []Item{dockerItem(t1), dockerItem(t2)},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonDistinctInstants,
		},
		{
			name:        "snapshot call with distinct instants proves no interval",
			outcome:     SourceOutcome{Kind: SourceLoki, Status: "ok", Complete: true, ItemCount: 2},
			items:       []Item{lokiItem(t1), lokiItem(t2)},
			wantUnknown: true, wantReason: CoverageReasonDistinctInstants,
		},
		{
			name:        "distinct collection derived instants prove no interval",
			outcome:     SourceOutcome{Kind: SourceDocker, Status: "ok", Complete: true, ItemCount: 2},
			items:       []Item{dockerItem(t1), dockerItem(t2)},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonDistinctInstants,
		},
		{
			name:      "snapshot call with a collection derived item reports the instant",
			outcome:   SourceOutcome{Kind: SourceDocker, Status: "ok", Complete: true, ItemCount: 1},
			items:     []Item{dockerItem(read)},
			wantStart: &read, wantEnd: &read,
		},
		{
			name:        "historical window on a snapshot source proves no interval",
			outcome:     SourceOutcome{Kind: SourceDocker, Status: "ok", Complete: false, Reason: "unsupported_history"},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonUnsupportedHistory,
		},
		{
			name:        "failed read proves no interval",
			outcome:     SourceOutcome{Kind: SourceLoki, Status: "error", Complete: false, Reason: "upstream_error"},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonSourceFailed,
		},
		{
			name:        "timed out read proves no interval",
			outcome:     SourceOutcome{Kind: SourceLoki, Status: "timeout", Complete: false, Reason: "timeout"},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonSourceFailed,
		},
		{
			name:         "absent source stays outside request coverage",
			outcome:      SourceOutcome{Kind: SourceDocker, Status: "absent", Complete: true, Reason: "no_binding"},
			windowed:     true,
			wantNoFields: true,
		},
		{
			name:         "skipped source stays outside request coverage",
			outcome:      SourceOutcome{Kind: SourceDocker, Status: "skipped", Complete: true, Reason: "not_queried_by_tool"},
			windowed:     true,
			wantNoFields: true,
		},
		{
			name:    "clamped task window reports unknown coverage",
			outcome: SourceOutcome{Kind: SourceKind("proxmox_backup"), Status: "ok", Complete: false, Truncated: true, LocalTruncated: true, RetentionLimited: true, Reason: "truncated", ItemCount: 2},
			items: []Item{
				{Source: SourceKind("proxmox_backup"), ObservedAt: t1, RetrievedAt: read, Attributes: map[string]any{"source_time_known": true}},
				{Source: SourceKind("proxmox_backup"), ObservedAt: t2, RetrievedAt: read, Attributes: map[string]any{"source_time_known": true}},
			},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonTruncated,
		},
		{
			name:        "truncated page reports unknown coverage",
			outcome:     SourceOutcome{Kind: SourceLoki, Status: "ok", Complete: false, Truncated: true, UpstreamTruncated: true, Reason: "truncated", ItemCount: 2},
			items:       []Item{lokiItem(t1), lokiItem(t2)},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonTruncated,
		},
		{
			name:    "cache state does not change the coverage reason of a partial read",
			outcome: SourceOutcome{Kind: SourceNtfy, Status: "ok", Complete: false, RetentionLimited: true, Reason: "retention_limited", CacheState: "hit", CacheAgeS: 60, ItemCount: 2},
			items: []Item{
				{Source: SourceNtfy, ObservedAt: t1, RetrievedAt: t2},
				{Source: SourceNtfy, ObservedAt: t2, RetrievedAt: t2},
			},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonRetentionLimited,
		},
		{
			name:    "low confidence time still proves an instant",
			outcome: SourceOutcome{Kind: SourceGatus, Status: "ok", Complete: true, ItemCount: 1},
			items: []Item{
				{Source: SourceGatus, ObservedAt: t1, RetrievedAt: read, Attributes: map[string]any{"source_time_known": true, "source_zone_known": false}},
			},
			wantStart: &t1, wantEnd: &t1,
		},
		{
			name:    "partial fetch with records reports unknown coverage",
			outcome: SourceOutcome{Kind: SourceKind("kubernetes"), Status: "ok", Complete: false, Reason: "partial_fetch", ItemCount: 2},
			items: []Item{
				{Source: SourceKind("kubernetes"), ObservedAt: t1, RetrievedAt: read, Attributes: map[string]any{"source_time_known": true}},
				{Source: SourceKind("kubernetes"), ObservedAt: read, RetrievedAt: read},
			},
			windowed:    true,
			wantUnknown: true, wantReason: CoverageReasonSourcePartial,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			outcomes := []SourceOutcome{test.outcome}
			var start, end time.Time
			if test.windowed {
				start, end = windowStart, windowEnd
			}
			AnnotateOutcomeCoverage(outcomes, test.items, start, end)
			got := outcomes[0]
			if test.wantNoFields {
				if got.CoveredStart != nil || got.CoveredEnd != nil || got.CoverageUnknown || got.CoverageReason != "" {
					t.Fatalf("outcome %+v, want no coverage fields", got)
				}
				return
			}
			if test.wantUnknown {
				if !got.CoverageUnknown {
					t.Fatalf("outcome %+v, want coverage_unknown", got)
				}
				if got.CoverageReason != test.wantReason {
					t.Fatalf("coverage_reason=%q, want %q", got.CoverageReason, test.wantReason)
				}
				if got.CoveredStart != nil || got.CoveredEnd != nil {
					t.Fatalf("outcome %+v, want no covered interval", got)
				}
				return
			}
			if got.CoverageUnknown {
				t.Fatalf("outcome %+v, want known coverage", got)
			}
			if got.CoverageReason != "" {
				t.Fatalf("coverage_reason=%q, want empty for a proven interval", got.CoverageReason)
			}
			if got.CoveredStart == nil || !got.CoveredStart.Equal(*test.wantStart) {
				t.Fatalf("covered_start=%v, want %v", got.CoveredStart, *test.wantStart)
			}
			if got.CoveredEnd == nil || !got.CoveredEnd.Equal(*test.wantEnd) {
				t.Fatalf("covered_end=%v, want %v", got.CoveredEnd, *test.wantEnd)
			}
		})
	}
}

// A second annotation must replace the first values, so a reused outcome
// cannot keep a stale interval.
func TestAnnotateOutcomeCoverageResets(t *testing.T) {
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	start := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	outcomes := []SourceOutcome{
		{Kind: SourceLoki, Status: "ok", Complete: true, ItemCount: 1,
			CoveredStart: &at, CoveredEnd: &at, CoverageUnknown: true, CoverageReason: "stale"},
	}
	AnnotateOutcomeCoverage(outcomes, []Item{{Source: SourceLoki, ObservedAt: at, RetrievedAt: at}}, start, end)
	got := outcomes[0]
	if got.CoverageUnknown || got.CoverageReason != "" {
		t.Fatalf("outcome %+v, want the stale unknown state cleared", got)
	}
	if got.CoveredStart == nil || !got.CoveredStart.Equal(start) {
		t.Fatalf("covered_start=%v, want %v", got.CoveredStart, start)
	}
}

// Each outcome keeps the interval of its own service binding.
func TestAnnotateOutcomeCoveragePerService(t *testing.T) {
	t1 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	outcomes := []SourceOutcome{
		{Kind: SourceLoki, ServiceID: "svc-a", Status: "ok", Complete: true, ItemCount: 1},
		{Kind: SourceLoki, ServiceID: "svc-b", Status: "ok", Complete: true, ItemCount: 1},
	}
	items := []Item{
		{Source: SourceLoki, ServiceID: "svc-a", ObservedAt: t1, RetrievedAt: t2},
		{Source: SourceLoki, ServiceID: "svc-b", ObservedAt: t2, RetrievedAt: t2},
	}
	AnnotateOutcomeCoverage(outcomes, items, time.Time{}, time.Time{})
	if outcomes[0].CoveredStart == nil || !outcomes[0].CoveredStart.Equal(t1) || !outcomes[0].CoveredEnd.Equal(t1) {
		t.Fatalf("svc-a coverage=%v..%v, want the instant %v", outcomes[0].CoveredStart, outcomes[0].CoveredEnd, t1)
	}
	if outcomes[1].CoveredStart == nil || !outcomes[1].CoveredStart.Equal(t2) || !outcomes[1].CoveredEnd.Equal(t2) {
		t.Fatalf("svc-b coverage=%v..%v, want the instant %v", outcomes[1].CoveredStart, outcomes[1].CoveredEnd, t2)
	}
}

// A proven coverage interval cannot end after the read time. The source cannot
// prove it observed time that had not elapsed when the server read it. The
// proven end clamps to the latest retrieved_at of the matched records.
func TestAnnotateOutcomeCoverageClampsEndToReadTime(t *testing.T) {
	windowStart := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	read := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	// The requested end is 10 minutes after the read time.
	windowEnd := read.Add(10 * time.Minute)
	t1 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	items := []Item{
		{Source: SourceLoki, ObservedAt: t1, RetrievedAt: read, Attributes: map[string]any{"source_time_known": true}},
	}
	outcomes := []SourceOutcome{
		{Kind: SourceLoki, Status: "ok", Complete: true, ItemCount: 1},
	}
	AnnotateOutcomeCoverage(outcomes, items, windowStart, windowEnd)
	got := outcomes[0]
	if got.CoverageUnknown {
		t.Fatalf("outcome %+v, want known coverage for the observed part", got)
	}
	if got.CoveredStart == nil || !got.CoveredStart.Equal(windowStart) {
		t.Fatalf("covered_start=%v, want %v", got.CoveredStart, windowStart)
	}
	if got.CoveredEnd == nil {
		t.Fatalf("outcome %+v, want a covered_end clamped to the read time", got)
	}
	if got.CoveredEnd.After(read) {
		t.Fatalf("covered_end=%v is after the read time %v", got.CoveredEnd, read)
	}
	if !got.CoveredEnd.Equal(read) {
		t.Fatalf("covered_end=%v, want the read time %v", got.CoveredEnd, read)
	}
}

// When the whole requested window lies after the read time, no part of it was
// observed. The read reports unknown coverage with source_partial and no
// interval, never a clamped interval.
func TestAnnotateOutcomeCoverageFutureWindowProvesNoInterval(t *testing.T) {
	read := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	// Both start and end are after the read time.
	windowStart := read.Add(5 * time.Minute)
	windowEnd := read.Add(10 * time.Minute)
	t1 := read.Add(6 * time.Minute)

	items := []Item{
		{Source: SourceLoki, ObservedAt: t1, RetrievedAt: read, Attributes: map[string]any{"source_time_known": true}},
	}
	outcomes := []SourceOutcome{
		{Kind: SourceLoki, Status: "ok", Complete: true, ItemCount: 1},
	}
	AnnotateOutcomeCoverage(outcomes, items, windowStart, windowEnd)
	got := outcomes[0]
	if !got.CoverageUnknown {
		t.Fatalf("outcome %+v, want coverage_unknown", got)
	}
	if got.CoverageReason != CoverageReasonSourcePartial {
		t.Fatalf("coverage_reason=%q, want %q", got.CoverageReason, CoverageReasonSourcePartial)
	}
	if got.CoveredStart != nil || got.CoveredEnd != nil {
		t.Fatalf("outcome %+v, want no covered interval", got)
	}
}
