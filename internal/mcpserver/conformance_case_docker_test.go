package mcpserver

import (
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

func init() {
	registerConformanceCase(conformanceCase{
		Kind:    evidence.SourceDocker,
		Binding: func(source string) config.Binding { return config.DockerRef{Source: source, ContainerName: "api"} },
		Path:    "/containers/json",
		Fixture: conformanceFixture("docker/containers-v1.56.json"),
		Text: func(value string) string {
			return `[{"Id":"9f0d2b7c4e1a","Names":["/api"],"Image":"example/api:3","State":"exited","Status":"` + value + `","Created":1760950000}]`
		},
		WrongTypes:           `[{"Id":"9f0d2b7c4e1a","Names":["/api"],"Created":"not-a-number"}]`,
		PartialReason:        "the adapter decodes the container list as one value, so one malformed container fails the read",
		ManyReason:           "the read selects one container",
		ErrorBodyReason:      "the Engine API reports an error with the HTTP status",
		CollectionTimeReason: "the container list gives the creation time, not the time of the state",
		PaginationReason:     "the container list is one response",
		E2E:                  "TestStdioExecutableEndToEnd",
	})
}
