package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/grafana"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// grafanaKind describes the grafana source kind. The kind serves
// incident_context only: annotation history is not a current alert state.
func grafanaKind() registry.Kind {
	return registry.Kind{
		Name:              grafana.Kind,
		AttributeSchemas:  grafanaAttributeSchemas(),
		Tools:             []registry.Tool{registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityWarning, evidence.SeverityError},
		Capabilities:      []string{"incident_context", "events", "alert_state_history"},
		Feature:           "grafana",
		CompatibilityNote: "Grafana uses GET /api/annotations only with a bearer service account token and a binding scope of tags or one dashboard UID. " +
			"Alert annotations report the history of a state change, never the current alert state. " +
			"service_status is not served because annotations have no current state. " +
			"An empty array can also mean a denied dashboard scope.",
		Binding: config.BindingCodecFor("grafana"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &grafana.Client{
				HTTP:     env.HTTP,
				DestName: env.DestName,
				Headers:  env.Headers,
				Redact:   env.Redact,
				MaxItems: env.Limits.MaxEvidenceItems,
			}, nil
		},
		Collector: registry.Collector{
			Window: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.GrafanaRef)
				if !ok {
					return bindingMismatch(grafana.Kind)
				}
				return collectGrafanaWindow(ctx, host, serviceID, ref, window)
			},
			Diagnostic: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.GrafanaRef)
				if !ok {
					return bindingMismatch(grafana.Kind)
				}
				// A diagnostic proves reachability and decoding with one record.
				window.Limit = 1
				outcome, items := collectGrafanaWindow(ctx, host, serviceID, ref, window)
				clearDiagnosticTruncation(&outcome, len(items))
				return outcome, items
			},
		},
	}
}

// grafanaBinding gives the adapter binding of one service. The scope comes
// from the configuration only.
func grafanaBinding(ref config.GrafanaRef) grafana.Binding {
	return grafana.Binding{
		Tags:         ref.Tags,
		DashboardUID: ref.DashboardUID,
		Type:         ref.Type,
		IncludeText:  ref.IncludeText,
		Limit:        ref.Limit,
		MaxWindow:    ref.MaxWindow,
	}
}

// collectGrafanaWindow reads one window of annotations. Annotations are
// historical evidence, so a past window is valid.
func collectGrafanaWindow(ctx context.Context, host registry.Host, serviceID string, ref config.GrafanaRef, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
	var result grafana.Result
	outcome, items := host.RunSource(ctx, ref.Source, grafana.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[grafana.Client](host, grafana.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		result, err = client.Window(ctx, serviceID, grafanaBinding(ref), window.Start, window.End, window.Limit)
		return result.Items, err
	})
	applyGrafanaResult(&outcome, result)
	markEmpty(&outcome)
	return outcome, items
}

// applyGrafanaResult states the coverage of one read. A discarded record, a
// full page, or a clamped window makes the read incomplete. An empty list is
// also incomplete, because Grafana hides the annotations of a dashboard that the
// token cannot read and gives no error.
func applyGrafanaResult(outcome *evidence.SourceOutcome, result grafana.Result) {
	if outcome.Status != "ok" {
		return
	}
	outcome.Discarded = result.Discarded
	outcome.Truncated = result.Truncated || result.WindowClamped
	outcome.LocalTruncated = result.Truncated || result.WindowClamped
	if outcome.Truncated || result.Discarded > 0 || len(result.Items) == 0 {
		outcome.Complete = false
	}
	switch {
	case result.Discarded > 0:
		outcome.Reason = "partial_invalid_records"
	case result.Truncated || result.WindowClamped:
		if outcome.Reason == "" {
			outcome.Reason = "truncated"
		}
	}
}
