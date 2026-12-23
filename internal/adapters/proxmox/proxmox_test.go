package proxmox

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

var readTime = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

func fixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "upstream", "testdata", "proxmox", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

type testServer struct {
	mu       sync.Mutex
	requests []string
	headers  []string
}

func setup(t *testing.T, routes map[string]string) (*Client, *testServer) {
	t.Helper()
	rec := &testServer{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.mu.Lock()
		rec.requests = append(rec.requests, r.Method+" "+r.URL.RequestURI())
		rec.headers = append(rec.headers, r.Header.Get("Authorization"))
		rec.mu.Unlock()
		body, ok := routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(ts.Close)
	hc := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, Now: func() time.Time { return readTime }})
	if err := hc.RegisterDestination("pve", ts.URL); err != nil {
		t.Fatal(err)
	}
	eng, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &Client{
		HTTP:     hc,
		DestName: "pve",
		Headers:  map[string]string{"Authorization": "PVEAPIToken=monitoring@pve!readonly=" + "test" + "secret" + "value"},
		Redact:   eng,
		Now:      func() time.Time { return readTime },
	}, rec
}

func baseOptions() Options {
	return Options{
		Nodes:         []string{"example-a"},
		Guests:        []int{101, 102},
		Storages:      []string{"local", "coldstore"},
		MaxGuests:     20,
		MaxStorages:   10,
		TaskLimit:     10,
		TaskRetention: 8760 * time.Hour,
	}
}

func TestSnapshotStates(t *testing.T) {
	cli, rec := setup(t, map[string]string{
		"/cluster/resources":       fixture(t, "cluster-resources-9.x.json"),
		"/nodes/example-a/status":  fixture(t, "node-status-9.x.json"),
		"/nodes/example-a/storage": fixture(t, "node-storage-9.x.json"),
	})
	res, err := cli.Snapshot(context.Background(), "cluster", baseOptions())
	if err != nil {
		t.Fatal(err)
	}
	if res.Truncated || res.Partial || res.MissingExpected || res.Discarded != 0 {
		t.Fatalf("unexpected result flags: %+v", res)
	}
	if len(res.Items) != 5 {
		t.Fatalf("want 5 items, got %d: %+v", len(res.Items), res.Items)
	}
	byID := map[string]evidence.Item{}
	for _, item := range res.Items {
		byID[item.SourceID] = item
		if item.Kind != evidence.KindResourceState {
			t.Fatalf("item %s kind %s", item.SourceID, item.Kind)
		}
		if item.Source != Kind {
			t.Fatalf("item %s source %s", item.SourceID, item.Source)
		}
		if !item.Untrusted {
			t.Fatalf("item %s is not untrusted", item.SourceID)
		}
		if acl, _ := item.Attributes["acl_filtered"].(bool); !acl {
			t.Fatalf("item %s misses the acl_filtered attribute", item.SourceID)
		}
	}
	if byID["node/example-a"].Severity != evidence.SeverityInfo {
		t.Fatalf("online node severity %s", byID["node/example-a"].Severity)
	}
	if byID["guest/101"].Severity != evidence.SeverityInfo {
		t.Fatalf("running guest severity %s", byID["guest/101"].Severity)
	}
	if byID["guest/102"].Severity != evidence.SeverityInfo {
		t.Fatalf("stopped guest must be info, got %s", byID["guest/102"].Severity)
	}
	if byID["storage/example-a/local"].Severity != evidence.SeverityInfo {
		t.Fatalf("active storage severity %s", byID["storage/example-a/local"].Severity)
	}
	if byID["storage/example-a/coldstore"].Severity != evidence.SeverityWarning {
		t.Fatalf("inactive storage severity %s", byID["storage/example-a/coldstore"].Severity)
	}
	wantHeader := "PVEAPIToken=monitoring@pve!readonly=" + "test" + "secret" + "value"
	for i, header := range rec.headers {
		if header != wantHeader {
			t.Fatalf("request %d sent header %q", i, header)
		}
	}
	for i, request := range rec.requests {
		if !strings.HasPrefix(request, "GET ") {
			t.Fatalf("request %d is not a GET: %s", i, request)
		}
	}
	body, _ := json.Marshal(res.Items)
	for _, forbidden := range []string{"root@pam", "UPID:", "example.invalid", "secretvalue"} {
		if strings.Contains(string(body), forbidden) {
			t.Fatalf("evidence shows %q: %s", forbidden, body)
		}
	}
}

