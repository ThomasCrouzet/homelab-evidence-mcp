package evidence

import "time"

// Coverage reason codes state why a source cannot prove an interval of the
// requested window. The vocabulary is closed and stable.
const (
	// CoverageReasonSourceFailed means the read failed, so no interval is
	// provable.
	CoverageReasonSourceFailed = "source_failed"
	// CoverageReasonUnsupportedHistory means a snapshot-only source cannot
	// answer a window that ends in the past.
	CoverageReasonUnsupportedHistory = "unsupported_history"
	// CoverageReasonRetentionLimited means the source keeps a bounded history
	// and no returned record proves an interval. A snapshot window read also
	// reports it when no record carries a collection derived time, because a
	// snapshot keeps one sample per series and a source date on a snapshot
	// record proves no part of the requested window.
	CoverageReasonRetentionLimited = "retention_limited"
	// CoverageReasonUnknownHistory means the upstream does not document its
	// retention and no returned record proves an interval.
	CoverageReasonUnknownHistory = "unknown_history_coverage"
	// CoverageReasonTruncated means a page or item limit cut the read and no
	// returned record proves an interval.
	CoverageReasonTruncated = "truncated"
	// CoverageReasonMissingTimestamps means records exist but none carries a
	// usable time.
	CoverageReasonMissingTimestamps = "missing_timestamps"
	// CoverageReasonEmptyResult means the read returned no record. An empty
	// result proves no interval and never proves health.
	CoverageReasonEmptyResult = "empty_result"
	// CoverageReasonSourcePartial means the read stayed incomplete for the
	// cause that the outcome reason field names, such as a request budget, a
	// failed fetch, or an omitted check.
	CoverageReasonSourcePartial = "source_partial"
	// CoverageReasonDistinctInstants means a complete read proved the
	// instants of its records, but the instants are distinct and no record
	// proves the interval between them.
	CoverageReasonDistinctInstants = "distinct_instants"
)

// AnnotateOutcomeCoverage writes the proven coverage interval of every source
// outcome. Pass all collected items, before a selection or a byte budget drops
// some of them, as for AnnotateOutcomeTimes. A zero start and end mark a
// snapshot call without a requested window. One caller, search_logs with
// several log sources, annotates after the shared line limit and marks the
// sources that lost lines as truncated, so their coverage reports that cause.
//
// The requested window stays separate from the proven coverage. A complete
// windowed read that enumerates the window proves it whole with source-dated
// records. A snapshot window read proves only the instants that the server
// dated itself, because a source date on a snapshot record states when the
// source collected that state and proves no part of the window. Any other
// complete read proves only the instants of its records: one interval when
// they are equal, and no interval when they are distinct. A partial read
// reports its cause, never an interval between its records, because a rotation
// or a page cut can drop a record anywhere. A source without a proven instant
// reports coverage_unknown with a stable coverage_reason. An empty result
// proves no interval and never proves health.
func AnnotateOutcomeCoverage(outcomes []SourceOutcome, items []Item, start, end time.Time) {
	for index := range outcomes {
		outcome := &outcomes[index]
		outcome.CoveredStart = nil
		outcome.CoveredEnd = nil
		outcome.CoverageUnknown = false
		outcome.CoverageReason = ""
		annotateOutcomeCoverage(outcome, items, start, end)
	}
}

