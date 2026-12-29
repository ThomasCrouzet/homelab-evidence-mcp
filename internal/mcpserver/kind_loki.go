package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/loki"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// lokiKind describes the loki source kind.
func lokiKind() registry.Kind {
	readLogs := func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
		ref, ok := binding.(config.LokiRef)
		if !ok {
			return bindingMismatch(evidence.SourceLoki)
		}
		return collectLoki(ctx, host, serviceID, ref, window.Start, window.End, window.Text, window.Regex, window.LogLimit)
	}
	return registry.Kind{
		Name:              evidence.SourceLoki,
		AttributeSchemas:  lokiAttributeSchemas(),
		AlwaysReported:    true,
		Tools:             []registry.Tool{registry.ToolSearchLogs, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityCritical},
		Capabilities:      []string{"search_logs", "incident_context", "historical_results"},
		Feature:           "loki",
		CompatibilityNote: "Loki uses GET /loki/api/v1/query_range. The configuration supplies the selector.",
		Binding:           config.BindingCodecFor("loki"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &loki.Client{
				HTTP:         env.HTTP,
				DestName:     env.DestName,
				Headers:      env.Headers,
				Redact:       env.Redact,
				MaxLineBytes: env.Limits.MaxLogLineBytes,
			}, nil
		},
		Collector: registry.Collector{
			Window: readLogs,
			Logs:   readLogs,
			Diagnostic: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.LokiRef)
				if !ok {
					return bindingMismatch(evidence.SourceLoki)
				}
				outcome, items := collectLoki(ctx, host, serviceID, ref, window.Start, window.End, "", "", 1)
				clearDiagnosticTruncation(&outcome, len(items))
				// The history coverage is not a diagnostic fault. A discarded
				// record and a cut stay visible.
				if outcome.Status == "ok" && (outcome.Reason == "retention_limited" || outcome.Reason == "unknown_history_coverage") {
					outcome.Reason = ""
					outcome.Complete = true
					outcome.RetentionLimited = false
					markEmpty(&outcome)
				}
				return outcome, items
			},
		},
	}
}
