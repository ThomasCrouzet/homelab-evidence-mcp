// Package evidence defines the evidence model shared by adapters.
package evidence

import (
	"sort"
	"time"
)

// Kind is the closed vocabulary of evidence types.
type Kind string

const (
	KindEndpointCheck Kind = "endpoint_check"
	KindContainer     Kind = "container_state"
	KindLogLine       Kind = "log_line"
	KindCronCheck     Kind = "cron_check"
	KindMetricSample  Kind = "metric_sample"
	KindNotification  Kind = "notification"
	// KindAlertState is the state of an alert or a silence.
	KindAlertState Kind = "alert_state"
	// KindEvent is one dated record of an occurrence, such as a task or a change.
	KindEvent Kind = "event"
	// KindResourceState is the current state of one infrastructure object.
	KindResourceState Kind = "resource_state"
)

// Severity is a closed vocabulary without causal interpretation.
type Severity string

const (
	SeverityInfo     Severity = "info"
	SeverityWarning  Severity = "warning"
	SeverityError    Severity = "error"
	SeverityCritical Severity = "critical"
	SeverityUnknown  Severity = "unknown"
)

// Freshness gives the age category of an evidence item at collection time.
type Freshness string

const (
	FreshnessLive    Freshness = "live"
	FreshnessRecent  Freshness = "recent"
	FreshnessStale   Freshness = "stale"
	FreshnessUnknown Freshness = "unknown"
	FreshnessCached  Freshness = "cached"
	FreshnessMissing Freshness = "missing"
)

// SourceKind identifies an adapter family.
type SourceKind string

const (
	SourceGatus        SourceKind = "gatus"
	SourceDocker       SourceKind = "docker"
	SourceLoki         SourceKind = "loki"
	SourceHealthchecks SourceKind = "healthchecks"
	SourceBeszel       SourceKind = "beszel"
	SourceNtfy         SourceKind = "ntfy"
)

// Item contains evidence, its source, and its truncation state.
type Item struct {
	ID                string         `json:"id"`
	ServiceID         string         `json:"service_id,omitempty"`
	Source            SourceKind     `json:"source"`
	SourceID          string         `json:"source_id"`
	Kind              Kind           `json:"kind"`
	ObservedAt        time.Time      `json:"observed_at"`
	RetrievedAt       time.Time      `json:"retrieved_at"`
	WindowStart       *time.Time     `json:"window_start,omitempty"`
	WindowEnd         *time.Time     `json:"window_end,omitempty"`
	Summary           string         `json:"summary"`
	Severity          Severity       `json:"severity"`
	Attributes        map[string]any `json:"attributes,omitempty"`
	Truncated         bool           `json:"truncated"`
	RedactionsApplied int            `json:"redactions_applied"`
	// AttributesOmitted counts the attribute keys that the structured
	// allowlist omitted before the item entered the cache. The count never
	// names a key or a value.
	AttributesOmitted int       `json:"attributes_omitted,omitempty"`
	Freshness         Freshness `json:"freshness"`
	// SourceFreshness keeps the source-derived age after a cache delivery
	// changes Freshness to cached.
	SourceFreshness Freshness `json:"source_freshness,omitempty"`
	// IdentityUnverified marks a source record without a stable unique identity.
	IdentityUnverified bool `json:"identity_unverified,omitempty"`
	// Untrusted marks text and attributes controlled by the upstream source.
	Untrusted bool `json:"untrusted"`
	// CacheReadAt records the current cache read without changing the source
	// collection time in RetrievedAt.
	CacheReadAt *time.Time `json:"cache_read_at,omitempty"`
	// ObservedAtQuality states how ObservedAt came to be. See ItemTimeQuality.
	ObservedAtQuality TimeQuality `json:"observed_at_quality,omitempty"`
	// ObservedAtFuture marks a source time ahead of the server clock beyond
	// FutureTolerance.
	ObservedAtFuture bool `json:"observed_at_future,omitempty"`
	// ClockSkewSeconds gives the measured lead of a future-dated exact time,
	// rounded down.
	ClockSkewSeconds int64 `json:"clock_skew_seconds,omitempty"`
	// TimeUncertaintySeconds bounds ObservedAt in whole seconds. It stays
	// absent for an exact time and for a time without a bound.
	TimeUncertaintySeconds int64 `json:"time_uncertainty_seconds,omitempty"`
	// Order is an internal stable position for equal observation times.
	// It does not appear in MCP output or cached evidence.
	Order int `json:"-"`
}