func annotateOutcomeCoverage(outcome *SourceOutcome, items []Item, start, end time.Time) {
	switch outcome.Status {
	case "absent", "skipped":
		// Absent and skipped sources are outside request coverage.
		return
	case "ok":
	default:
		outcome.CoverageUnknown = true
		outcome.CoverageReason = CoverageReasonSourceFailed
		return
	}
	if outcome.Reason == "unsupported_history" {
		outcome.CoverageUnknown = true
		outcome.CoverageReason = CoverageReasonUnsupportedHistory
		return
	}
	if outcome.Complete && (outcome.Reason == CoverageReasonEmptyResult || outcome.Reason == "status_filter_no_match") {
		// A complete read that names an empty result proves no interval, even
		// when a placeholder item carries a collection derived time. The
		// placeholder states the absence of records, not an observed instant.
		outcome.CoverageUnknown = true
		outcome.CoverageReason = CoverageReasonEmptyResult
		return
	}
	// Collect the proven instants of the items of this outcome. An exact, a
	// low confidence, and a collection derived time each prove one instant. A
	// missing time proves nothing. The collection derived instants stay
	// separate, because a snapshot window read proves only them.
	matched := 0
	proven := 0
	sourced := 0
	derived := 0
	var oldest, newest time.Time
	var derivedOldest, derivedNewest time.Time
	var latestRetrieved time.Time
	for _, item := range items {
		if item.Source != outcome.Kind {
			continue
		}
		if outcome.ServiceID != "" && item.ServiceID != outcome.ServiceID {
			continue
		}
		matched++
		if matched == 1 || item.RetrievedAt.After(latestRetrieved) {
			latestRetrieved = item.RetrievedAt
		}
		quality, _ := ItemTimeQuality(item)
		if quality == TimeQualityMissing {
			continue
		}
		if quality == TimeQualityExact || quality == TimeQualityLowConfidence {
			sourced++
		}
		if proven == 0 || item.ObservedAt.Before(oldest) {
			oldest = item.ObservedAt
		}
		if proven == 0 || item.ObservedAt.After(newest) {
			newest = item.ObservedAt
		}
		proven++
		if quality == TimeQualityCollectionDerived {
			if derived == 0 || item.ObservedAt.Before(derivedOldest) {
				derivedOldest = item.ObservedAt
			}
			if derived == 0 || item.ObservedAt.After(derivedNewest) {
				derivedNewest = item.ObservedAt
			}
			derived++
		}
	}
	if matched == 0 {
		// No record proves an interval. An empty result never becomes proof
		// of health or of coverage.
		outcome.CoverageUnknown = true
		outcome.CoverageReason = coverageCause(outcome, false)
		return
	}
	if !outcome.Complete || outcome.RetentionLimited || outcome.Truncated {
		// A partial read reports its cause, never an interval between its
		// records. A rotation or a page cut can drop a record anywhere,
		// including between two returned records. The partial cause wins over
		// missing_timestamps, because the outcome state names it first.
		outcome.CoverageUnknown = true
		outcome.CoverageReason = coverageCause(outcome, true)
		return
	}
	windowed := !start.IsZero() && !end.IsZero()
	if windowed && outcome.SnapshotWindow {
		// A snapshot window read serves the current state of the source. It
		// does not enumerate the requested window, so a source date on one of
		// its records states when the source collected that state and proves no
		// part of the window. Only the instants that the server dated itself
		// prove. This cause precedes missing_timestamps, as
		// docs/evidence-model.md states.
		if derived == 0 {
			// A snapshot keeps one sample per series, so its bounded history
			// proves no interval of the requested window.
			outcome.CoverageUnknown = true
			outcome.CoverageReason = CoverageReasonRetentionLimited
			return
		}
		oldest, newest = derivedOldest, derivedNewest
	}
	if proven == 0 {
		outcome.CoverageUnknown = true
		outcome.CoverageReason = CoverageReasonMissingTimestamps
		return
	}
	if windowed && sourced > 0 && !outcome.SnapshotWindow {
		// A complete windowed read that enumerates the requested window proves
		// it whole with source-dated records, including its empty parts. The
		// proven end clamps to the latest read time of the matched records,
		// because the source cannot prove it observed time that had not
		// elapsed at the read.
		coveredStart, coveredEnd := start.UTC(), end.UTC()
		if !latestRetrieved.IsZero() && coveredEnd.After(latestRetrieved) {
			coveredEnd = latestRetrieved.UTC()
		}
		if coveredEnd.Before(coveredStart) {
			// The requested window lies entirely after the read time. No part
			// of it was observed, so no interval is proven.
			outcome.CoverageUnknown = true
			outcome.CoverageReason = CoverageReasonSourcePartial
			return
		}
		outcome.CoveredStart = &coveredStart
		outcome.CoveredEnd = &coveredEnd
		return
	}
	if oldest.Equal(newest) {
		// One proven instant needs no proof of a gap. A current snapshot with
		// collection derived times proves its collection instant only, never
		// the whole window.
		coveredStart, coveredEnd := oldest.UTC(), newest.UTC()
		outcome.CoveredStart = &coveredStart
		outcome.CoveredEnd = &coveredEnd
		return
	}
	// Distinct proven instants prove each instant, not the interval between
	// them.
	outcome.CoverageUnknown = true
	outcome.CoverageReason = CoverageReasonDistinctInstants
}

// coverageCause gives the coverage reason of an ok read that proves no
// interval. The reason codes take precedence over the flags, so the coverage
// reason agrees with the outcome reason when the outcome names a specific
// cause. A read without records reports empty_result when its own reason is
// empty, empty_result, or status_filter_no_match. Any other cause reports
// source_partial, and the outcome reason field names the specific cause.
func coverageCause(outcome *SourceOutcome, withRecords bool) string {
	switch {
	case outcome.Reason == CoverageReasonRetentionLimited:
		return CoverageReasonRetentionLimited
	case outcome.Reason == CoverageReasonUnknownHistory:
		return CoverageReasonUnknownHistory
	case outcome.Reason == CoverageReasonTruncated:
		return CoverageReasonTruncated
	case outcome.RetentionLimited:
		return CoverageReasonRetentionLimited
	case outcome.Truncated:
		return CoverageReasonTruncated
	case !withRecords && (outcome.Reason == "" || outcome.Reason == CoverageReasonEmptyResult || outcome.Reason == "status_filter_no_match"):
		return CoverageReasonEmptyResult
	default:
		return CoverageReasonSourcePartial
	}
}
