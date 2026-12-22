package mcpserver

import (
	"fmt"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/metrics"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

// The case names one exporter scrape. A scrape carries no event time, so the
// adapter states the read time and the case gives no source time.
func init() {
	scrape := func(records int) string {
		body := "# TYPE node_load1 gauge\n"
		for index := range records {
			body += fmt.Sprintf("node_load1{cpu=\"%d\"} 1\n", index)
		}
		return body
	}
	registerConformanceCase(conformanceCase{
		Kind: metrics.Kind,
		Binding: func(source string) config.Binding {
			return config.MetricsRef{
				Source: source,
				Families: []string{
					"node_cpu_seconds_total",
					"node_load1",
					"http_request_duration_seconds",
					"app_build_info",
					"rpc_duration_seconds",
				},
				Labels: []string{"cpu", "mode", "le", "build", "quantile"},
			}
		},
		Path:      "/metrics",
		PlainText: true,
		Fixture:   conformanceFixture("metrics/prometheus-text-v0.0.4-synthetic.txt"),
		// A snapshot read gets no window, so the record bound of the read
		// cannot apply. The snapshot holds one sample.
		Reads: map[conformanceRead]func(*conformanceCase){
			readSnapshot: func(c *conformanceCase) {
				c.Fixture = "# TYPE node_load1 gauge\nnode_load1 1.42\n"
				c.Many = nil
				c.ManyReason = "a snapshot read holds one sample"
			},
		},
		// Text puts a value into a label, which is the only text of an
		// exposition line.
		Text: func(value string) string {
			return "# TYPE app_build_info gauge\napp_build_info{build=\"" + value + "\"} 1\n"
		},
		// WrongTypes holds a value that the text format does not permit.
		WrongTypes: "# TYPE node_load1 gauge\nnode_load1 not-a-number\n",
		// Partial holds one invalid line after one valid line.
		Partial: "# TYPE node_load1 gauge\nnode_load1 1.42\nnode_load1 broken\n",
		Many:    scrape,
		// The record bound keeps two samples of the three of the read.
		ManyLimit: 2,
		ErrorBody: func(message string) string { return "<html><body>" + message + "</body></html>" },
		// An exposition holds no event time.
		CollectionTimeReason: "a scrape carries no event time, so the observed time is the read time",
		PaginationReason:     "one scrape gives the whole exposition",
		E2E:                  "TestStdioMetricsScrape",
	})
}