// A bound that cuts the item list keeps a guest in error and drops a running one.
func TestItemBoundKeepsAFailedGuest(t *testing.T) {
	cluster := `{"data":[
		{"type":"node","node":"node-a","status":"online"},
		{"type":"qemu","node":"node-a","vmid":101,"status":"running"},
		{"type":"qemu","node":"node-a","vmid":102,"status":"running"},
		{"type":"qemu","node":"node-a","vmid":103,"status":"io-error"}]}`
	client, _ := setup(t, map[string]string{"/cluster/resources": cluster})
	client.MaxItems = 2
	result, err := client.Snapshot(context.Background(), "cluster", Options{Nodes: []string{"node-a"}, Guests: []int{101, 102, 103}})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 2 || !result.Truncated {
		t.Fatalf("items=%d truncated=%t", len(result.Items), result.Truncated)
	}
	byID := map[string]evidence.Item{}
	for _, item := range result.Items {
		byID[item.SourceID] = item
	}
	if failed, ok := byID["guest/103"]; !ok || failed.Severity != evidence.SeverityWarning {
		t.Fatalf("the bound cut the failed guest: %+v", result.Items)
	}
	if result.Items[0].SourceID != "node/node-a" {
		t.Fatalf("the kept items lost the published order: %+v", result.Items)
	}
}

// A bound that cuts the node rows keeps an offline node and drops an online one.
func TestRowBoundKeepsAnOfflineNode(t *testing.T) {
	cluster := `{"data":[
		{"type":"node","node":"node-a","status":"online"},
		{"type":"node","node":"node-b","status":"online"},
		{"type":"node","node":"node-c","status":"offline"}]}`
	client, _ := setup(t, map[string]string{"/cluster/resources": cluster})
	client.MaxItems = 2
	result, err := client.Snapshot(context.Background(), "cluster", Options{Nodes: []string{"node-a", "node-b", "node-c"}})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Truncated {
		t.Fatal("the row bound did not report the cut")
	}
	var offline bool
	for _, item := range result.Items {
		if item.SourceID == "node/node-c" && item.Severity == evidence.SeverityWarning {
			offline = true
		}
	}
	if !offline {
		t.Fatalf("the row bound cut the offline node: %+v", result.Items)
	}
}

