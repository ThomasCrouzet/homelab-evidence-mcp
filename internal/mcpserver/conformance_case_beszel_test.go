package mcpserver

import (
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

func init() {
	page := func(records string) string {
		return `{"page":1,"perPage":2,"totalPages":1,"items":[` + records + `]}`
	}
	registerConformanceCase(conformanceCase{
		Kind: evidence.SourceBeszel,
		// The selected system is on the last page.
		Binding: func(source string) config.Binding { return config.BeszelRef{Source: source, SystemName: "host-two"} },
		Path:    "/api/collections/systems/records",
		Pages: []string{
			conformanceFixture("beszel/systems-page-1-v0.21.1.json"),
			conformanceFixture("beszel/systems-page-2-v0.21.1.json"),
		},
		LastPageText: "host-two",
		Text: func(value string) string {
			return page(`{"id":"rec000000000002","name":"host-two","status":"` + value + `"}`)
		},
		WrongTypes:           page(`{"id":"rec000000000002","name":"host-two","status":["up"]}`),
		Partial:              page(`{"id":"rec000000000002","name":"host-two","status":"up"},{"name":"host-one","status":"up"}`),
		ManyReason:           "the read selects one system from every page",
		ErrorBodyReason:      "PocketBase reports an error with the HTTP status",
		CollectionTimeReason: "the systems collection gives no event time",
		E2E:                  "TestStdioBeszelPaginationWrappers",
	})
}
