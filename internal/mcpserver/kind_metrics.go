package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/metrics"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// metricsKind describes the metrics source kind. One source reads one fixed
// metrics URL. An exposition states the current value of each sample and no
// history, so the kind answers a past window with unsupported_history.
func metricsKind() registry.Kind {
	read := func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
		ref, ok := binding.(config.MetricsRef)
		if !ok {
			return bindingMismatch(metrics.Kind)
		}
		return collectMetrics(ctx, host, serviceID, ref, window)
	}
	return registry.Kind{
		Name:              metrics.Kind,
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityWarning},
		Capabilities:      []string{"service_status", "incident_context"},
		Feature:           "metrics",
		CompatibilityNote: "Prometheus text 0.0.4 and OpenMetrics 1.0 use GET /metrics. The adapter reads only the configured families and labels, and refuses protobuf.",
		Binding:           config.BindingCodecFor("metrics"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &metrics.Client{
				HTTP:       env.HTTP,
				DestName:   env.DestName,
				Headers:    env.Headers,
				Redact:     env.Redact,
				MaxSamples: env.Limits.MaxEvidenceItems,
			}, nil
		},
		Collector: registry.Collector{
			Snapshot: read,
			Window:   read,
			Diagnostic: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.MetricsRef)
				if !ok {
					return bindingMismatch(metrics.Kind)
				}
				// A diagnostic proves reachability and decoding with one sample.
				window.Limit = 1
				outcome, items := collectMetrics(ctx, host, serviceID, ref, window)
				clearDiagnosticTruncation(&outcome, len(items))
				return outcome, items
			},
		},
	}
}

// collectMetrics reads one binding. A window that ends in the past gets
// unsupported_history, because an exposition holds no history.
func collectMetrics(ctx context.Context, host registry.Host, serviceID string, ref config.MetricsRef, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
	if !window.End.IsZero() && windowIsHistorical(window.End) {
		return unsupportedHistory(ref.Source, metrics.Kind), nil
	}
	result := metrics.Result{}
	outcome, items := host.RunSource(ctx, ref.Source, metrics.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[metrics.Client](host, metrics.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		result, err = client.Read(ctx, metrics.Request{
			ServiceID: serviceID,
			Families:  ref.Families,
			Labels:    ref.Labels,
			Limit:     window.Limit,
		})
		return result.Items, err
	})
	if outcome.Status != "ok" {
		return outcome, items
	}
	outcome.Omitted = result.Omitted
	markDiscarded(&outcome, result.Discarded)
	markTruncated(&outcome, result.UpstreamTruncated, result.Truncated)
	if !window.End.IsZero() {
		// A sample states the current value, so the window keeps the samples
		// that the read time places inside it.
		items = filterCurrentSnapshots(items, window.Start, window.End)
		outcome.ItemCount = len(items)
		markSnapshotHistory(&outcome, window.Start, window.End)
	}
	if len(items) == 0 && outcome.Reason == "" {
		// The allowlist selected no sample of a body that holds families.
		outcome.Reason = "empty_result"
		outcome.Complete = false
	}
	markEmpty(&outcome)
	return outcome, items
}
