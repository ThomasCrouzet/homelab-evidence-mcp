package mcpserver

import (
	"strings"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

const (
	conformanceAdGuardStatusBody = `{"version":"v1.0.3","language":"en","dns_addresses":["192.0.2.53"],"dns_port":53,"http_port":3000,"protection_enabled":true,"protection_disabled_duration":0,"start_time":1790000000000,"dhcp_available":false,"running":true}`
	conformanceAdGuardStatsBody  = `{"time_units":"hours","num_dns_queries":42,"num_blocked_filtering":7,"num_replaced_safebrowsing":1,"num_replaced_safesearch":2,"num_replaced_parental":0,"avg_processing_time":0.0125,"top_queried_domains":[{"example.invalid":12}],"top_clients":[{"192.0.2.10":20}],"top_blocked_domains":[{"ads.example.invalid":5}],"top_upstreams_responses":[{"tcp://192.0.2.54":30}],"top_upstreams_avg_time":[{"tcp://192.0.2.54":0.02}],"dns_queries":[10,12,20],"blocked_filtering":[1,2,4],"replaced_safebrowsing":[0,0,1],"replaced_safesearch":[1,1,0],"replaced_parental":[0,0,0]}`
)

func init() {
	registerConformanceCase(conformanceCase{
		Kind: evidence.SourceKind("adguard_home"),
		Binding: func(source string) config.Binding {
			return config.AdGuardHomeRef{
				Source:            source,
				QueryLog:          true,
				QueryLogLimit:     1,
				QueryLogWindow:    24 * time.Hour,
				QueryLogRetention: 720 * time.Hour,
			}
		},
		Reads: map[conformanceRead]func(*conformanceCase){
			readSnapshot: func(c *conformanceCase) {
				c.Path = "/control/stats"
				c.Routes = map[string]string{"/control/status": conformanceAdGuardStatusBody}
				c.Fixture = conformanceAdGuardStatsBody
				c.Pages = nil
				c.LastPageText = ""
				c.RequestsPerRead = 2
				c.Many = nil
				c.ManyLimit = 0
				c.ManyReason = "the snapshot combines two fixed routes into one resource_state item"
				c.Partial = `{"time_units":"hours","num_dns_queries":"many","dns_queries":[1]}`
				c.PartialReason = ""
				c.Truncated = ""
				c.SourceTime = time.Time{}
				c.CollectionTimeReason = "status and statistics have no event time; observed_at is the collection time"
				c.NoZoneReason = "the snapshot has no event time"
				c.ErrorBody = nil
				c.ErrorBodyReason = "the two routes return JSON objects, not an error envelope"
				c.PaginationReason = "the snapshot reads two fixed routes and has no page walk"
				c.MayBeIncompleteReason = ""
			},
			readWindow: func(c *conformanceCase) {
				c.Path = "/control/querylog"
				c.Routes = nil
				c.Fixture = ""
				c.Pages = []string{
					`{"oldest":"2026-12-21T10:00:00Z","data":[{"time":"2026-12-21T10:00:00+00:00","question":{"name":"laptop.example.invalid"},"status":"NOERROR","elapsedMs":"12.5","client":"192.0.2.10","reason":"NotFilteredNotFound","answer":[{"type":"A","value":"192.0.2.20"}],"upstream":"tcp://192.0.2.54","ecs":"192.0.2.0/24","rules":[{"text":"example rule"}],"client_info":{"name":"laptop"},"service_name":"svc"}]}`,
					`{"oldest":"","data":[{"time":"2026-12-21T09:00:00+00:00","question":{"name":"missing.example.invalid"},"status":"NXDOMAIN","client":"192.0.2.11","reason":"NotFilteredError"}]}`,
				}
				c.LastPageText = "NXDOMAIN"
				c.RequestsPerRead = 0
				c.Many = func(records int) string {
					parts := make([]string, 0, records)
					for index := 0; index < records; index++ {
						parts = append(parts, `{"time":"2026-12-21T10:00:00+00:00","question":{"name":"laptop.example.invalid"},"status":"NOERROR","client":"192.0.2.10","reason":"NotFilteredNotFound"}`)
					}
					return `{"oldest":"","data":[` + strings.Join(parts, ",") + `]}`
				}
				c.ManyLimit = 1
				c.ManyReason = ""
				c.Partial = `{"oldest":"","data":[{"time":"2026-12-21T10:00:00+00:00","question":{"name":"laptop.example.invalid"},"status":"NOERROR","client":"192.0.2.10","reason":"NotFilteredNotFound"},{"time":"not-a-time","status":"NOERROR","reason":"NotFilteredNotFound"}]}`
				c.PartialReason = ""
				c.Truncated = ""
				c.SourceTime = time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
				c.CollectionTimeReason = ""
				c.NoZoneReason = ""
				c.ErrorBody = nil
				c.ErrorBodyReason = "the query log returns a page object, not an error envelope"
				c.PaginationReason = ""
			},
		},
		Text:                  nil,
		NoTextReason:          "the adapter reports closed enum words and keyed identifiers only, never source text",
		WrongTypes:            `{"oldest":"","data":[{"time":"2026-12-21T10:00:00+00:00","cached":"yes"}]}`,
		NoSourceCacheReason:   "the query log and statistics hold personal data, so the adapter never stores a response body",
		LastPageText:          "NXDOMAIN",
		MayBeIncompleteReason: "a query-log read is always retention_limited because the bound page walk cannot prove full history",
		E2E:                   "TestStdioAdGuardHomeEvidence",
	})
}
