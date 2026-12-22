package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/tailscale"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// tailscaleHost gives one Tailscale client to the collector.
type tailscaleHost struct {
	stubHost
	client *tailscale.Client
}

func (h *tailscaleHost) Adapters(evidence.SourceKind) map[string]any {
	return map[string]any{"ts": h.client}
}

// TestTailscaleWindowBoundsTheSnapshot proves that a device state stays out of
// a window that does not contain the collection time, and that an item in the
// window names its bounds.
func TestTailscaleWindowBoundsTheSnapshot(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"devices":[{"nodeId":"nSynthetic1","connectedToControl":true}]}`))
	}))
	defer server.Close()
	client := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second})
	if err := client.RegisterDestination("ts", server.URL); err != nil {
		t.Fatal(err)
	}
	host := &tailscaleHost{client: &tailscale.Client{HTTP: client, DestName: "ts"}}
	ref := config.TailscaleRef{Source: "ts", Tailnet: "example.com", Devices: []string{"nSynthetic1"}}
	now := time.Now().UTC()

	outcome, items := collectTailscaleWindow(context.Background(), host, "edge", ref,
		registry.Window{Start: now.Add(-time.Hour), End: now, Limit: 10})
	if len(items) != 1 || outcome.ItemCount != 1 || items[0].WindowStart == nil || items[0].WindowEnd == nil {
		t.Fatalf("current window: outcome %+v, items %+v", outcome, items)
	}
	outcome, items = collectTailscaleWindow(context.Background(), host, "edge", ref,
		registry.Window{Start: now.Add(time.Hour), End: now.Add(2 * time.Hour), Limit: 10})
	if len(items) != 0 || outcome.ItemCount != 0 || outcome.Reason != "empty_result" {
		t.Fatalf("later window: outcome %+v, items %+v", outcome, items)
	}
}
