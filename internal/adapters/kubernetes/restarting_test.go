package kubernetes

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// TestSnapshotRestartingNeedsACurrentRestart detects a restarting flag that
// reads the lifetime restart count. A pod that restarted last month and now
// runs a container is not restarting.
func TestSnapshotRestartingNeedsACurrentRestart(t *testing.T) {
	cases := map[string]struct {
		ready    string
		restarts int
		status   string
		want     bool
	}{
		"ready pod with an old restart": {
			ready: "True", restarts: 3, want: false,
			status: `{"name":"api","ready":true,"restartCount":3,"state":{"running":{}},` +
				`"lastState":{"terminated":{"exitCode":0,"reason":"Completed","finishedAt":"2026-11-22T10:00:00Z"}}}`,
		},
		"not ready pod with an old restart": {
			ready: "False", restarts: 2, want: false,
			status: `{"name":"api","ready":false,"restartCount":2,"state":{"running":{}},` +
				`"lastState":{"terminated":{"exitCode":137,"reason":"OOMKilled","finishedAt":"2026-11-22T10:00:00Z"}}}`,
		},
		"container that waits to start again": {
			ready: "False", restarts: 7, want: true,
			status: `{"name":"api","ready":false,"restartCount":7,"state":{"waiting":{"reason":"CrashLoopBackOff"}},` +
				`"lastState":{"terminated":{"exitCode":137,"reason":"OOMKilled","finishedAt":"2026-12-22T10:00:00Z"}}}`,
		},
		"ready pod with a recent restart": {
			ready: "True", restarts: 1, want: false,
			status: `{"name":"api","ready":true,"restartCount":1,"state":{"running":{}},` +
				`"lastState":{"terminated":{"exitCode":137,"reason":"OOMKilled","finishedAt":"2026-12-22T11:58:00Z"}}}`,
		},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			body := pod("media", "media-api-1", "Running",
				`"conditions":[{"type":"Ready","status":"`+testCase.ready+`"}],`+
					`"containerStatuses":[`+testCase.status+`]`)
			f := serve(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(podList("", body)))
			})
			res, err := f.client.Snapshot(context.Background(), "svc", Binding{Namespaces: []string{"media"}}, 10)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Items) != 1 {
				t.Fatalf("items = %d, want 1", len(res.Items))
			}
			if got := res.Items[0].Attributes["restarting"]; got != testCase.want {
				t.Fatalf("restarting = %v, want %v", got, testCase.want)
			}
			if got := res.Items[0].Attributes["restart_count"]; got != testCase.restarts {
				t.Fatalf("restart_count = %v, want %d", got, testCase.restarts)
			}
			if !strings.Contains(res.Items[0].Summary, "restarts=") {
				t.Fatalf("summary %q does not keep the restart count", res.Items[0].Summary)
			}
		})
	}
}
