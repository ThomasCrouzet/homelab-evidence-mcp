package mcpserver

import (
	"context"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// stubHost answers one collection without an HTTP client.
type stubHost struct {
	called int
}

func (h *stubHost) Adapters(evidence.SourceKind) map[string]any { return nil }

func (h *stubHost) Limits() config.Limits { return config.Limits{} }

func (h *stubHost) RunSource(ctx context.Context, sourceName string, kind evidence.SourceKind, fn func(context.Context) ([]evidence.Item, error)) (evidence.SourceOutcome, []evidence.Item) {
	h.called++
	items, err := fn(ctx)
	if err != nil {
		return evidence.SourceOutcome{SourceName: sourceName, Kind: kind, Status: "error", Reason: "upstream_error"}, nil
	}
	return evidence.SourceOutcome{SourceName: sourceName, Kind: kind, Status: "ok", ItemCount: len(items), Complete: true}, items
}

// TestMetricsHistoricalWindowIsUnsupported proves that a window that ends in
// the past reads nothing and reports unsupported_history.
func TestMetricsHistoricalWindowIsUnsupported(t *testing.T) {
	host := &stubHost{}
	ref := config.MetricsRef{Source: "prom", Families: []string{"node_load1"}}
	end := time.Now().UTC().Add(-6 * time.Hour)
	outcome, items := collectMetrics(context.Background(), host, "app", ref, registry.Window{Start: end.Add(-15 * time.Minute), End: end, Limit: 10})
	if outcome.Reason != "unsupported_history" || outcome.Complete || outcome.Status != "ok" {
		t.Fatalf("outcome %+v", outcome)
	}
	if len(items) != 0 || host.called != 0 {
		t.Fatalf("items=%d calls=%d", len(items), host.called)
	}
}

// TestMetricsReadErrorKeepsTheSourceName proves that a failed read still names
// the source, so the tool can report it.
func TestMetricsReadErrorKeepsTheSourceName(t *testing.T) {
	host := &stubHost{}
	ref := config.MetricsRef{Source: "prom", Families: []string{"node_load1"}}
	outcome, items := collectMetrics(context.Background(), host, "app", ref, registry.Window{})
	if outcome.Status != "error" || outcome.SourceName != "prom" || len(items) != 0 {
		t.Fatalf("outcome %+v", outcome)
	}
	if host.called != 1 {
		t.Fatalf("calls %d", host.called)
	}
}
