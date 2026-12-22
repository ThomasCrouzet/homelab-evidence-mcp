package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/opensearch"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// opensearchKind describes the opensearch source kind. It reads cluster
// health and one fixed search that the binding defines.
func opensearchKind() registry.Kind {
	readHealth := func(ctx context.Context, host registry.Host, serviceID string, ref config.OpensearchRef) (evidence.SourceOutcome, []evidence.Item) {
		var result opensearch.Result
		outcome, items := host.RunSource(ctx, ref.Source, opensearch.Kind, func(ctx context.Context) ([]evidence.Item, error) {
			client, err := adapterOf[opensearch.Client](host, opensearch.Kind, ref.Source)
			if err != nil {
				return nil, err
			}
			read, err := client.Snapshot(ctx, serviceID, ref.Product)
			if err != nil {
				return nil, err
			}
			result = read
			return read.Items, nil
		})
		applyOpensearchResult(&outcome, result)
		markEmpty(&outcome)
		return outcome, items
	}
	readWindow := func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
		ref, ok := binding.(config.OpensearchRef)
		if !ok {
			return bindingMismatch(opensearch.Kind)
		}
		if len(ref.Indices) == 0 {
			// Without a search, the source gives its current state only.
			if window.End.IsZero() || windowIsHistorical(window.End) {
				outcome := unsupportedHistory(ref.Source, opensearch.Kind)
				outcome.ServiceID = serviceID
				return outcome, nil
			}
			outcome, items := readHealth(ctx, host, serviceID, ref)
			items = filterCurrentSnapshots(items, window.Start, window.End)
			outcome.ItemCount = len(items)
			markSnapshotHistory(&outcome, window.Start, window.End)
			markEmpty(&outcome)
			return outcome, items
		}
		includeHealth := !window.End.IsZero() && !windowIsHistorical(window.End)
		var result opensearch.Result
		outcome, items := host.RunSource(ctx, ref.Source, opensearch.Kind, func(ctx context.Context) ([]evidence.Item, error) {
			client, err := adapterOf[opensearch.Client](host, opensearch.Kind, ref.Source)
			if err != nil {
				return nil, err
			}
			read, err := client.Window(ctx, opensearch.Options{
				ServiceID: serviceID,
				Binding: opensearch.Binding{
					Indices:        ref.Indices,
					Query:          ref.Query,
					TimeField:      ref.TimeField,
					MessageField:   ref.MessageField,
					SeverityField:  ref.SeverityField,
					Product:        ref.Product,
					Fields:         ref.Fields,
					Size:           ref.Size,
					Timeout:        ref.Timeout,
					TerminateAfter: ref.TerminateAfter,
					MaxWindow:      ref.MaxWindow,
				},
				Start: window.Start,
				End:   window.End,
				Limit: window.Limit,
			})
			if err != nil {
				return nil, err
			}
			result = read
			items := read.Items
			if includeHealth {
				health, healthErr := client.Snapshot(ctx, serviceID, ref.Product)
				if healthErr != nil {
					result.Partial = true
				} else {
					items = append(items, health.Items...)
				}
			}
			return items, nil
		})
		outcome.ServiceID = serviceID
		if outcome.Status == "ok" && includeHealth {
			for index := range items {
				items[index].Order = index + 1
			}
		}
		applyOpensearchResult(&outcome, result)
		markEmpty(&outcome)
		return outcome, items
	}
	return registry.Kind{
		Name:              opensearch.Kind,
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityWarning, evidence.SeverityCritical},
		Capabilities:      []string{"service_status", "incident_context", "cluster_health", "fixed_search", "resource_state"},
		Feature:           "opensearch",
		CompatibilityNote: "OpenSearch uses GET / to prove the product, GET /_cluster/health?level=cluster for cluster health, " +
			"and an optional GET /{indices}/_search with the fixed q, time field, and _source allowlist of the binding. " +
			"The search severity comes from one allowlisted field path, then from the line text. " +
			"The adapter sends no POST request, no request body, no scroll, and no source parameter. " +
			"The binding can declare the product opensearch or elasticsearch. Elasticsearch is read only from 8.15.0 to 9.6.0, with basic authentication and an unverified row. " +
			"The kind is not part of search_logs.",
		Binding: config.BindingCodecFor("opensearch"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &opensearch.Client{
				HTTP:         env.HTTP,
				DestName:     env.DestName,
				Headers:      env.Headers,
				Redact:       env.Redact,
				MaxLineBytes: env.Limits.MaxLogLineBytes,
				MaxItems:     env.Limits.MaxEvidenceItems,
			}, nil
		},
		Collector: registry.Collector{
			Snapshot: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.OpensearchRef)
				if !ok {
					return bindingMismatch(opensearch.Kind)
				}
				return readHealth(ctx, host, serviceID, ref)
			},
			Window: readWindow,
		},
	}
}

// applyOpensearchResult states the coverage of one read. An invalid record, a
// partial shard answer, a timeout, a terminated page, a gte count, a full page,
// or a clamped window makes the read incomplete.
func applyOpensearchResult(outcome *evidence.SourceOutcome, result opensearch.Result) {
	if outcome == nil {
		return
	}
	if outcome.Status == "ok" {
		markDiscarded(outcome, result.Discarded)
		markTruncated(outcome, result.UpstreamTruncated, result.Truncated || result.WindowClamped)
		if result.Partial {
			outcome.Complete = false
			if outcome.Reason == "" {
				outcome.Reason = "partial_fetch"
			}
		}
	}
	markEmpty(outcome)
}
