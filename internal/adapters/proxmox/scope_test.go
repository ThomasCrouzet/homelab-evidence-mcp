package proxmox

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
)

var (
	taskStart = time.Date(2026, 12, 20, 9, 45, 0, 0, time.UTC)
	taskEnd   = time.Date(2026, 12, 20, 10, 5, 0, 0, time.UTC)
)

func taskJSON(index int, id, rest string) string {
	return fmt.Sprintf(`{"upid":"UPID:%d","node":"example-a","type":"vzdump","id":%q,"starttime":1797760200%s}`, index, id, rest)
}

func sourceIDs(items []evidence.Item) string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.SourceID)
	}
	return strings.Join(ids, " ")
}

// TestNodeLoadUsesTheUpstreamStringForm detects a node status that never
// decodes. The API gives the load averages as strings.
func TestNodeLoadUsesTheUpstreamStringForm(t *testing.T) {
	cli, _ := setup(t, map[string]string{
		"/cluster/resources":      `{"data":[{"type":"node","node":"example-a","status":"online"}]}`,
		"/nodes/example-a/status": `{"data":{"loadavg":["0.52","0.44","0.39"]}}`,
	})
	res, err := cli.Snapshot(context.Background(), "cluster", Options{Nodes: []string{"example-a"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Partial || res.Items[0].Attributes["load1"] != 0.52 {
		t.Fatalf("partial=%t attributes %v", res.Partial, res.Items[0].Attributes)
	}
}

// TestUnnamedObjectsAreNotEvidence detects a guest, a storage, or a task of an
// object that the binding does not name.
func TestUnnamedObjectsAreNotEvidence(t *testing.T) {
	cli, _ := setup(t, map[string]string{
		"/cluster/resources":      fixture(t, "cluster-resources-9.x.json"),
		"/nodes/example-a/status": fixture(t, "node-status-9.x.json"),
		"/nodes/example-a/tasks": `{"data":[` + strings.Join([]string{
			taskJSON(1, "101", `,"endtime":1797760260,"status":"OK"`),
			taskJSON(2, "900", `,"endtime":1797760260,"status":"OK"`),
			taskJSON(3, "900@local", `,"endtime":1797760260,"status":"OK"`),
			taskJSON(4, "900@secret-store", `,"endtime":1797760260,"status":"OK"`),
			taskJSON(5, "", `,"endtime":1797760260,"status":"OK"`),
			taskJSON(6, "secret-store", `,"endtime":1797760260,"status":"OK"`),
		}, ",") + `]}`,
	})
	opts := Options{Nodes: []string{"example-a"}, TaskRetention: 8760 * time.Hour}
	res, err := cli.Snapshot(context.Background(), "cluster", opts)
	if err != nil {
		t.Fatal(err)
	}
	if got := sourceIDs(res.Items); got != "node/example-a" {
		t.Errorf("a binding with one node shows %q", got)
	}
	opts.Guests, opts.Storages = []int{101}, []string{"local"}
	tasks, err := cli.Tasks(context.Background(), "cluster", opts, taskStart, taskEnd)
	if err != nil {
		t.Fatal(err)
	}
	// Guest 101, storage local, and the node task stay.
	if len(tasks.Items) != 3 {
		t.Errorf("tasks=%d, want 3", len(tasks.Items))
	}
}

// TestFullPageOfOtherTasksIsTruncated detects a page of unrelated tasks that
// hides the tasks of the binding without a report.
func TestFullPageOfOtherTasksIsTruncated(t *testing.T) {
	rows := []string{taskJSON(1, "900", ""), taskJSON(2, "900", ""), taskJSON(3, "900", "")}
	cli, _ := setup(t, map[string]string{"/nodes/example-a/tasks": `{"data":[` + strings.Join(rows, ",") + `]}`})
	res, err := cli.Tasks(context.Background(), "cluster", Options{Nodes: []string{"example-a"}, Guests: []int{101}, TaskLimit: 2, TaskRetention: 8760 * time.Hour}, taskStart, taskEnd)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 0 || !res.Truncated {
		t.Fatalf("items=%d truncated=%t, want a truncated read", len(res.Items), res.Truncated)
	}
}

// TestTaskStatesFollowTheUpstreamText uses the texts of PVE::UPID and of the
// active task list.
func TestTaskStatesFollowTheUpstreamText(t *testing.T) {
	for rest, want := range map[string]string{
		`,"endtime":1797760260,"status":"OK"`:                "ok:info",
		`,"endtime":1797760260,"status":"WARNINGS: 2"`:       "warning:warning",
		`,"endtime":1797760260,"status":"WARNINGS: x"`:       "failed:warning",
		`,"endtime":1797760260,"status":"job errors"`:        "failed:warning",
		`,"endtime":1797760260,"status":"unexpected status"`: "unknown:unknown",
		`,"status":"RUNNING"`:                                "running:info",
		``:                                                   "unknown:unknown",
	} {
		cli, _ := setup(t, map[string]string{"/nodes/example-a/tasks": `{"data":[` + taskJSON(1, "", rest) + `]}`})
		res, err := cli.Tasks(context.Background(), "cluster", Options{Nodes: []string{"example-a"}, TaskRetention: 8760 * time.Hour}, taskStart, taskEnd)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprintf("%v:%s", res.Items[0].Attributes["state"], res.Items[0].Severity); got != want {
			t.Errorf("%s: %s, want %s", rest, got, want)
		}
	}
}

// TestOneFailedNodeKeepsTheOtherTasks detects a node that hides the tasks of
// the other nodes.
func TestOneFailedNodeKeepsTheOtherTasks(t *testing.T) {
	cli, _ := setup(t, map[string]string{"/nodes/example-b/tasks": `{"data":[` + taskJSON(1, "", `,"endtime":1797760260,"status":"OK"`) + `]}`})
	opts := Options{Nodes: []string{"example-a", "example-b"}, TaskRetention: 8760 * time.Hour}
	res, err := cli.Tasks(context.Background(), "cluster", opts, taskStart, taskEnd)
	if err != nil {
		t.Fatalf("one failed node fails the read: %v", err)
	}
	if len(res.Items) != 1 || !res.Partial {
		t.Fatalf("items=%d partial=%t, want one task and a partial read", len(res.Items), res.Partial)
	}
	opts.Nodes = []string{"example-a", "example-c"}
	if _, err := cli.Tasks(context.Background(), "cluster", opts, taskStart, taskEnd); err == nil {
		t.Fatal("a read without one readable node must fail")
	}
}

// TestStorageOnTwoNodesHasTwoIdentities detects two storages with one id, and a
// storage of a node that the binding does not name.
func TestStorageOnTwoNodesHasTwoIdentities(t *testing.T) {
	body := `{"data":[{"type":"node","node":"example-a","status":"offline"},{"type":"node","node":"example-b","status":"offline"},` +
		`{"type":"storage","node":"example-a","storage":"local","status":"available"},` +
		`{"type":"storage","node":"example-b","storage":"local","status":"unknown"},` +
		`{"type":"storage","node":"example-c","storage":"local","status":"unknown"}]}`
	cli, _ := setup(t, map[string]string{"/cluster/resources": body})
	res, err := cli.Snapshot(context.Background(), "cluster", Options{Nodes: []string{"example-a", "example-b"}, Storages: []string{"local"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := sourceIDs(res.Items); got != "node/example-a node/example-b storage/example-a/local storage/example-b/local" {
		t.Errorf("source ids %q", got)
	}
	open, err := cli.Snapshot(context.Background(), "cluster", Options{Storages: []string{"local"}})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, item := range open.Items {
		if seen[item.SourceID] || strings.Contains(item.SourceID, "example-") {
			t.Errorf("source id %q is not unique or shows a node name", item.SourceID)
		}
		seen[item.SourceID] = true
	}
}

// TestEmptyListReportsTheExpectedObjects detects an ACL-filtered empty list that
// hides the objects that the binding names.
func TestEmptyListReportsTheExpectedObjects(t *testing.T) {
	cli, _ := setup(t, map[string]string{"/cluster/resources": `{"data":[]}`})
	res, err := cli.Snapshot(context.Background(), "cluster", Options{Guests: []int{101}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.MissingExpected || sourceIDs(res.Items) != "guest/101" {
		t.Fatalf("missing=%t items %q", res.MissingExpected, sourceIDs(res.Items))
	}
}

// TestGuestRunStates uses the QEMU run states that the server sends.
func TestGuestRunStates(t *testing.T) {
	for status, want := range map[string]string{
		"paused": "paused:info", "suspended": "suspended:info", "io-error": "io-error:warning",
		"internal-error": "internal-error:warning", "guest-panicked": "guest-panicked:warning", "new-state": "unknown:unknown",
	} {
		state, severity := guestState(status)
		if got := state + ":" + string(severity); got != want {
			t.Errorf("%s: %s, want %s", status, got, want)
		}
	}
}

// TestSpentRequestBudgetKeepsTheClusterState detects a second route that drops
// the state that the first route gave.
func TestSpentRequestBudgetKeepsTheClusterState(t *testing.T) {
	cli, rec := setup(t, map[string]string{"/cluster/resources": fixture(t, "cluster-resources-9.x.json")})
	if err := cli.HTTP.SetSourceLimits("pve", httpx.SourceLimits{MaxRequestsPerMinute: 1}); err != nil {
		t.Fatal(err)
	}
	res, err := cli.Snapshot(context.Background(), "cluster", baseOptions())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 5 || !res.Partial || len(rec.requests) != 1 {
		t.Fatalf("items=%d partial=%t requests=%v", len(res.Items), res.Partial, rec.requests)
	}
}

// TestErrorsHideANodeNameOfTheSource detects a node name that the binding does
// not hold in an error.
func TestErrorsHideANodeNameOfTheSource(t *testing.T) {
	cli, _ := setup(t, map[string]string{"/nodes": `{"data":[{"node":"private-node"}]}`})
	_, err := cli.Tasks(context.Background(), "cluster", Options{}, taskStart, taskEnd)
	if err == nil || strings.Contains(err.Error(), "private-node") || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatalf("error %v, want the status without the node name", err)
	}
}
