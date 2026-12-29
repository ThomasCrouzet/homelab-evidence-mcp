package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/homeassistant"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// homeAssistantKind describes the home_assistant source kind.
func homeAssistantKind() registry.Kind {
	return registry.Kind{
		Name:              homeassistant.Kind,
		AttributeSchemas:  homeAssistantAttributeSchemas(),
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityUnknown},
		Capabilities:      []string{"service_status", "incident_context", "entity_state", "history", "logbook"},
		Feature:           "home_assistant",
		CompatibilityNote: "Home Assistant uses GET /api/states/{entity_id} for each allowlisted entity. " +
			"Incident context uses GET /api/history/period/{start} when history is enabled and GET /api/logbook/{start} when logbook is enabled. " +
			"With both disabled, incident context gives the entity state for a current window. " +
			"The adapter never calls GET /api/states, changes a state, or calls a service.",
		Binding: config.BindingCodecFor("home_assistant"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &homeassistant.Client{
				HTTP:     env.HTTP,
				DestName: env.DestName,
				Headers:  env.Headers,
				Redact:   env.Redact,
				MaxItems: env.Limits.MaxEvidenceItems,
			}, nil
		},
		Collector: registry.Collector{
			Snapshot: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.HomeAssistantRef)
				if !ok {
					return bindingMismatch(homeassistant.Kind)
				}
				return collectHomeAssistantSnapshot(ctx, host, serviceID, ref)
			},
			Window: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.HomeAssistantRef)
				if !ok {
					return bindingMismatch(homeassistant.Kind)
				}
				return collectHomeAssistantWindow(ctx, host, serviceID, ref, window)
			},
		},
	}
}

func homeAssistantBinding(ref config.HomeAssistantRef) homeassistant.Binding {
	return homeassistant.Binding{
		Entities:         ref.Entities,
		History:          ref.History,
		Logbook:          ref.Logbook,
		HistoryRetention: ref.HistoryRetention,
		MaxWindow:        ref.MaxWindow,
		LogbookLimit:     ref.LogbookLimit,
	}
}

func collectHomeAssistantSnapshot(ctx context.Context, host registry.Host, serviceID string, ref config.HomeAssistantRef) (evidence.SourceOutcome, []evidence.Item) {
	var result homeassistant.Result
	outcome, items := host.RunSource(ctx, ref.Source, homeassistant.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[homeassistant.Client](host, homeassistant.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		max := host.Limits().MaxEvidenceItems
		if max <= 0 {
			max = 200
		}
		result, err = client.Snapshot(ctx, serviceID, homeAssistantBinding(ref), max)
		return result.Items, err
	})
	applyHomeAssistantResult(&outcome, result)
	markEmpty(&outcome)
	return outcome, items
}

func collectHomeAssistantWindow(ctx context.Context, host registry.Host, serviceID string, ref config.HomeAssistantRef, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
	if !ref.History && !ref.Logbook {
		// Without history and logbook, the source gives its current state only.
		if windowIsHistorical(window.End) {
			outcome := unsupportedHistory(ref.Source, homeassistant.Kind)
			outcome.ServiceID = serviceID
			return outcome, nil
		}
		outcome, items := collectHomeAssistantSnapshot(ctx, host, serviceID, ref)
		items = filterCurrentSnapshots(items, window.Start, window.End)
		outcome.ItemCount = len(items)
		markSnapshotHistory(&outcome, window.Start, window.End)
		markEmpty(&outcome)
		return outcome, items
	}
	var result homeassistant.Result
	outcome, items := host.RunSource(ctx, ref.Source, homeassistant.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[homeassistant.Client](host, homeassistant.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		result, err = client.Window(ctx, serviceID, homeAssistantBinding(ref), window.Start, window.End, window.Limit)
		return result.Items, err
	})
	applyHomeAssistantResult(&outcome, result)
	markEmpty(&outcome)
	return outcome, items
}

// applyHomeAssistantResult reports every loss of a Home Assistant read. A
// discarded record, a failed entity route, a retention limit, an empty
// history or logbook response, and a local bound each make the read
// incomplete.
func applyHomeAssistantResult(outcome *evidence.SourceOutcome, result homeassistant.Result) {
	if outcome.Status != "ok" {
		return
	}
	outcome.Discarded = result.Discarded
	outcome.Omitted = result.Omitted
	outcome.RetentionLimited = result.RetentionLimited
	outcome.LocalTruncated = result.Truncated
	outcome.Truncated = result.Truncated
	if result.Truncated {
		outcome.Complete = false
	}
	switch {
	case result.Discarded > 0:
		outcome.Complete = false
		outcome.Reason = "partial_invalid_records"
	case result.Partial:
		outcome.Complete = false
		outcome.Reason = "partial_fetch"
	case result.RetentionLimited:
		outcome.Complete = false
		outcome.Reason = "retention_limited"
	case result.UnknownCoverage:
		outcome.Complete = false
		outcome.Reason = "unknown_history_coverage"
	case result.Truncated:
		outcome.Reason = "truncated"
	}
}
