package mcpserver

import (
	"encoding/json"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/grafana"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

const grafanaFixtureTime = int64(1797762000000) // 2026-12-20T10:20:00Z

func grafanaTextRecord(value string) string {
	raw, _ := json.Marshal(map[string]any{
		"id":      9001,
		"time":    grafanaFixtureTime,
		"timeEnd": grafanaFixtureTime,
		"tags":    []string{"env:prod"},
		"text":    value,
	})
	return "[" + string(raw) + "]"
}

func grafanaRecords(records int) string {
	out := make([]string, 0, records)
	for index := 0; index < records; index++ {
		at := grafanaFixtureTime - int64(records-index)*60000
		raw, _ := json.Marshal(map[string]any{
			"id":      5000 + index,
			"time":    at,
			"timeEnd": at,
			"tags":    []string{"env:prod"},
			"text":    "note",
		})
		out = append(out, string(raw))
	}
	return "[" + joinJSON(out) + "]"
}

func joinJSON(parts []string) string {
	out := ""
	for index, part := range parts {
		if index > 0 {
			out += ","
		}
		out += part
	}
	return out
}

func init() {
	registerConformanceCase(conformanceCase{
		Kind: grafana.Kind,
		Binding: func(source string) config.Binding {
			return config.GrafanaRef{
				Source:      source,
				Tags:        []string{"env:prod"},
				IncludeText: true,
				Limit:       100,
			}
		},
		Path:            grafana.AnnotationsPath,
		Routes:          nil,
		Fixture:         conformanceFixture("grafana/annotations-v13.4.0.json"),
		RequestsPerRead: 1,
		Text:            grafanaTextRecord,
		SourceTime:      time.Date(2026, 12, 20, 10, 20, 0, 0, time.UTC),
		WrongTypes:      `[{"id":1,"time":"not-a-number","tags":["env:prod"]}]`,
		Partial:         `[{"id":1,"time":1797762000000,"timeEnd":1797762000000,"tags":["env:prod"]},{"id":2,"time":"bad","tags":["env:prod"]}]`,
		Many:            grafanaRecords,
		ManyLimit:       5,
		ErrorBody: func(message string) string {
			raw, _ := json.Marshal(map[string]string{"message": message})
			return string(raw)
		},
		NoSourceCacheReason: "each annotations response holds user fields and free text, so the adapter stores no response in the source cache",
		PaginationReason:    "Grafana GET /api/annotations returns one limited page; the adapter sends one request with an explicit limit and reports a full page as truncated",
		E2E:                 "TestStdioGrafanaEvidence",
	})
}

var _ = evidence.KindEvent
