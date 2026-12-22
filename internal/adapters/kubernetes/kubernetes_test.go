package kubernetes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// readTime is the fixed source clock of these tests.
var readTime = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

// hostileValue is a label and annotation value that no item may show.
const hostileValue = "example.invalid/owner=ops-sentinel-7761"

// kubernetesClient is a client with a fixed clock and a real redactor.
type fixture struct {
	client *Client
	mu     sync.Mutex
	calls  []string
}

// serve starts a local API server and records the method and URI of each call.
func serve(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *fixture {
	t.Helper()
	f := &fixture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.calls = append(f.calls, r.Method+" "+r.URL.RequestURI())
		f.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	hc := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, Now: func() time.Time { return readTime }})
	if err := hc.RegisterDestination("cluster", server.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	f.client = &Client{HTTP: hc, DestName: "cluster", Redact: engine, Now: func() time.Time { return readTime }}
	return f
}

// requests gives a copy of the recorded call lines.
func (f *fixture) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.calls...)
}

// podList builds one ListMeta envelope around pod objects.
func podList(continueToken string, pods ...string) string {
	metadata := `{}`
	if continueToken != "" {
		metadata = `{"continue":"` + continueToken + `"}`
	}
	return `{"kind":"PodList","metadata":` + metadata + `,"items":[` + strings.Join(pods, ",") + `]}`
}

// eventList builds one ListMeta envelope around event objects.
func eventList(continueToken string, events ...string) string {
	metadata := `{}`
	if continueToken != "" {
		metadata = `{"continue":"` + continueToken + `"}`
	}
	return `{"kind":"EventList","metadata":` + metadata + `,"items":[` + strings.Join(events, ",") + `]}`
}

// pod builds one pod object with two labels and one annotation.
func pod(namespace, name, phase, status string) string {
	return `{"metadata":{"name":"` + name + `","namespace":"` + namespace + `",` +
		`"uid":"urn:kubernetes:pod:` + name + `","creationTimestamp":"2026-12-20T08:00:00Z",` +
		`"labels":{"app":"media","tier":"backend"},` +
		`"annotations":{"example.internal/owner":"` + hostileValue + `","example.invalid/note":"` + hostileValue + `"}},` +
		`"status":{"phase":"` + phase + `",` + status + `}}`
}

// runningStatus is one ready container without a restart.
const runningStatus = `"conditions":[{"type":"Ready","status":"True"}],` +
	`"containerStatuses":[{"name":"app","ready":true,"restartCount":0,"state":{"running":{"startedAt":"2026-12-20T08:00:05Z"}}}]`

// event builds one core v1 event object.
func event(name, eventType, reason, eventTime, lastTimestamp, firstTimestamp, storedAt, message string) string {
	fields := []string{
		`"metadata":{"name":"` + name + `","namespace":"media","uid":"urn:kubernetes:event:` + name + `","creationTimestamp":"` + storedAt + `"}`,
		`"involvedObject":{"kind":"Pod","name":"media-api-1","namespace":"media"}`,
		`"type":"` + eventType + `"`,
		`"reason":"` + reason + `"`,
		`"message":"` + message + `"`,
		`"count":1`,
	}
	if eventTime != "" {
		fields = append(fields, `"eventTime":"`+eventTime+`"`)
	}
	if lastTimestamp != "" {
		fields = append(fields, `"lastTimestamp":"`+lastTimestamp+`"`)
	}
	if firstTimestamp != "" {
		fields = append(fields, `"firstTimestamp":"`+firstTimestamp+`"`)
	}
	return `{` + strings.Join(fields, ",") + `}`
}

// status answers one Kubernetes error body.
func status(w http.ResponseWriter, code int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":` + itoa(code) + `}`))
}

func itoa(value int) string {
	return strings.TrimSpace(strings.ReplaceAll(jsonNumber(value), "\"", ""))
}

