package proxmox

import (
	"sort"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// severityRank orders a severity for a bound. A failure goes before a warning,
// a warning before an item whose state is unknown, and a healthy item last.
func severityRank(severity evidence.Severity) int {
	switch severity {
	case evidence.SeverityCritical:
		return 4
	case evidence.SeverityError:
		return 3
	case evidence.SeverityWarning:
		return 2
	case evidence.SeverityUnknown:
		return 1
	default:
		return 0
	}
}

// keepBySeverity applies the item limit to a snapshot. It keeps the items with
// the highest severity first, then the earliest item, and it restores the
// published order of the kept items, so the limit cannot hide a failure behind
// a healthy record.
func keepBySeverity(items []evidence.Item, max int) ([]evidence.Item, bool) {
	if max <= 0 || len(items) <= max {
		return items, false
	}
	kept := make([]int, len(items))
	for index := range kept {
		kept[index] = index
	}
	sort.SliceStable(kept, func(left, right int) bool {
		first, second := items[kept[left]], items[kept[right]]
		if a, b := severityRank(first.Severity), severityRank(second.Severity); a != b {
			return a > b
		}
		return kept[left] < kept[right]
	})
	kept = kept[:max]
	sort.Ints(kept)
	out := make([]evidence.Item, 0, max)
	for _, index := range kept {
		out = append(out, items[index])
	}
	return out, true
}

// keepRows applies a row bound to one sorted row slice. It keeps the rows whose
// state is worst first, then the earliest row, and it restores the sorted order
// of the kept rows, so the row bound cannot hide a failed row.
func keepRows[T any](rows []T, max int, severity func(T) evidence.Severity) ([]T, int) {
	if max <= 0 || len(rows) <= max {
		return rows, 0
	}
	kept := make([]int, len(rows))
	for index := range kept {
		kept[index] = index
	}
	sort.SliceStable(kept, func(left, right int) bool {
		a := severityRank(severity(rows[kept[left]]))
		b := severityRank(severity(rows[kept[right]]))
		if a != b {
			return a > b
		}
		return kept[left] < kept[right]
	})
	kept = kept[:max]
	sort.Ints(kept)
	out := make([]T, 0, max)
	for _, index := range kept {
		out = append(out, rows[index])
	}
	return out, len(rows) - max
}
