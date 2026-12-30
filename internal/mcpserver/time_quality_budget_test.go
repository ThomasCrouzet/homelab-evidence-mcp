package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// TestOrderConfidenceAfterByteTrim detects an order marker that describes an
// omitted item, and a source summary that loses the omitted item.
func TestOrderConfidenceAfterByteTrim(t *testing.T) {
	t.Setenv("HC_ORDER_TOKEN", "fixture-token")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/endpoints/statuses" {
			_ = json.NewEncoder(w).Encode([]map[string]any{{"key": "web", "name": "web", "results": []map[string]any{{
				"success": true, "status": 200, "timestamp": time.Now().UTC().Add(-time.Minute).Format(time.RFC3339),
			}}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"checks": []map[string]any{{
			"name": "job", "slug": "job", "status": "down", "unique_key": fmt.Sprintf("%032d", 1),
		}}})
	}))
	defer server.Close()
	cfg, err := config.Parse([]byte(fmt.Sprintf(`version: 1
sources:
  gatus: { kind: gatus, base_url: %[1]s }
  hc: { kind: healthchecks, base_url: %[1]s, token_env: HC_ORDER_TOKEN }
services:
  - id: web
    sources:
      gatus: { source: gatus, endpoint_key: web }
      healthchecks: { source: hc, check_name: job }
`, server.URL)))
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		t.Fatal(err)
	}

	type view struct {
		items         []evidence.Item
		sources       []evidence.SourceOutcome
		confidence    string
		pairs         int
		refs          []evidence.UncertainOrderRef
		refsTruncated bool
		size          int
	}
	tools := map[string]func() view{
		"service_status": func() view {
			res, out, err := app.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "web"})
			if err != nil || res.IsError {
				t.Fatalf("service_status: %v %v", err, res)
			}
			body := out.(ServiceStatusOut)
			return view{
				items: body.Items, sources: body.Sources, confidence: body.OrderConfidence,
				pairs: body.ApproximateOrderPairs, refs: body.UncertainOrderRefs,
				refsTruncated: body.UncertainOrderRefsTruncated, size: body.ByteSize,
			}
		},
		"incident_context": func() view {
			res, out, err := app.toolIncidentContext(context.Background(), nil, incidentIn{ServiceID: "web", Duration: "10m"})
			if err != nil || res.IsError {
				t.Fatalf("incident_context: %v %v", err, res)
			}
			body := out.(IncidentContextOut)
			return view{
				items: body.Items, sources: body.Sources, confidence: body.OrderConfidence,
				pairs: body.ApproximateOrderPairs, refs: body.UncertainOrderRefs,
				refsTruncated: body.UncertainOrderRefsTruncated, size: body.ByteSize,
			}
		},
	}
	for name, probe := range tools {
		t.Run(name, func(t *testing.T) {
			app.Cfg.Limits.MaxIncidentBytes = 1 << 20
			full := probe()
			if len(full.items) != 2 || full.confidence != evidence.OrderConfidenceApproximate || full.pairs != 1 {
				t.Fatalf("full items=%d order=%s/%d, want 2 approximate/1", len(full.items), full.confidence, full.pairs)
			}
			// The healthchecks item has a collection-derived time, so its
			// order against the gatus item is uncertain and the list names
			// that one comparison.
			wantRefs := []evidence.UncertainOrderRef{{Earlier: 0, Later: 1}}
			if !slices.Equal(full.refs, wantRefs) || full.refsTruncated {
				t.Fatalf("full refs=%v truncated=%v, want %v and false", full.refs, full.refsTruncated, wantRefs)
			}
			app.Cfg.Limits.MaxIncidentBytes = full.size - 400
			trimmed := probe()
			if len(trimmed.items) != 1 || trimmed.confidence != evidence.OrderConfidenceExact || trimmed.pairs != 0 {
				t.Fatalf("trimmed items=%d order=%s/%d, want 1 exact/0", len(trimmed.items), trimmed.confidence, trimmed.pairs)
			}
			// The item drop removes the only uncertain comparison, so the
			// rebuilt list is empty and carries no truncation mark.
			if len(trimmed.refs) != 0 || trimmed.refsTruncated {
				t.Fatalf("trimmed refs=%v truncated=%v, want none", trimmed.refs, trimmed.refsTruncated)
			}
			for _, source := range trimmed.sources {
				if source.Kind == evidence.SourceGatus && source.ExactTimestamps != 1 {
					t.Fatalf("the omitted gatus item left the source summary: %+v", source)
				}
			}
		})
	}
}