func jsonNumber(value int) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func TestSnapshotReadsOneListForEachNamespace(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/namespaces/media/pods":
			_, _ = w.Write([]byte(podList("", pod("media", "media-api-1", "Running", runningStatus))))
		case "/api/v1/namespaces/edge/pods":
			_, _ = w.Write([]byte(podList("", pod("edge", "edge-api-1", "Pending",
				`"containerStatuses":[{"name":"app","ready":false,"restartCount":0,"state":{"waiting":{"reason":"ContainerCreating"}}}]`))))
		default:
			http.NotFound(w, r)
		}
	})
	res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media", "edge"}}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %d, want one pod for each namespace", len(res.Items))
	}
	if res.Partial || res.Truncated {
		t.Fatalf("result = %#v, want a complete read", res)
	}
	calls := f.requests()
	if len(calls) != 2 {
		t.Fatalf("requests = %v, want one list for each namespace", calls)
	}
	for _, want := range []string{"GET /api/v1/namespaces/media/pods?", "GET /api/v1/namespaces/edge/pods?"} {
		if !strings.HasPrefix(calls[0], want) && !strings.HasPrefix(calls[1], want) {
			t.Fatalf("requests = %v, want %s", calls, want)
		}
	}
	for _, call := range calls {
		if strings.HasPrefix(call, "GET /api/v1/pods") {
			t.Fatalf("the read uses a cluster-wide list: %s", call)
		}
		if !strings.Contains(call, "limit=") {
			t.Fatalf("the list carries no page limit: %s", call)
		}
	}
	severity := map[string]evidence.Severity{}
	for _, item := range res.Items {
		if item.Kind != evidence.KindResourceState {
			t.Fatalf("kind = %q, want a resource state", item.Kind)
		}
		if item.Source != Kind {
			t.Fatalf("source = %q", item.Source)
		}
		if item.SourceID == "" || item.Summary == "" {
			t.Fatalf("item without identity or summary: %#v", item)
		}
		if item.RedactionsApplied != 0 {
			t.Fatalf("a pod state reports %d redactions, want none", item.RedactionsApplied)
		}
		state, _ := item.Attributes["state"].(string)
		severity[state] = item.Severity
	}
	if severity["running"] != evidence.SeverityInfo {
		t.Fatalf("a ready running pod has severity %q, want info", severity["running"])
	}
	if severity["pending"] != evidence.SeverityWarning {
		t.Fatalf("a pending pod has severity %q, want warning", severity["pending"])
	}
}

func TestSnapshotKeepsPodTextOutOfTheEvidence(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(podList("", pod("media", "media-api-7d9f8c6b5-x2k4q", "Running", runningStatus))))
	})
	res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, 100)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(res.Items)
	if err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"media-api-7d9f8c6b5-x2k4q", hostileValue, "urn:kubernetes:pod:", "media", "backend", "tier"} {
		if strings.Contains(string(raw), leaked) {
			t.Fatalf("the evidence shows %q: %s", leaked, raw)
		}
	}
	if got := res.Items[0].Attributes["labels_dropped"]; got != 2 {
		t.Fatalf("labels_dropped = %v, want 2", got)
	}
	if got := res.Items[0].Attributes["annotations_dropped"]; got != 2 {
		t.Fatalf("annotations_dropped = %v, want 2", got)
	}
}

func TestSnapshotMapsContainerStateToAClosedSet(t *testing.T) {
	body := pod("media", "media-worker-1", "Running",
		`"conditions":[{"type":"Ready","status":"False"}],`+
			`"containerStatuses":[{"name":"app","ready":false,"restartCount":7,`+
			`"state":{"waiting":{"reason":"CrashLoopBackOff","message":"`+hostileValue+`"}},`+
			`"lastState":{"terminated":{"exitCode":137,"reason":"OOMKilled","message":"`+hostileValue+`","finishedAt":"2026-12-22T10:00:00Z"}}}]`)
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(podList("", body)))
	})
	res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d", len(res.Items))
	}
	item := res.Items[0]
	checks := map[string]any{
		"state":           "running",
		"restart_count":   7,
		"restarting":      true,
		"restart_reason":  "oomkilled",
		"waiting_reason":  "crashloopbackoff",
		"exit_code":       137,
		"ready":           false,
		"container_count": 1,
	}
	for key, want := range checks {
		if got := item.Attributes[key]; got != want {
			t.Fatalf("%s = %#v, want %#v", key, got, want)
		}
	}
	if item.Severity != evidence.SeverityWarning {
		t.Fatalf("severity = %q, want warning for a pod that is not ready", item.Severity)
	}
	raw, _ := json.Marshal(res.Items)
	for _, leaked := range []string{hostileValue, "OOMKilled", "CrashLoopBackOff", "media-worker-1"} {
		if strings.Contains(string(raw), leaked) {
			t.Fatalf("the evidence shows %q: %s", leaked, raw)
		}
	}
	if !strings.Contains(item.Summary, "restarts=7") {
		t.Fatalf("summary = %q, want the restart count", item.Summary)
	}
}

