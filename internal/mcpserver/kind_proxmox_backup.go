package mcpserver

import (
	"context"
	"sort"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/proxmoxbackup"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// proxmoxBackupKind describes the proxmox_backup source kind.
func proxmoxBackupKind() registry.Kind {
	return registry.Kind{
		Name:              proxmoxbackup.Kind,
		AttributeSchemas:  proxmoxBackupAttributeSchemas(),
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext, registry.ToolFailedCrons},
		SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityWarning},
		Capabilities:      []string{"service_status", "incident_context", "failed_crons", "resource_state", "task_history"},
		Feature:           "proxmox_backup",
		CompatibilityNote: "Proxmox Backup Server uses GET /status/datastore-usage, /admin/datastore, and /nodes/{node}/tasks. " +
			"The configuration fixes the datastore and node. The adapter starts no task and changes no datastore.",
		Binding: config.BindingCodecFor("proxmox_backup"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &proxmoxbackup.Client{
				HTTP:     env.HTTP,
				DestName: env.DestName,
				Headers:  env.Headers,
				Redact:   env.Redact,
				MaxItems: env.Limits.MaxEvidenceItems,
			}, nil
		},
		Collector: registry.Collector{
			Snapshot: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.ProxmoxBackupRef)
				if !ok {
					return bindingMismatch(proxmoxbackup.Kind)
				}
				return collectProxmoxBackupSnapshot(ctx, host, serviceID, ref)
			},
			Window: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.ProxmoxBackupRef)
				if !ok {
					return bindingMismatch(proxmoxbackup.Kind)
				}
				return collectProxmoxBackupWindow(ctx, host, serviceID, ref, window)
			},
			Crons: func(ctx context.Context, host registry.Host, services []config.Service, window registry.Window) ([]evidence.SourceOutcome, []evidence.Item, bool) {
				return collectProxmoxBackupCrons(ctx, host, services, window)
			},
		},
	}
}

// collectProxmoxBackupSnapshot reads the datastore state and maintenance state.
func collectProxmoxBackupSnapshot(ctx context.Context, host registry.Host, serviceID string, ref config.ProxmoxBackupRef) (evidence.SourceOutcome, []evidence.Item) {
	var result proxmoxbackup.Result
	outcome, items := host.RunSource(ctx, ref.Source, proxmoxbackup.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[proxmoxbackup.Client](host, proxmoxbackup.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		read, err := client.Snapshot(ctx, serviceID, ref.Datastore)
		if err != nil {
			return nil, err
		}
		result = read
		return read.Items, nil
	})
	outcome.ServiceID = serviceID
	if outcome.Status == "ok" && result.Partial {
		outcome.Complete = false
		if outcome.Reason == "" {
			outcome.Reason = "partial_fetch"
		}
	}
	markEmpty(&outcome)
	return outcome, items
}

// collectProxmoxBackupWindow reads the task history inside the window. A task
// is evidence for one bounded window only, so the read stays incomplete.
func collectProxmoxBackupWindow(ctx context.Context, host registry.Host, serviceID string, ref config.ProxmoxBackupRef, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
	return collectProxmoxBackupTasks(ctx, host, serviceID, ref, window, window.FailedOnly)
}

// collectProxmoxBackupTasks reads the task history or only its failed tasks.
func collectProxmoxBackupTasks(ctx context.Context, host registry.Host, serviceID string, ref config.ProxmoxBackupRef, window registry.Window, failedOnly bool) (evidence.SourceOutcome, []evidence.Item) {
	var result proxmoxbackup.Result
	outcome, items := host.RunSource(ctx, ref.Source, proxmoxbackup.Kind, func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[proxmoxbackup.Client](host, proxmoxbackup.Kind, ref.Source)
		if err != nil {
			return nil, err
		}
		var read proxmoxbackup.Result
		if failedOnly {
			read, err = client.Crons(ctx, serviceID, ref.Datastore, ref.Node, window.Start, window.End, window.Limit, ref.TaskLimit, ref.TaskWindow)
		} else {
			read, err = client.Window(ctx, serviceID, ref.Datastore, ref.Node, window.Start, window.End, window.Limit, ref.TaskLimit, ref.TaskWindow)
		}
		if err != nil {
			return nil, err
		}
		result = read
		return read.Items, nil
	})
	outcome.ServiceID = serviceID
	if outcome.Status == "ok" {
		applyProxmoxBackupTaskResult(&outcome, result)
	}
	markEmpty(&outcome)
	return outcome, items
}

// applyProxmoxBackupTaskResult states the coverage of one task read. A
// discarded record, a page cut, or a clamped window makes the read incomplete.
func applyProxmoxBackupTaskResult(outcome *evidence.SourceOutcome, result proxmoxbackup.Result) {
	if outcome == nil || outcome.Status != "ok" {
		return
	}
	markDiscarded(outcome, result.Discarded)
	// A clamped window is a cut of the read, also when the window holds no
	// task: the same rule as the opensearch, the grafana, and the adguard home
	// kinds.
	markTruncated(outcome, false, result.Truncated || result.WindowClamped)
	if result.RetentionLimited {
		outcome.RetentionLimited = true
		if outcome.Reason == "" {
			outcome.Complete = false
			outcome.Reason = "retention_limited"
		}
	}
}

// collectProxmoxBackupCrons reads the failed tasks of every registered
// Proxmox Backup Server binding. It does not enumerate unbound datastores.
func collectProxmoxBackupCrons(ctx context.Context, host registry.Host, services []config.Service, window registry.Window) ([]evidence.SourceOutcome, []evidence.Item, bool) {
	type boundService struct {
		service config.Service
		ref     config.ProxmoxBackupRef
	}
	bindings := make([]boundService, 0)
	bound := map[string]bool{}
	for _, svc := range services {
		value := svc.Sources.Binding("proxmox_backup")
		if value == nil {
			continue
		}
		ref, ok := value.(config.ProxmoxBackupRef)
		if !ok {
			continue
		}
		bindings = append(bindings, boundService{service: svc, ref: ref})
		bound[ref.Source] = true
	}
	outcomes := make([]evidence.SourceOutcome, 0, len(bindings))
	items := make([]evidence.Item, 0)
	for _, job := range bindings {
		outcome, its := collectProxmoxBackupTasks(ctx, host, job.service.ID, job.ref, window, true)
		outcomes = append(outcomes, outcome)
		items = append(items, its...)
	}
	adapters := host.Adapters(proxmoxbackup.Kind)
	names := make([]string, 0, len(adapters))
	for name := range adapters {
		if !bound[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	excluded := len(names) > 0
	for _, name := range names {
		outcomes = append(outcomes, evidence.SourceOutcome{
			SourceName: name,
			Kind:       proxmoxbackup.Kind,
			Status:     "skipped",
			Reason:     "outside_registry_scope",
			Complete:   false,
		})
	}
	return outcomes, items, excluded
}