// SourceOutcome gives the result of a source query.
type SourceOutcome struct {
	SourceName string `json:"source_name"`
	// ServiceID identifies the binding when the outcome belongs to one.
	ServiceID string     `json:"service_id,omitempty"`
	Kind      SourceKind `json:"kind"`
	Status    string     `json:"status"` // ok | error | skipped | timeout | absent | canceled
	Reason    string     `json:"reason,omitempty"`
	Error     string     `json:"error,omitempty"`
	ItemCount int        `json:"item_count"`
	Complete  bool       `json:"complete"`
	Truncated bool       `json:"truncated"`
	// UpstreamTruncated and LocalTruncated explain Truncated.
	UpstreamTruncated bool `json:"upstream_truncated"`
	LocalTruncated    bool `json:"local_truncated"`
	// Discarded counts invalid source records that the adapter skipped.
	Discarded int `json:"discarded"`
	// Omitted counts selected objects left out by an explicit collection bound.
	Omitted int `json:"omitted"`
	// The check counters make partial Healthchecks history explicit.
	QueriedChecks         int `json:"queried_checks,omitempty"`
	FailedChecks          int `json:"failed_checks,omitempty"`
	UnauthorizedChecks    int `json:"unauthorized_checks,omitempty"`
	MissingIdentityChecks int `json:"missing_identity_checks,omitempty"`
	// RetentionLimited reports that the source keeps a bounded history and the
	// adapter cannot prove full coverage of the requested window.
	RetentionLimited bool `json:"retention_limited,omitempty"`
	// CoveredStart and CoveredEnd bound the part of the requested window that
	// the source proves it observed. They stay absent when the source cannot
	// prove an interval. See AnnotateOutcomeCoverage.
	CoveredStart *time.Time `json:"covered_start,omitempty"`
	CoveredEnd   *time.Time `json:"covered_end,omitempty"`
	// CoverageUnknown reports that the source cannot prove an interval of the
	// requested window. CoverageReason gives the stable cause.
	CoverageUnknown bool   `json:"coverage_unknown,omitempty"`
	CoverageReason  string `json:"coverage_reason,omitempty"`
	// SnapshotWindow marks a windowed read that served the current snapshot of
	// the source instead of enumerating the requested window. The window
	// collectors set it, and AnnotateOutcomeCoverage reads it. It stays out of
	// the wire format.
	SnapshotWindow bool `json:"-"`
	// CollectedAt is the collection time of the oldest response the read
	// served. RunSource sets it from the source cache record. A collector
	// evaluates a time-dependent verdict at this time, so a cache hit keeps
	// the verdict of the original collection. It stays out of the wire format.
	CollectedAt time.Time `json:"-"`
	// UnknownTimeRecords counts records without a usable source time.
	UnknownTimeRecords int `json:"unknown_time_records,omitempty"`
	// TimestampQuality gives the weakest timestamp quality of the collected
	// items. The counters state how many items had each quality. They include
	// items that a selection limit or the byte budget omits.
	TimestampQuality             string `json:"timestamp_quality,omitempty"`
	ExactTimestamps              int    `json:"exact_timestamps,omitempty"`
	LowConfidenceTimestamps      int    `json:"low_confidence_timestamps,omitempty"`
	CollectionDerivedTimestamps  int    `json:"collection_derived_timestamps,omitempty"`
	MissingTimestamps            int    `json:"missing_timestamps,omitempty"`
	ClockOffsetSeconds           int64  `json:"clock_offset_seconds,omitempty"`
	ClockOffsetResolutionSeconds int    `json:"clock_offset_resolution_seconds,omitempty"`
	CacheState                   string `json:"cache_state,omitempty"`
	CacheAgeS                    int64  `json:"cache_age_seconds,omitempty"`
	DurationMS                   int64  `json:"duration_ms"`
}

