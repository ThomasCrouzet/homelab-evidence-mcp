package mcpserver

import (
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/scrutiny"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

// scrutinySummaryAt gives a summary body with one healthy disk, dated by the
// caller. The window read needs a collector date inside the window, so the body
// takes the date from the test clock.
func scrutinySummaryAt(at time.Time) string {
	return `{"success":true,"data":{"summary":{` +
		`"00000000-0000-4000-8000-000000000001":{"device":{"archived":false,"device_status":0},` +
		`"smart":{"collector_date":"` + at.UTC().Format(time.RFC3339) + `","temp":34,"power_on_hours":1200}}}}}`
}

// scrutinyPartialAt gives a summary body with one valid record and one invalid
// record.
func scrutinyPartialAt(at time.Time) string {
	return `{"success":true,"data":{"summary":{` +
		`"00000000-0000-4000-8000-000000000001":{"device":{"archived":false,"device_status":0},` +
		`"smart":{"collector_date":"` + at.UTC().Format(time.RFC3339) + `","temp":34,"power_on_hours":1200}},` +
		`"00000000-0000-4000-8000-000000000009":{"device":{"archived":false,"device_status":"many"}}}}}`
}

func init() {
	registerConformanceCase(conformanceCase{
		Kind: scrutiny.Kind,
		Binding: func(source string) config.Binding {
			return config.ScrutinyRef{
				Source: source,
				Disks: []config.ScrutinyDisk{{
					ScrutinyUUID: "00000000-0000-4000-8000-000000000001",
					Label:        "disk-a",
				}},
			}
		},
		Path: "/api/summary",
		Routes: map[string]string{
			scrutiny.HealthPath: conformanceFixture("scrutiny/health-ok-v0.11.0.json"),
		},
		Fixture:         conformanceFixture("scrutiny/summary-v0.11.0.json"),
		RequestsPerRead: 2,
		SourceTime:      time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC),
		NoTextReason:    "the adapter emits closed state words, operator labels, bounded numbers, and parsed timestamps only; it drops serial numbers, WWNs, device paths, host identifiers, names, and the upstream map key",
		WrongTypes:      `{"success":true,"data":{"summary":{"00000000-0000-4000-8000-000000000001":{"device":{"archived":false,"device_status":"many"},"smart":{"collector_date":"2026-12-21T10:00:00Z","temp":34}}}}}`,
		Partial: `{"success":true,"data":{"summary":{` +
			`"00000000-0000-4000-8000-000000000001":{"device":{"archived":false,"device_status":0},"smart":{"collector_date":"2026-12-21T10:00:00Z","temp":34,"power_on_hours":1200}},` +
			`"00000000-0000-4000-8000-000000000009":{"device":{"archived":false,"device_status":"many"}}}}}`,
		ManyReason:          "the binding names one disk, so the snapshot has at most one disk item",
		ErrorBodyReason:     "the Scrutiny summary route reports a failed read with HTTP 500 and no error object; a 200 body with success false is an error whose text stays out of the message",
		PaginationReason:    "the Scrutiny summary route has no pagination parameters; the adapter sends one GET to each of two fixed routes",
		NoSourceCacheReason: "each Scrutiny response holds disk serial numbers, device paths, host identifiers, and the operator disk identifiers, so the adapter stores no response in the source cache",
		E2E:                 "TestStdioScrutinyEvidence",
		Reads: map[conformanceRead]func(*conformanceCase){
			readWindow: func(c *conformanceCase) {
				// Scrutiny keeps one summary and no history. The window read
				// serves the current state, so this case dates the sample from
				// the test clock.
				at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
				c.Fixture = scrutinySummaryAt(at)
				c.Partial = scrutinyPartialAt(at)
				c.SourceTime = at
				c.E2E = "TestStdioScrutinyIncidentContext"
			},
		},
	})
}
