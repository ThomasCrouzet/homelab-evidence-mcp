package registry

import (
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

func TestListAndCoverage(t *testing.T) {
	cfg := &config.Config{
		Services: []config.Service{
			{ID: "alpha", DisplayName: "Alpha", Sources: config.Sources(config.GatusRef{Source: "g", EndpointKey: "a"})},
			{ID: "beta", DisplayName: "Beta", Sources: config.Sources(config.DockerRef{Source: "d", ContainerName: "b"})},
		},
	}
	r := New(catalogForTest(), cfg)
	if r.Len() != 2 {
		t.Fatal(r.Len())
	}
	views, total := r.List("alp", 0, 10)
	if total != 1 || views[0].ID != "alpha" || !views[0].Coverage.Has(evidence.SourceGatus) {
		t.Fatalf("%+v %d", views, total)
	}
	if _, err := r.Require("nope"); err == nil {
		t.Fatal("expected error")
	}
}
