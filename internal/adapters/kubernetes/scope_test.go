package kubernetes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
)

// eventFor builds one event of the given object at 11:30.
func eventFor(name, kind, object string) string {
	return `{"metadata":{"name":"` + name + `"},"type":"Warning","reason":"` + name + `","eventTime":"2026-12-22T11:30:00Z",` +
		`"involvedObject":{"kind":"` + kind + `","name":"` + object + `"}}`
}

func reasons(res Result) string {
	var out []string
	for _, item := range res.Items {
		out = append(out, item.Attributes["reason"].(string))
	}
	return strings.Join(out, " ")
}

// TestWindowScopesTheEventsWithTheSelectedPods detects an event list that uses
// the pod selector. An event has no pod label, so the server would give an
// empty list.
func TestWindowScopesTheEventsWithTheSelectedPods(t *testing.T) {
	selected := `{"metadata":{"name":"media-1","ownerReferences":[{"kind":"ReplicaSet","name":"media"}]},"status":{"phase":"Running"}}`
	events := []string{eventFor("own", "Pod", "media-1"), eventFor("owner", "ReplicaSet", "media")}
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		selector := r.URL.Query().Get("labelSelector")
		if strings.HasSuffix(r.URL.Path, "/pods") {
			if selector != "app=media" {
				t.Errorf("the pod list has selector %q", selector)
			}
			_, _ = w.Write([]byte(podList("", selected)))
			return
		}
		if selector != "" {
			_, _ = w.Write([]byte(eventList("")))
			return
		}
		_, _ = w.Write([]byte(eventList("", events...)))
	})
	read := func() Result {
		t.Helper()
		res, err := f.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}, LabelSelector: "app=media", EventRetention: 2 * time.Hour},
			readTime.Add(-time.Hour), readTime)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := read()
	if got := reasons(res); got != "own owner" || res.Unattributed != 0 {
		t.Fatalf("reasons %q unattributed %d, want the events of the pod and of its owner", got, res.Unattributed)
	}
	if got := len(f.requests()); got != 3 {
		t.Fatalf("requests=%d, want one pod list, one ReplicaSet get, and one event list", got)
	}
	// Another workload object is not certain. It can be the service without a
	// current pod, so the read cannot claim full coverage. A kind outside the
	// known workload set can concern the service too, so it stays uncertain.
	events = append(events, eventFor("other", "Pod", "database-0"), eventFor("kind", "Service", "media-1"))
	res = read()
	if got := reasons(res); got != "own owner" || res.Unattributed != 2 || res.OtherObjects != 0 {
		t.Fatalf("reasons %q unattributed %d other %d", got, res.Unattributed, res.OtherObjects)
	}
}

// TestWindowFailsWhenTheSelectedPodsAreForbidden detects events without a scope.
func TestWindowFailsWhenTheSelectedPodsAreForbidden(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/pods") {
			status(w, http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(eventList("", eventFor("own", "Pod", "media-1"))))
	})
	if _, err := f.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}, LabelSelector: "app=media"},
		readTime.Add(-time.Hour), readTime); err == nil {
		t.Fatal("a refused pod list must fail the scoped event read")
	}
}

// TestWindowDatesARepeatedEvent detects an active series that falls outside the
// window, because eventTime is only the first observation.
func TestWindowDatesARepeatedEvent(t *testing.T) {
	series := `{"metadata":{"name":"series"},"type":"Warning","reason":"Unhealthy","eventTime":"2026-12-22T08:00:00Z",` +
		`"series":{"count":12,"lastObservedTime":"2026-12-22T11:30:00Z"}}`
	old := `{"metadata":{"name":"old"},"type":"Warning","reason":"Unhealthy","count":3,"eventTime":null,` +
		`"firstTimestamp":"2026-12-22T08:00:00Z","lastTimestamp":"2026-12-22T11:30:00Z"}`
	at := func(hour, minute int) time.Time { return time.Date(2026, 12, 22, hour, minute, 0, 0, time.UTC) }
	for name, tc := range map[string]struct {
		body, field        string
		start, end, wanted time.Time
		partial            bool
	}{
		"series last":  {series, "series.lastObservedTime", at(11, 0), at(12, 0), at(11, 30), false},
		"series first": {series, "eventTime", at(7, 0), at(9, 0), at(8, 0), false},
		"series span":  {series, "", at(9, 0), at(10, 0), time.Time{}, true},
		"old first":    {old, "firstTimestamp", at(7, 0), at(9, 0), at(8, 0), false},
		"series after": {series, "", at(6, 0), at(7, 0), time.Time{}, false},
	} {
		f := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(eventList("", tc.body))) })
		res, err := f.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}, EventRetention: 24 * time.Hour}, tc.start, tc.end)
		if err != nil {
			t.Fatal(err)
		}
		if res.Partial != tc.partial || (len(res.Items) == 1) != (tc.field != "") {
			t.Errorf("%s: partial=%t items=%d", name, res.Partial, len(res.Items))
			continue
		}
		if tc.field != "" && (!res.Items[0].ObservedAt.Equal(tc.wanted) || res.Items[0].Attributes["observed_at_field"] != tc.field) {
			t.Errorf("%s: observed_at %s from %v", name, res.Items[0].ObservedAt, res.Items[0].Attributes["observed_at_field"])
		}
	}
}

