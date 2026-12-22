package kubernetes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

func replayFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "upstream", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func replayClient(t *testing.T, pods, events []byte) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/namespaces/media/pods":
			_, _ = w.Write(pods)
		case "/api/v1/namespaces/media/events":
			_, _ = w.Write(events)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	httpClient := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second})
	if err := httpClient.RegisterDestination("cluster", server.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &Client{HTTP: httpClient, DestName: "cluster", Redact: engine}
}

func TestReplayKubernetesV1_36(t *testing.T) {
	pods := replayFixture(t, "kubernetes/pods-v1.36.8.json")
	events := replayFixture(t, "kubernetes/events-v1.36.8.json")
	client := replayClient(t, pods, events)
	readTime := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	client.Now = func() time.Time { return readTime }

	snapshot, err := client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}, RestartWarning: 2}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Partial || snapshot.Truncated || len(snapshot.Items) != 5 {
		t.Fatalf("snapshot items=%d partial=%t truncated=%t", len(snapshot.Items), snapshot.Partial, snapshot.Truncated)
	}
	states := map[string]int{}
	for _, item := range snapshot.Items {
		states[item.Attributes["state"].(string)]++
		if item.SourceID == "" || item.SourceID == "media-worker-1" {
			t.Fatalf("pod source id is empty or raw: %q", item.SourceID)
		}
	}
	for _, state := range []string{"running", "pending", "failed"} {
		if states[state] == 0 {
			t.Fatalf("snapshot lacks state %q: %v", state, states)
		}
	}
	for _, item := range snapshot.Items {
		if item.Attributes["state"] == "running" && item.Attributes["restarting"] == true {
			if item.Severity != evidence.SeverityWarning {
				t.Fatalf("restarting pod severity=%s", item.Severity)
			}
		}
		if item.Attributes["state"] == "running" && item.Attributes["terminating"] == true && item.Summary == "" {
			t.Fatalf("terminating pod has no summary")
		}
	}

	start := time.Date(2026, 12, 22, 11, 40, 0, 0, time.UTC)
	end := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	window, err := client.Window(context.Background(), "svc", Binding{
		Namespaces: []string{"media"}, IncludeMessage: true, EventRetention: 4 * time.Hour,
	}, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if window.Partial || window.Truncated || window.RetentionLimited || len(window.Items) != 4 {
		t.Fatalf("window items=%d partial=%t truncated=%t retention_limited=%t", len(window.Items), window.Partial, window.Truncated, window.RetentionLimited)
	}
	var backOff, deleted bool
	for _, item := range window.Items {
		if item.Kind != evidence.KindEvent {
			t.Fatalf("window item kind=%s", item.Kind)
		}
		if item.Attributes["reason"] == "BackOff" {
			backOff = true
			if item.Attributes["count"] != 4 {
				t.Fatalf("series count=%v, want 4", item.Attributes["count"])
			}
			if item.Attributes["observed_at_field"] != "series.lastObservedTime" || item.Attributes["stored_at"] != "2026-12-22T11:57:01Z" {
				t.Fatalf("event time fields=%v", item.Attributes)
			}
		}
		if item.Summary == "kubernetes event normal reason=Killing count=1" && item.Attributes["involved_object_kind"] == "pod" {
			if item.Attributes["message"] == "Stopping container worker" {
				deleted = true
			}
		}
	}
	if !backOff || !deleted {
		t.Fatalf("window lacks the BackOff or deleted-pod event: backOff=%t deleted=%t", backOff, deleted)
	}
}
