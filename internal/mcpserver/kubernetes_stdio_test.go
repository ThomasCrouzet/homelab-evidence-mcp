package mcpserver

import (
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

// TestStdioKubernetesEvidence runs the executable against a synthetic
// Kubernetes core v1 server. It proves that pod state stays free of source
// text, that an included event message is redacted, that a forbidden namespace
// makes the read partial, that a window beyond the configured retention is
// retention_limited, that a local item cap stays visible, and that the adapter
// sends GET requests only.
func TestStdioKubernetesEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	base := time.Now().UTC().Truncate(time.Second).Add(-10 * time.Minute)
	var failEdge atomic.Bool
	var nonGET atomic.Int32

	leakToken := strings.Repeat("kub", 1) + "e_" + "tok" + "en"
	emptyPods := `{"kind":"PodList","apiVersion":"v1","metadata":{},"items":[]}`
	emptyEvents := `{"kind":"EventList","apiVersion":"v1","metadata":{},"items":[]}`
	podsBody := fmt.Sprintf(`{"kind":"PodList","apiVersion":"v1","metadata":{},"items":[
	  {"metadata":{"name":"media-api-6f8c","namespace":"media","uid":"uid-1","creationTimestamp":%q,
	   "labels":{"app":"media"},"annotations":{"owner.example.internal/team":"platform-team-text","leak.example.internal":"%s"}},
	   "status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}],
	    "containerStatuses":[{"name":"api","ready":true,"restartCount":0,"state":{"running":{}},"lastState":{}}]}},
	  {"metadata":{"name":"media-worker-1","namespace":"media","uid":"uid-2","creationTimestamp":%q},
	   "status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}],
	    "containerStatuses":[{"name":"worker","ready":true,"restartCount":3,
	     "state":{"running":{}},"lastState":{"terminated":{"reason":"OOMKilled","exitCode":137}}}]}},
	  {"metadata":{"name":"media-worker-0","namespace":"media","uid":"uid-3","creationTimestamp":%q},
	   "status":{"phase":"Failed","conditions":[{"type":"Ready","status":"False"}],
	    "containerStatuses":[{"name":"worker","ready":false,"restartCount":0,
	     "state":{"terminated":{"reason":"Error","exitCode":1}},"lastState":{}}]}}
	]}`, base.Add(-20*time.Minute).Format(time.RFC3339), leakToken, base.Add(-15*time.Minute).Format(time.RFC3339), base.Add(-12*time.Minute).Format(time.RFC3339))
	eventsBody := fmt.Sprintf(`{"kind":"EventList","apiVersion":"v1","metadata":{},"items":[
	  {"metadata":{"name":"media-event-1","namespace":"media","uid":"event-uid-1","creationTimestamp":%q},
	   "involvedObject":{"kind":"Pod","name":"media-api-6f8c","namespace":"media"},
	   "reason":"BackOff","type":"Warning","count":1,"eventTime":%q,
	   "message":"Back-off disk pressure on node-1.example.internal credential=%s"},
	  {"metadata":{"name":"media-event-2","namespace":"media","uid":"event-uid-2","creationTimestamp":%q},
	   "involvedObject":{"kind":"Pod","name":"media-api-6f8c","namespace":"media"},
	   "reason":"Killing","type":"Normal","count":1,"eventTime":%q,
	   "message":"Stopping container api"}
	]}`, base.Add(time.Second).Format(time.RFC3339), base.Format(time.RFC3339), leakToken,
		base.Add(2*time.Second).Format(time.RFC3339), base.Add(-time.Minute).Format(time.RFC3339))

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			nonGET.Add(1)
		}
		if strings.HasPrefix(r.URL.Path, "/apis/apps/v1/namespaces/media/replicasets/") {
			// The optional permission get on replicasets in apps is absent.
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/api/v1/namespaces/media/pods":
			_, _ = w.Write([]byte(podsBody))
		case "/api/v1/namespaces/edge/pods":
			if failEdge.Load() {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			_, _ = w.Write([]byte(emptyPods))
		case "/api/v1/namespaces/media/events":
			if r.URL.Query().Get("labelSelector") != "" {
				// An event has no pod label, so the API server selects none.
				_, _ = w.Write([]byte(emptyEvents))
				return
			}
			_, _ = w.Write([]byte(eventsBody))
		case "/api/v1/namespaces/edge/events":
			_, _ = w.Write([]byte(emptyEvents))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := fmt.Sprintf(`version: 1
limits:
  default_window: 15m
  max_incident_window: 3h
  source_cache_ttl: 0s
redact:
  - exact: %s
sources:
  kube:
    kind: kubernetes
    base_url: %s
services:
  - id: media
    display_name: Media
    sources:
      kubernetes:
        source: kube
        namespaces: [media, edge]
        page_limit: 2
        restart_warning: 2
        include_message: true
        event_retention: 1h
`, leakToken, upstream.URL)
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	client := mcp.NewClient(&mcp.Implementation{Name: "kubernetes-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v", err)
	}
	defer func() { _ = session.Close() }()

	statusRaw := executableE2ECall(t, ctx, session, "service_status", map[string]any{"service_id": "media"})
	var status executableE2EResponse
	executableE2EDecode(t, statusRaw, &status)
	executableE2EAssertSourceStatus(t, status.Sources, "kubernetes", "ok")
	if len(status.Items) != 3 {
		t.Fatalf("item count=%d, want three pods: %s", len(status.Items), statusRaw)
	}
	executableE2EAssertContains(t, statusRaw, "kubernetes pod running ready=true restarts=0",
		"kubernetes pod running ready=true restarts=3", "kubernetes pod failed ready=false restarts=0")
	for _, source := range status.Sources {
		if source.Kind != "kubernetes" {
			continue
		}
		if !source.Complete || source.Reason != "" {
			t.Fatalf("a complete pod read must be complete without a reason: %+v", source)
		}
	}
	for _, hidden := range []string{leakToken, "media-api-6f8c", "media-worker-1", "platform-team-text", "OOMKilled", "owner.example.internal"} {
		if strings.Contains(string(statusRaw), hidden) {
			t.Fatalf("the pod evidence shows %q: %s", hidden, statusRaw)
		}
	}

	window := map[string]any{
		"service_id": "media",
		"start":      base.Add(-2 * time.Hour).Format(time.RFC3339),
		"end":        base.Add(5 * time.Minute).Format(time.RFC3339),
	}
	incidentRaw := executableE2ECall(t, ctx, session, "incident_context", window)
	var incident executableE2EResponse
	executableE2EDecode(t, incidentRaw, &incident)
	executableE2EAssertSourceStatus(t, incident.Sources, "kubernetes", "ok")
	if len(incident.Items) != 2 {
		t.Fatalf("window item count=%d, want two events: %s", len(incident.Items), incidentRaw)
	}
	executableE2EAssertContains(t, incidentRaw, "kubernetes event warning reason=BackOff", "[REDACTED]", "Stopping container api")
	for _, source := range incident.Sources {
		if source.Kind != "kubernetes" {
			continue
		}
		if source.Complete || source.Reason != "retention_limited" {
			t.Fatalf("a window before the configured retention must be limited: %+v", source)
		}
	}
	if strings.Contains(string(incidentRaw), leakToken) {
		t.Fatalf("the event evidence shows the credential: %s", incidentRaw)
	}

	failEdge.Store(true)
	partialRaw := executableE2ECall(t, ctx, session, "service_status", map[string]any{"service_id": "media"})
	var partial executableE2EResponse
	executableE2EDecode(t, partialRaw, &partial)
	executableE2EAssertSourceStatus(t, partial.Sources, "kubernetes", "ok")
	if len(partial.Items) != 3 {
		t.Fatalf("a forbidden namespace loses the kept pods: %s", partialRaw)
	}
	for _, source := range partial.Sources {
		if source.Kind != "kubernetes" {
			continue
		}
		if source.Complete || source.Reason != "partial_fetch" {
			t.Fatalf("a forbidden namespace must make the read partial: %+v", source)
		}
	}

	// A local item trim stays visible, and it is not source loss.
	failEdge.Store(false)
	smallConfig := filepath.Join(t.TempDir(), "config-small.yaml")
	smallText := strings.Replace(configText, "  source_cache_ttl: 0s",
		"  source_cache_ttl: 0s\n  max_evidence_items: 2", 1)
	if err := os.WriteFile(smallConfig, []byte(smallText), 0o600); err != nil {
		t.Fatal(err)
	}
	smallCommand := exec.CommandContext(ctx, binary, "--config", smallConfig)
	smallSession, err := client.Connect(ctx, &mcp.CommandTransport{Command: smallCommand, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v", err)
	}
	defer func() { _ = smallSession.Close() }()
	smallRaw := executableE2ECall(t, ctx, smallSession, "service_status", map[string]any{"service_id": "media"})
	var small executableE2EResponse
	executableE2EDecode(t, smallRaw, &small)
	if !small.Truncated || len(small.Items) != 2 {
		t.Fatalf("truncated=%t items=%d, want a truncated read of two items: %s", small.Truncated, len(small.Items), smallRaw)
	}
	for _, source := range small.Sources {
		if source.Kind != "kubernetes" {
			continue
		}
		if source.Complete || !source.Truncated || !source.LocalTruncated || source.UpstreamTruncated {
			t.Fatalf("an item cap is a local truncation, not a source failure: %+v", source)
		}
	}

	// A label selector keeps the events of the selected pods only. An event of
	// another object can belong to a deleted pod, so the read is incomplete.
	selectorConfig := filepath.Join(t.TempDir(), "config-selector.yaml")
	selectorText := strings.Replace(configText, "        page_limit: 2", "        page_limit: 2\n        label_selector: app=media", 1)
	if err := os.WriteFile(selectorConfig, []byte(selectorText), 0o600); err != nil {
		t.Fatal(err)
	}
	eventsBody = strings.Replace(eventsBody, `"name":"media-api-6f8c"`, `"name":"database-0"`, 1)
	selectorCommand := exec.CommandContext(ctx, binary, "--config", selectorConfig)
	selectorSession, err := client.Connect(ctx, &mcp.CommandTransport{Command: selectorCommand, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v", err)
	}
	defer func() { _ = selectorSession.Close() }()
	selectorRaw := executableE2ECall(t, ctx, selectorSession, "incident_context", map[string]any{
		"service_id": "media",
		"start":      base.Add(-5 * time.Minute).Format(time.RFC3339),
		"end":        base.Add(5 * time.Minute).Format(time.RFC3339),
	})
	var selected executableE2EResponse
	executableE2EDecode(t, selectorRaw, &selected)
	if len(selected.Items) != 1 || !strings.Contains(string(selectorRaw), "reason=Killing") {
		t.Fatalf("item count=%d, want the event of the selected pod: %s", len(selected.Items), selectorRaw)
	}
	for _, source := range selected.Sources {
		if source.Kind == "kubernetes" && (source.Complete || source.Reason != "identity_unverified") {
			t.Fatalf("an event of another object must make the read incomplete: %+v", source)
		}
	}

	// A Deployment is not a direct owner of a pod. The adapter reads the
	// ReplicaSet of the pod by name to find the Deployment. Without get on
	// replicasets in apps the read keeps the pod scope and states the cause.
	podsBody = strings.Replace(podsBody, `"labels":{"app":"media"}`,
		`"labels":{"app":"media"},"ownerReferences":[{"kind":"ReplicaSet","name":"media-api-6f8c"}]`, 1)
	eventsBody = strings.Replace(eventsBody, `"involvedObject":{"kind":"Pod","name":"database-0","namespace":"media"}`,
		`"involvedObject":{"kind":"Deployment","name":"media-api","namespace":"media"}`, 1)
	rbacRaw := executableE2ECall(t, ctx, selectorSession, "incident_context", map[string]any{
		"service_id": "media",
		"start":      base.Add(-5 * time.Minute).Format(time.RFC3339),
		"end":        base.Add(5 * time.Minute).Format(time.RFC3339),
	})
	var rbac executableE2EResponse
	executableE2EDecode(t, rbacRaw, &rbac)
	if len(rbac.Items) != 1 || !strings.Contains(string(rbacRaw), "reason=Killing") {
		t.Fatalf("item count=%d, want the event of the selected pod: %s", len(rbac.Items), rbacRaw)
	}
	for _, source := range rbac.Sources {
		if source.Kind != "kubernetes" {
			continue
		}
		if source.Complete || source.Reason != "identity_unverified" {
			t.Fatalf("a refused optional permission keeps the present reason: %+v", source)
		}
		if !strings.Contains(source.Error, "replicasets") {
			t.Fatalf("the outcome does not state the missing permission: %+v", source)
		}
	}

	if nonGET.Load() != 0 {
		t.Fatalf("the upstream received %d non-GET requests", nonGET.Load())
	}
}
