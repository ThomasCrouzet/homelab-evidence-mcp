package mcpserver

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestStdioProxmoxBackupEvidence runs the executable against a synthetic
// Proxmox Backup Server 4.2.15-1 server. It proves that datastore state and
// task records become evidence, that task history stays retention limited,
// that a failed task becomes a cron_check item, that a local task limit is
// visible, that a route body never leaks credentials or free text, and that
// the adapter sends GET requests only.
func TestStdioProxmoxBackupEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	base := time.Now().UTC().Truncate(time.Second).Add(-5 * time.Minute)
	startUnix := base.Unix()

	// leakToken is a fake credential. It is built from parts, so a secret scan
	// does not read the test source as a leak.
	leakToken := strings.Repeat("pb", 2) + "_" + "fixt" + "ure_secret"
	tokenID := "reader@pbs!audit"
	wantHeader := "PBSAPIToken " + tokenID + ":" + leakToken

	var failUsage atomic.Bool
	var emptyTasks atomic.Bool
	var manyTasks atomic.Bool
	var nonGET atomic.Int32

	usageBody := fmt.Sprintf(`{"data":[
	  {"store":"store-a","total":1000,"used":400,"avail":600,"backend-type":"filesystem"},
	  {"store":"store-other","total":2000,"used":100,"avail":1900,"backend-type":"s3"}
	],"note":%q}`, leakToken)
	adminBody := fmt.Sprintf(`{"data":[
	  {"store":"store-a","comment":"private comment %s","backend-type":"filesystem"}
	]}`, leakToken)
	taskRecord := func(index int, status string) string {
		return fmt.Sprintf(`{"upid":"UPID:node-a:%012d:%012d:%d:backup:store-a:10%d:%s:","node":"localhost","starttime":%d,"endtime":%d,"worker_type":"backup","worker_id":"store-a:vm/10%d","user":%q,"status":%q}`,
			index, index, startUnix, index, leakToken, startUnix, startUnix+60, index, leakToken, status)
	}
	tasksBody := func(records int, failed bool) string {
		entries := make([]string, 0, records)
		for index := 0; index < records; index++ {
			if failed {
				entries = append(entries, taskRecord(index, "backup failed: "+leakToken))
			} else {
				entries = append(entries, taskRecord(index, "OK"))
			}
		}
		return `{"data":[` + strings.Join(entries, ",") + `]}`
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			nonGET.Add(1)
		}
		if r.Header.Get("Authorization") != wantHeader {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api2/json/status/datastore-usage":
			if failUsage.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("upstream failure " + leakToken))
				return
			}
			_, _ = w.Write([]byte(usageBody))
		case "/api2/json/admin/datastore":
			_, _ = w.Write([]byte(adminBody))
		case "/api2/json/nodes/node-a/tasks":
			if emptyTasks.Load() {
				_, _ = w.Write([]byte(`{"data":[]}`))
				return
			}
			failed := r.URL.Query().Get("errors") == "1"
			records := 1
			if manyTasks.Load() && !failed {
				records = 3
			}
			_, _ = w.Write([]byte(tasksBody(records, failed)))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	configText := func(extra string) string {
		return fmt.Sprintf(`version: 1
limits:
  default_window: 15m
  max_incident_window: 1h
  source_cache_ttl: 0s
%s
redact:
  - exact: %s
sources:
  pbs:
    kind: proxmox_backup
    base_url: %s
    auth:
      scheme: pbs_api_token
      token_id: %s
      secret_env: HEM_PBS_E2E_SECRET
services:
  - id: backups
    display_name: Backups
    sources:
      proxmox_backup:
        source: pbs
        datastore: store-a
        node: node-a
        task_limit: 100
        task_window: 168h
`, extra, leakToken, upstream.URL+"/api2/json", tokenID)
	}
	t.Setenv("HEM_PBS_E2E_SECRET", leakToken)

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(configPath, []byte(configText("")), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	var serverLog bytes.Buffer
	command.Stderr = &serverLog
	client := mcp.NewClient(&mcp.Implementation{Name: "proxmox-backup-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v", err)
	}
	defer func() { _ = session.Close() }()

	statusRaw := executableE2ECall(t, ctx, session, "service_status", map[string]any{"service_id": "backups"})
	var status executableE2EResponse
	executableE2EDecode(t, statusRaw, &status)
	executableE2EAssertSourceStatus(t, status.Sources, "proxmox_backup", "ok")
	if len(status.Items) != 1 {
		t.Fatalf("item count=%d, want one datastore state: %s", len(status.Items), statusRaw)
	}
	executableE2EAssertContains(t, statusRaw, "proxmox_backup datastore available", "resource_state")
	for _, source := range status.Sources {
		if source.Kind != "proxmox_backup" {
			continue
		}
		if !source.Complete || source.Reason != "" {
			t.Fatalf("a complete datastore read must be complete without a reason: %+v", source)
		}
	}

	window := map[string]any{
		"service_id": "backups",
		"start":      base.Add(-5 * time.Minute).Format(time.RFC3339),
		"end":        base.Add(5 * time.Minute).Format(time.RFC3339),
	}
	incidentRaw := executableE2ECall(t, ctx, session, "incident_context", window)
	var incident executableE2EResponse
	executableE2EDecode(t, incidentRaw, &incident)
	executableE2EAssertSourceStatus(t, incident.Sources, "proxmox_backup", "ok")
	if len(incident.Items) != 1 {
		t.Fatalf("task item count=%d, want one: %s", len(incident.Items), incidentRaw)
	}
	executableE2EAssertContains(t, incidentRaw, "proxmox_backup task backup ok", "observed", "event")
	for _, source := range incident.Sources {
		if source.Kind != "proxmox_backup" {
			continue
		}
		if source.Complete || source.Reason != "retention_limited" {
			t.Fatalf("a task window cannot prove coverage: %+v", source)
		}
	}

	cronsRaw := executableE2ECall(t, ctx, session, "failed_crons", map[string]any{})
	var crons executableE2EResponse
	executableE2EDecode(t, cronsRaw, &crons)
	if len(crons.Items) != 1 {
		t.Fatalf("failed task count=%d, want one: %s", len(crons.Items), cronsRaw)
	}
	executableE2EAssertContains(t, cronsRaw, "proxmox_backup task backup error", "cron_check")
	for _, item := range crons.Items {
		if item.Kind != "cron_check" || item.Severity != "error" {
			t.Fatalf("failed task is not a cron_check error: %+v", item)
		}
	}

	// The same tool with a service must not give a successful task.
	serviceRaw := executableE2ECall(t, ctx, session, "failed_crons", map[string]any{"service_id": "backups"})
	var service executableE2EResponse
	executableE2EDecode(t, serviceRaw, &service)
	if len(service.Items) != 1 || service.Items[0].Severity != "error" {
		t.Fatalf("failed_crons for one service must give the failed task only: %s", serviceRaw)
	}

	emptyTasks.Store(true)
	emptyRaw := executableE2ECall(t, ctx, session, "incident_context", window)
	var empty executableE2EResponse
	executableE2EDecode(t, emptyRaw, &empty)
	if len(empty.Items) != 0 {
		t.Fatalf("an empty task list is not evidence: %s", emptyRaw)
	}
	for _, source := range empty.Sources {
		if source.Kind != "proxmox_backup" {
			continue
		}
		if source.Status != "ok" || source.Complete || source.Reason != "retention_limited" {
			t.Fatalf("missing task history must stay explicit: %+v", source)
		}
	}
	if strings.Contains(string(emptyRaw), "healthy") {
		t.Fatalf("missing task history must not claim health: %s", emptyRaw)
	}
	emptyTasks.Store(false)

	// A local task limit stays visible, and it is not a source failure.
	manyTasks.Store(true)
	smallConfig := filepath.Join(t.TempDir(), "config-small.yaml")
	smallText := strings.Replace(configText(""), "        task_limit: 100", "        task_limit: 1", 1)
	if err := os.WriteFile(smallConfig, []byte(smallText), 0o600); err != nil {
		t.Fatal(err)
	}
	smallCommand := exec.CommandContext(ctx, binary, "--config", smallConfig)
	smallSession, err := client.Connect(ctx, &mcp.CommandTransport{Command: smallCommand, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v", err)
	}
	defer func() { _ = smallSession.Close() }()
	smallRaw := executableE2ECall(t, ctx, smallSession, "incident_context", window)
	var small executableE2EResponse
	executableE2EDecode(t, smallRaw, &small)
	if !small.Truncated || len(small.Items) != 1 {
		t.Fatalf("truncated=%t items=%d, want a truncated read of one item: %s", small.Truncated, len(small.Items), smallRaw)
	}
	for _, source := range small.Sources {
		if source.Kind != "proxmox_backup" {
			continue
		}
		if source.Complete || !source.Truncated || !source.LocalTruncated || source.UpstreamTruncated {
			t.Fatalf("a task limit is a local truncation, not a source failure: %+v", source)
		}
	}
	manyTasks.Store(false)

	// A row without a size does not prove an available datastore.
	usageBody = `{"data":[{"store":"store-a","mount-status":"nonremovable","backend-type":"filesystem"}]}`
	unknownRaw := executableE2ECall(t, ctx, session, "service_status", map[string]any{"service_id": "backups"})
	var unknown executableE2EResponse
	executableE2EDecode(t, unknownRaw, &unknown)
	executableE2EAssertContains(t, unknownRaw, "proxmox_backup datastore state unknown")
	for _, source := range unknown.Sources {
		if source.Kind == "proxmox_backup" && (source.Complete || source.Reason != "partial_fetch") {
			t.Fatalf("a datastore without a size must make the read partial: %+v", source)
		}
	}

	// A failed route is a source error, and the route body never leaks its text.
	failUsage.Store(true)
	failedRaw := executableE2ECall(t, ctx, session, "service_status", map[string]any{"service_id": "backups"})
	var failed executableE2EResponse
	executableE2EDecode(t, failedRaw, &failed)
	executableE2EAssertSourceStatus(t, failed.Sources, "proxmox_backup", "error")
	if len(failed.Items) != 0 {
		t.Fatalf("a failed route is not evidence: %s", failedRaw)
	}
	if strings.Contains(string(failedRaw), leakToken) {
		t.Fatalf("a route error shows the credential: %s", failedRaw)
	}
	executableE2EAssertContains(t, failedRaw, "HTTP 500")
	failUsage.Store(false)

	// The server log ends with the process, so close the session first.
	_ = session.Close()
	if serverLog.Len() == 0 {
		t.Fatal("the server wrote no log, so the log check proves nothing")
	}
	for _, secret := range []string{leakToken, tokenID} {
		if strings.Contains(serverLog.String(), secret) {
			t.Fatal("the server log discloses the token")
		}
	}
	for _, raw := range [][]byte{statusRaw, incidentRaw, cronsRaw, serviceRaw, emptyRaw, smallRaw} {
		for _, secret := range []string{leakToken, tokenID, "store-a", "private comment", "UPID:node-a", "reader@pbs"} {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("the evidence shows %q: %s", secret, raw)
			}
		}
	}

	if nonGET.Load() != 0 {
		t.Fatalf("the upstream received %d non-GET requests", nonGET.Load())
	}
}
