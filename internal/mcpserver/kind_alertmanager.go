package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/alertmanager"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// alertmanagerKind describes the alertmanager source kind.
func alertmanagerKind() registry.Kind {
	return registry.Kind{
		Name:              alertmanager.Kind,
		AttributeSchemas:  alertmanagerAttributeSchemas(),
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityWarning},
		Capabilities:      []string{"service_status", "incident_context", "alert_states", "silences"},
		Feature:           "alertmanager",
		CompatibilityNote: "Alertmanager uses GET /api/v2/status, /api/v2/alerts, and /api/v2/silences. " +
			"The configuration supplies the matcher filters. The API never returns a resolved alert, " +
			"so no read observes a recovery.",
		Binding: config.BindingCodecFor("alertmanager"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &alertmanager.Client{
				HTTP:     env.HTTP,
				DestName: env.DestName,
				Headers:  env.Headers,
				Redact:   env.Redact,
				MaxItems: env.Limits.MaxEvidenceItems,
			}, nil
		},
		Collector: registry.Collector{
			Snapshot: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.AlertmanagerRef)
				if !ok {
					return bindingMismatch(alertmanager.Kind)
				}
				return collectAlertmanagerSnapshot(ctx, host, serviceID, ref)
			},
			Window: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.AlertmanagerRef)
				if !ok {
					return bindingMismatch(alertmanager.Kind)
				}
				return collectAlertmanagerWindow(ctx, host, serviceID, ref, window)
			},
		},
	}
}

// collectAlertmanagerSnapshot reads the current alert and silence state.
func collectAlertmanagerSnapshot(ctx context.Context, host registry.Host, serviceID string, ref config.AlertmanagerRef) (evidence.SourceOutcome, []evidence.Item) {
	var result alertmanager.Result
	outcome, items := host.RunSource(ctx, ref.Source, alertmanager.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[alertmanager.Client](host, alertmanager.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		read, err := client.Snapshot(ctx, serviceID, alertmanagerFilters(ref), 0)
		if err != nil {
			return nil, err
		}
		result = read
		return read.Items, nil
	})
	markAlertmanagerRead(&outcome, result, false)
	return outcome, items
}

// collectAlertmanagerWindow reads the alerts and the silences that started
// inside the window.
func collectAlertmanagerWindow(ctx context.Context, host registry.Host, serviceID string, ref config.AlertmanagerRef, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
	var result alertmanager.Result
	outcome, items := host.RunSource(ctx, ref.Source, alertmanager.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[alertmanager.Client](host, alertmanager.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		read, err := client.Window(ctx, serviceID, alertmanagerFilters(ref), window.Start, window.End, window.Limit)
		if err != nil {
			return nil, err
		}
		result = read
		return read.Items, nil
	})
	markAlertmanagerRead(&outcome, result, true)
	return outcome, items
}

// markAlertmanagerRead states the coverage of one read. Every route must answer
// for a read to succeed, because an alert without its silences shows a silenced
// alert as firing. A window read is never complete: the API does not return a
// resolved alert, so it cannot prove that an alert did not fire.
func markAlertmanagerRead(outcome *evidence.SourceOutcome, result alertmanager.Result, window bool) {
	if outcome.Status == "ok" {
		if result.UnknownTime > 0 {
			outcome.UnknownTimeRecords = result.UnknownTime
		}
		markDiscarded(outcome, result.Discarded)
	}
	markTruncated(outcome, false, result.Truncated)
	if window && outcome.Status == "ok" && outcome.Reason == "" {
		outcome.Complete = false
		outcome.Reason = "retention_limited"
	}
	markEmpty(outcome)
}

// alertmanagerFilters gives the configured filters of one binding. No tool
// argument can change them.
func alertmanagerFilters(ref config.AlertmanagerRef) alertmanager.Filters {
	return alertmanager.Filters{Alerts: ref.AlertFilters, Silences: ref.SilenceFilters}
}
