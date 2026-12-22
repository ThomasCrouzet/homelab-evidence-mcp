package mcpserver

import (
	"encoding/json"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/opnsense"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

func opnsenseServiceRows(records int) string {
	rows := make([]map[string]any, 0, records)
	for i := 0; i < records; i++ {
		rows = append(rows, map[string]any{
			"id":          "openssh",
			"locked":      0,
			"running":     1,
			"description": "Secure Shell",
			"name":        "openssh",
		})
	}
	raw, _ := json.Marshal(map[string]any{
		"total":    records,
		"rowCount": records,
		"current":  1,
		"rows":     rows,
	})
	return string(raw)
}

func init() {
	registerConformanceCase(conformanceCase{
		Kind: opnsense.Kind,
		Binding: func(source string) config.Binding {
			return config.OpnsenseRef{
				Source:     source,
				Gateways:   []string{"WAN_GW"},
				Interfaces: []string{"wan"},
				Services:   []string{"openssh"},
			}
		},
		Path: opnsense.ServicesPath,
		Routes: map[string]string{
			opnsense.FirmwarePath:   conformanceFixture("opnsense/firmware-status-26.7.11.json"),
			opnsense.GatewayPath:    conformanceFixture("opnsense/gateway-status-26.7.11.json"),
			opnsense.InterfacesPath: conformanceFixture("opnsense/interfaces-info-26.7.11.json"),
		},
		Fixture:              conformanceFixture("opnsense/service-search-26.7.11.json"),
		RequestsPerRead:      4,
		NoTextReason:         "the adapter emits closed state words, configured object names, and bounded numeric values; descriptions, addresses, and message text stay out",
		CollectionTimeReason: "the four OPNsense routes give no event time; the adapter uses the collection time of each response",
		NoSourceCacheReason:  "each OPNsense response holds configuration data such as addresses, interface records, or descriptions, so the adapter stores no response in the source cache",
		WrongTypes:           `{"total":1,"rowCount":1,"current":1,"rows":[{"id":"openssh","locked":0,"running":"many","description":"Secure Shell","name":"openssh"}]}`,
		Partial:              `{"total":2,"rowCount":2,"current":1,"rows":[{"id":"openssh","locked":0,"running":1,"description":"Secure Shell","name":"openssh"},{"id":"openssh","locked":0,"running":"many","description":"Secure Shell","name":"openssh"}]}`,
		Many:                 opnsenseServiceRows,
		ManyLimit:            200,
		ErrorBodyReason:      "the service search route returns a recordset without an error object; a firmware or gateway error with HTTP 200 gives a partial read",
		PaginationReason:     "the OPNsense recordset routes cannot page with GET; the adapter sends one bounded request per route and reports truncation",
		E2E:                  "TestStdioOpnsenseEvidence",
	})
}
