package mcpserver

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

func init() {
	anchor := time.Date(2026, 12, 4, 8, 15, 0, 504504400, time.UTC)
	// record builds one MessageExternal record. The message argument is the
	// already escaped content of a JSON string.
	record := func(id int, title, messageJSON string, priority int, at time.Time) string {
		titleJSON, _ := json.Marshal(title)
		return fmt.Sprintf(`{"id":%d,"appid":7,"title":%s,"message":"%s","priority":%d,"date":%q}`,
			id, titleJSON, messageJSON, priority, at.Format(time.RFC3339Nano))
	}
	page := func(since int, records ...string) string {
		return fmt.Sprintf(`{"paging":{"size":%d,"limit":200,"since":%d},"messages":[%s]}`,
			len(records), since, strings.Join(records, ","))
	}
	registerConformanceCase(conformanceCase{
		Kind: evidence.SourceKind("gotify"),
		Binding: func(source string) config.Binding {
			return config.GotifyRef{Source: source, ApplicationID: 7, IncludeTitle: true, IncludeMessage: true}
		},
		Path: "/application/7/message",
		Pages: []string{
			conformanceFixture("gotify/messages-page-1-v3.2.0.json"),
			conformanceFixture("gotify/messages-page-2-v3.2.0.json"),
		},
		LastPageText: "older-page-marker",
		Text: func(value string) string {
			return page(0, record(1, "Note", value, 4, anchor))
		},
		WrongTypes: page(0, `{"id":"two","appid":7,"title":"t","message":"m","priority":4,"date":"2026-12-04T08:15:00Z"}`),
		Partial: page(0,
			record(5, "Valid", "kept", 4, anchor),
			`{"id":"six","appid":7,"title":"t","message":"m","priority":4,"date":"2026-12-04T08:15:00Z"}`),
		Many: func(records int) string {
			list := make([]string, 0, records)
			for index := range records {
				list = append(list, record(index+1, "Bulk", "message", 4, anchor))
			}
			return page(0, list...)
		},
		ManyLimit: 200,
		ErrorBody: func(message string) string {
			encoded, _ := json.Marshal(message)
			return `{"error":` + string(encoded) + `,"errorCode":400,"errorDescription":""}`
		},
		SourceTime:            anchor,
		MayBeIncompleteReason: "the binding states no retention, so the bounded message history cannot prove full coverage",
		NoSourceCacheReason:   "each response body holds notification text, so the adapter stores no response body",
		E2E:                   "TestStdioGotifyEvidence",
	})
}
