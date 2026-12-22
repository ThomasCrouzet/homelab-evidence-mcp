package prometheus

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// fixtureFile reads one recorded Prometheus response.
func fixtureFile(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "upstream", "testdata", "prometheus", name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return string(raw)
}

func TestSnapshotScalarFixture(t *testing.T) {
	client := snapshotClient(t, fixtureFile(t, "query-scalar-v3.17.0.json"), emptyRules(), emptyAlerts())
	res, err := client.Snapshot(context.Background(), testServiceID, testRef())
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Attributes["value"] != "42.5" {
		t.Fatalf("scalar fixture gave %+v", res.Items)
	}
	if got := res.Items[0].ObservedAt.Unix(); got != 1795089600 {
		t.Fatalf("scalar sample time %d", got)
	}
}

func TestSnapshotEmptyFixture(t *testing.T) {
	client := snapshotClient(t, fixtureFile(t, "query-empty-v3.17.0.json"), emptyRules(), emptyAlerts())
	res, err := client.Snapshot(context.Background(), testServiceID, testRef())
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(res.Items) != 0 || res.Discarded != 0 || res.Truncated || res.Partial {
		t.Fatalf("empty fixture gave %+v", res)
	}
}
