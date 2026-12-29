package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/ntfy"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// ntfyKind describes the ntfy source kind.
func ntfyKind() registry.Kind {
	read := func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
		ref, ok := binding.(config.NtfyRef)
		if !ok {
			return bindingMismatch(evidence.SourceNtfy)
		}
		return collectNtfy(ctx, host, serviceID, ref, window.Start, window.End, window.LogLimit)
	}
	return registry.Kind{
		Name:              evidence.SourceNtfy,
		AttributeSchemas:  ntfyAttributeSchemas(),
		InstanceClock:     true,
		AlwaysReported:    true,
		Tools:             []registry.Tool{registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityCritical, evidence.SeverityWarning},
		Capabilities:      []string{"incident_context", "stored_notifications"},
		Feature:           "ntfy",
		CompatibilityNote: "ntfy uses GET /{topic}/json?poll=1. The configuration supplies the topic.",
		Binding:           config.BindingCodecFor("ntfy"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &ntfy.Client{
				HTTP:         env.HTTP,
				DestName:     env.DestName,
				Headers:      env.Headers,
				Redact:       env.Redact,
				MaxLineBytes: env.Limits.MaxLogLineBytes,
			}, nil
		},
		Collector: registry.Collector{
			Window: read,
			Diagnostic: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.NtfyRef)
				if !ok {
					return bindingMismatch(evidence.SourceNtfy)
				}
				return collectNtfyDiagnostic(ctx, host, serviceID, ref, window.Start, window.End, 1)
			},
		},
	}
}
