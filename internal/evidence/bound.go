package evidence

import "sort"

// SeverityRank orders the severities for a bound. A higher rank is worse. An
// unknown state goes before a healthy one, because it can hide a failure.
func SeverityRank(severity Severity) int {
	switch severity {
	case SeverityCritical:
		return 4
	case SeverityError:
		return 3
	case SeverityWarning:
		return 2
	case SeverityUnknown:
		return 1
	default:
		return 0
	}
}

// KeepWorstRows applies a bound to rows that have a state. It keeps the rows
// with the worst severity, then the first rows, and gives the number of omitted
// rows. The kept rows stay in their order.
func KeepWorstRows[T any](rows []T, max int, severity func(T) Severity) ([]T, int) {
	return keepWorst(rows, max, severity, false)
}

// KeepWorst applies KeepWorstRows to the items of one snapshot.
func KeepWorst(items []Item, max int) ([]Item, bool) {
	kept, omitted := keepWorst(items, max, itemSeverity, false)
	return kept, omitted > 0
}

// KeepWorstNewest puts items in order and applies a bound. It keeps the items
// with the worst severity, then the newest items. The kept items stay in
// SortItems order.
func KeepWorstNewest(items []Item, max int) ([]Item, bool) {
	SortItems(items)
	kept, omitted := keepWorst(items, max, itemSeverity, true)
	return kept, omitted > 0
}

func itemSeverity(item Item) Severity { return item.Severity }

func keepWorst[T any](rows []T, max int, severity func(T) Severity, lastWins bool) ([]T, int) {
	if max <= 0 || len(rows) <= max {
		return rows, 0
	}
	order := make([]int, len(rows))
	for index := range order {
		order[index] = index
	}
	sort.Slice(order, func(i, j int) bool {
		a, b := SeverityRank(severity(rows[order[i]])), SeverityRank(severity(rows[order[j]]))
		if a != b {
			return a > b
		}
		return (order[i] > order[j]) == lastWins
	})
	order = order[:max]
	sort.Ints(order)
	kept := make([]T, 0, max)
	for _, index := range order {
		kept = append(kept, rows[index])
	}
	return kept, len(rows) - max
}
