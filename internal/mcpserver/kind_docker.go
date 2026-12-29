package mcpserver

import (
	"context"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/docker"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// dockerKind describes the docker source kind.
func dockerKind() registry.Kind {
	return registry.Kind{
		Name:              evidence.SourceDocker,
		AttributeSchemas:  dockerAttributeSchemas(),
		AlwaysReported:    true,
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext},
		SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityWarning},
		Capabilities:      []string{"service_status", "incident_context", "current_snapshot"},
		Feature:           "docker",
		CompatibilityNote: "Docker uses GET /containers/json?all=true. It gives filtered fields and does not include Config.Env. observed_at is the initial collection time.",
		Binding:           config.BindingCodecFor("docker"),
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &docker.Client{HTTP: env.HTTP, DestName: env.DestName, Headers: env.Headers, Redact: env.Redact, APIVersion: env.Source.APIVersion}, nil
		},
		Collector: registry.Collector{
			Snapshot: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.DockerRef)
				if !ok {
					return bindingMismatch(evidence.SourceDocker)
				}
				return collectDockerStatus(ctx, host, serviceID, ref)
			},
			Window: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
				ref, ok := binding.(config.DockerRef)
				if !ok {
					return bindingMismatch(evidence.SourceDocker)
				}
				return collectDockerWindow(ctx, host, serviceID, ref, window.Start, window.End)
			},
		},
	}
}
