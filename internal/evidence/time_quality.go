package evidence

import "time"

// TimeQuality states how an item obtained observed_at.
type TimeQuality string

const (
	// TimeQualityExact means the source supplied the event time.
	TimeQualityExact TimeQuality = "exact"
	// TimeQualityLowConfidence means the source supplied a time without a zone,
	// so the time bounds the event only loosely.
	TimeQualityLowConfidence TimeQuality = "low_confidence"
	// TimeQualityCollectionDerived means observed_at is the server read time,
	// because the source did not supply an event time.
	TimeQualityCollectionDerived TimeQuality = "collection_derived"
	// TimeQualityMissing means the item has no usable time.
	TimeQualityMissing TimeQuality = "missing"
)

// OrderConfidence values for a cross-source timeline.
const (
	OrderConfidenceExact       = "exact"
	OrderConfidenceApproximate = "approximate"
)

// FutureTolerance is the allowed lead of a source clock over the server clock.
// A larger lead marks a future-dated timestamp.
const FutureTolerance = 5 * time.Second

// ClockOffsetResolutionSeconds is the resolution of the clock offset indicator.
// The indicator is a lower bound, so the server rounds the lead down.
const ClockOffsetResolutionSeconds = 1

// zoneUncertaintySeconds bounds a time without a zone. The server reads it as
// UTC, and civil offsets stay between UTC-12 and UTC+14.
const zoneUncertaintySeconds int64 = 14 * 60 * 60

// TimeUncertaintyUnbounded marks a time with no usable bound.
const TimeUncertaintyUnbounded int64 = -1

// ItemTimeQuality gives the timestamp quality of one item and the uncertainty
// of observed_at in whole seconds. The uncertainty is TimeUncertaintyUnbounded
// when the event time has no bound.
//
// Only positive evidence of a source time gives an exact quality:
//   - Loki and ntfy drop a record without a source time.
//   - Gatus and each new kind state in attributes if the item has a source time
//     (source_time_known) and a zone (source_zone_known).
//   - A Healthchecks transition carries the source time. A snapshot reports the
//     read time. last_ping does not bound the state change, because a check can
//     stay up or down through many pings.
//   - Docker, Beszel, and an item without source_time_known report the read
//     time.
func ItemTimeQuality(item Item) (TimeQuality, int64) {
	if item.ObservedAt.IsZero() {
		return TimeQualityMissing, TimeUncertaintyUnbounded
	}
	switch item.Source {
	case SourceLoki, SourceNtfy:
		return TimeQualityExact, 0
	case SourceHealthchecks:
		if current, ok := item.Attributes["current"].(bool); ok && !current {
			return TimeQualityExact, 0
		}
	default:
		if known, ok := item.Attributes["source_time_known"].(bool); ok && known {
			if zone, ok := item.Attributes["source_zone_known"].(bool); ok && !zone {
				return TimeQualityLowConfidence, zoneUncertaintySeconds
			}
			return TimeQualityExact, 0
		}
	}
	return TimeQualityCollectionDerived, TimeUncertaintyUnbounded
}

// AnnotateItemTimes writes the timestamp quality fields of every item. It
// keeps observed_at unchanged, because a source time must stay the source time.
func AnnotateItemTimes(items []Item) {
	for index := range items {
		annotateItemTime(&items[index])
	}
}

func annotateItemTime(item *Item) {
	quality, uncertainty := ItemTimeQuality(*item)
	item.ObservedAtQuality = quality
	item.TimeUncertaintySeconds = 0
	if uncertainty > 0 {
		item.TimeUncertaintySeconds = uncertainty
	}
	item.ObservedAtFuture = false
	item.ClockSkewSeconds = 0
	if future, skew := futureSkew(*item); future {
		item.ObservedAtFuture = true
		if quality == TimeQualityExact {
			// A time without a zone can lead because of its zone.
			item.ClockSkewSeconds = skew
		}
	}
}

// futureSkew reports a source time ahead of the server clock beyond tolerance.
func futureSkew(item Item) (bool, int64) {
	if item.ObservedAt.IsZero() || item.RetrievedAt.IsZero() {
		return false, 0
	}
	skew := item.ObservedAt.Sub(item.RetrievedAt)
	if skew <= FutureTolerance {
		return false, 0
	}
	return true, int64(skew / time.Second)
}

