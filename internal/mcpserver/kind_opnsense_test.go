package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/opnsense"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
)

// opnsenseHost gives one OPNsense client to the collector.
type opnsenseHost struct {
	stubHost
	client *opnsense.Client
}

func (h *opnsenseHost) Adapters(evidence.SourceKind) map[string]any {
	return map[string]any{"opn": h.client}
}

// TestOpnsenseOutcomeStatesTheCoverage proves that the source outcome tells an
// absent object from a list that the source cut.
func TestOpnsenseOutcomeStatesTheCoverage(t *testing.T) {
	for name, test := range map[string]struct {
		services string
		reason   string
		cut      bool
	}{
		"absent object": {`{"total":1,"rowCount":1,"current":1,"rows":[{"id":"cron","running":1,"locked":0}]}`, "unmatched_binding", false},
		"cut list":      {`{"total":9,"rowCount":1,"current":1,"rows":[{"id":"cron","running":1,"locked":0}]}`, "truncated", true},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case opnsense.FirmwarePath:
					_, _ = w.Write([]byte(conformanceFixture("opnsense/firmware-status-26.7.11.json")))
				case opnsense.ServicesPath:
					_, _ = w.Write([]byte(test.services))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			client := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second})
			if err := client.RegisterDestination("opn", server.URL); err != nil {
				t.Fatal(err)
			}
			host := &opnsenseHost{client: &opnsense.Client{HTTP: client, DestName: "opn"}}
			outcome, _ := collectOpnsense(context.Background(), host, "edge", config.OpnsenseRef{Source: "opn", Services: []string{"openssh"}})
			if outcome.Status != "ok" || outcome.Complete || outcome.Reason != test.reason || outcome.UpstreamTruncated != test.cut {
				t.Fatalf("outcome %+v", outcome)
			}
		})
	}
}
