package mcpserver

import (
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/prometheus"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// TestPrometheusLossIsNeverComplete detects a loss of a read that the source
// outcome does not report.
func TestPrometheusLossIsNeverComplete(t *testing.T) {
	for reason, result := range map[string]prometheus.Result{
		"partial_invalid_records": {Discarded: 1},
		"unmatched_binding":       {MissingRules: 1},
		"truncated":               {Truncated: true},
		"partial_fetch":           {Partial: true},
		"retention_limited":       {RetentionLimited: true},
	} {
		outcome := evidence.SourceOutcome{Status: "ok", Complete: true}
		applyPrometheusResult(&outcome, result)
		if outcome.Complete || outcome.Reason != reason {
			t.Errorf("%+v: complete=%t reason=%q, want the reason %q", result, outcome.Complete, outcome.Reason, reason)
		}
	}
}