func TestSnapshotMapsAnUnknownReasonToUnknown(t *testing.T) {
	body := pod("media", "media-api-2", "Running",
		`"containerStatuses":[{"name":"app","ready":false,"restartCount":1,`+
			`"state":{"waiting":{"reason":"SomeFutureReason"}},`+
			`"lastState":{"terminated":{"exitCode":2,"reason":"SomeFutureTermination"}}}]`)
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(podList("", body)))
	})
	res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Items[0].Attributes["waiting_reason"]; got != "unknown" {
		t.Fatalf("waiting_reason = %v, want unknown", got)
	}
	if got := res.Items[0].Attributes["restart_reason"]; got != "unknown" {
		t.Fatalf("restart_reason = %v, want unknown", got)
	}
}

// TestSnapshotSeparatesTheTerminationReasonFromTheRestartReason detects a
// restart reason on a container that did not restart.
func TestSnapshotSeparatesTheTerminationReasonFromTheRestartReason(t *testing.T) {
	cases := map[string]struct {
		phase  string
		status string
		want   map[string]any
	}{
		"restarted container": {
			phase: "Running",
			status: `"containerStatuses":[{"name":"app","ready":true,"restartCount":2,"state":{"running":{}},` +
				`"lastState":{"terminated":{"exitCode":137,"reason":"OOMKilled"}}}]`,
			want: map[string]any{"restart_reason": "oomkilled", "termination_reason": nil, "exit_code": 137},
		},
		"ended container": {
			phase: "Succeeded",
			status: `"containerStatuses":[{"name":"app","ready":false,"restartCount":0,` +
				`"state":{"terminated":{"exitCode":1,"reason":"Error"}}}]`,
			want: map[string]any{"restart_reason": nil, "termination_reason": "error", "exit_code": 1, "restarting": false},
		},
		"completed init container": {
			phase: "Running",
			status: `"initContainerStatuses":[{"name":"setup","restartCount":0,` +
				`"state":{"terminated":{"exitCode":0,"reason":"Completed"}}}],` +
				`"containerStatuses":[{"name":"app","ready":true,"restartCount":0,"state":{"running":{}}}]`,
			want: map[string]any{"restart_reason": nil, "termination_reason": nil, "exit_code": nil, "init_container": nil},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(podList("", pod("media", "media-job-1", tc.phase, tc.status))))
			})
			res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Items) != 1 {
				t.Fatalf("items = %d", len(res.Items))
			}
			for key, want := range tc.want {
				if got := res.Items[0].Attributes[key]; got != want {
					t.Errorf("%s = %v, want %v", key, got, want)
				}
			}
		})
	}
}

func TestSnapshotRaisesSeverityAtTheConfiguredRestartThreshold(t *testing.T) {
	body := pod("media", "media-api-3", "Running", `"conditions":[{"type":"Ready","status":"True"}],`+
		`"containerStatuses":[{"name":"app","ready":true,"restartCount":5,`+
		`"lastState":{"terminated":{"exitCode":0,"reason":"Completed","finishedAt":"2026-12-22T09:00:00Z"}}}]`)
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(podList("", body)))
	})
	below, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}, RestartWarning: 6}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if below.Items[0].Severity != evidence.SeverityInfo {
		t.Fatalf("severity below the threshold = %q, want info", below.Items[0].Severity)
	}
	at, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}, RestartWarning: 5}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if at.Items[0].Severity != evidence.SeverityWarning {
		t.Fatalf("severity at the threshold = %q, want warning", at.Items[0].Severity)
	}
	if got := at.Items[0].Attributes["restart_reason"]; got != "completed" {
		t.Fatalf("restart_reason = %v", got)
	}
}

