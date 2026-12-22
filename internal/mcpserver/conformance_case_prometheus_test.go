package mcpserver

import (
	"fmt"
	"strings"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/prometheus"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

func init() {
	// The fixtures start at 2026-11-19T12:00:00Z.
	const t0 = 1795089600
	sourceTime := time.Unix(t0, 0).UTC()

	instant := func(records ...string) string {
		return `{"status":"success","data":{"resultType":"vector","result":[` + strings.Join(records, ",") + `]}}`
	}
	rangeBody := func(records ...string) string {
		return `{"status":"success","data":{"resultType":"matrix","result":[` + strings.Join(records, ",") + `]}}`
	}
	series := func(job string, at int64, value string) string {
		return fmt.Sprintf(`{"metric":{"__name__":"up","job":%q,"instance":"fixture"},"value":[%d,%q]}`, job, at, value)
	}
	matrixSeries := func(job string, points ...string) string {
		return fmt.Sprintf(`{"metric":{"__name__":"up","job":%q,"instance":"fixture"},"values":[%s]}`, job, strings.Join(points, ","))
	}
	point := func(at int64, value string) string {
		return fmt.Sprintf(`[%d,%q]`, at, value)
	}
	errorBody := func(message string) string {
		return `{"status":"error","errorType":"bad_data","error":"` + message + `"}`
	}

	registerConformanceCase(conformanceCase{
		Kind:    prometheus.Kind,
		Binding: binding,
		Path:    "/api/v1/query",
		Routes: map[string]string{
			"/api/v1/rules":  conformanceFixture("prometheus/rules-v3.17.0.json"),
			"/api/v1/alerts": conformanceFixture("prometheus/alerts-v3.17.0.json"),
		},
		Fixture:         conformanceFixture("prometheus/query-vector-v3.17.0.json"),
		RequestsPerRead: 3,
		Text: func(value string) string {
			return instant(`{"metric":{"__name__":"up","job":"` + value + `","instance":"fixture"},"value":[` +
				fmt.Sprint(t0) + `,"1"]}`)
		},
		WrongTypes: instant(
			series("api", t0, "1"),
			`{"metric":{"__name__":42},"value":[`+fmt.Sprint(t0)+`,"1"]}`,
		),
		Partial: instant(
			series("api", t0, "1"),
			`{"metric":{"__name__":"up","job":"api"},"value":[`+fmt.Sprint(t0)+`]}`,
		),
		ErrorBody:       errorBody,
		ErrorBodyReason: "",
		Many: func(records int) string {
			entries := make([]string, 0, records)
			for index := 0; index < records; index++ {
				entries = append(entries, series(fmt.Sprintf("job-%d", index), t0, "1"))
			}
			return instant(entries...)
		},
		ManyLimit:        3,
		ManyReason:       "",
		SourceTime:       sourceTime,
		PaginationReason: "each route returns its complete result in one response",
		E2E:              "TestStdioPrometheusSnapshot",
		Reads: map[conformanceRead]func(*conformanceCase){
			readWindow: func(c *conformanceCase) {
				c.Path = "/api/v1/query_range"
				c.Routes = nil
				c.Fixture = conformanceFixture("prometheus/query-range-matrix-v3.17.0.json")
				c.RequestsPerRead = 1
				c.Text = func(value string) string {
					return rangeBody(matrixSeries(value, point(t0, "1")))
				}
				c.WrongTypes = rangeBody(
					matrixSeries("api", point(t0, "1")),
					`{"metric":{"__name__":42},"values":[`+point(t0, "1")+`]}`,
				)
				c.Partial = rangeBody(
					matrixSeries("api", point(t0, "1")),
					`{"metric":{"__name__":"up","job":"api"},"values":[`+fmt.Sprint(t0)+`]}`,
				)
				c.Many = func(records int) string {
					entries := make([]string, 0, records)
					for index := 0; index < records; index++ {
						entries = append(entries, matrixSeries(fmt.Sprintf("job-%d", index), point(t0, "1")))
					}
					return rangeBody(entries...)
				}
				c.ManyLimit = 3
			},
		},
	})
}

// binding gives the fixed Prometheus binding of the conformance case.
func binding(source string) config.Binding {
	threshold := 1.0
	return config.PrometheusRef{
		Source: source,
		Queries: []config.PrometheusQuery{{
			Name:         "api_up",
			Expression:   `up{job="api"}`,
			WarningBelow: &threshold,
		}},
		Metrics:     []string{"up"},
		Labels:      []string{"job", "instance"},
		Rules:       []string{"ApiDown"},
		Step:        time.Minute,
		SeriesLimit: 3,
		SampleLimit: 3,
		// The fixture has a fixed date, so its window must stay retained.
		Retention: 100 * 365 * 24 * time.Hour,
	}
}

// The case registers itself; the descriptor must know the same kind.
var _ = evidence.SourceKind(prometheus.Kind)
