package mcpserver

import (
	"strings"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

func init() {
	const start = `[{"name":"api","group":"prod","key":"prod_api","results":[`
	const result = `{"success":true,"status":200,"timestamp":"2026-10-20T10:05:00Z"}`
	registerConformanceCase(conformanceCase{
		Kind:    evidence.SourceGatus,
		Binding: func(source string) config.Binding { return config.GatusRef{Source: source, EndpointKey: "prod_api"} },
		Path:    "/api/v1/endpoints/statuses",
		Fixture: conformanceFixture("gatus/statuses-v5.38.0.json"),
		Text: func(value string) string {
			return start + `{"success":false,"status":503,"timestamp":"2026-10-20T10:05:00Z","errors":["` + value + `"]}]}]`
		},
		WrongTypes:       start + `{"success":"yes","status":[1],"timestamp":42}]}]`,
		Partial:          start + result + `,{"success":true,"status":200,"timestamp":"not-a-time"}]}]`,
		ManyReason:       "the snapshot selects one endpoint",
		ErrorBodyReason:  "Gatus reports an error with the HTTP status",
		SourceTime:       time.Date(2026, 10, 20, 10, 5, 0, 0, time.UTC),
		PaginationReason: "the statuses route gives every endpoint in one response",
		E2E:              "TestStdioExecutableEndToEnd",
		Reads: map[conformanceRead]func(*conformanceCase){
			readWindow: func(c *conformanceCase) {
				c.MayBeIncompleteReason = "Gatus keeps a limited number of results"
				c.ManyReason, c.ManyLimit = "", 3
				c.Many = func(records int) string {
					return start + strings.TrimSuffix(strings.Repeat(result+",", records), ",") + `]}]`
				}
			},
		},
	})
}