func TestSnapshotFollowsContinueWithTheConfiguredBounds(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("continue") == "page-2" {
			_, _ = w.Write([]byte(podList("", pod("media", "media-api-2", "Running", runningStatus))))
			return
		}
		_, _ = w.Write([]byte(podList("page-2", pod("media", "media-api-1", "Running", runningStatus))))
	})
	res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}, LabelSelector: "app=media", PageLimit: 50}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %d, want the records of both pages", len(res.Items))
	}
	calls := f.requests()
	if len(calls) != 2 {
		t.Fatalf("requests = %v, want two pages", calls)
	}
	if !strings.Contains(calls[0], "limit=50") || !strings.Contains(calls[0], "labelSelector=app%3Dmedia") {
		t.Fatalf("first request = %s, want the configured page limit and selector", calls[0])
	}
	if !strings.Contains(calls[1], "continue=page-2") {
		t.Fatalf("second request = %s, want the continue token", calls[1])
	}
}

func TestSnapshotRestartsOnceOnAnExpiredToken(t *testing.T) {
	var f *fixture
	f = serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("continue") {
		case "expired":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte(`{"kind":"Status","status":"Failure","reason":"Expired","code":410}`))
		case "fresh":
			_, _ = w.Write([]byte(podList("", pod("media", "media-api-2", "Running", runningStatus))))
		default:
			token := "expired"
			if len(f.requests()) > 2 {
				token = "fresh"
			}
			_, _ = w.Write([]byte(podList(token, pod("media", "media-api-1", "Running", runningStatus))))
		}
	})
	res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, 100)
	if err != nil {
		t.Fatalf("an expired token must not fail the read: %v", err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %d, want both pages after the restart", len(res.Items))
	}
	if res.PaginationUnverified {
		t.Fatal("a successful restart leaves the pagination verified")
	}
	if got := len(f.requests()); got != 4 {
		t.Fatalf("requests = %d, want two pages, one expired token, and a restart", got)
	}
}

func TestSnapshotReportsAnotherExpiredTokenAsUnverified(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("continue") != "" {
			w.WriteHeader(http.StatusGone)
			_, _ = w.Write([]byte(`{"kind":"Status","status":"Failure","reason":"Expired","code":410}`))
			return
		}
		_, _ = w.Write([]byte(podList("expired", pod("media", "media-api-1", "Running", runningStatus))))
	})
	res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, 100)
	if err != nil {
		t.Fatalf("a second expiry is a partial read, not an error: %v", err)
	}
	if !res.PaginationUnverified {
		t.Fatal("a second expired token must leave the pagination unverified")
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d, want the records of the pages that were read", len(res.Items))
	}
}

func TestSnapshotStopsAtThePageLimit(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(podList("more", pod("media", "media-api-1", "Running", runningStatus))))
	})
	res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, 100)
	if err != nil {
		t.Fatalf("the page limit must not fail the read: %v", err)
	}
	if !res.PaginationUnverified {
		t.Fatal("a list that never ends must leave the pagination unverified")
	}
	if got := len(f.requests()); got != pagesMaxPerList {
		t.Fatalf("requests = %d, want the page limit of %d", got, pagesMaxPerList)
	}
	if len(res.Items) != pagesMaxPerList {
		t.Fatalf("items = %d, want one record for each page", len(res.Items))
	}
}

func TestSnapshotReportsAForbiddenNamespaceAsPartial(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/edge/") {
			status(w, http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(podList("", pod("media", "media-api-1", "Running", runningStatus))))
	})
	res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media", "edge"}}, 100)
	if err != nil {
		t.Fatalf("one forbidden namespace must keep the other evidence: %v", err)
	}
	if !res.Partial {
		t.Fatal("a forbidden namespace must leave the read partial")
	}
	if res.Forbidden != 1 {
		t.Fatalf("forbidden = %d, want 1", res.Forbidden)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d, want the media pod", len(res.Items))
	}
}

