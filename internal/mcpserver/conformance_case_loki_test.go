package mcpserver

import (
	"fmt"
	"strings"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

func init() {
	streams := func(values string) string {
		return `{"status":"success","data":{"resultType":"streams","result":[{"stream":{"job":"example"},"values":[` + values + `]}]}}`
	}
	registerConformanceCase(conformanceCase{
		Kind: evidence.SourceLoki,
		Binding: func(source string) config.Binding {
			return config.LokiRef{Source: source, Selector: `{job="example"}`, Retention: 8760 * time.Hour}
		},
		Path:       "/loki/api/v1/query_range",
		Fixture:    conformanceFixture("loki/query-range-v3.7.9.json"),
		Text:       func(value string) string { return streams(`["1792490700000000000","` + value + `"]`) },
		WrongTypes: `{"status":"success","data":{"resultType":"streams","result":"nope"}}`,
		Partial:    streams(`["2026-10-20T10:05:00Z","invalid timestamp"],["1792490400000000000","level=info request served"]`),
		ManyLimit:  2,
		Many: func(records int) string {
			var values []string
			for index := range records {
				values = append(values, fmt.Sprintf(`["179249040000000000%d","level=info line %d"]`, index, index))
			}
			return streams(strings.Join(values, ","))
		},
		ErrorBody: func(message string) string {
			return `{"status":"error","errorType":"bad_data","error":"` + message + `"}`
		},
		SourceTime:       time.Date(2026, 10, 20, 10, 5, 0, 0, time.UTC),
		PaginationReason: "query_range has no cursor; the read reports a truncation at the line limit",
		E2E:              "TestStdioLokiStableOrdering",
	})
}
