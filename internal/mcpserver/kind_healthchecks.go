package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/healthchecks"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// healthchecksKind describes the healthchecks source kind.
func healthchecksKind() registry.Kind {
	return registry.Kind{
		Name:              evidence.SourceHealthchecks,
		AttributeSchemas:  healthchecksAttributeSchemas(),
		InstanceClock:     true,
		AlwaysReported:    true,
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolFailedCrons, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityWarning},
		Capabilities:      []string{"service_status", "failed_crons", "current_state"},
		Feature:           "healthchecks",
		CompatibilityNote: "Healthchecks uses GET /api/v3/checks/ with X-Api-Key. It accepts the unique_key from a read-only key. It does not include ping URLs, UUIDs, or unique keys.",
		Binding:           config.BindingCodecFor("healthchecks"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &healthchecks.Client{
				HTTP:     env.HTTP,
				DestName: env.DestName,
				Headers:  env.Headers,
				Redact:   env.Redact,
			}, nil
		},
		Collector: registry.Collector{
			Snapshot: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.HealthchecksRef)
				if !ok {
					return bindingMismatch(evidence.SourceHealthchecks)
				}
				return collectHCStatus(ctx, host, serviceID, ref)
			},
			Window: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.HealthchecksRef)
				if !ok {
					return bindingMismatch(evidence.SourceHealthchecks)
				}
				return collectHCWindow(ctx, host, serviceID, ref, window.Start, window.End)
			},
			Crons: func(ctx context.Context, host registry.Host, services []config.Service, window registry.Window) ([]evidence.SourceOutcome, []evidence.Item, bool) {
				return collectRegisteredFailedCrons(ctx, host, services, window.Start, window.End)
			},
		},
	}
}