func TestSnapshotFailsWhenNoNamespaceIsReadable(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		status(w, http.StatusForbidden)
	})
	res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, 100)
	if err == nil {
		t.Fatal("a refused namespace with no other evidence must fail the read")
	}
	if len(res.Items) != 0 {
		t.Fatalf("items = %d, want none", len(res.Items))
	}
	if got := len(f.requests()); got != 1 {
		t.Fatalf("requests = %d, want one refused list", got)
	}
}

func TestSnapshotStopsOnABadCredential(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		status(w, http.StatusUnauthorized)
	})
	if _, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media", "edge"}}, 100); err == nil {
		t.Fatal("a refused credential must fail the read")
	}
	if got := len(f.requests()); got != 1 {
		t.Fatalf("requests = %d, want one request and no retry for the other namespace", got)
	}
}

func TestSnapshotDiscardsARecordWithoutIdentity(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(podList("", pod("media", "media-api-1", "Running", runningStatus),
			`{"metadata":{"namespace":"media"},"status":{"phase":"Running"}}`, `7`)))
	})
	res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d, want the one valid record", len(res.Items))
	}
	if res.Discarded != 2 {
		t.Fatalf("discarded = %d, want 2", res.Discarded)
	}
}

func TestSnapshotBoundsTheRecords(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(podList("", pod("media", "media-api-1", "Running", runningStatus),
			pod("media", "media-api-2", "Running", runningStatus), pod("media", "media-api-3", "Running", runningStatus))))
	})
	res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 2 {
		t.Fatalf("items = %d, want the bound", len(res.Items))
	}
	if !res.Truncated {
		t.Fatal("a cut record list must report the truncation")
	}
}

func TestSnapshotKeepsATerminatingPod(t *testing.T) {
	body := `{"metadata":{"name":"media-api-4","namespace":"media","uid":"urn:kubernetes:pod:media-api-4",` +
		`"creationTimestamp":"2026-12-20T08:00:00Z","deletionTimestamp":"2026-12-22T11:59:00Z","deletionGracePeriodSeconds":30},` +
		`"status":{"phase":"Running",` + runningStatus + `}}`
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(podList("", body)))
	})
	res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d", len(res.Items))
	}
	if got := res.Items[0].Attributes["terminating"]; got != true {
		t.Fatalf("terminating = %v, want true", got)
	}
	if got := res.Items[0].Attributes["state"]; got != "running" {
		t.Fatalf("state = %v, want the phase", got)
	}
	raw, _ := json.Marshal(res.Items)
	if strings.Contains(string(raw), "deleted") {
		t.Fatalf("the evidence claims a deletion: %s", raw)
	}
}

func TestWindowKeepsTheEventTimeApartFromTheStoredTime(t *testing.T) {
	body := eventList("", event("media-api-1.17a1", "Warning", "BackOff",
		"2026-12-22T11:40:00.500000Z", "2026-12-22T11:40:00Z", "2026-12-22T11:39:00Z",
		"2026-12-22T11:40:01Z", "back-off restarting the container"))
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	res, err := f.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}, EventRetention: 2 * time.Hour},
		readTime.Add(-3*time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d", len(res.Items))
	}
	item := res.Items[0]
	want := time.Date(2026, 12, 22, 11, 40, 0, 500000000, time.UTC)
	if !item.ObservedAt.Equal(want) {
		t.Fatalf("observed at = %s, want the event time %s", item.ObservedAt, want)
	}
	if !item.RetrievedAt.Equal(readTime) {
		t.Fatalf("retrieved at = %s, want the read time %s", item.RetrievedAt, readTime)
	}
	if got := item.Attributes["observed_at_field"]; got != "eventTime" {
		t.Fatalf("observed_at_field = %v", got)
	}
	if got := item.Attributes["stored_at"]; got != "2026-12-22T11:40:01Z" {
		t.Fatalf("stored_at = %v, want the creation time of the record", got)
	}
	if got := item.Attributes["event_type"]; got != "warning" {
		t.Fatalf("event_type = %v", got)
	}
	if item.Kind != evidence.KindEvent {
		t.Fatalf("kind = %q, want an event", item.Kind)
	}
	if item.Severity != evidence.SeverityWarning {
		t.Fatalf("severity = %q", item.Severity)
	}
	if got := item.Attributes["source_time_known"]; got != true {
		t.Fatalf("source_time_known = %v", got)
	}
	if !strings.Contains(item.Summary, "reason=BackOff") {
		t.Fatalf("summary = %q", item.Summary)
	}
}

