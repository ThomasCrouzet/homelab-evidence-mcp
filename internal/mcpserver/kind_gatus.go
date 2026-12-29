package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/gatus"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// gatusKind describes the gatus source kind.
func gatusKind() registry.Kind {
	return registry.Kind{
		Name:              evidence.SourceGatus,
		AttributeSchemas:  gatusAttributeSchemas(),
		InstanceClock:     true,
		AlwaysReported:    true,
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityCritical},
		Capabilities:      []string{"service_status", "incident_context", "historical_results"},
		Feature:           "gatus",
		CompatibilityNote: "Gatus uses GET /api/v1/endpoints/statuses. It selects the result with the maximum timestamp, not by slice order.",
		Binding:           config.BindingCodecFor("gatus"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &gatus.Client{HTTP: env.HTTP, DestName: env.DestName, Headers: env.Headers, Redact: env.Redact}, nil
		},
		Collector: registry.Collector{
			Snapshot: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.GatusRef)
				if !ok {
					return bindingMismatch(evidence.SourceGatus)
				}
				return collectGatusStatus(ctx, host, serviceID, ref)
			},
			Window: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.GatusRef)
				if !ok {
					return bindingMismatch(evidence.SourceGatus)
				}
				return collectGatusWindow(ctx, host, serviceID, ref, window.Start, window.End, window.Limit)
			},
		},
	}
}
