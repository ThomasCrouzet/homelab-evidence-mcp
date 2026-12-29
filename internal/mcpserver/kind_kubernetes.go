package mcpserver

import (
	"context"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/kubernetes"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// kubernetesKind describes the kubernetes source kind.
func kubernetesKind() registry.Kind {
	return registry.Kind{
		Name:              kubernetes.Kind,
		AttributeSchemas:  kubernetesAttributeSchemas(),
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityWarning, evidence.SeverityError},
		Capabilities:      []string{"service_status", "incident_context", "pods", "events"},
		Feature:           "kubernetes",
		CompatibilityNote: "Kubernetes uses GET list routes for pods and core v1 events in each configured namespace. It reads no secret, log, or exec route.",
		Binding:           config.BindingCodecFor("kubernetes"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &kubernetes.Client{
				HTTP:     env.HTTP,
				DestName: env.DestName,
				Headers:  env.Headers,
				Redact:   env.Redact,
				MaxItems: env.Limits.MaxEvidenceItems,
			}, nil
		},
		Collector: registry.Collector{
			Snapshot: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.KubernetesRef)
				if !ok {
					return bindingMismatch(kubernetes.Kind)
				}
				return collectKubernetesSnapshot(ctx, host, serviceID, ref)
			},
			Window: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.KubernetesRef)
				if !ok {
					return bindingMismatch(kubernetes.Kind)
				}
				return collectKubernetesWindow(ctx, host, serviceID, ref, window)
			},
		},
	}
}

func kubernetesBinding(ref config.KubernetesRef) kubernetes.Binding {
	return kubernetes.Binding{
		Namespaces:     ref.Namespaces,
		LabelSelector:  ref.LabelSelector,
		PageLimit:      ref.PageLimit,
		RestartWarning: ref.RestartWarning,
		IncludeMessage: ref.IncludeMessage,
		EventRetention: ref.EventRetention,
		Workloads:      ref.Workloads,
	}
}

func collectKubernetesSnapshot(ctx context.Context, host registry.Host, serviceID string, ref config.KubernetesRef) (evidence.SourceOutcome, []evidence.Item) {
	var result kubernetes.Result
	outcome, items := host.RunSource(ctx, ref.Source, kubernetes.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[kubernetes.Client](host, kubernetes.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		max := host.Limits().MaxEvidenceItems
		if max <= 0 {
			max = 200
		}
		result, err = client.Snapshot(ctx, serviceID, kubernetesBinding(ref), max)
		return result.Items, err
	})
	applyKubernetesResult(&outcome, result)
	markEmpty(&outcome)
	return outcome, items
}

func collectKubernetesWindow(ctx context.Context, host registry.Host, serviceID string, ref config.KubernetesRef, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
	var result kubernetes.Result
	outcome, items := host.RunSource(ctx, ref.Source, kubernetes.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[kubernetes.Client](host, kubernetes.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		result, err = client.Window(ctx, serviceID, kubernetesBinding(ref), window.Start, window.End)
		if err != nil {
			return result.Items, err
		}
		if window.Limit > 0 && window.Limit < len(result.Items) {
			kept, cut := evidence.KeepNewest(result.Items, window.Limit)
			result.Items = kept
			result.Truncated = result.Truncated || cut
		}
		return result.Items, nil
	})
	applyKubernetesResult(&outcome, result)
	// The retention verdict is evaluated at the collection time of the read,
	// not at the wall clock of this call, so a source cache hit keeps the
	// verdict of the original collection. A binding without a stated event
	// retention falls back to the adapter default of one hour. A more specific
	// loss that applyKubernetesResult already named keeps its reason.
	if outcome.Status == "ok" && !window.Start.IsZero() {
		effectiveRetention := ref.EventRetention
		if effectiveRetention <= 0 {
			effectiveRetention = time.Hour
		}
		collectedAt := outcome.CollectedAt
		if collectedAt.IsZero() {
			collectedAt = time.Now().UTC()
		}
		if window.Start.Before(collectedAt.Add(-effectiveRetention)) {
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

// applyKubernetesResult reports every loss of a Kubernetes read. A forbidden
// namespace, a page walk that stopped, an undated event, a discarded record,
// an item bound each make the read incomplete. The retention verdict is
// evaluated in collectKubernetesWindow at the collection time of the read.
func applyKubernetesResult(outcome *evidence.SourceOutcome, result kubernetes.Result) {
	if outcome.Status != "ok" {
		return
	}
	outcome.Discarded = result.Discarded
	outcome.UnknownTimeRecords = result.UnknownTime
	outcome.LocalTruncated = result.Truncated
	outcome.Truncated = result.Truncated
	if result.Truncated {
		outcome.Complete = false
	}
	switch {
	case result.Discarded > 0:
		outcome.Complete = false
		outcome.Reason = "partial_invalid_records"
	case result.PaginationUnverified:
		outcome.Complete = false
		outcome.Reason = "pagination_unverified"
	case result.Forbidden > 0 || result.Partial:
		outcome.Complete = false
		outcome.Reason = "partial_fetch"
	case result.Unattributed > 0:
		// The window has events of other objects. One of them can be a deleted
		// pod of the service.
		outcome.Complete = false
		outcome.Reason = "identity_unverified"
		if result.ReplicaSetForbidden > 0 {
			// Without the optional permission the adapter keeps the pod scope,
			// so a Deployment event stays unverified. State the cause.
			outcome.Error = "the ReplicaSet get route returned HTTP 403, so a Deployment event stays unverified. Grant get on replicasets in the apps group."
		}
	case result.Truncated:
		outcome.Reason = "truncated"
	}
}
