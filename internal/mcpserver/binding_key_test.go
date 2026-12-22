package mcpserver

import (
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

// TestBindingKeyComparesValues detects a key that holds the address of a
// pointer. Two services with the same binding would then not share one read.
func TestBindingKeyComparesValues(t *testing.T) {
	binding := func(threshold float64) config.Binding {
		return config.PrometheusRef{Source: "prom", Queries: []config.PrometheusQuery{{Name: "up", Expression: "up", WarningBelow: &threshold}}}
	}
	first, second := bindingKey(binding(1)), bindingKey(binding(1))
	if first != second {
		t.Error("two equal bindings have different keys")
	}
	if first == bindingKey(binding(2)) {
		t.Error("two thresholds have the same key")
	}
}
