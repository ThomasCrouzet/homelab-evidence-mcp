package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/tailscale"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// tailscaleKind describes the tailscale source kind.
func tailscaleKind() registry.Kind {
	return registry.Kind{
		Name:              tailscale.Kind,
		AttributeSchemas:  tailscaleAttributeSchemas(),
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityWarning, evidence.SeverityError},
		Capabilities:      []string{"service_status", "incident_context", "device_state", "key_expiry", "snapshot_only"},
		Feature:           "tailscale",
		CompatibilityNote: "Tailscale uses GET /api/v2/tailnet/{tailnet}/devices with the default fields. " +
			"The adapter reads one tailnet device list, filters it locally, and changes no device, route, or key. " +
			"The local API is out of scope.",
		Binding: config.BindingCodecFor("tailscale"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &tailscale.Client{
				HTTP:     env.HTTP,
				DestName: env.DestName,
				Headers:  env.Headers,
				Redact:   env.Redact,
				MaxItems: env.Limits.MaxEvidenceItems,
			}, nil
		},
		Collector: registry.Collector{
			Snapshot: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.TailscaleRef)
				if !ok {
					return bindingMismatch(tailscale.Kind)
				}
				return collectTailscaleSnapshot(ctx, host, serviceID, ref)
			},
			Window: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.TailscaleRef)
				if !ok {
					return bindingMismatch(tailscale.Kind)
				}
				return collectTailscaleWindow(ctx, host, serviceID, ref, window)
			},
		},
	}
}

func tailscaleBinding(ref config.TailscaleRef) tailscale.Binding {
	return tailscale.Binding{Tailnet: ref.Tailnet, Devices: ref.Devices}
}

func collectTailscaleSnapshot(ctx context.Context, host registry.Host, serviceID string, ref config.TailscaleRef) (evidence.SourceOutcome, []evidence.Item) {
	var result tailscale.Result
	outcome, items := host.RunSource(ctx, ref.Source, tailscale.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[tailscale.Client](host, tailscale.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		max := host.Limits().MaxEvidenceItems
		if max <= 0 {
			max = 200
		}
		result, err = client.Snapshot(ctx, serviceID, tailscaleBinding(ref), max)
		return result.Items, err
	})
	applyTailscaleResult(&outcome, result)
	markEmpty(&outcome)
	return outcome, items
}

func collectTailscaleWindow(ctx context.Context, host registry.Host, serviceID string, ref config.TailscaleRef, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
	if windowIsHistorical(window.End) {
		return unsupportedHistory(ref.Source, tailscale.Kind), nil
	}
	outcome, items := collectTailscaleSnapshot(ctx, host, serviceID, ref)
	items = filterCurrentSnapshots(items, window.Start, window.End)
	outcome.ItemCount = len(items)
	markSnapshotHistory(&outcome, window.Start, window.End)
	markEmpty(&outcome)
	return outcome, items
}

// applyTailscaleResult states the coverage of one read. A discarded record, a
// missing configured device, or a response above the local device budget makes
// the read incomplete.
func applyTailscaleResult(outcome *evidence.SourceOutcome, result tailscale.Result) {
	if outcome.Status != "ok" {
		return
	}
	outcome.Discarded = result.Discarded
	outcome.LocalTruncated = result.Truncated
	outcome.Truncated = result.Truncated
	if result.Truncated || result.MissingExpected || result.Partial || result.Discarded > 0 {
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
	}
}