// Bundle contains a multi-source response.
type Bundle struct {
	ServiceID      string          `json:"service_id,omitempty"`
	RequestedStart time.Time       `json:"requested_start,omitempty"`
	RequestedEnd   time.Time       `json:"requested_end,omitempty"`
	EffectiveStart time.Time       `json:"effective_start,omitempty"`
	EffectiveEnd   time.Time       `json:"effective_end,omitempty"`
	Items          []Item          `json:"items"`
	Sources        []SourceOutcome `json:"sources"`
	// OrderConfidence is exact or approximate for the cross-source order.
	OrderConfidence string `json:"order_confidence"`
	// ApproximateOrderPairs counts the returned items whose order relative to an
	// earlier item of another source is uncertain.
	ApproximateOrderPairs int `json:"approximate_order_pairs,omitempty"`
	// UncertainOrderRefs lists bounded references to the uncertain cross-source
	// order comparisons. Each entry names the positions of two items in the
	// Items array whose relative order is uncertain. The list names every
	// uncertain comparison in timeline order and holds at most
	// MaxUncertainOrderRefs entries. The display order is not a causal order.
	UncertainOrderRefs []UncertainOrderRef `json:"uncertain_order_refs,omitempty"`
	// UncertainOrderRefsTruncated reports that more comparisons remain
	// uncertain than the list holds. The list then names the first
	// MaxUncertainOrderRefs comparisons in timeline order.
	UncertainOrderRefsTruncated bool      `json:"uncertain_order_refs_truncated,omitempty"`
	Complete                    bool      `json:"complete"`
	SourceComplete              bool      `json:"source_complete"`
	DeliveryComplete            bool      `json:"delivery_complete"`
	Reason                      string    `json:"reason,omitempty"`
	Truncated                   bool      `json:"truncated"`
	Compact                     bool      `json:"compact"`
	ByteBudget                  int       `json:"byte_budget"`
	ByteSize                    int       `json:"byte_size"`
	SelectionTruncated          bool      `json:"selection_truncated"`
	ByteBudgetTruncated         bool      `json:"byte_budget_truncated"`
	OmittedItems                int       `json:"omitted_items"`
	OmittedSources              []string  `json:"omitted_sources"`
	Warnings                    []string  `json:"warnings,omitempty"`
	FactualSummary              string    `json:"factual_summary,omitempty"`
	RetrievedAt                 time.Time `json:"retrieved_at"`
	// Scope is set only for a host or dependency-group call. A service call
	// leaves it empty, so its output does not change.
	Scope *ScopeSummary `json:"scope,omitempty"`
	// HasMore reports that omitted retained items remain. NextCursor continues
	// the pagination. See the cursor documentation in docs/tools.md. HasMore is
	// a pointer: a response without pagination leaves it nil and keeps its
	// previous byte size. Every cursor page states it, including the last page
	// with false.
	HasMore    *bool  `json:"has_more,omitempty"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// KeepNewest puts items in order and keeps the newest max entries.
// The returned slice stays in SortItems order (oldest first among keepers).
func KeepNewest(items []Item, max int) ([]Item, bool) {
	if max <= 0 || len(items) <= max {
		SortItems(items)
		return items, false
	}
	SortItems(items)
	return items[len(items)-max:], true
}

// snapshotTieWindow is the gap below which two adjacent snapshot reads count as
// one read. Concurrent reads start in a random order within this gap.
const snapshotTieWindow = time.Second

// SortItems puts evidence in order by time, source, stable source position,
// source identity, and then id. An opaque id must not decide equal-time order.
// Snapshot items with read times in one snapshotTieWindow use the source order,
// because their read order depends on goroutine scheduling.
func SortItems(items []Item) {
	sortByTime(items)
	for start := 0; start < len(items); {
		end := start + 1
		for end < len(items) && isSnapshotTie(items[end-1], items[end]) {
			end++
		}
		sortSnapshotTie(items[start:end])
		start = end
	}
}

// isSnapshotTie reports two adjacent items that both carry the server read time
// and that the server read at nearly the same time.
func isSnapshotTie(a, b Item) bool {
	first, _ := ItemTimeQuality(a)
	second, _ := ItemTimeQuality(b)
	return first == TimeQualityCollectionDerived && second == TimeQualityCollectionDerived &&
		b.ObservedAt.Sub(a.ObservedAt) < snapshotTieWindow
}

// sortSnapshotTie orders tied snapshot items by source and service. Items of
// one binding keep the order of sortByTime.
func sortSnapshotTie(items []Item) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Source != items[j].Source {
			return items[i].Source < items[j].Source
		}
		return items[i].ServiceID < items[j].ServiceID
	})
}

func sortByTime(items []Item) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if !a.ObservedAt.Equal(b.ObservedAt) {
			return a.ObservedAt.Before(b.ObservedAt)
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		if a.ServiceID != b.ServiceID {
			return a.ServiceID < b.ServiceID
		}
		if a.Order != b.Order {
			return a.Order < b.Order
		}
		if a.SourceID != b.SourceID {
			return a.SourceID < b.SourceID
		}
		return a.ID < b.ID
	})
}

// SortOutcomes puts outcomes in order by kind and then name.
func SortOutcomes(outcomes []SourceOutcome) {
	sort.SliceStable(outcomes, func(i, j int) bool {
		if outcomes[i].Kind != outcomes[j].Kind {
			return outcomes[i].Kind < outcomes[j].Kind
		}
		if outcomes[i].ServiceID != outcomes[j].ServiceID {
			return outcomes[i].ServiceID < outcomes[j].ServiceID
		}
		return outcomes[i].SourceName < outcomes[j].SourceName
	})
}

// MarkSourceFreshness records the source-derived freshness before a cache
// delivery changes Freshness to cached.
func MarkSourceFreshness(items []Item) {
	for index := range items {
		if items[index].SourceFreshness == "" {
			items[index].SourceFreshness = items[index].Freshness
		}
	}
}

// ComputeFreshness gives a freshness category for age relative to now. It
// uses the normal profile, which keeps the original global thresholds. A
// source that selects another profile uses ComputeFreshnessWith.
func ComputeFreshness(observed, now time.Time) Freshness {
	thresholds, _ := ProfileThresholds(ProfileNormal)
	return ComputeFreshnessWith(observed, now, thresholds)
}
