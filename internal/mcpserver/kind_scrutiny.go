package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/scrutiny"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// scrutinyKind describes the scrutiny source kind. Scrutiny publishes the
// current disk summary only, so a past window answers unsupported_history.
func scrutinyKind() registry.Kind {
	return registry.Kind{
		Name:              scrutiny.Kind,
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityWarning, evidence.SeverityUnknown},
		Capabilities:      []string{"service_status", "incident_context", "resource_state", "drive_health", "smart", "snapshot_only"},
		Feature:           "scrutiny",
		CompatibilityNote: "Scrutiny uses GET /api/summary and GET /api/health. The adapter reads the allowlisted disk records only. " +
			"Scrutiny has no authentication, so bind it to loopback or an authenticating read-only proxy. " +
			"The adapter changes no disk, setting, or cron.",
		Binding: config.BindingCodecFor("scrutiny"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &scrutiny.Client{
				HTTP:     env.HTTP,
				DestName: env.DestName,
				Headers:  env.Headers,
				Redact:   env.Redact,
				MaxItems: env.Limits.MaxEvidenceItems,
			}, nil
		},
		Collector: registry.Collector{
			Snapshot: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.ScrutinyRef)
				if !ok {
					return bindingMismatch(scrutiny.Kind)
				}
				return collectScrutinySnapshot(ctx, host, serviceID, ref)
			},
			Window: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.ScrutinyRef)
				if !ok {
					return bindingMismatch(scrutiny.Kind)
				}
				return collectScrutinyWindow(ctx, host, serviceID, ref, window)
			},
		},
	}
}

func scrutinyBinding(ref config.ScrutinyRef) scrutiny.Options {
	disks := make([]scrutiny.Disk, 0, len(ref.Disks))
	for _, disk := range ref.Disks {
		disks = append(disks, scrutiny.Disk{ScrutinyUUID: disk.ScrutinyUUID, Label: disk.Label})
	}
	return scrutiny.Options{Disks: disks, StaleAfter: ref.StaleAfter}
}

func collectScrutinySnapshot(ctx context.Context, host registry.Host, serviceID string, ref config.ScrutinyRef) (evidence.SourceOutcome, []evidence.Item) {
	var result scrutiny.Result
	outcome, items := host.RunSource(ctx, ref.Source, scrutiny.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[scrutiny.Client](host, scrutiny.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		result, err = client.Read(ctx, serviceID, scrutinyBinding(ref))
		return result.Items, err
	})
	applyScrutinyResult(&outcome, result)
	markEmpty(&outcome)
	return outcome, items
}

// collectScrutinyWindow serves a current window from the disk summary. Scrutiny
// keeps no history, so a window that ends in the past reports
// unsupported_history and sends no request.
func collectScrutinyWindow(ctx context.Context, host registry.Host, serviceID string, ref config.ScrutinyRef, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
	if window.End.IsZero() || windowIsHistorical(window.End) {
		return unsupportedHistory(ref.Source, scrutiny.Kind), nil
	}
	outcome, items := collectScrutinySnapshot(ctx, host, serviceID, ref)
	items = filterCurrentSnapshots(items, window.Start, window.End)
	outcome.ItemCount = len(items)
	markSnapshotHistory(&outcome, window.Start, window.End)
	markEmpty(&outcome)
	return outcome, items
}

// applyScrutinyResult states the coverage of one read. A discarded record, a
// failed health route, a missing configured disk, or a response above the
// local item budget makes the read incomplete.
func applyScrutinyResult(outcome *evidence.SourceOutcome, result scrutiny.Result) {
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
