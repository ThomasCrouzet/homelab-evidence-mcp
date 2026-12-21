package mcpserver

import (
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

func init() {
	registerConformanceCase(conformanceCase{
		Kind: evidence.SourceHealthchecks,
		Binding: func(source string) config.Binding {
			return config.HealthchecksRef{Source: source, CheckTags: []string{"ops"}}
		},
		Path:    "/api/v3/checks",
		Fixture: conformanceFixture("healthchecks/checks-v3-readonly.json"),
		Text: func(value string) string {
			return `{"checks":[{"name":"` + value + `","slug":"backup","tags":"ops","status":"down","unique_key":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]}`
		},
		WrongTypes:               `{"checks":[{"name":["backup"],"slug":"backup","tags":"ops","status":"down"}]}`,
		PartialReason:            "the adapter decodes the checks list as one value, so one malformed check fails the read",
		ManyReason:               "the binding selects one check",
		ErrorBodyReason:          "the Management API reports an error with the HTTP status",
		CollectionTimeReason:     "last_ping does not give the time of the state change",
		PaginationReason:         "the checks list is one response",
		CredentialRequiredReason: "the Management API has no anonymous access",
		E2E:                      "TestStdioHealthchecksReadOnlyIdentity",
	})
}