func TestSnapshotStatesAcrossCluster(t *testing.T) {
	cli, _ := setup(t, map[string]string{
		"/cluster/resources": fixture(t, "cluster-resources-9.x.json"),
	})
	res, err := cli.Snapshot(context.Background(), "cluster", Options{
		MaxGuests: 20, MaxStorages: 10, TaskLimit: 10, TaskRetention: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]evidence.Item{}
	for _, item := range res.Items {
		byID[item.SourceID] = item
	}
	if _, ok := byID["node/example-b"]; ok {
		t.Fatalf("an empty node allowlist must not show source node names: %+v", res.Items)
	}
	severities := map[string]evidence.Severity{}
	for _, item := range res.Items {
		if strings.HasPrefix(item.SourceID, "node/node_") {
			severities[item.Summary] = item.Severity
		}
	}
	if severities["proxmox node state offline"] != evidence.SeverityWarning {
		t.Fatalf("offline node severity map %v", severities)
	}
	if severities["proxmox node state unknown"] != evidence.SeverityUnknown {
		t.Fatalf("unknown node severity map %v", severities)
	}
	if severities["proxmox node state online"] != evidence.SeverityInfo {
		t.Fatalf("online node severity map %v", severities)
	}
}

func TestSnapshotMissingExpectedNode(t *testing.T) {
	cli, _ := setup(t, map[string]string{
		"/cluster/resources": fixture(t, "cluster-resources-9.x.json"),
	})
	opts := baseOptions()
	opts.Nodes = []string{"example-a", "example-z"}
	res, err := cli.Snapshot(context.Background(), "cluster", opts)
	if err != nil {
		t.Fatal(err)
	}
	if !res.MissingExpected {
		t.Fatal("a missing expected node must set MissingExpected")
	}
	found := false
	for _, item := range res.Items {
		if item.SourceID == "node/example-z" {
			found = true
			if item.Freshness != evidence.FreshnessMissing {
				t.Fatalf("missing node freshness %s", item.Freshness)
			}
			if got, _ := item.Attributes["found"].(bool); got {
				t.Fatal("missing node reports found=true")
			}
		}
	}
	if !found {
		t.Fatalf("no missing item for example-z: %+v", res.Items)
	}
}

func TestSnapshotStorageBudget(t *testing.T) {
	body := `{"data":[{"type":"storage","node":"example-a","storage":"local","status":"available"},{"type":"storage","node":"example-a","storage":"coldstore","status":"available"},{"type":"storage","node":"example-c","storage":"archive","status":"unknown"}]}`
	cli, _ := setup(t, map[string]string{
		"/cluster/resources": body,
	})
	res, err := cli.Snapshot(context.Background(), "cluster", Options{
		Storages:    []string{"local", "coldstore", "archive"},
		MaxGuests:   20,
		MaxStorages: 1,
		TaskLimit:   10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Fatal("a storage list above the bound must truncate")
	}
	if res.Omitted != 2 {
		t.Fatalf("want 2 omitted storages, got %d", res.Omitted)
	}
	if len(res.Items) != 1 {
		t.Fatalf("want 1 storage item, got %d", len(res.Items))
	}
}

func TestSnapshotStorageRouteFailureIsPartial(t *testing.T) {
	cli, rec := setup(t, map[string]string{
		"/cluster/resources":      fixture(t, "cluster-resources-9.x.json"),
		"/nodes/example-a/status": fixture(t, "node-status-9.x.json"),
	})
	res, err := cli.Snapshot(context.Background(), "cluster", baseOptions())
	if err != nil {
		t.Fatal(err)
	}
	if !res.Partial {
		t.Fatal("a failed storage route must mark the result partial")
	}
	if res.Truncated {
		t.Fatal("partial is not a local truncation")
	}
	if len(res.Items) == 0 {
		t.Fatal("a failed storage route dropped the cluster items")
	}
	if len(rec.requests) != 3 {
		t.Fatalf("want 3 requests, got %v", rec.requests)
	}
}

func TestSnapshotRejectsNullData(t *testing.T) {
	cli, _ := setup(t, map[string]string{"/cluster/resources": `{"data":null}`})
	if _, err := cli.Snapshot(context.Background(), "cluster", baseOptions()); err == nil {
		t.Fatal("a null data list must be an error")
	}
}

func TestSnapshotDiscardsInvalidRecord(t *testing.T) {
	body := `{"data":[{"type":"node","node":"example-a","status":"online"},{"type":"qemu","vmid":"bad","node":"example-a","status":"running"}]}`
	cli, _ := setup(t, map[string]string{
		"/cluster/resources":      body,
		"/nodes/example-a/status": fixture(t, "node-status-9.x.json"),
	})
	res, err := cli.Snapshot(context.Background(), "cluster", Options{
		Nodes: []string{"example-a"}, MaxGuests: 5, MaxStorages: 5, TaskLimit: 5,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Discarded != 1 {
		t.Fatalf("want 1 discarded record, got %d", res.Discarded)
	}
	if len(res.Items) != 1 || res.Items[0].SourceID != "node/example-a" {
		t.Fatalf("want the valid node item, got %+v", res.Items)
	}
}

func TestTaskWindow(t *testing.T) {
	cli, rec := setup(t, map[string]string{
		"/nodes/example-a/tasks": fixture(t, "task-list-9.x.json"),
	})
	start := time.Date(2026, 12, 20, 9, 45, 0, 0, time.UTC)
	end := time.Date(2026, 12, 20, 10, 5, 0, 0, time.UTC)
	res, err := cli.Tasks(context.Background(), "cluster", baseOptions(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if res.Truncated || res.Discarded != 0 {
		t.Fatalf("unexpected task flags: %+v", res)
	}
	if len(res.Items) != 3 {
		t.Fatalf("want 3 tasks, got %d: %+v", len(res.Items), res.Items)
	}
	states := map[string]string{}
	for _, item := range res.Items {
		if item.Kind != evidence.KindEvent {
			t.Fatalf("task %s kind %s", item.SourceID, item.Kind)
		}
		if item.Untrusted != true {
			t.Fatalf("task %s must be marked untrusted", item.SourceID)
		}
		state, _ := item.Attributes["state"].(string)
		states[state] = string(item.Severity)
		if item.ObservedAt.Location() != time.UTC {
			t.Fatalf("task %s observed_at zone %s", item.SourceID, item.ObservedAt.Location())
		}
	}
	if states["ok"] != "info" {
		t.Fatalf("ok task severity %v", states)
	}
	if states["failed"] != "warning" {
		t.Fatalf("failed task severity %v", states)
	}
	if states["running"] != "info" {
		t.Fatalf("running task severity %v", states)
	}
	body, _ := json.Marshal(res.Items)
	for _, forbidden := range []string{"root@pam", "UPID:", "command failed", "exit code"} {
		if strings.Contains(string(body), forbidden) {
			t.Fatalf("task evidence shows %q: %s", forbidden, body)
		}
	}
	if len(rec.requests) != 1 || !strings.HasPrefix(rec.requests[0], "GET /nodes/example-a/tasks?") {
		t.Fatalf("unexpected task requests: %v", rec.requests)
	}
	if strings.Contains(rec.requests[0], "user") || strings.Contains(rec.requests[0], "secret") {
		t.Fatalf("task query has unexpected parameters: %s", rec.requests[0])
	}
}

func TestTaskWindowFiltersOutsideRange(t *testing.T) {
	body := `{"data":[{"upid":"UPID:example-a:1:1:1:vzdump:101:root@pam:","node":"example-a","type":"vzdump","id":"101","status":"OK","starttime":1797760200,"endtime":1797760260},{"upid":"UPID:example-a:2:2:2:vzdump:102:root@pam:","node":"example-a","type":"vzdump","id":"102","status":"OK","starttime":1797765000,"endtime":1797765060}]}`
	cli, _ := setup(t, map[string]string{"/nodes/example-a/tasks": body})
	start := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 20, 10, 30, 0, 0, time.UTC)
	res, err := cli.Tasks(context.Background(), "cluster", baseOptions(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("want 1 task inside the window, got %d", len(res.Items))
	}
}

// The task retention bounds the start of the window in the request and in the
// result. The first fixture task starts before the cutoff.
func TestTaskRetentionBoundsTheWindow(t *testing.T) {
	cli, rec := setup(t, map[string]string{
		"/nodes/example-a/tasks": fixture(t, "task-list-9.x.json"),
	})
	cutoff := time.Date(2026, 12, 20, 9, 55, 0, 0, time.UTC)
	opts := baseOptions()
	opts.TaskRetention = cli.Now().Sub(cutoff)
	res, err := cli.Tasks(context.Background(), "cluster", opts,
		time.Date(2026, 12, 20, 9, 45, 0, 0, time.UTC), time.Date(2026, 12, 20, 10, 5, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("want the 2 tasks after the cutoff, got %d: %+v", len(res.Items), res.Items)
	}
	for _, item := range res.Items {
		if item.ObservedAt.Before(cutoff) {
			t.Fatalf("task %s starts at %s, before the cutoff", item.SourceID, item.ObservedAt)
		}
	}
	since := fmt.Sprintf("since=%d", cutoff.Unix())
	if len(rec.requests) != 1 || !strings.Contains(rec.requests[0], since) {
		t.Fatalf("the request must have %s: %v", since, rec.requests)
	}
}

func TestTaskBudget(t *testing.T) {
	cli, _ := setup(t, map[string]string{
		"/nodes/example-a/tasks": fixture(t, "task-list-9.x.json"),
	})
	opts := baseOptions()
	opts.TaskLimit = 2
	start := time.Date(2026, 12, 20, 9, 45, 0, 0, time.UTC)
	end := time.Date(2026, 12, 20, 10, 5, 0, 0, time.UTC)
	res, err := cli.Tasks(context.Background(), "cluster", opts, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Fatal("a task list above the bound must truncate")
	}
	if res.Omitted != 1 {
		t.Fatalf("want 1 omitted task, got %d", res.Omitted)
	}
	if len(res.Items) != 2 {
		t.Fatalf("want 2 task items, got %d", len(res.Items))
	}
}

func TestTaskRejectsNullData(t *testing.T) {
	cli, _ := setup(t, map[string]string{"/nodes/example-a/tasks": `{"data":null}`})
	if _, err := cli.Tasks(context.Background(), "cluster", baseOptions(),
		time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC), time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)); err == nil {
		t.Fatal("a null task list must be an error")
	}
}

func TestErrorsOmitBody(t *testing.T) {
	token := "test" + "secret" + "value"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprintf(w, `{"data":null,"message":"failed with %s"}`, token)
	}))
	t.Cleanup(ts.Close)
	hc := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, Now: func() time.Time { return readTime }})
	if err := hc.RegisterDestination("pve", ts.URL); err != nil {
		t.Fatal(err)
	}
	eng, _ := redaction.New(nil)
	cli := &Client{HTTP: hc, DestName: "pve", Redact: eng, Now: func() time.Time { return readTime }}
	_, err := cli.Snapshot(context.Background(), "cluster", baseOptions())
	if err == nil {
		t.Fatal("HTTP 500 must be an error")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("error shows the token: %s", err)
	}
	if !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("error does not name the status: %s", err)
	}
}

