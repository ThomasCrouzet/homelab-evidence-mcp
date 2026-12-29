package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/adguardhome"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// adguardHomeKind describes the adguard_home source kind.
func adguardHomeKind() registry.Kind {
	return registry.Kind{
		Name:              adguardhome.Kind,
		AttributeSchemas:  adguardHomeAttributeSchemas(),
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityWarning},
		Capabilities:      []string{"service_status", "incident_context", "dns_status", "dns_stats", "query_log"},
		Feature:           "adguard_home",
		CompatibilityNote: "AdGuard Home uses GET /control/status and /control/stats, with an optional GET /control/querylog read. " +
			"The binding fixes the query-log filter. The adapter sends no POST route. " +
			"Read-only is not enforceable at the server because its one user database has no roles. " +
			"The kind is not part of search_logs.",
		Binding: config.BindingCodecFor("adguard_home"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &adguardhome.Client{
				HTTP:     env.HTTP,
				DestName: env.DestName,
				Headers:  env.Headers,
				Redact:   env.Redact,
				MaxItems: env.Limits.MaxEvidenceItems,
			}, nil
		},
		Collector: registry.Collector{
			Snapshot: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.AdGuardHomeRef)
				if !ok {
					return bindingMismatch(adguardhome.Kind)
				}
				return collectAdGuardHomeSnapshot(ctx, host, serviceID, ref)
			},
			Window: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.AdGuardHomeRef)
				if !ok {
					return bindingMismatch(adguardhome.Kind)
				}
				return collectAdGuardHomeWindow(ctx, host, serviceID, ref, window)
			},
		},
	}
}

func adGuardHomeOptions(ref config.AdGuardHomeRef) adguardhome.Options {
	return adguardhome.Options{
		QueryLog:       ref.QueryLog,
		QueryLogLimit:  ref.QueryLogLimit,
		QueryLogWindow: ref.QueryLogWindow,
		QueryLogReason: ref.QueryLogReason,
	}
}

func collectAdGuardHomeSnapshot(ctx context.Context, host registry.Host, serviceID string, ref config.AdGuardHomeRef) (evidence.SourceOutcome, []evidence.Item) {
	var result adguardhome.Result
	outcome, items := host.RunSource(ctx, ref.Source, adguardhome.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[adguardhome.Client](host, adguardhome.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		read, err := client.Snapshot(ctx, serviceID, adGuardHomeOptions(ref))
		if err != nil {
			return nil, err
		}
		result = read
		return read.Items, nil
	})
	outcome.ServiceID = serviceID
	applyAdGuardHomeResult(&outcome, result)
	return outcome, items
}

func collectAdGuardHomeWindow(ctx context.Context, host registry.Host, serviceID string, ref config.AdGuardHomeRef, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
	if !ref.QueryLog {
		// Without the query log, the source gives its current state only.
		if windowIsHistorical(window.End) {
			outcome := unsupportedHistory(ref.Source, adguardhome.Kind)
			outcome.ServiceID = serviceID
			return outcome, nil
		}
		outcome, items := collectAdGuardHomeSnapshot(ctx, host, serviceID, ref)
		items = filterCurrentSnapshots(items, window.Start, window.End)
		outcome.ItemCount = len(items)
		markSnapshotHistory(&outcome, window.Start, window.End)
		markEmpty(&outcome)
		return outcome, items
	}
	var result adguardhome.Result
	outcome, items := host.RunSource(ctx, ref.Source, adguardhome.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[adguardhome.Client](host, adguardhome.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		read, err := client.Window(ctx, serviceID, window.Start, window.End, window.Limit, adGuardHomeOptions(ref))
		if err != nil {
			return nil, err
		}
		result = read
		return read.Items, nil
	})
	outcome.ServiceID = serviceID
	applyAdGuardHomeResult(&outcome, result)
	return outcome, items
}

// applyAdGuardHomeResult states the coverage of one read.
func applyAdGuardHomeResult(outcome *evidence.SourceOutcome, result adguardhome.Result) {
	if outcome == nil {
		return
	}
	if outcome.Status == "ok" {
		markDiscarded(outcome, result.Discarded)
		markTruncated(outcome, false, result.Truncated || result.WindowClamped)
		if result.Partial {
			outcome.Complete = false
			if outcome.Reason == "" {
				outcome.Reason = "partial_fetch"
			}
		}
		if result.RetentionLimited {
			outcome.RetentionLimited = true
			outcome.Complete = false
			if outcome.Reason == "" {
				outcome.Reason = "retention_limited"
			}
		}
		if result.Empty {
			outcome.Complete = false
			if outcome.Reason == "" {
				outcome.Reason = "empty_result"
			}
		}
	}
	markEmpty(outcome)
}
