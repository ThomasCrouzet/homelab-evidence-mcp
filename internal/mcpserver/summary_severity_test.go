package mcpserver

import (
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// TestSummaryCountsNoInformation detects a kind whose informational items the
// factual summary counts. The sentence names warning and error severity only.
func TestSummaryCountsNoInformation(t *testing.T) {
	for _, kind := range builtinKinds() {
		if kind.CountsSeverity(evidence.SeverityInfo) {
			t.Errorf("%s: an info item counts as a warning or an error", kind.Name)
		}
	}
}
