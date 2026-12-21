package mcpserver

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestServiceStatusSnapshotOrder detects a response order that follows the
// goroutine that read its snapshot source first.
func TestServiceStatusSnapshotOrder(t *testing.T) {
	for attempt := 0; attempt < 20; attempt++ {
		// A new application has an empty source cache, so it reads again.
		app := newTestApp(t, false)
		result, _, err := app.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "media"})
		if err != nil || result.IsError {
			t.Fatalf("service_status: %v %+v", err, result)
		}
		var body timelineStatus
		if err := json.Unmarshal([]byte(result.Content[0].(*mcp.TextContent).Text), &body); err != nil {
			t.Fatal(err)
		}
		var order []string
		for _, item := range body.Items {
			if item.ObservedAtQuality == "collection_derived" {
				order = append(order, item.Source)
			}
		}
		if len(order) != 2 || order[0] != "docker" || order[1] != "healthchecks" {
			t.Fatalf("attempt %d: snapshot order=%v, want docker, healthchecks", attempt, order)
		}
		if body.OrderConfidence != "approximate" {
			t.Fatalf("attempt %d: order_confidence=%q", attempt, body.OrderConfidence)
		}
	}
}
