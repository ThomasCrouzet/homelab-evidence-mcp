package mcpserver

import (
	"fmt"
	"strings"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

func init() {
	message := func(id int, at, text string) string {
		return fmt.Sprintf(`{"id":"msg%d","time":%s,"event":"message","topic":"alerts","message":"%s","priority":3}`+"\n", id, at, text)
	}
	registerConformanceCase(conformanceCase{
		Kind:       evidence.SourceNtfy,
		Binding:    func(source string) config.Binding { return config.NtfyRef{Source: source, Topic: "alerts"} },
		Path:       "/alerts/json",
		Fixture:    conformanceFixture("ntfy/replay-v2.37.2.ndjson"),
		Text:       func(value string) string { return message(1, "1792490400", value) },
		WrongTypes: message(1, `"not-a-time"`, "wrong type"),
		Partial:    message(1, "1792490400", "valid") + message(2, `"not-a-time"`, "invalid"),
		ManyLimit:  2,
		Many: func(records int) string {
			var body strings.Builder
			for index := range records {
				body.WriteString(message(index, fmt.Sprint(1792490400+index), "text"))
			}
			return body.String()
		},
		ErrorBodyReason:       "ntfy reports an error with the HTTP status",
		SourceTime:            time.Date(2026, 10, 20, 10, 0, 0, 0, time.UTC),
		MayBeIncompleteReason: "the replay endpoint is a bounded cache",
		PaginationReason:      "one poll gives every stored message",
		E2E:                   "TestStdioNtfyRecordValidityAndCoverage",
	})
}
