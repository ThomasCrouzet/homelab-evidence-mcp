package opensearch

import (
	"context"
	"strings"
	"testing"
	"time"
)

const searchLogsHits = `{"took":4,"timed_out":false,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},"hits":{"total":{"value":3,"relation":"eq"},"hits":[
{"_index":"app-logs","_id":"doc-1","_source":{"@timestamp":"2026-12-22T11:58:00.000Z","message":"alpha request ok","level":"info"}},
{"_index":"app-logs","_id":"doc-2","_source":{"@timestamp":"2026-12-22T11:59:00.000Z","message":"beta request failed","level":"error"}},
{"_index":"app-logs","_id":"doc-3","_source":{"@timestamp":"2026-12-22T12:00:00.000Z","message":"gamma request ok","level":"info"}}]}}`

func searchLogsBinding() Binding {
	return Binding{
		Indices:      []string{"app-logs"},
		Query:        "level:ERROR",
		TimeField:    "@timestamp",
		MessageField: "message",
		Fields:       []string{"@timestamp", "message", "level"},
		Size:         100,
	}
}

func searchLogsOptions(binding Binding) Options {
	return Options{
		ServiceID: "logs",
		Binding:   binding,
		Start:     time.Date(2026, 12, 22, 11, 0, 0, 0, time.UTC),
		End:       time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC),
		Limit:     100,
	}
}

// TestWindowLocalFilter covers the local text and regex filter of search_logs.
func TestWindowLocalFilter(t *testing.T) {
	server := &testServer{bodies: map[string]string{"/app-logs/_search": searchLogsHits}}
	client := newTestClient(t, server)

	read := func(t *testing.T, options Options) Result {
		t.Helper()
		result, err := client.Window(context.Background(), options)
		if err != nil {
			t.Fatalf("window: %v", err)
		}
		return result
	}

	t.Run("text keeps the matching records only", func(t *testing.T) {
		options := searchLogsOptions(searchLogsBinding())
		options.Text = "request ok"
		result := read(t, options)
		if len(result.Items) != 2 {
			t.Fatalf("items %d", len(result.Items))
		}
		for _, item := range result.Items {
			if !strings.Contains(item.Summary, "request ok") {
				t.Fatalf("item %+v", item)
			}
		}
		if result.FilterBounded {
			t.Fatal("the whole page held every hit")
		}
	})

	t.Run("the filter reads the message before the line cut", func(t *testing.T) {
		options := searchLogsOptions(searchLogsBinding())
		options.Text = "tail-marker"
		long := strings.Repeat("x", 900) + "tail-marker"
		server := &testServer{bodies: map[string]string{"/app-logs/_search": strings.Replace(searchLogsHits, "alpha request ok", long, 1)}}
		client := newTestClient(t, server)
		result, err := client.Window(context.Background(), options)
		if err != nil {
			t.Fatalf("window: %v", err)
		}
		if len(result.Items) != 1 {
			t.Fatalf("the filter did not read the full message: %d items", len(result.Items))
		}
		if line, _ := result.Items[0].Attributes["line"].(string); len(line) >= len(long) {
			t.Fatalf("the line is not cut: %d bytes", len(line))
		}
	})

	t.Run("a bounded page with a filter is incomplete", func(t *testing.T) {
		options := searchLogsOptions(searchLogsBinding())
		options.Limit = 1
		options.Text = "request"
		result := read(t, options)
		if !result.FilterBounded {
			t.Fatal("the search holds more hits than the page")
		}
	})

	t.Run("regex filters and refuses a bad expression", func(t *testing.T) {
		options := searchLogsOptions(searchLogsBinding())
		options.Regex = "^beta"
		result := read(t, options)
		if len(result.Items) != 1 || !strings.Contains(result.Items[0].Summary, "beta") {
			t.Fatalf("regex items %+v", result.Items)
		}
		for expression, wanted := range map[string]string{
			"beta (":                 "invalid search regex",
			"a\nb":                   "search regex must be single-line",
			strings.Repeat("a", 201): "search regex too long",
		} {
			options := searchLogsOptions(searchLogsBinding())
			options.Regex = expression
			if _, err := client.Window(context.Background(), options); err == nil || !strings.Contains(err.Error(), wanted) {
				t.Fatalf("regex %q gave %v", expression, err)
			}
		}
		options = searchLogsOptions(searchLogsBinding())
		options.Text = "a\nb"
		if _, err := client.Window(context.Background(), options); err == nil || !strings.Contains(err.Error(), "single-line") {
			t.Fatalf("multiline text gave %v", err)
		}
	})
}
