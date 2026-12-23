package opensearch

import (
	"context"
	"testing"
	"time"
)

// TestWindowCutKeepsTheNewestRecord states the cut of a window read. A log
// record carries its own time, so the bound keeps the newest record even when
// the older one is an error.
func TestWindowCutKeepsTheNewestRecord(t *testing.T) {
	older := time.Date(2026, 12, 21, 10, 1, 0, 0, time.UTC).Format("2006-01-02T15:04:05.000Z")
	newer := time.Date(2026, 12, 21, 10, 3, 0, 0, time.UTC).Format("2006-01-02T15:04:05.000Z")
	server := &testServer{bodies: map[string]string{
		"/app-logs/_search": `{"timed_out":false,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},` +
			`"hits":{"total":{"value":2,"relation":"eq"},"hits":[` +
			`{"_source":{"@timestamp":"` + newer + `","message":"started","level":"info"}},` +
			`{"_source":{"@timestamp":"` + older + `","message":"failed","level":"error"}}]}}`,
	}}
	start := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	binding := Binding{Indices: []string{"app-logs"}, Query: "a", TimeField: "@timestamp", MessageField: "message",
		Fields: []string{"@timestamp", "message", "level"}, Size: 10, Timeout: time.Second, TerminateAfter: 500}
	result, err := newTestClient(t, server).Window(context.Background(), Options{
		ServiceID: "logs", Binding: binding, Start: start, End: end, Limit: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Truncated {
		t.Fatal("the item bound cut no record, so the case did not apply")
	}
	if len(result.Items) != 1 {
		t.Fatalf("items = %d, want the bound of 1", len(result.Items))
	}
	if got := result.Items[0].Summary; got != "started" {
		t.Fatalf("kept %q, want the newest record", got)
	}
}
