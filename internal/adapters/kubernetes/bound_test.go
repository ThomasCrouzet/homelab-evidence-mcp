package kubernetes

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// TestSnapshotBoundKeepsAFailedPod detects a bound that drops a failed pod for
// a running pod that the API lists after it. Every pod of one response carries
// the same read time, so a cut by time alone takes the last record of the list.
func TestSnapshotBoundKeepsAFailedPod(t *testing.T) {
	failed := pod("media", "api-0", "Failed",
		`"state":{"terminated":{"exitCode":1,"reason":"Error"}}`)
	healthy := pod("media", "api-1", "Running", runningStatus)
	f := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(podList("", failed, healthy)))
	})
	res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Fatal("the bound cut no pod, so the case did not apply")
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d, want the bound of 1", len(res.Items))
	}
	if res.Items[0].Severity != evidence.SeverityError || res.Items[0].Attributes["state"] != "failed" {
		t.Fatalf("kept %+v, want the failed pod", res.Items[0])
	}
}

// TestWindowCutKeepsTheNewestEvent states the cut of a window read. An event
// carries its own time, so the bound keeps the newest event and drops the older
// one, even when the older one is a warning.
func TestWindowCutKeepsTheNewestEvent(t *testing.T) {
	older := event("api.older", "Warning", "BackOff", "2026-12-22T11:40:00Z",
		"", "", "2026-12-22T11:40:01Z", "back-off restarting the container")
	newer := event("api.newer", "Normal", "Started", "2026-12-22T11:50:00Z",
		"", "", "2026-12-22T11:50:01Z", "started container app")
	f := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(eventList("", older, newer)))
	})
	f.client.MaxItems = 1
	res, err := f.client.Window(context.Background(), "svc",
		Binding{Namespaces: []string{"media"}, EventRetention: 2 * time.Hour},
		readTime.Add(-time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Fatal("the bound cut no event, so the case did not apply")
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d, want the bound of 1", len(res.Items))
	}
	if got := res.Items[0].ObservedAt; !got.Equal(time.Date(2026, 12, 22, 11, 50, 0, 0, time.UTC)) {
		t.Fatalf("kept the event of %s, want the newest event", got)
	}
}

// TestSnapshotPageLimitClampsToTheMaximum detects a page limit above the
// maximum that reaches the API server.
func TestSnapshotPageLimitClampsToTheMaximum(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(podList("", pod("media", "api-0", "Running", runningStatus))))
	})
	if _, err := f.client.Snapshot(context.Background(), "svc",
		Binding{Namespaces: []string{"media"}, PageLimit: maxPageLimit + 1}, 10); err != nil {
		t.Fatal(err)
	}
	requests := f.requests()
	if len(requests) != 1 || !strings.Contains(requests[0], "limit=500") {
		t.Fatalf("requests %v, want the clamped page limit of 500", requests)
	}
}
