package proxmox

import (
	"context"
	"strings"
	"testing"
)

// TestSnapshotStorageBoundUsesTheDetailState detects a storage bound that cuts
// an inactive storage because the cluster list still shows it as available.
func TestSnapshotStorageBoundUsesTheDetailState(t *testing.T) {
	rename := strings.NewReplacer(`"coldstore"`, `"z-inactive"`, `"local"`, `"a-active"`)
	cli, _ := setup(t, map[string]string{
		"/cluster/resources":       rename.Replace(fixture(t, "cluster-resources-9.x.json")),
		"/nodes/example-a/status":  fixture(t, "node-status-9.x.json"),
		"/nodes/example-a/storage": rename.Replace(fixture(t, "node-storage-9.x.json")),
	})
	opts := baseOptions()
	opts.Storages = []string{"a-active", "z-inactive"}
	opts.MaxStorages = 1
	res, err := cli.Snapshot(context.Background(), "cluster", opts)
	if err != nil {
		t.Fatal(err)
	}
	if res.Omitted != 1 || !res.Truncated {
		t.Fatalf("omitted=%d truncated=%t, want one omitted storage", res.Omitted, res.Truncated)
	}
	storages := 0
	for _, item := range res.Items {
		if !strings.HasPrefix(item.SourceID, "storage/") {
			continue
		}
		storages++
		if !strings.HasSuffix(item.SourceID, "/z-inactive") || item.Attributes["state"] != "inactive" {
			t.Errorf("kept %s with state %v, want the inactive storage", item.SourceID, item.Attributes["state"])
		}
	}
	if storages != 1 {
		t.Fatalf("kept %d storages, want 1", storages)
	}
}
