package unifi

import (
	"sort"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// severityRank orders a severity for a bound. A failure goes before a warning,
// a warning before an unknown state, and a healthy item last.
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

// keepRows applies a bound to the selected devices. It keeps the rows whose
// state is worst first, then the earliest row, and it restores the binding
// order of the kept rows, so the bound cannot hide a failed device.
func keepRows(rows []deviceSelection, max int, severity func(deviceSelection) evidence.Severity) ([]deviceSelection, int) {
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
	out := make([]deviceSelection, 0, max)
	for _, index := range kept {
		out = append(out, rows[index])
	}
	return out, len(rows) - max
}

// deviceSelectionSeverity gives the severity that the item of one selected
// device will carry. A device that the list does not prove and a shared name
// are unknown, because the adapter has no state for them.
func deviceSelectionSeverity(chosen deviceSelection) evidence.Severity {
	switch {
	case chosen.missing, chosen.ambiguous:
		return evidence.SeverityUnknown
	case chosen.record.State == nil:
		return evidence.SeverityUnknown
	default:
		return stateSeverity(mapState(*chosen.record.State))
	}
}
