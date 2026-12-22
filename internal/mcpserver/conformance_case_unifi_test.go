package mcpserver

import (
	"fmt"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/unifi"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

// unifiSourceTime is the newest heartbeat of the normal device read. It stays
// before the read time, and the window end that the conformance probe derives
// from it stays ahead of the read time during the suite.
var unifiSourceTime = time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Second)

func init() {
	const siteID = "11111111-1111-4111-8111-111111111111"
	const deviceID = "22222222-2222-4222-8222-222222222222"
	heartbeat := unifiSourceTime.Format("2006-01-02T15:04:05.000Z")
	nextHeartbeat := unifiSourceTime.Add(5 * time.Minute).Format("2006-01-02T15:04:05.000Z")
	stats := fmt.Sprintf(`{"cpuUtilizationPct":12.5,"memoryUtilizationPct":34.25,"loadAverage1Min":0.42,"loadAverage5Min":0.35,"loadAverage15Min":0.3,"uptimeSec":86400,"lastHeartbeatAt":%q,"nextHeartbeatAt":%q,"interfaces":{"radios":[]}}`, heartbeat, nextHeartbeat)
	textBody := func(value string) string {
		return `{"count":1,"data":[{"id":"` + deviceID + `","name":"ap.example.invalid","model":"U6-LR","macAddress":"02:00:00:00:00:02","ipAddress":"192.0.2.12","state":"ONLINE","firmwareVersion":"` + value + `","firmwareUpdatable":false,"supported":true,"features":["accessPoint"],"interfaces":["radios"]}],"limit":200,"offset":0,"totalCount":1}`
	}
	registerConformanceCase(conformanceCase{
		Kind: unifi.Kind,
		Binding: func(source string) config.Binding {
			return config.UnifiRef{
				Source:  source,
				Site:    "example.internal",
				Devices: []string{"ap.example.invalid"},
			}
		},
		Path:         unifi.DevicesPath(siteID),
		Pages:        []string{conformanceFixture("unifi/devices-page1-11.1.61.json"), conformanceFixture("unifi/devices-page2-11.1.61.json")},
		LastPageText: "version-2-last",
		Routes: map[string]string{
			unifi.InfoPath:                         conformanceFixture("unifi/info-11.1.61.json"),
			unifi.SitesPath:                        conformanceFixture("unifi/sites-11.1.61.json"),
			unifi.StatisticsPath(siteID, deviceID): stats,
		},
		RequestsPerRead: 5,
		SourceTime:      unifiSourceTime,
		Text:            textBody,
		WrongTypes:      `{"count":1,"data":[{"id":"` + deviceID + `","name":"ap.example.invalid","model":"U6-LR","macAddress":"02:00:00:00:00:02","ipAddress":"192.0.2.12","state":12,"firmwareVersion":"9.1.0","firmwareUpdatable":false,"supported":true,"features":["accessPoint"],"interfaces":["radios"]}],"limit":200,"offset":0,"totalCount":1}`,
		Partial: `{"count":2,"data":[{"id":"` + deviceID + `","name":"ap.example.invalid","model":"U6-LR","macAddress":"02:00:00:00:00:02","ipAddress":"192.0.2.12","state":"ONLINE","firmwareVersion":"9.1.0","firmwareUpdatable":false,"supported":true,"features":["accessPoint"],"interfaces":["radios"]},` +
			`{"id":"33333333-3333-4333-8333-333333333333","name":"bad.example.invalid","state":7}],"limit":200,"offset":0,"totalCount":2}`,
		ManyReason:          "the conformance binding names one device, so the snapshot has at most one device item",
		ErrorBodyReason:     "UniFi reports a failed call with a non-200 status; a 200 body without the required page fields is a decode error",
		NoSourceCacheReason: "the device list holds network identifiers for the whole site, so the adapter sends each read with the source cache disabled",
		E2E:                 "TestStdioUnifiEvidence",
	})
}
