package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/opnsense"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// opnsenseKind describes the opnsense source kind. OPNsense publishes the
// current state only, so a past window answers unsupported_history.
func opnsenseKind() registry.Kind {
	read := func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
		ref, ok := binding.(config.OpnsenseRef)
		if !ok {
			return bindingMismatch(opnsense.Kind)
		}
		if !window.End.IsZero() && windowIsHistorical(window.End) {
			return unsupportedHistory(ref.Source, opnsense.Kind), nil
		}
		outcome, items := collectOpnsense(ctx, host, serviceID, ref)
		if outcome.Status == "ok" && !window.End.IsZero() {
			items = filterCurrentSnapshots(items, window.Start, window.End)
			outcome.ItemCount = len(items)
			markSnapshotHistory(&outcome, window.Start, window.End)
			markEmpty(&outcome)
		}
		return outcome, items
	}
	return registry.Kind{
		Name:              opnsense.Kind,
		AttributeSchemas:  opnsenseAttributeSchemas(),
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityWarning},
		Capabilities:      []string{"service_status", "incident_context", "resource_state", "firmware", "gateways", "interfaces", "services", "snapshot_only"},
		Feature:           "opnsense",
		CompatibilityNote: "OPNsense uses GET /api/core/firmware/status, /api/routes/gateway/status, /api/interfaces/overview/interfacesInfo, and /api/core/service/search. " +
			"The adapter reads no system status route, no log route, and no route that needs POST.",
		Binding: config.BindingCodecFor("opnsense"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &opnsense.Client{
				HTTP:     env.HTTP,
				DestName: env.DestName,
				Headers:  env.Headers,
				Redact:   env.Redact,
				MaxItems: env.Limits.MaxEvidenceItems,
			}, nil
		},
		Collector: registry.Collector{
			Snapshot: read,
			Window:   read,
		},
	}
}

// collectOpnsense reads the firmware state and the allowlisted objects of one
// binding.
func collectOpnsense(ctx context.Context, host registry.Host, serviceID string, ref config.OpnsenseRef) (evidence.SourceOutcome, []evidence.Item) {
	var result opnsense.Result
	outcome, items := host.RunSource(ctx, ref.Source, opnsense.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[opnsense.Client](host, opnsense.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		read, err := client.Read(ctx, serviceID, opnsense.Options{
			Gateways:   ref.Gateways,
			Interfaces: ref.Interfaces,
			Services:   ref.Services,
		})
		if err != nil {
			return nil, err
		}
		result = read
		return read.Items, nil
	})
	outcome.ServiceID = serviceID
	if outcome.Status == "ok" {
		markDiscarded(&outcome, result.Discarded)
		markTruncated(&outcome, result.UpstreamTruncated, result.Truncated)
		if result.Partial {
			outcome.Complete = false
			if outcome.Reason == "" {
				outcome.Reason = "partial_fetch"
			}
		}
		if result.MissingExpected {
			outcome.Complete = false
			if outcome.Reason == "" {
				outcome.Reason = "unmatched_binding"
			}
		}
	}
	markEmpty(&outcome)
	return outcome, items
}
