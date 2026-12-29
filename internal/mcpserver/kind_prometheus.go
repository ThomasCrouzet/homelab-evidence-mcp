package mcpserver

import (
	"context"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/prometheus"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// prometheusKind describes the prometheus source kind.
func prometheusKind() registry.Kind {
	return registry.Kind{
		Name:              prometheus.Kind,
		AttributeSchemas:  prometheusAttributeSchemas(),
		InstanceClock:     true,
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityWarning, evidence.SeverityError},
		Capabilities:      []string{"service_status", "incident_context", "instant_queries", "range_queries", "rules", "alerts"},
		Feature:           "prometheus",
		CompatibilityNote: "Prometheus uses GET /api/v1/query, /api/v1/query_range, /api/v1/rules, and /api/v1/alerts. Every PromQL expression comes from the configuration.",
		Binding:           config.BindingCodecFor("prometheus"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &prometheus.Client{HTTP: env.HTTP, DestName: env.DestName, Headers: env.Headers, Redact: env.Redact}, nil
		},
		Collector: registry.Collector{
			Snapshot: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.PrometheusRef)
				if !ok {
					return bindingMismatch(prometheus.Kind)
				}
				return collectPrometheusSnapshot(ctx, host, serviceID, ref)
			},
			Window: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.PrometheusRef)
				if !ok {
					return bindingMismatch(prometheus.Kind)
				}
				return collectPrometheusWindow(ctx, host, serviceID, ref, window.Start, window.End, window.Limit)
			},
		},
	}
}

// collectPrometheusSnapshot reads the named instant queries, and the state and
// the current alerts of the named rules.
func collectPrometheusSnapshot(ctx context.Context, host registry.Host, serviceID string, ref config.PrometheusRef) (evidence.SourceOutcome, []evidence.Item) {
	var result prometheus.Result
	outcome, items := host.RunSource(ctx, ref.Source, prometheus.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[prometheus.Client](host, prometheus.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		result, err = client.Snapshot(ctx, serviceID, ref)
		return result.Items, err
	})
	applyPrometheusResult(&outcome, result)
	markEmpty(&outcome)
	return outcome, items
}

// collectPrometheusWindow runs the named range queries over one window.
func collectPrometheusWindow(ctx context.Context, host registry.Host, serviceID string, ref config.PrometheusRef, start, end time.Time, max int) (evidence.SourceOutcome, []evidence.Item) {
	var result prometheus.Result
	outcome, items := host.RunSource(ctx, ref.Source, prometheus.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[prometheus.Client](host, prometheus.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		if max <= 0 || max > host.Limits().MaxEvidenceItems {
			max = host.Limits().MaxEvidenceItems
		}
		result, err = client.Window(ctx, serviceID, ref, start, end, max)
		return result.Items, err
	})
	applyPrometheusResult(&outcome, result)
	// The server answers a window before its retention with an empty matrix and
	// no error. The age of the window start decides, not the window length. The
	// verdict is evaluated at the collection time of the read, not at the wall
	// clock of this call, so a source cache hit keeps the verdict of the
	// original collection. A more specific loss that applyPrometheusResult
	// already named keeps its reason.
	if outcome.Status == "ok" && ref.Retention > 0 && !start.IsZero() {
		collectedAt := outcome.CollectedAt
		if collectedAt.IsZero() {
			collectedAt = time.Now().UTC()
		}
		if collectedAt.Sub(start) > ref.Retention {
			outcome.RetentionLimited = true
			outcome.Complete = false
			if outcome.Reason == "" {
				outcome.Reason = "retention_limited"
			}
		}
	}
	markEmpty(&outcome)
	return outcome, items
}

// applyPrometheusResult reports every loss of a Prometheus read. An upstream
// warning, a cut list, a cut label value, or a configured rule that the server
// does not have makes the read partial.
func applyPrometheusResult(outcome *evidence.SourceOutcome, result prometheus.Result) {
	if outcome.Status != "ok" {
		return
	}
	outcome.Discarded = result.Discarded
	outcome.UpstreamTruncated = false
	outcome.LocalTruncated = result.Truncated
	outcome.Truncated = result.Truncated
	if result.Truncated {
		outcome.Complete = false
	}
	switch {
	case result.Discarded > 0:
		outcome.Complete = false
		outcome.Reason = "partial_invalid_records"
	case result.MissingRules > 0:
		outcome.Complete = false
		outcome.Reason = "unmatched_binding"
	case result.Truncated:
		outcome.Reason = "truncated"
	}
	if result.Partial {
		outcome.Complete = false
		if outcome.Reason == "" {
			outcome.Reason = "partial_fetch"
		}
	}
}