// AnnotateOutcomeTimes writes the per-source timestamp summary. Pass all
// collected items, before a selection or a byte budget drops some of them.
// An outcome without items gets no summary.
func AnnotateOutcomeTimes(outcomes []SourceOutcome, items []Item) {
	for index := range outcomes {
		outcome := &outcomes[index]
		outcome.TimestampQuality = ""
		outcome.ExactTimestamps = 0
		outcome.LowConfidenceTimestamps = 0
		outcome.CollectionDerivedTimestamps = 0
		outcome.MissingTimestamps = 0
		outcome.ClockOffsetSeconds = 0
		outcome.ClockOffsetResolutionSeconds = 0
		if outcome.ItemCount == 0 {
			continue
		}
		var worst TimeQuality
		offset := int64(0)
		count := 0
		for _, item := range items {
			if item.Source != outcome.Kind {
				continue
			}
			if outcome.ServiceID != "" && item.ServiceID != outcome.ServiceID {
				continue
			}
			quality, _ := ItemTimeQuality(item)
			count++
			switch quality {
			case TimeQualityExact:
				outcome.ExactTimestamps++
			case TimeQualityLowConfidence:
				outcome.LowConfidenceTimestamps++
			case TimeQualityCollectionDerived:
				outcome.CollectionDerivedTimestamps++
			default:
				outcome.MissingTimestamps++
			}
			if worst == "" || qualityRank(quality) > qualityRank(worst) {
				worst = quality
			}
			if future, skew := futureSkew(item); future && quality == TimeQualityExact && skew > offset {
				offset = skew
			}
		}
		if count == 0 {
			continue
		}
		outcome.TimestampQuality = string(worst)
		if offset > 0 {
			outcome.ClockOffsetSeconds = offset
			outcome.ClockOffsetResolutionSeconds = ClockOffsetResolutionSeconds
		}
	}
}

func qualityRank(quality TimeQuality) int {
	switch quality {
	case TimeQualityLowConfidence:
		return 1
	case TimeQualityCollectionDerived:
		return 2
	case TimeQualityMissing:
		return 3
	}
	return 0
}

// OrderConfidence labels the cross-source order of items that are already in
// SortItems order. The count is the number of items whose order relative to an
// earlier item of another source is uncertain. Each item counts once. A gap
// below FutureTolerance is uncertain, because the server does not mark a clock
// lead up to that value.
func OrderConfidence(items []Item) (string, int) {
	return OrderConfidenceBy(items, func(item Item) OrderOrigin {
		return OrderOrigin{Read: string(item.Source), Clock: string(item.Source)}
	})
}

// OrderOrigin states where an item of a multi-service timeline comes from.
type OrderOrigin struct {
	// Read identifies one source read. The items of one read keep the order of
	// their source.
	Read string
	// Clock identifies the clock that dated the item. Two exact times of one
	// clock have a certain order.
	Clock string
}

// OrderConfidenceBy is OrderConfidence for a timeline in which several reads
// can have the same source kind.
func OrderConfidenceBy(items []Item, origin func(Item) OrderOrigin) (string, int) {
	type reachKey struct {
		OrderOrigin
		exact bool
	}
	// latest holds the latest possible event time per origin. A check of
	// adjacent items alone would miss a pair with a same-origin item between.
	latest := make(map[reachKey]time.Time)
	pairs := 0
	for _, item := range items {
		low, high := timeBounds(item)
		key := reachKey{origin(item), low.Equal(high)}
		for other, reach := range latest {
			sameClock := other.Clock == key.Clock && other.exact && key.exact
			if other.Read != key.Read && !sameClock && low.Sub(reach) < FutureTolerance {
				pairs++
				break
			}
		}
		if high.After(latest[key]) {
			latest[key] = high
		}
	}
	if pairs > 0 {
		return OrderConfidenceApproximate, pairs
	}
	return OrderConfidenceExact, 0
}

// timeBounds gives the earliest and the latest possible event time. A
// future-dated or unbounded time has no usable bound.
func timeBounds(item Item) (time.Time, time.Time) {
	_, uncertainty := ItemTimeQuality(item)
	if future, _ := futureSkew(item); future || uncertainty == TimeUncertaintyUnbounded {
		return time.Time{}, time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	}
	span := time.Duration(uncertainty) * time.Second
	return item.ObservedAt.Add(-span), item.ObservedAt.Add(span)
}