// taskRowAt builds one task record of /nodes/{node}/tasks. An end time of zero
// writes no endtime field, which is the running-task shape of the source.
func taskRowAt(upid string, start, end time.Time, status string) string {
	if end.IsZero() {
		return fmt.Sprintf(`{"upid":%q,"node":"example-a","type":"vzdump","id":"101","status":%q,"starttime":%d}`,
			upid, status, start.Unix())
	}
	return fmt.Sprintf(`{"upid":%q,"node":"example-a","type":"vzdump","id":"101","status":%q,"starttime":%d,"endtime":%d}`,
		upid, status, start.Unix(), end.Unix())
}

// TestTaskWindowKeepsTasksThatOverlapTheStart covers issue #261 for the
// Proxmox VE kind: the window keeps a task whose run interval overlaps it, the
// request asks before the window start, and a task that starts before the
// window says so.
func TestTaskWindowKeepsTasksThatOverlapTheStart(t *testing.T) {
	start := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	body := `{"data":[` +
		taskRowAt("UPID:example-a:01:01:01:vzdump:101:root@pam:", start.Add(-2*time.Hour), start.Add(-115*time.Minute), "OK") + `,` +
		taskRowAt("UPID:example-a:02:02:02:vzdump:101:root@pam:", start.Add(-30*time.Minute), start.Add(10*time.Minute), "OK") + `,` +
		taskRowAt("UPID:example-a:03:03:03:vzdump:101:root@pam:", start.Add(-45*time.Minute), start.Add(20*time.Minute), "command failed") + `,` +
		taskRowAt("UPID:example-a:04:04:04:vzdump:101:root@pam:", start.Add(-10*time.Minute), time.Time{}, "RUNNING") + `,` +
		taskRowAt("UPID:example-a:05:05:05:vzdump:101:root@pam:", start.Add(20*time.Minute), start.Add(30*time.Minute), "OK") + `,` +
		taskRowAt("UPID:example-a:06:06:06:vzdump:101:root@pam:", start.Add(90*time.Minute), start.Add(95*time.Minute), "OK") + `,` +
		taskRowAt("UPID:example-a:07:07:07:vzdump:101:root@pam:", end, end.Add(10*time.Minute), "OK") +
		`]}`
	cli, rec := setup(t, map[string]string{"/nodes/example-a/tasks": body})
	res, err := cli.Tasks(context.Background(), "cluster", baseOptions(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if res.UnknownTime != 0 {
		t.Fatalf("unknown_time_records = %d", res.UnknownTime)
	}
	if len(res.Items) != 5 {
		t.Fatalf("items = %d, want the 5 tasks that overlap the window: %+v", len(res.Items), res.Items)
	}
	flagged := 0
	for _, item := range res.Items {
		if flag, present := item.Attributes["started_before_window"]; present {
			if flag != true {
				t.Fatalf("started_before_window = %v", flag)
			}
			flagged++
			if !item.ObservedAt.Before(start) {
				t.Fatalf("a task at %s carries started_before_window", item.ObservedAt)
			}
		}
	}
	if flagged != 3 {
		t.Fatalf("started_before_window on %d items, want the 3 tasks that start before the window", flagged)
	}
	if len(rec.requests) != 1 {
		t.Fatalf("requests %v", rec.requests)
	}
	wantSince := fmt.Sprintf("since=%d", start.Add(-24*time.Hour).Unix())
	if !strings.Contains(rec.requests[0], wantSince) || !strings.Contains(rec.requests[0], fmt.Sprintf("until=%d", end.Unix())) {
		t.Fatalf("request %s must carry %s and until=%d", rec.requests[0], wantSince, end.Unix())
	}
}

// TestTaskWindowCutKeepsTheTasksInTheWindow covers the item cut of issue #261:
// older finished tasks must not displace the tasks of the window.
func TestTaskWindowCutKeepsTheTasksInTheWindow(t *testing.T) {
	start := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	body := `{"data":[` +
		taskRowAt("UPID:example-a:11:11:11:vzdump:101:root@pam:", start.Add(-20*time.Hour), start.Add(-20*time.Hour+60), "OK") + `,` +
		taskRowAt("UPID:example-a:12:12:12:vzdump:101:root@pam:", start.Add(-3*time.Hour), start.Add(-3*time.Hour+60), "OK") + `,` +
		taskRowAt("UPID:example-a:13:13:13:vzdump:101:root@pam:", start.Add(-2*time.Hour), start.Add(-2*time.Hour+60), "OK") + `,` +
		taskRowAt("UPID:example-a:14:14:14:vzdump:101:root@pam:", start.Add(10*time.Minute), start.Add(20*time.Minute), "OK") + `,` +
		taskRowAt("UPID:example-a:15:15:15:vzdump:101:root@pam:", start.Add(30*time.Minute), start.Add(40*time.Minute), "OK") +
		`]}`
	cli, _ := setup(t, map[string]string{"/nodes/example-a/tasks": body})
	opts := baseOptions()
	opts.TaskLimit = 2
	res, err := cli.Tasks(context.Background(), "cluster", opts, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Truncated {
		t.Fatal("a page above the bound must stay visible as truncated")
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(res.Items))
	}
	for _, item := range res.Items {
		if !item.ObservedAt.Before(end) || item.ObservedAt.Before(start) {
			t.Fatalf("item at %s is not a task of the window", item.ObservedAt)
		}
		if _, present := item.Attributes["started_before_window"]; present {
			t.Fatalf("an old finished task displaced a task of the window: %+v", item.Attributes)
		}
	}
}

// TestTaskPageFullOfLookbackTasksIsTruncated covers FIX1 item 4: a page that is
// full because the lookback holds tasks keeps the present truncated marker,
// because a task that started before the lookback can be behind the cut.
func TestTaskPageFullOfLookbackTasksIsTruncated(t *testing.T) {
	start := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	body := `{"data":[` +
		taskRowAt("UPID:example-a:11:11:11:vzdump:101:root@pam:", start.Add(-5*time.Hour), start.Add(-4*time.Hour), "OK") + `,` +
		taskRowAt("UPID:example-a:12:12:12:vzdump:101:root@pam:", start.Add(-4*time.Hour), start.Add(-3*time.Hour), "OK") + `,` +
		taskRowAt("UPID:example-a:13:13:13:vzdump:101:root@pam:", start.Add(-3*time.Hour), start.Add(-2*time.Hour), "OK") +
		`]}`
	cli, _ := setup(t, map[string]string{"/nodes/example-a/tasks": body})
	opts := baseOptions()
	opts.TaskLimit = 2
	res, err := cli.Tasks(context.Background(), "cluster", opts, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 0 {
		t.Fatalf("items = %d, want no task in the window", len(res.Items))
	}
	if !res.Truncated {
		t.Fatal("a full page that holds tasks of the lookback only is not truncated")
	}
}

// TestTaskEndBeforeStartKeepsTheFinalState covers FIX1 item 5: a row whose
// endtime is before its starttime keeps the state of its status text, and the
// item does not claim to be current.
func TestTaskEndBeforeStartKeepsTheFinalState(t *testing.T) {
	start := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	body := `{"data":[` +
		taskRowAt("UPID:example-a:21:21:21:vzdump:101:root@pam:", start.Add(-10*time.Minute), start.Add(-70*time.Minute), "OK") +
		`]}`
	cli, _ := setup(t, map[string]string{"/nodes/example-a/tasks": body})
	res, err := cli.Tasks(context.Background(), "cluster", baseOptions(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d, want the task with the broken end time", len(res.Items))
	}
	item := res.Items[0]
	if state, _ := item.Attributes["state"].(string); state != "ok" {
		t.Fatalf("state = %v, want the final status text", state)
	}
	if current, ok := item.Attributes["current"].(bool); !ok || current {
		t.Fatalf("an ended task current = %v, present = %t, want false", current, ok)
	}
}

// TestTaskRetentionDoesNotMoveTheWindowStart detects a task of the requested
// window with the attribute of an earlier task. The retention is shorter than
// the window, and the task runs across the retention cutoff.
func TestTaskRetentionDoesNotMoveTheWindowStart(t *testing.T) {
	end := readTime
	start := end.Add(-10 * time.Hour)
	body := `{"data":[` +
		taskRowAt("UPID:example-a:01:01:01:vzdump:101:root@pam:", start.Add(-time.Hour), time.Time{}, "RUNNING") + `,` +
		taskRowAt("UPID:example-a:02:02:02:vzdump:101:root@pam:", start.Add(time.Hour), time.Time{}, "RUNNING") +
		`]}`
	cli, _ := setup(t, map[string]string{"/nodes/example-a/tasks": body})
	opts := baseOptions()
	opts.TaskRetention = 5 * time.Hour
	res, err := cli.Tasks(context.Background(), "cluster", opts, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(res.Items))
	}
	for index, want := range []bool{true, false} {
		if _, got := res.Items[index].Attributes["started_before_window"]; got != want {
			t.Fatalf("item %d: started_before_window present = %t, want %t", index, got, want)
		}
	}
}

// TestTaskUnknownStateOmitsCurrent checks that a task with an unknown state
// does not state current=false as a fact. A known state keeps the attribute.
func TestTaskUnknownStateOmitsCurrent(t *testing.T) {
	start := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	body := `{"data":[` +
		taskRowAt("UPID:example-a:31:31:31:vzdump:101:root@pam:", start.Add(10*time.Minute), start.Add(20*time.Minute), "") + `,` +
		taskRowAt("UPID:example-a:32:32:32:vzdump:101:root@pam:", start.Add(10*time.Minute), start.Add(20*time.Minute), "unexpected status") + `,` +
		taskRowAt("UPID:example-a:33:33:33:vzdump:101:root@pam:", start.Add(10*time.Minute), start.Add(20*time.Minute), "OK") +
		`]}`
	cli, _ := setup(t, map[string]string{"/nodes/example-a/tasks": body})
	res, err := cli.Tasks(context.Background(), "cluster", baseOptions(), start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 3 {
		t.Fatalf("items = %d, want 3", len(res.Items))
	}
	for index, item := range res.Items {
		state, _ := item.Attributes["state"].(string)
		if index < 2 {
			if state != "unknown" {
				t.Fatalf("item %d state = %q, want unknown", index, state)
			}
			if value, ok := item.Attributes["current"]; ok {
				t.Fatalf("item %d states current=%v for an unknown state", index, value)
			}
			continue
		}
		if value, ok := item.Attributes["current"]; !ok || value != false {
			t.Fatalf("known ok task current = %v, present = %t", value, ok)
		}
	}
}
