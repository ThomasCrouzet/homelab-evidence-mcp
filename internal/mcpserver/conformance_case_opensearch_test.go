package mcpserver

import (
	"fmt"
	"strings"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

func init() {
	root := `{"name":"node-1.example.internal","cluster_name":"example-cluster","version":{"distribution":"opensearch","number":"3.10.1"}}`
	const healthGreen = `{"cluster_name":"example-cluster","status":"green","timed_out":false,"number_of_nodes":1,"number_of_data_nodes":1,"discovered_master":true,"discovered_cluster_manager":true,"active_primary_shards":2,"active_shards":4,"relocating_shards":0,"initializing_shards":0,"unassigned_shards":0,"delayed_unassigned_shards":0,"number_of_pending_tasks":0,"number_of_in_flight_fetch":0,"task_max_waiting_in_queue_millis":0,"active_shards_percent_as_number":100.0}`
	const searchHits = `{"took":4,"timed_out":false,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},"hits":{"total":{"value":2,"relation":"eq"},"max_score":1.0,"hits":[{"_index":"app-logs","_id":"doc-1","_score":1.0,"_source":{"@timestamp":"2026-12-21T10:05:00.000Z","message":"request ok","level":"info","service":"api"}},{"_index":"app-logs","_id":"doc-2","_score":0.5,"_source":{"@timestamp":"2026-12-21T10:04:00.000Z","message":"slow request warning","level":"warning","service":"api"}}]}}`
	sourceTime := time.Date(2026, 12, 21, 10, 5, 0, 0, time.UTC)
	searchBody := func(value string) string {
		return `{"took":4,"timed_out":false,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},"hits":{"total":{"value":2,"relation":"eq"},"hits":[{"_index":"app-logs","_id":"doc-1","_source":{"@timestamp":"2026-12-21T10:05:00.000Z","message":"` + value + `","level":"info","service":"api"}},{"_index":"app-logs","_id":"doc-2","_source":{"@timestamp":"2026-12-21T10:04:00.000Z","message":"slow request warning","level":"warning","service":"api"}}]}}`
	}
	searchCase := func(c *conformanceCase) {
		c.Path = "/app-logs/_search"
		c.Routes = map[string]string{"/": root}
		c.Fixture = searchHits
		c.Text = searchBody
		c.NoTextReason = ""
		c.RequestsPerRead = 2
		c.Many = func(records int) string {
			parts := make([]string, 0, records)
			for index := 0; index < records; index++ {
				at := sourceTime.Add(-time.Duration(index) * time.Minute).Format("2006-01-02T15:04:05.000Z")
				parts = append(parts, fmt.Sprintf(`{"_index":"app-logs","_id":"doc-%d","_source":{"@timestamp":"%s","message":"line","level":"info","service":"api"}}`, index, at))
			}
			return fmt.Sprintf(`{"took":4,"timed_out":false,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},"hits":{"total":{"value":%d,"relation":"eq"},"hits":[%s]}}`, records, strings.Join(parts, ","))
		}
		c.ManyLimit = 2
		c.ManyReason = ""
		c.WrongTypes = `{"timed_out":false,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},"hits":{"total":{"value":"two","relation":"eq"},"hits":[]}}`
		c.Partial = `{"timed_out":false,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},"hits":{"total":{"value":2,"relation":"eq"},"hits":[{"_source":{"@timestamp":"2026-12-21T10:05:00.000Z","message":"request ok","level":"info"}},{"_source":{"@timestamp":"2026-12-21T10:06:00","message":"no zone","level":"info"}}]}}`
		c.PartialReason = ""
		c.Truncated = ""
		c.SourceTime = sourceTime
		c.CollectionTimeReason = ""
		c.NoZoneReason = ""
		c.ErrorBody = nil
		c.ErrorBodyReason = "OpenSearch reports errors with an HTTP status, not an error object with HTTP 200"
		c.PaginationReason = "the adapter sends one bounded search request and does not page"
		c.MayBeIncompleteReason = ""
	}
	registerConformanceCase(conformanceCase{
		Kind: evidence.SourceKind("opensearch"),
		Binding: func(source string) config.Binding {
			return config.OpensearchRef{
				Source:         source,
				Indices:        []string{"app-logs"},
				Query:          "level:ERROR AND service:api",
				TimeField:      "@timestamp",
				MessageField:   "message",
				Fields:         []string{"@timestamp", "message", "level", "service"},
				Size:           2,
				Timeout:        time.Second,
				TerminateAfter: 500,
				MaxWindow:      24 * time.Hour,
			}
		},
		Reads: map[conformanceRead]func(*conformanceCase){
			readSnapshot: func(c *conformanceCase) {
				c.Path = "/_cluster/health"
				c.Routes = map[string]string{"/": root}
				c.Fixture = healthGreen
				c.Text = nil
				c.NoTextReason = "the health read reports closed status words and counts only"
				c.RequestsPerRead = 2
				c.Many = nil
				c.ManyLimit = 0
				c.ManyReason = "cluster health is one resource_state item; the search read tests the record bound"
				c.WrongTypes = `{"status":42,"timed_out":false,"number_of_nodes":1}`
				c.Partial = `{"status":"green","timed_out":true,"number_of_nodes":1,"number_of_data_nodes":1,"active_primary_shards":1,"active_shards":2,"relocating_shards":0,"initializing_shards":0,"unassigned_shards":0,"delayed_unassigned_shards":0,"active_shards_percent_as_number":100.0}`
				c.PartialReason = ""
				c.Truncated = ""
				c.SourceTime = time.Time{}
				c.CollectionTimeReason = "cluster health has no event time; observed_at is the collection time"
				c.NoZoneReason = "the health snapshot has no event time"
				c.ErrorBody = nil
				c.ErrorBodyReason = "OpenSearch reports errors with an HTTP status, not an error object with HTTP 200"
				c.PaginationReason = "the health read sends one root request and one health request and does not page"
				c.MayBeIncompleteReason = ""
			},
			readWindow: searchCase,
			readLogs: func(c *conformanceCase) {
				// search_logs sends the same fixed search and keeps the
				// log_line items only.
				searchCase(c)
			},
		},
		NoSourceCacheReason: "health bodies hold cluster state and search bodies hold log data, so the adapter stores no response body",
		E2E:                 "TestStdioOpensearchEvidence",
	})
}
