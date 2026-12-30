package evidence

import "time"

// MaxUncertainOrderRefs bounds the number of uncertain order references that
// a response carries. The bound keeps the additional data within the response
// byte budget. A timeline with more uncertain comparisons than the bound
// reports the first MaxUncertainOrderRefs references in timeline order and
// marks the list as truncated.
const MaxUncertainOrderRefs = 32

// UncertainOrderRef identifies one uncertain order comparison between two
// items of a sorted timeline. The indices are positions in the items array of
// the same response. They are deterministic: they follow the sort order, not
// the random opaque item identifiers.
type UncertainOrderRef struct {
	// Earlier is the index of the earlier item in the sorted items array.
	Earlier int `json:"earlier"`
	// Later is the index of the later item in the sorted items array. The
	// order of Later relative to Earlier is uncertain.
	Later int `json:"later"`
}

// OrderDetails computes the cross-source order details of a timeline that is
// already in SortItems order. It returns the order confidence, the number of
// items whose order relative to an earlier item of another source is
// uncertain, the bounded references to the uncertain comparisons, and whether
// the bound truncated the reference list.
func OrderDetails(items []Item) (confidence string, pairs int, refs []UncertainOrderRef, truncated bool) {
	return OrderDetailsBy(items, func(item Item) OrderOrigin {
		return OrderOrigin{Read: string(item.Source), Clock: string(item.Source)}
	}, MaxUncertainOrderRefs)
}

// OrderDetailsBy is OrderDetails for a timeline in which several reads can
// have the same source kind. The origin function states the read and the
// clock of each item, like in OrderConfidenceBy. The maxRefs bound limits the
// number of returned references. A bound of zero or less returns no reference
// and never marks the list as truncated, but it keeps the pair count.
//
// The references name every uncertain comparison in timeline order, ordered
// by the later position and then the earlier position. Two items compare
// uncertain when their reads differ, when one reliable clock did not date
// both with an exact time, and when the low bound of the later item reaches
// the high bound of the earlier item within FutureTolerance. Each uncertain
// item counts once in pairs, although the references name each of its
// uncertain comparisons. One pass computes the count and the references, so
// the two fields cannot disagree about the same items.
func OrderDetailsBy(items []Item, origin func(Item) OrderOrigin, maxRefs int) (confidence string, pairs int, refs []UncertainOrderRef, truncated bool) {
	if len(items) < 2 {
		return OrderConfidenceExact, 0, nil, false
	}
	type itemBound struct {
		origin OrderOrigin
		low    time.Time
		high   time.Time
		exact  bool
	}
	bounds := make([]itemBound, len(items))
	for index, item := range items {
		low, high := timeBounds(item)
		bounds[index] = itemBound{origin: origin(item), low: low, high: high, exact: low.Equal(high)}
	}
	for later := 1; later < len(items); later++ {
		key := bounds[later]
		uncertain := false
		for earlier := 0; earlier < later; earlier++ {
			other := bounds[earlier]
			if other.origin.Read == key.origin.Read {
				continue
			}
			if other.origin.Clock == key.origin.Clock && other.exact && key.exact {
				continue
			}
			if key.low.Sub(other.high) >= FutureTolerance {
				continue
			}
			// The order of the item at later relative to the item at earlier
			// is uncertain.
			uncertain = true
			if maxRefs <= 0 {
				break
			}
			if len(refs) < maxRefs {
				refs = append(refs, UncertainOrderRef{Earlier: earlier, Later: later})
				continue
			}
			truncated = true
			break
		}
		if uncertain {
			pairs++
		}
	}
	if pairs > 0 {
		return OrderConfidenceApproximate, pairs, refs, truncated
	}
	return OrderConfidenceExact, 0, refs, truncated
}
