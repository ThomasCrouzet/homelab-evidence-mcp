package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/unifi"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

type unifiHost struct {
	stubHost
	client *unifi.Client
}

func (h *unifiHost) Adapters(evidence.SourceKind) map[string]any {
	return map[string]any{"ui": h.client}
}

func TestUnifiWindowBoundsTheSnapshot(t *testing.T) {
	const siteID = "11111111-1111-4111-8111-111111111111"
	const devID = "22222222-2222-4222-8222-222222222222"
	state := "ONLINE"
	now := time.Now().UTC()
	heartbeat := now.Add(-time.Minute).Format("2006-01-02T15:04:05.000Z")
	next := now.Add(4 * time.Minute).Format("2006-01-02T15:04:05.000Z")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case unifi.InfoPath:
			_, _ = w.Write([]byte(`{"applicationVersion":"11.1.61"}`))
		case unifi.SitesPath:
			_, _ = w.Write([]byte(`{"count":1,"data":[{"id":"` + siteID + `","internalReference":"default","name":"example.internal"}],"limit":200,"offset":0,"totalCount":1}`))
		case unifi.DevicesPath(siteID):
			_, _ = w.Write([]byte(`{"count":1,"data":[{"id":"` + devID + `","name":"ap.example.invalid","model":"U6-LR","macAddress":"02:00:00:00:00:02","ipAddress":"192.0.2.12","state":"` + state + `","firmwareVersion":"9.1.0","firmwareUpdatable":false,"supported":true,"features":["accessPoint"],"interfaces":["radios"]}],"limit":200,"offset":0,"totalCount":1}`))
		case unifi.StatisticsPath(siteID, devID):
			_, _ = w.Write([]byte(`{"interfaces":{"radios":[]},"lastHeartbeatAt":"` + heartbeat + `","nextHeartbeatAt":"` + next + `"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second})
	if err := client.RegisterDestination("ui", server.URL); err != nil {
		t.Fatal(err)
	}
	host := &unifiHost{client: &unifi.Client{HTTP: client, DestName: "ui"}}
	ref := config.UnifiRef{Source: "ui", Site: "example.internal", Devices: []string{"ap.example.invalid"}}

	outcome, items := collectUnifiWindow(context.Background(), host, "edge", ref,
		registry.Window{Start: now.Add(-time.Hour), End: now, Limit: 10})
	if len(items) != 1 || outcome.ItemCount != 1 || items[0].WindowStart == nil || items[0].WindowEnd == nil {
		t.Fatalf("current window: outcome %+v, items %+v", outcome, items)
	}
	outcome, items = collectUnifiWindow(context.Background(), host, "edge", ref,
		registry.Window{Start: now.Add(time.Hour), End: now.Add(2 * time.Hour), Limit: 10})
	if len(items) != 0 || outcome.ItemCount != 0 || outcome.Reason != "empty_result" {
		t.Fatalf("later window: outcome %+v, items %+v", outcome, items)
	}

	// An offline device keeps an old heartbeat. The state is current, so the
	// window must hold the device.
	state = "OFFLINE"
	heartbeat = now.Add(-72 * time.Hour).Format("2006-01-02T15:04:05.000Z")
	next = now.Add(-72*time.Hour + 5*time.Minute).Format("2006-01-02T15:04:05.000Z")
	outcome, items = collectUnifiWindow(context.Background(), host, "edge", ref,
		registry.Window{Start: now.Add(-time.Hour), End: now, Limit: 10})
	if len(items) != 1 || outcome.ItemCount != 1 || items[0].Attributes["state"] != "offline" {
		t.Fatalf("offline device in a current window: outcome %+v, items %+v", outcome, items)
	}
	if items[0].Attributes["last_heartbeat"] != now.Add(-72*time.Hour).Truncate(time.Millisecond).Format(time.RFC3339Nano) || items[0].Attributes["heartbeat_status"] != "stale" {
		t.Fatalf("offline heartbeat attributes %+v", items[0].Attributes)
	}
}
