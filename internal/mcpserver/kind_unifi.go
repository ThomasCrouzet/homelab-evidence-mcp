package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/unifi"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

func unifiKind() registry.Kind {
	return registry.Kind{
		Name:              unifi.Kind,
		AttributeSchemas:  unifiAttributeSchemas(),
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityWarning, evidence.SeverityError},
		Capabilities:      []string{"service_status", "incident_context", "device_state", "client_counts", "snapshot_only"},
		Feature:           "unifi",
		CompatibilityNote: "UniFi Network uses GET /v1/info, /v1/sites, /v1/sites/{siteId}/devices, /v1/sites/{siteId}/devices/{deviceId}/statistics/latest, and /v1/sites/{siteId}/clients with limit 0. " +
			"The adapter reads one local console and changes no device, client, or setting.",
		Binding: config.BindingCodecFor("unifi"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &unifi.Client{
				HTTP:     env.HTTP,
				DestName: env.DestName,
				Headers:  env.Headers,
				Redact:   env.Redact,
				MaxItems: env.Limits.MaxEvidenceItems,
			}, nil
		},
		Collector: registry.Collector{
			Snapshot: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.UnifiRef)
				if !ok {
					return bindingMismatch(unifi.Kind)
				}
				return collectUnifiSnapshot(ctx, host, serviceID, ref)
			},
			Window: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.UnifiRef)
				if !ok {
					return bindingMismatch(unifi.Kind)
				}
				return collectUnifiWindow(ctx, host, serviceID, ref, window)
			},
		},
	}
}

func collectUnifiSnapshot(ctx context.Context, host registry.Host, serviceID string, ref config.UnifiRef) (evidence.SourceOutcome, []evidence.Item) {
	var result unifi.Result
	outcome, items := host.RunSource(ctx, ref.Source, unifi.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[unifi.Client](host, unifi.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		max := host.Limits().MaxEvidenceItems
		if max <= 0 {
			max = 200
		}
		result, err = client.Snapshot(ctx, serviceID, unifi.Binding{
			Site: ref.Site, Devices: ref.Devices, ClientCount: ref.ClientCount,
		}, max)
		for index := range result.Items {
			result.Items[index].Order = index
		}
		return result.Items, err
	})
	applyUnifiResult(&outcome, result)
	markEmpty(&outcome)
	return outcome, items
}

func collectUnifiWindow(ctx context.Context, host registry.Host, serviceID string, ref config.UnifiRef, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
	if windowIsHistorical(window.End) {
		return unsupportedHistory(ref.Source, unifi.Kind), nil
	}
	outcome, items := collectUnifiSnapshot(ctx, host, serviceID, ref)
	items = filterCurrentSnapshots(items, window.Start, window.End)
	outcome.ItemCount = len(items)
	markSnapshotHistory(&outcome, window.Start, window.End)
	markEmpty(&outcome)
	return outcome, items
}

func applyUnifiResult(outcome *evidence.SourceOutcome, result unifi.Result) {
	if outcome.Status != "ok" {
		return
	}
	outcome.Discarded = result.Discarded
	outcome.Omitted = result.Omitted
	outcome.LocalTruncated = result.Truncated
	outcome.Truncated = result.Truncated
	if result.Truncated || result.MissingExpected || result.Partial || result.Discarded > 0 || result.Omitted > 0 {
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
