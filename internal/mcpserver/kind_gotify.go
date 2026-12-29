package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/gotify"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// gotifyKind describes the gotify source kind.
func gotifyKind() registry.Kind {
	read := func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
		ref, ok := binding.(config.GotifyRef)
		if !ok {
			return bindingMismatch(gotify.Kind)
		}
		return collectGotify(ctx, host, serviceID, ref, window)
	}
	return registry.Kind{
		Name:             gotify.Kind,
		AttributeSchemas: gotifyAttributeSchemas(),
		InstanceClock:    true,
		Tools:            []registry.Tool{registry.ToolIncidentContext},
		// A Gotify message carries the integer priority of the sender. The
		// adapter maps only the warning and error bands, so info does not
		// count toward the summary.
		SummarySeverities: []evidence.Severity{evidence.SeverityWarning, evidence.SeverityError},
		Capabilities:      []string{"incident_context", "stored_notifications"},
		Feature:           "gotify",
		CompatibilityNote: "Gotify uses GET /application/{id}/message with the limit and since query parameters. " +
			"The configuration supplies the application id. " +
			"The adapter never calls GET /application and drops message extras.",
		Binding: config.BindingCodecFor("gotify"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &gotify.Client{
				HTTP:         env.HTTP,
				DestName:     env.DestName,
				Headers:      env.Headers,
				Redact:       env.Redact,
				MaxItems:     env.Limits.MaxEvidenceItems,
				MaxLineBytes: env.Limits.MaxLogLineBytes,
			}, nil
		},
		Collector: registry.Collector{
			Window: read,
			Diagnostic: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				outcome, items := read(ctx, host, serviceID, binding, window)
				// The history coverage is not a diagnostic fault. A discarded
				// record, a cut, and a pagination fault stay visible.
				if outcome.Status == "ok" && (outcome.Reason == "retention_limited" || outcome.Reason == "unknown_history_coverage") {
					outcome.Reason = ""
					outcome.Complete = true
					outcome.RetentionLimited = false
					markEmpty(&outcome)
				}
				return outcome, items
			},
		},
	}
}

// collectGotify reads one bounded window of stored messages.
func collectGotify(ctx context.Context, host registry.Host, serviceID string, ref config.GotifyRef, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
	var result gotify.Result
	binding := gotify.Binding{
		ApplicationID:  ref.ApplicationID,
		IncludeTitle:   ref.IncludeTitle,
		IncludeMessage: ref.IncludeMessage,
		Retention:      ref.Retention,
	}
	outcome, items := host.RunSource(ctx, ref.Source, gotify.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		cli, err := adapterOf[gotify.Client](host, gotify.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		result, err = cli.Window(ctx, serviceID, binding, window.Start, window.End)
		if err != nil {
			return result.Items, err
		}
		if limit := window.Limit; limit > 0 && limit < len(result.Items) {
			kept, cut := evidence.KeepNewest(result.Items, limit)
			result.Items = kept
			result.Truncated = result.Truncated || cut
		}
		return result.Items, nil
	})
	applyGotifyResult(&outcome, result)
	markEmpty(&outcome)
	return outcome, items
}

// applyGotifyResult maps the adapter losses to the closed reason codes. The
// first loss in the list is the reason of the source outcome.
func applyGotifyResult(outcome *evidence.SourceOutcome, result gotify.Result) {
	if outcome.Status != "ok" {
		return
	}
	outcome.Discarded = result.Discarded
	outcome.UnknownTimeRecords = result.UnknownTime
	outcome.RetentionLimited = result.RetentionLimited
	markTruncated(outcome, false, result.Truncated)
	switch {
	case result.Discarded > 0:
		outcome.Complete = false
		outcome.Reason = "partial_invalid_records"
	case result.Overlap:
		outcome.Complete = false
		outcome.Reason = "pagination_overlap"
	case result.PaginationUnverified:
		outcome.Complete = false
		outcome.Reason = "pagination_unverified"
	case result.Partial:
		outcome.Complete = false
		outcome.Reason = "partial_fetch"
	case result.Truncated:
		outcome.Complete = false
		outcome.Reason = "truncated"
	case result.WalkStoppedByDate:
		outcome.Complete = false
		outcome.Reason = "unknown_history_coverage"
	case result.RetentionLimited:
		outcome.Complete = false
		outcome.Reason = "retention_limited"
	}
}
