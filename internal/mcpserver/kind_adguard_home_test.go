package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/adguardhome"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// adGuardHomeHost gives one AdGuard Home client to the collector.
type adGuardHomeHost struct {
	stubHost
	client *adguardhome.Client
}

func (h *adGuardHomeHost) Adapters(evidence.SourceKind) map[string]any {
	return map[string]any{"dns": h.client}
}

// TestAdGuardHomeWindowWithoutQueryLog proves that a binding without the query
// log gives the current state for a current window, and an empty result for a
// window that starts after the collection time.
func TestAdGuardHomeWindowWithoutQueryLog(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/control/status":
			_, _ = w.Write([]byte(conformanceFixture("adguard-home/status-v1.0.3.json")))
		case "/control/stats":
			_, _ = w.Write([]byte(conformanceFixture("adguard-home/stats-v1.0.3.json")))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second})
	if err := client.RegisterDestination("dns", server.URL); err != nil {
		t.Fatal(err)
	}
	host := &adGuardHomeHost{client: &adguardhome.Client{HTTP: client, DestName: "dns"}}
	ref := config.AdGuardHomeRef{Source: "dns"}
	now := time.Now().UTC()

	outcome, items := collectAdGuardHomeWindow(context.Background(), host, "dns", ref,
		registry.Window{Start: now.Add(-time.Hour), End: now, Limit: 10})
	if outcome.Status != "ok" || outcome.Reason != "" || len(items) != 1 {
		t.Fatalf("current window: outcome %+v, %d items", outcome, len(items))
	}
	outcome, items = collectAdGuardHomeWindow(context.Background(), host, "dns", ref,
		registry.Window{Start: now.Add(20 * time.Second), End: now.Add(time.Minute), Limit: 10})
	if len(items) != 0 || outcome.ItemCount != 0 || outcome.Reason != "empty_result" {
		t.Fatalf("later window: outcome %+v, %d items", outcome, len(items))
	}
}
