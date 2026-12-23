package mcpserver

import (
	"context"
	"testing"
)

// TestSearchLogsSingleSourceItemCountMatchesRetainedLines proves that the only
// source of a trimmed search_logs response counts the lines that the response
// emits, and not the lines that the read found.
func TestSearchLogsSingleSourceItemCountMatchesRetainedLines(t *testing.T) {
	app := budgetApp(t, lokiBulkServer(t).URL)
	_, out, err := app.toolSearchLogs(context.Background(), nil, searchLogsIn{ServiceID: "logs", Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	body, ok := out.(SearchLogsOut)
	if !ok {
		t.Fatalf("output type %T", out)
	}
	if !body.ByteBudgetTruncated {
		t.Fatalf("the fixture must trim: size=%d budget=%d", body.ByteSize, body.ByteBudget)
	}
	if len(body.Sources) != 0 {
		t.Fatalf("sources=%d, want one source field only", len(body.Sources))
	}
	if body.Source.ItemCount != len(body.Items) {
		t.Fatalf("item_count=%d, want %d emitted items", body.Source.ItemCount, len(body.Items))
	}
}