// TestWindowCountsASingleEvent uses an event of the new API, which has no count.
func TestWindowCountsASingleEvent(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(eventList("", eventFor("single", "Pod", "media-1"))))
	})
	res, err := f.client.Window(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, readTime.Add(-time.Hour), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Items[0].Attributes["count"]; got != 1 {
		t.Fatalf("count = %v, want 1", got)
	}
}

// TestSnapshotTakesOneFailureFromOneContainer detects an exit code and a reason
// of two containers, and a pod that fails in an init container.
func TestSnapshotTakesOneFailureFromOneContainer(t *testing.T) {
	for name, tc := range map[string]struct {
		status string
		want   map[string]any
	}{
		"two containers": {
			`"containerStatuses":[{"name":"a","lastState":{"terminated":{"exitCode":0}}},` +
				`{"name":"b","lastState":{"terminated":{"exitCode":137,"reason":"OOMKilled"}}}]`,
			map[string]any{"exit_code": 137, "termination_reason": "oomkilled", "restart_reason": nil, "waiting_reason": nil, "init_container": nil},
		},
		"current state": {
			`"containerStatuses":[{"name":"a","state":{"terminated":{"exitCode":1,"reason":"Error"}},"lastState":{"terminated":{"exitCode":137,"reason":"OOMKilled"}}}]`,
			map[string]any{"exit_code": 1, "termination_reason": "error", "restart_reason": nil},
		},
		"init failure": {
			`"initContainerStatuses":[{"name":"i","restartCount":4,"state":{"waiting":{"reason":"CrashLoopBackOff"}},"lastState":{"terminated":{"exitCode":2,"reason":"Error"}}}],` +
				`"containerStatuses":[{"name":"a","state":{"waiting":{"reason":"PodInitializing"}}}]`,
			map[string]any{"exit_code": 2, "restart_reason": "error", "waiting_reason": "crashloopbackoff", "init_container": true},
		},
		"init image": {
			`"initContainerStatuses":[{"name":"i","state":{"waiting":{"reason":"ImagePullBackOff"}}}],` +
				`"containerStatuses":[{"name":"a","state":{"waiting":{"reason":"PodInitializing"}}}]`,
			map[string]any{"exit_code": nil, "waiting_reason": "imagepullbackoff", "init_container": true},
		},
		"init done": {
			`"initContainerStatuses":[{"name":"i","state":{"terminated":{"exitCode":0,"reason":"Completed"}},"lastState":{"terminated":{"exitCode":2,"reason":"Error"}}}],` +
				`"containerStatuses":[{"name":"a","ready":true,"state":{"running":{}}}]`,
			map[string]any{"exit_code": nil, "restart_reason": nil, "init_container": nil},
		},
	} {
		f := serve(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(podList("", pod("media", "media-1", "Pending", tc.status))))
		})
		res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, 10)
		if err != nil {
			t.Fatal(err)
		}
		for key, want := range tc.want {
			if got := res.Items[0].Attributes[key]; got != want {
				t.Errorf("%s: %s = %v, want %v", name, key, got, want)
			}
		}
	}
}

// TestReadTimesAndPodBodyStorage uses a moving clock and a source cache. The pod
// list holds environment values, so it stays out of the cache. A read time is
// never before the collection time.
func TestReadTimesAndPodBodyStorage(t *testing.T) {
	now := readTime
	clock := func() time.Time { now = now.Add(time.Second); return now }
	pods := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/pods") {
			pods++
			_, _ = w.Write([]byte(podList("", pod("media", "media-1", "Running", runningStatus))))
			return
		}
		_, _ = w.Write([]byte(eventList("", eventFor("own", "Pod", "media-1"))))
	}))
	defer server.Close()
	hc := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, Now: clock, CacheTTL: time.Hour, CacheBudget: httpx.NewCacheBudget(1 << 20)})
	if err := hc.RegisterDestination("cluster", server.URL); err != nil {
		t.Fatal(err)
	}
	client := &Client{HTTP: hc, DestName: "cluster", Now: clock}
	for range 2 {
		res, err := client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, 10)
		if err != nil {
			t.Fatal(err)
		}
		if item := res.Items[0]; item.RetrievedAt.Before(item.ObservedAt) {
			raw, _ := json.Marshal(item)
			t.Errorf("retrieved_at is before observed_at: %s", raw)
		}
	}
	if pods != 2 {
		t.Errorf("pod requests=%d, want 2 without the source cache", pods)
	}
}

// TestReadStopsAtTheRequestBudget detects a read that sends a request for each
// page of each namespace.
func TestReadStopsAtTheRequestBudget(t *testing.T) {
	f := serve(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(eventList("more"))) })
	res, err := f.client.Window(context.Background(), "svc",
		Binding{Namespaces: []string{"a", "b", "c"}, LabelSelector: "app=media"}, readTime.Add(-time.Minute), readTime)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(f.requests()); got != requestsMaxPerRead || !res.Partial || !res.PaginationUnverified {
		t.Fatalf("requests=%d partial=%t unverified=%t, want %d and a partial read", got, res.Partial, res.PaginationUnverified, requestsMaxPerRead)
	}
}
