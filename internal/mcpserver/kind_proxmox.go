package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/proxmox"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// proxmoxKind describes the proxmox source kind.
func proxmoxKind() registry.Kind {
	return registry.Kind{
		Name:              proxmox.Kind,
		AttributeSchemas:  proxmoxAttributeSchemas(),
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityWarning},
		Capabilities:      []string{"service_status", "incident_context", "resource_state", "task_history"},
		Feature:           "proxmox",
		CompatibilityNote: "Proxmox VE uses GET /cluster/resources, GET /nodes/{node}/status, " +
			"GET /nodes/{node}/storage, and GET /nodes/{node}/tasks on the PVE 9.x API. " +
			"The API filters every list by the token ACL and returns no marker for a hidden row. " +
			"Task history has a retention limit and is not a backup history.",
		Binding: config.BindingCodecFor("proxmox"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &proxmox.Client{
				HTTP:     env.HTTP,
				DestName: env.DestName,
				Headers:  env.Headers,
				Redact:   env.Redact,
				MaxItems: env.Limits.MaxEvidenceItems,
			}, nil
		},
		Collector: registry.Collector{
			Snapshot: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.ProxmoxRef)
				if !ok {
					return bindingMismatch(proxmox.Kind)
				}
				return collectProxmoxSnapshot(ctx, host, serviceID, ref)
			},
			Window: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.ProxmoxRef)
				if !ok {
					return bindingMismatch(proxmox.Kind)
				}
				return collectProxmoxWindow(ctx, host, serviceID, ref, window)
			},
		},
	}
}

// collectProxmoxSnapshot reads the current state of the configured nodes,
// guests, and storages.
func collectProxmoxSnapshot(ctx context.Context, host registry.Host, serviceID string, ref config.ProxmoxRef) (evidence.SourceOutcome, []evidence.Item) {
	var result proxmox.Result
	outcome, items := host.RunSource(ctx, ref.Source, proxmox.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[proxmox.Client](host, proxmox.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		read, err := client.Snapshot(ctx, serviceID, proxmoxOptions(ref))
		if err != nil {
			return nil, err
		}
		result = read
		return read.Items, nil
	})
	markProxmoxRead(&outcome, result, false)
	return outcome, items
}

// collectProxmoxWindow reads the tasks of the configured nodes inside the
// window.
func collectProxmoxWindow(ctx context.Context, host registry.Host, serviceID string, ref config.ProxmoxRef, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
	var result proxmox.Result
	outcome, items := host.RunSource(ctx, ref.Source, proxmox.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[proxmox.Client](host, proxmox.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		read, err := client.Tasks(ctx, serviceID, proxmoxOptions(ref), window.Start, window.End)
		if err != nil {
			return nil, err
		}
		result = read
		return read.Items, nil
	})
	markProxmoxRead(&outcome, result, true)
	return outcome, items
}

// markProxmoxRead states the coverage of one read. A missing expected object
// or a failed secondary route makes the read incomplete. A task window is
// always retention limited: the API does not publish its task history
// retention.
func markProxmoxRead(outcome *evidence.SourceOutcome, result proxmox.Result, window bool) {
	if outcome.Status == "ok" {
		if result.UnknownTime > 0 {
			outcome.UnknownTimeRecords = result.UnknownTime
		}
		markDiscarded(outcome, result.Discarded)
		if result.Omitted > 0 {
			outcome.Omitted = result.Omitted
		}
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
	markTruncated(outcome, false, result.Truncated)
	if window && outcome.Status == "ok" {
		outcome.RetentionLimited = true
		outcome.Complete = false
		if outcome.Reason == "" {
			outcome.Reason = "retention_limited"
		}
	}
	markEmpty(outcome)
}

// proxmoxOptions gives the configured allowlists and bounds of one binding.
func proxmoxOptions(ref config.ProxmoxRef) proxmox.Options {
	return proxmox.Options{
		Nodes:         ref.Nodes,
		Guests:        ref.Guests,
		Storages:      ref.Storages,
		MaxGuests:     ref.MaxGuests,
		MaxStorages:   ref.MaxStorages,
		TaskLimit:     ref.TaskLimit,
		TaskRetention: ref.TaskRetention,
	}
}
