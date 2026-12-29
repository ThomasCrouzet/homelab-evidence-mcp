package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/uptimekuma"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// uptimeKumaKind describes the uptime_kuma source kind. The public status-page
// route is the default read mode. An operator may put the status page behind
// proxy basic or header authentication.
func uptimeKumaKind() registry.Kind {
	return registry.Kind{
		Name:              uptimekuma.Kind,
		AttributeSchemas:  uptimeKumaAttributeSchemas(),
		InstanceClock:     true,
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityWarning},
		Capabilities:      []string{"service_status", "incident_context", "historical_results"},
		Feature:           "uptime_kuma",
		CompatibilityNote: "Uptime Kuma uses GET /api/status-page/{slug} and GET /api/status-page/heartbeat/{slug}. " +
			"The adapter reads no Socket.IO stream, no /metrics route, no badge, and no incident text. " +
			"The server keeps at most 100 heartbeats for each monitor and gives no total.",
		Binding: config.BindingCodecFor("uptime_kuma"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &uptimekuma.Client{
				HTTP:     env.HTTP,
				DestName: env.DestName,
				Headers:  env.Headers,
				Redact:   env.Redact,
				MaxItems: env.Limits.MaxEvidenceItems,
			}, nil
		},
		Collector: registry.Collector{
			Snapshot: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.UptimeKumaRef)
				if !ok {
					return bindingMismatch(uptimekuma.Kind)
				}
				return collectUptimeKumaSnapshot(ctx, host, serviceID, ref)
			},
			Window: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.UptimeKumaRef)
				if !ok {
					return bindingMismatch(uptimekuma.Kind)
				}
				return collectUptimeKumaWindow(ctx, host, serviceID, ref, window)
			},
		},
	}
}

func uptimeKumaBinding(ref config.UptimeKumaRef) uptimekuma.Binding {
	return uptimekuma.Binding{Slug: ref.Slug, Monitors: ref.Monitors}
}

func collectUptimeKumaSnapshot(ctx context.Context, host registry.Host, serviceID string, ref config.UptimeKumaRef) (evidence.SourceOutcome, []evidence.Item) {
	var result uptimekuma.Result
	outcome, items := host.RunSource(ctx, ref.Source, uptimekuma.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[uptimekuma.Client](host, uptimekuma.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		max := host.Limits().MaxEvidenceItems
		if max <= 0 {
			max = 200
		}
		result, err = client.Snapshot(ctx, serviceID, uptimeKumaBinding(ref), max)
		return result.Items, err
	})
	outcome.ServiceID = serviceID
	applyUptimeKumaResult(&outcome, result)
	markEmpty(&outcome)
	return outcome, items
}

func collectUptimeKumaWindow(ctx context.Context, host registry.Host, serviceID string, ref config.UptimeKumaRef, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
	var result uptimekuma.Result
	outcome, items := host.RunSource(ctx, ref.Source, uptimekuma.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[uptimekuma.Client](host, uptimekuma.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		max := window.Limit
		limit := host.Limits().MaxEvidenceItems
		if max <= 0 || (limit > 0 && max > limit) {
			max = limit
		}
		if max <= 0 {
			max = 200
		}
		result, err = client.Window(ctx, serviceID, uptimeKumaBinding(ref), window.Start, window.End, max)
		return result.Items, err
	})
	outcome.ServiceID = serviceID
	applyUptimeKumaResult(&outcome, result)
	markEmpty(&outcome)
	return outcome, items
}

// applyUptimeKumaResult states the coverage of one read. A discarded record, a
// failed heartbeat route, a missing named monitor, a record bound, or a
// heartbeat list that cannot cover the window start makes the read incomplete.
// An empty heartbeat list is empty_result with complete coverage and unknown
// state.
func applyUptimeKumaResult(outcome *evidence.SourceOutcome, result uptimekuma.Result) {
	if outcome.Status != "ok" {
		return
	}
	outcome.Discarded = result.Discarded
	outcome.RetentionLimited = result.RetentionLimited
	outcome.LocalTruncated = result.Truncated
	outcome.Truncated = result.Truncated
	if result.Truncated || result.MissingExpected || result.Partial || result.Discarded > 0 || result.RetentionLimited {
		outcome.Complete = false
	}
	switch {
	case result.Discarded > 0:
		outcome.Reason = "partial_invalid_records"
	case result.Partial:
		if outcome.Reason == "" {
			outcome.Reason = "partial_fetch"
		}
	case result.Truncated:
		if outcome.Reason == "" {
			outcome.Reason = "truncated"
		}
	case result.MissingExpected:
		if outcome.Reason == "" {
			outcome.Reason = "unmatched_binding"
		}
	case result.RetentionLimited:
		if outcome.Reason == "" {
			outcome.Reason = "retention_limited"
		}
	case result.EmptyResult:
		if outcome.Reason == "" {
			outcome.Reason = "empty_result"
		}
	}
}
