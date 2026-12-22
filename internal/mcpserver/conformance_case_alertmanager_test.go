package mcpserver

import (
	"fmt"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/alertmanager"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

func init() {
	// alert builds one complete alert record. The label value carries a text
	// value, because the alertname is the only label that the evidence shows.
	alert := func(label, startsAt, endsAt, fingerprint string) string {
		return `{"labels":{"alertname":"` + label + `"},"startsAt":"` + startsAt +
			`","endsAt":"` + endsAt + `","fingerprint":"` + fingerprint + `"}`
	}
	registerConformanceCase(conformanceCase{
		Kind: alertmanager.Kind,
		Binding: func(source string) config.Binding {
			return config.AlertmanagerRef{Source: source, AlertFilters: []string{`alertname=~".+"`}}
		},
		Path: "/api/v2/alerts",
		Routes: map[string]string{
			"/api/v2/status":   conformanceFixture("alertmanager/status-v0.35.1.json"),
			"/api/v2/silences": conformanceFixture("alertmanager/silences-v0.35.1.json"),
		},
		Fixture:         conformanceFixture("alertmanager/alerts-v0.35.1.json"),
		RequestsPerRead: 3,
		SourceTime:      time.Date(2026, 10, 20, 10, 5, 0, 0, time.UTC),
		Text: func(value string) string {
			return "[" + `{"labels":{"alertname":"` + value + `"},"startsAt":"2026-10-20T10:05:00Z","fingerprint":"abc"}` + "]"
		},
		WrongTypes: `[{"labels":{"alertname":5},"startsAt":"2026-10-20T10:05:00Z","fingerprint":"abc"}]`,
		Partial: `[` + alert("Kept", "2026-10-20T10:00:00Z", "0001-01-01T00:00:00Z", "c0ffee00000000a1") + `,` +
			`{"labels":{"alertname":5},"startsAt":"2026-10-20T10:01:00Z","fingerprint":"c0ffee00000000a2"}]`,
		ManyLimit:        200,
		Many:             func(records int) string { return alertmanagerMany(alert, records) },
		ErrorBodyReason:  "every v2 route reports an error with the HTTP status, and no route returns an error object with HTTP 200",
		PaginationReason: "no v2 route paginates, so one request returns every matching record",
		Reads: map[conformanceRead]func(*conformanceCase){
			readWindow: func(c *conformanceCase) {
				c.MayBeIncompleteReason = "the API does not return a resolved alert, so a window cannot prove that an alert did not fire"
			},
		},
		E2E: "TestStdioAlertmanagerEvidence",
	})
}

// alertmanagerMany builds a body with one record for each requested record.
// Every record starts at the same source time, so a window keeps them all.
func alertmanagerMany(alert func(label, startsAt, endsAt, fingerprint string) string, records int) string {
	body := "["
	for index := 0; index < records; index++ {
		if index > 0 {
			body += ","
		}
		body += alert("Many", "2026-10-20T10:05:00Z", "0001-01-01T00:00:00Z", fmt.Sprintf("beef%012d", index))
	}
	return body + "]"
}
