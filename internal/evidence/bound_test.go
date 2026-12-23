package evidence

import (
	"fmt"
	"testing"
	"time"
)

func boundFixture(severities ...Severity) []Item {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	items := make([]Item, len(severities))
	for index, severity := range severities {
		items[index] = Item{
			ID: fmt.Sprint(index), Source: SourceGatus, Severity: severity,
			ObservedAt: at.Add(time.Duration(index) * time.Minute), RetrievedAt: at.Add(time.Hour),
		}
	}
	return items
}

func boundIDs(items []Item) string {
	out := ""
	for _, item := range items {
		out += item.ID
	}
	return out
}

// TestKeepWorst detects a bound that drops a worse item, that changes the order
// of the kept items, or that reports a cut that did not occur.
func TestKeepWorst(t *testing.T) {
	mixed := []Severity{SeverityInfo, SeverityUnknown, SeverityWarning, SeverityInfo, SeverityCritical, SeverityError}
	same := []Severity{SeverityInfo, SeverityInfo, SeverityInfo, SeverityInfo}
	for _, test := range []struct {
		name          string
		severities    []Severity
		max           int
		first, newest string
		cut           bool
	}{
		{"critical", mixed, 1, "4", "4", true},
		{"error", mixed, 2, "45", "45", true},
		{"warning", mixed, 3, "245", "245", true},
		{"unknown", mixed, 4, "1245", "1245", true},
		{"healthy tie", mixed, 5, "01245", "12345", true},
		{"equal", same, 2, "01", "23", true},
		{"at the bound", same, 4, "0123", "0123", false},
		{"no bound", same, 0, "0123", "0123", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			kept, cut := KeepWorst(boundFixture(test.severities...), test.max)
			if boundIDs(kept) != test.first || cut != test.cut {
				t.Errorf("KeepWorst = %s cut=%v, want %s cut=%v", boundIDs(kept), cut, test.first, test.cut)
			}
			kept, cut = KeepWorstNewest(boundFixture(test.severities...), test.max)
			if boundIDs(kept) != test.newest || cut != test.cut {
				t.Errorf("KeepWorstNewest = %s cut=%v, want %s cut=%v", boundIDs(kept), cut, test.newest, test.cut)
			}
		})
	}
}

// TestKeepWorstNewestSortsTheItems detects a result without the evidence order.
func TestKeepWorstNewestSortsTheItems(t *testing.T) {
	for _, max := range []int{0, 2} {
		items := boundFixture(SeverityError, SeverityInfo, SeverityError)
		items[0], items[2] = items[2], items[0]
		want := map[int]string{0: "012", 2: "02"}[max]
		if kept, _ := KeepWorstNewest(items, max); boundIDs(kept) != want {
			t.Errorf("max %d: order = %s, want %s", max, boundIDs(kept), want)
		}
	}
}

// TestKeepWorstRowsCountsTheOmittedRows detects a wrong count of omitted rows.
func TestKeepWorstRowsCountsTheOmittedRows(t *testing.T) {
	rows := []string{"info", "error", "info"}
	kept, omitted := KeepWorstRows(rows, 1, func(row string) Severity { return Severity(row) })
	if len(kept) != 1 || kept[0] != "error" || omitted != 2 {
		t.Fatalf("kept %v omitted %d, want the error row and 2", kept, omitted)
	}
}
