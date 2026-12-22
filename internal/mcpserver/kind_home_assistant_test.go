package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/homeassistant"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// homeAssistantHost gives one Home Assistant client to the collector.
type homeAssistantHost struct {
	stubHost
	client *homeassistant.Client
}

func (h *homeAssistantHost) Adapters(evidence.SourceKind) map[string]any {
	return map[string]any{"ha": h.client}
}

// TestHomeAssistantWindowWithoutHistory proves that a binding without history
// and logbook gives the entity state for a current window, and sends no request
// for a past window.
func TestHomeAssistantWindowWithoutHistory(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/api/states/"+conformanceHomeAssistantEntity {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(conformanceFixture("homeassistant/state-available-2026.12.3.json")))
	}))
	defer server.Close()
	client := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second})
	if err := client.RegisterDestination("ha", server.URL); err != nil {
		t.Fatal(err)
	}
	host := &homeAssistantHost{client: &homeassistant.Client{HTTP: client, DestName: "ha"}}
	ref := config.HomeAssistantRef{Source: "ha", Entities: []string{conformanceHomeAssistantEntity}}
	now := time.Now().UTC()

	outcome, items := collectHomeAssistantWindow(context.Background(), host, "boiler", ref,
		registry.Window{Start: now.Add(-3 * time.Hour), End: now.Add(-2 * time.Hour), Limit: 10})
	if outcome.Reason != "unsupported_history" || len(items) != 0 || requests != 0 {
		t.Fatalf("past window: outcome %+v, %d items, %d requests", outcome, len(items), requests)
	}

	outcome, items = collectHomeAssistantWindow(context.Background(), host, "boiler", ref,
		registry.Window{Start: now.Add(-time.Hour), End: now, Limit: 10})
	if outcome.Status != "ok" || outcome.Reason != "" || len(items) != 1 || requests != 1 {
		t.Fatalf("current window: outcome %+v, %d items, %d requests", outcome, len(items), requests)
	}

	// The window tolerance permits a start that is some seconds ahead.
	outcome, items = collectHomeAssistantWindow(context.Background(), host, "boiler", ref,
		registry.Window{Start: now.Add(20 * time.Second), End: now.Add(time.Minute), Limit: 10})
	if len(items) != 0 || outcome.ItemCount != 0 || outcome.Reason != "empty_result" {
		t.Fatalf("later window: outcome %+v, %d items", outcome, len(items))
	}
}