func TestWindowFallsBackToTheOlderTimeFields(t *testing.T) {
	cases := map[string]struct {
		body  string
		field string
		want  time.Time
	}{
		"last timestamp": {
			body:  event("a", "Normal", "Pulled", "", "2026-12-22T11:30:00Z", "2026-12-22T11:20:00Z", "2026-12-22T11:30:01Z", "pulled"),
			field: "lastTimestamp", want: time.Date(2026, 12, 22, 11, 30, 0, 0, time.UTC),
		},
		"first timestamp": {
			body:  event("b", "Normal", "Pulled", "", "", "2026-12-22T11:20:00Z", "2026-12-22T11:30:01Z", "pulled"),
			field: "firstTimestamp", want: time.Date(2026, 12, 22, 11, 20, 0, 0, time.UTC),
		},
		"creation timestamp": {
			body:  event("c", "Normal", "Pulled", "", "", "", "2026-12-22T11:30:01Z", "pulled"),
			field: "creationTimestamp", want: time.Date(2026, 12, 22, 11, 30, 1, 0, time.UTC),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := serve(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(eventList("", tc.body)))
			})
			res, err := f.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}, EventRetention: 2 * time.Hour},
				readTime.Add(-3*time.Hour), readTime)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Items) != 1 {
				t.Fatalf("items = %d", len(res.Items))
			}
			if got := res.Items[0].Attributes["observed_at_field"]; got != tc.field {
				t.Fatalf("observed_at_field = %v, want %s", got, tc.field)
			}
			if !res.Items[0].ObservedAt.Equal(tc.want) {
				t.Fatalf("observed at = %s, want %s", res.Items[0].ObservedAt, tc.want)
			}
		})
	}
}

func TestWindowDropsAnEventOutsideTheWindow(t *testing.T) {
	body := eventList("",
		event("inside", "Warning", "FailedScheduling", "2026-12-22T11:00:00Z", "", "", "2026-12-22T11:00:01Z", "no node"),
		event("before", "Warning", "FailedScheduling", "2026-12-22T06:00:00Z", "", "", "2026-12-22T06:00:01Z", "no node"))
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	res, err := f.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}, EventRetention: 4 * time.Hour},
		readTime.Add(-2*time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d, want only the event inside the window", len(res.Items))
	}
	if res.RetentionLimited {
		t.Fatalf("a window inside the configured retention must be complete: %#v", res)
	}
}

func TestWindowReportsAnUnknownRetention(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(eventList("")))
	})
	res, err := f.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}},
		readTime.Add(-2*time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if !res.RetentionLimited {
		t.Fatal("a window without a configured retention cannot prove coverage")
	}
	f2 := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(eventList("")))
	})
	wide, err := f2.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}, EventRetention: time.Hour},
		readTime.Add(-4*time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if !wide.RetentionLimited {
		t.Fatal("a window that is wider than the retention cannot prove coverage")
	}
}

func TestWindowRedactsTheMessageOnlyWhenTheBindingAllowsIt(t *testing.T) {
	body := eventList("", event("msg", "Warning", "BackOff", "2026-12-22T11:00:00Z", "", "", "2026-12-22T11:00:01Z",
		"token=abc123secret and "+hostileValue))
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	closed, err := f.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}, EventRetention: 2 * time.Hour},
		readTime.Add(-time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := closed.Items[0].Attributes["message"]; ok {
		t.Fatal("a binding without include_message shows free text")
	}
	if got := closed.Items[0].Attributes["message_dropped"]; got != true {
		t.Fatalf("message_dropped = %v, want true", got)
	}
	open, err := f.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}, EventRetention: 2 * time.Hour, IncludeMessage: true},
		readTime.Add(-time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	message, _ := open.Items[0].Attributes["message"].(string)
	if message == "" {
		t.Fatal("an opted-in message is missing")
	}
	if strings.Contains(message, "abc123secret") {
		t.Fatalf("the message keeps the secret: %q", message)
	}
	if closed.Items[0].RedactionsApplied != 0 {
		t.Fatalf("a read without a message reports %d redactions", closed.Items[0].RedactionsApplied)
	}
	if open.Items[0].RedactionsApplied == 0 {
		t.Fatal("a redacted message must count its redactions")
	}
}

