package mcpserver

import (
	"strconv"
	"strings"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/uptimekuma"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

func init() {
	registerConformanceCase(conformanceCase{
		Kind: uptimekuma.Kind,
		Binding: func(source string) config.Binding {
			return config.UptimeKumaRef{Source: source, Slug: "public-status", Monitors: []string{"1"}}
		},
		Path: uptimekuma.HeartbeatPath + "public-status",
		Routes: map[string]string{
			uptimekuma.StatusPagePath + "public-status": conformanceFixture("uptimekuma/status-page-2.5.13.json"),
		},
		Fixture:             conformanceFixture("uptimekuma/heartbeat-2.5.13.json"),
		RequestsPerRead:     2,
		SourceTime:          time.Date(2026, 10, 20, 10, 5, 0, 0, time.UTC),
		NoTextReason:        "the adapter emits closed state words, configured monitor labels, and bounded numbers; it drops upstream monitor names, URLs, groups, tags, incident text, and the public msg field",
		Partial:             `{"heartbeatList":{"1":[{"status":1,"time":"2026-10-20 10:05:00.000","msg":"","ping":12},{"status":"up","time":"2026-10-20 10:04:00.000","msg":"","ping":12}]},"uptimeList":{}}`,
		WrongTypes:          `{"heartbeatList":{"1":[{"status":"up","time":"2026-10-20 10:05:00.000","msg":"","ping":null}]},"uptimeList":{}}`,
		ManyReason:          "the binding names one monitor, so the snapshot has at most one item; the window read returns one item for each heartbeat record inside it",
		ErrorBodyReason:     "Uptime Kuma reports a failed route with an HTTP status; a 200 body without the heartbeatList member is a decode error",
		PaginationReason:    "both status-page routes have no pagination parameters; the adapter sends two GET requests for one read",
		NoSourceCacheReason: "both responses hold operator configuration and monitor data, so the adapter sends each read with the source cache disabled",
		E2E:                 "TestStdioUptimeKumaEvidence",
		Reads: map[conformanceRead]func(*conformanceCase){
			readWindow: func(c *conformanceCase) {
				c.ManyReason, c.ManyLimit = "", 3
				c.Many = func(records int) string {
					const startText = "2026-10-20 08:05:00.000"
					start, _ := time.ParseInLocation("2006-01-02 15:04:05.000", startText, time.UTC)
					end := time.Date(2026, 10, 20, 10, 5, 0, 0, time.UTC)
					span := end.Sub(start)
					parts := make([]string, 0, records)
					for i := 0; i < records; i++ {
						when := start
						if records > 1 {
							when = start.Add(span * time.Duration(i) / time.Duration(records-1))
						}
						status := 1
						if i%2 == 1 {
							status = 0
						}
						parts = append(parts, `{"status":`+strconv.Itoa(status)+`,"time":"`+when.Format("2006-01-02 15:04:05.000")+`","msg":"","ping":10}`)
					}
					return `{"heartbeatList":{"1":[` + strings.Join(parts, ",") + `]},"uptimeList":{}}`
				}
			},
		},
	})
}
