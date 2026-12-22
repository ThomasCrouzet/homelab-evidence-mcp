package mcpserver

import (
	"sync"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// builtinKinds lists the descriptor of every source kind. A new adapter adds
// its own descriptor file and one entry here.
func builtinKinds() []registry.Kind {
	return []registry.Kind{
		gatusKind(),
		dockerKind(),
		lokiKind(),
		healthchecksKind(),
		beszelKind(),
		ntfyKind(),
		prometheusKind(),
		alertmanagerKind(),
		metricsKind(),
		kubernetesKind(),
		proxmoxKind(),
		proxmoxBackupKind(),
		opnsenseKind(),
		adguardHomeKind(),
		homeAssistantKind(),
		tailscaleKind(),
		unifiKind(),
		opensearchKind(),
		uptimeKumaKind(),
		scrutinyKind(),
		grafanaKind(),
		gotifyKind(),
	}
}

var (
	catalogOnce   sync.Once
	catalogResult *registry.Catalog
	catalogErr    error
)

// builtinCatalog gives the validated catalog of the registered kinds. The
// descriptors are static, so one build serves every app in the process.
func builtinCatalog() *registry.Catalog {
	catalogOnce.Do(func() {
		catalogResult = registry.NewCatalog(builtinKinds()...)
		catalogErr = catalogResult.Validate()
	})
	if catalogErr != nil {
		panic("source kind catalog: " + catalogErr.Error())
	}
	return catalogResult
}

// bindingMismatch reports a binding that does not match its descriptor. The
// configuration decoder cannot produce this state, so it fails closed.
func bindingMismatch(kind evidence.SourceKind) (evidence.SourceOutcome, []evidence.Item) {
	return evidence.SourceOutcome{
		Kind:   kind,
		Status: "error",
		Reason: "unmatched_binding",
		Error:  "binding type does not match the descriptor for " + string(kind),
	}, nil
}