func TestWindowBoundsTheMessage(t *testing.T) {
	long := strings.Repeat("x", messageMax*4)
	body := eventList("", event("long", "Warning", "BackOff", "2026-12-22T11:00:00Z", "", "", "2026-12-22T11:00:01Z", long))
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	res, err := f.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}, EventRetention: 2 * time.Hour, IncludeMessage: true},
		readTime.Add(-time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	message, _ := res.Items[0].Attributes["message"].(string)
	if len(message) > messageMax {
		t.Fatalf("message length = %d, want at most %d", len(message), messageMax)
	}
	if !res.Items[0].Truncated {
		t.Fatal("a cut message must mark the item truncated")
	}
}

func TestWindowReportsAnEventWithoutAnyTime(t *testing.T) {
	body := eventList("", `{"metadata":{"name":"timeless","namespace":"media","uid":"urn:kubernetes:event:timeless"},"type":"Warning","reason":"BackOff"}`)
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	res, err := f.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}, EventRetention: 2 * time.Hour},
		readTime.Add(-time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 0 {
		t.Fatalf("items = %d, want the undated event dropped", len(res.Items))
	}
	if res.UnknownTime != 1 {
		t.Fatalf("unknown time = %d, want 1", res.UnknownTime)
	}
}

func TestWindowReportsAFailedPageAsPartial(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("continue") == "page-2" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"kind":"Status","status":"Failure","code":500}`))
			return
		}
		_, _ = w.Write([]byte(eventList("page-2",
			event("a", "Warning", "BackOff", "2026-12-22T11:00:00Z", "", "", "2026-12-22T11:00:01Z", "back-off"))))
	})
	res, err := f.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}, EventRetention: 2 * time.Hour},
		readTime.Add(-time.Hour), readTime)
	if err != nil {
		t.Fatalf("a failed page must keep the pages that were read: %v", err)
	}
	if !res.Partial {
		t.Fatal("a failed page must leave the read partial")
	}
	if len(res.Items) != 1 {
		t.Fatalf("items = %d", len(res.Items))
	}
}

func TestWindowFailsOnAnErrorStatus(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"kind":"Status","status":"Failure","code":500}`))
	})
	if _, err := f.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}, EventRetention: 2 * time.Hour},
		readTime.Add(-time.Hour), readTime); err == nil {
		t.Fatal("an error status on the first page must fail the read")
	}
}

func TestWindowUsesTheSeriesCount(t *testing.T) {
	body := eventList("", `{"metadata":{"name":"series","namespace":"media","uid":"urn:kubernetes:event:series","creationTimestamp":"2026-12-22T11:00:01Z"},`+
		`"type":"Warning","reason":"Unhealthy","count":1,"series":{"count":12,"lastObservedTime":"2026-12-22T11:30:00Z"},`+
		`"eventTime":"2026-12-22T11:00:00Z"}`)
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	})
	res, err := f.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}, EventRetention: 2 * time.Hour},
		readTime.Add(-time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Items[0].Attributes["count"]; got != 12 {
		t.Fatalf("count = %v, want the series count", got)
	}
}

func TestWindowUsesOnlyGet(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(eventList("")))
	})
	if _, err := f.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}, EventRetention: time.Hour},
		readTime.Add(-time.Hour), readTime); err != nil {
		t.Fatal(err)
	}
	if _, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, 100); err != nil {
		t.Fatal(err)
	}
	for _, call := range f.requests() {
		if !strings.HasPrefix(call, "GET ") {
			t.Fatalf("the adapter sent %s", call)
		}
	}
}
