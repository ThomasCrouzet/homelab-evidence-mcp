package grafana

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"
)

// TestWindowCutKeepsTheNewestAnnotation states the cut of a window read. The
// annotation list comes newest first, so the bound keeps the newest events and
// drops the older history, including a state change that is not current.
func TestWindowCutKeepsTheNewestAnnotation(t *testing.T) {
	older := testStart.Add(10 * time.Minute)
	newer := testStart.Add(20 * time.Minute)
	newest := testStart.Add(30 * time.Minute)
	records := []string{
		record(map[string]any{"id": 1, "time": ms(newest), "tags": []string{"env:prod"}}),
		record(map[string]any{"id": 2, "time": ms(newer), "tags": []string{"env:prod"}, "newState": "Normal"}),
		record(map[string]any{"id": 3, "time": ms(older), "tags": []string{"env:prod"}, "newState": "Alerting"}),
	}
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit > len(records) {
			limit = len(records)
		}
		_, _ = w.Write([]byte(body(records[:limit]...)))
	})
	result, err := client.Window(context.Background(), "app", Binding{Tags: []string{"env:prod"}, Limit: 2}, testStart, testEnd, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 || !result.Truncated {
		t.Fatalf("items %d truncated %t", len(result.Items), result.Truncated)
	}
	kept := map[time.Time]bool{}
	for _, item := range result.Items {
		kept[item.ObservedAt] = true
	}
	if !kept[newest] || !kept[newer] {
		t.Fatalf("kept %v, want the two newest annotations", kept)
	}
	if kept[older] {
		t.Fatalf("kept the oldest annotation: %v", kept)
	}
}

// TestDefaultItemBoundIsTwoHundred states the default item bound. A read under
// the default bound keeps every annotation of the page.
func TestDefaultItemBoundIsTwoHundred(t *testing.T) {
	records := make([]string, 150)
	for index := range records {
		records[index] = record(map[string]any{
			"id": index + 1, "time": ms(testStart.Add(time.Duration(index+1) * time.Second)),
			"tags": []string{"env:prod"}, "text": "note",
		})
	}
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit > len(records) {
			limit = len(records)
		}
		_, _ = w.Write([]byte(body(records[:limit]...)))
	})
	client.MaxItems = 0
	result, err := client.Window(context.Background(), "app", Binding{Tags: []string{"env:prod"}}, testStart, testEnd, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 150 || result.Truncated {
		t.Fatalf("items %d truncated %t, want the 150 records under the default bound", len(result.Items), result.Truncated)
	}
}

// TestWindowItemCutKeepsTheNewestWhenServerOverReturns covers the item cut.
// A server that returns more records than the requested limit makes the cut
// run on the item list. The newest annotations must stay.
func TestWindowItemCutKeepsTheNewestWhenServerOverReturns(t *testing.T) {
	older := testStart.Add(10 * time.Minute)
	newer := testStart.Add(20 * time.Minute)
	newest := testStart.Add(30 * time.Minute)
	payload := body(
		record(map[string]any{"id": 1, "time": ms(newest), "tags": []string{"env:prod"}}),
		record(map[string]any{"id": 2, "time": ms(newer), "tags": []string{"env:prod"}}),
		record(map[string]any{"id": 3, "time": ms(older), "tags": []string{"env:prod"}}),
	)
	client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(payload))
	})
	result, err := client.Window(context.Background(), "app", Binding{Tags: []string{"env:prod"}, Limit: 2}, testStart, testEnd, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 || !result.Truncated {
		t.Fatalf("items %d truncated %t, want the bound of 2", len(result.Items), result.Truncated)
	}
	kept := map[time.Time]bool{}
	for _, item := range result.Items {
		kept[item.ObservedAt] = true
	}
	if !kept[newest] || !kept[newer] || kept[older] {
		t.Fatalf("kept %v, want the two newest annotations", kept)
	}
}
