package grafana

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// TestReplayDocumentedFixtures replays the committed Grafana fixtures through
// the window read. The versioned fixture annotations-v13.4.0.json is the
// offline proof of the live record VR-0013 and covers the deploys and the
// alert annotations. The synthetic fixtures cover the empty result and the
// malformed payload of issue #251; their names carry no version, because they
// hold no capture of one release.
func TestReplayDocumentedFixtures(t *testing.T) {
	read := func(name string) []byte {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("..", "upstream", "testdata", "grafana", name))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	// The fixture times span 08:10 to 10:20 on 2026-12-20. The window starts
	// inside the region annotation, so its time is before the window and its
	// timeEnd is inside it.
	start := time.Date(2026, 12, 20, 8, 30, 0, 0, time.UTC)
	end := time.Date(2026, 12, 20, 11, 0, 0, 0, time.UTC)
	window := func(body []byte) (Result, error) {
		t.Helper()
		client := testClient(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(body)
		})
		return client.Window(context.Background(), "app", baseBinding(), start, end, 100)
	}

	result, err := window(read("annotations-v13.4.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 4 || result.Discarded != 0 || result.Truncated {
		t.Fatalf("items %d result %+v", len(result.Items), result)
	}
	alerts, plain := 0, 0
	for _, item := range result.Items {
		if item.Kind != evidence.KindEvent {
			t.Fatalf("kind %q", item.Kind)
		}
		switch item.Attributes["annotation_type"] {
		case "alert_state_change":
			alerts++
			if item.Attributes["history_only"] != true {
				t.Fatalf("alert item without history_only: %+v", item.Attributes)
			}
		case "annotation":
			plain++
		default:
			t.Fatalf("annotation_type %+v", item.Attributes)
		}
		tags, ok := item.Attributes["tags"].([]string)
		if !ok || len(tags) != 1 || tags[0] != "env:prod" {
			t.Fatalf("tags %+v", item.Attributes["tags"])
		}
		for _, dropped := range []string{"login", "email", "avatarUrl", "userUID", "userId", "data", "dashboardUID", "panelId"} {
			if _, present := item.Attributes[dropped]; present {
				t.Fatalf("identity field %s entered the evidence: %+v", dropped, item.Attributes)
			}
		}
		raw, _ := json.Marshal(item)
		if strings.Contains(string(raw), "ops-bot") || strings.Contains(string(raw), "example.invalid") {
			t.Fatalf("identity text entered the evidence: %s", raw)
		}
	}
	if alerts != 2 || plain != 2 {
		t.Fatalf("alerts %d plain %d", alerts, plain)
	}

	empty, err := window(read("annotations-empty.json"))
	if err != nil || len(empty.Items) != 0 || empty.Discarded != 0 || empty.Truncated {
		t.Fatalf("empty result %+v err %v", empty, err)
	}

	if _, err := window(read("annotations-malformed.json")); err == nil {
		t.Fatal("an object instead of an array must fail")
	}
}
