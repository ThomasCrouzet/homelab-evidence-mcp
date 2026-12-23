package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// manyKindSources declares one source for each of the kinds that serve the
// service scope. Each source points at the same local server, because the test
// counts the reads that run at the same time, not their results.
var manyKindSources = []struct {
	kind    string
	source  string
	binding string
}{
	{"gatus", "s-gatus", "gatus: { source: s-gatus, endpoint_key: api }"},
	{"docker", "s-docker", "docker: { source: s-docker, container_name: web }"},
	{"beszel", "s-beszel", "beszel: { source: s-beszel, system_name: host }"},
	{"prometheus", "s-prometheus", "prometheus: { source: s-prometheus, queries: [{ name: up, query: up }], metrics: [up], labels: [instance], step: 30s, retention: 24h }"},
	{"alertmanager", "s-alertmanager", "alertmanager: { source: s-alertmanager }"},
	{"metrics", "s-metrics", "metrics: { source: s-metrics, families: [node_load1], labels: [] }"},
	{"opnsense", "s-opnsense", "opnsense: { source: s-opnsense }"},
	{"adguard_home", "s-adguard_home", "adguard_home: { source: s-adguard_home }"},
	{"scrutiny", "s-scrutiny", "scrutiny: { source: s-scrutiny, disks: [{ scrutiny_uuid: \"00000000-0000-4000-8000-000000000001\" }] }"},
	{"uptime_kuma", "s-uptime_kuma", "uptime_kuma: { source: s-uptime_kuma, slug: public, monitors: [one] }"},
	{"kubernetes", "s-kubernetes", "kubernetes: { source: s-kubernetes, namespaces: [default] }"},
	{"proxmox", "s-proxmox", "proxmox: { source: s-proxmox, nodes: [pve] }"},
}

// manyKindConfig builds one service that binds every kind of manyKindSources.
func manyKindConfig(baseURL string) string {
	var builder strings.Builder
	builder.WriteString("version: 1\nlimits:\n  per_source_timeout: 20s\n  total_timeout: 45s\nsources:\n")
	for _, entry := range manyKindSources {
		fmt.Fprintf(&builder, "  %s:\n    kind: %s\n    base_url: %s\n", entry.source, entry.kind, baseURL)
	}
	builder.WriteString("services:\n  - id: wide\n    sources:\n")
	for _, entry := range manyKindSources {
		fmt.Fprintf(&builder, "      %s\n", entry.binding)
	}
	return builder.String()
}

// holdServer answers every request only after the test releases it, and it
// counts the requests that arrive at the same time.
type holdServer struct {
	server  *httptest.Server
	active  atomic.Int32
	peak    atomic.Int32
	started atomic.Int32
	release chan struct{}
	once    sync.Once
}

// releaseAll lets every held request answer.
func (h *holdServer) releaseAll() {
	h.once.Do(func() { close(h.release) })
}

func newHoldServer(t *testing.T) *holdServer {
	t.Helper()
	hold := &holdServer{release: make(chan struct{})}
	hold.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hold.started.Add(1)
		current := hold.active.Add(1)
		defer hold.active.Add(-1)
		for {
			old := hold.peak.Load()
			if current <= old || hold.peak.CompareAndSwap(old, current) {
				break
			}
		}
		select {
		case <-hold.release:
		case <-r.Context().Done():
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(func() {
		hold.releaseAll()
		hold.server.Close()
	})
	return hold
}

// waitForActive waits until the server holds the wanted number of requests.
func (h *holdServer) waitForActive(t *testing.T, want int32) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for h.active.Load() < want {
		if time.Now().After(deadline) {
			t.Fatalf("concurrent requests=%d, want %d", h.active.Load(), want)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestServiceScopeReadsKeepTheWorkerBound proves that service_status and the
// service scope of incident_context read at most maxCollectionWorkers sources
// at the same time, as evidence_capabilities advertises.
func TestServiceScopeReadsKeepTheWorkerBound(t *testing.T) {
	for _, tool := range []string{"service_status", "incident_context"} {
		t.Run(tool, func(t *testing.T) {
			hold := newHoldServer(t)
			app := limitsApp(t, manyKindConfig(hold.server.URL))
			done := make(chan struct{})
			go func() {
				defer close(done)
				if tool == "service_status" {
					_, _, _ = app.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "wide"})
					return
				}
				_, _, _ = app.toolIncidentContext(context.Background(), nil, incidentIn{ServiceID: "wide"})
			}()
			hold.waitForActive(t, maxCollectionWorkers)
			// Give every unbounded goroutine the time to start its read.
			time.Sleep(200 * time.Millisecond)
			peak := hold.peak.Load()
			hold.releaseAll()
			select {
			case <-done:
			case <-time.After(30 * time.Second):
				t.Fatal("the tool call did not return")
			}
			if peak > int32(maxCollectionWorkers) {
				t.Fatalf("%s started %d concurrent source reads, want at most %d", tool, peak, maxCollectionWorkers)
			}
		})
	}
}

// TestServiceScopeCancellationReportsUnstartedSources proves that a canceled
// call returns at once and that every source which did not start reports the
// canceled outcome of the scope path.
func TestServiceScopeCancellationReportsUnstartedSources(t *testing.T) {
	for _, tool := range []string{"service_status", "incident_context"} {
		t.Run(tool, func(t *testing.T) {
			hold := newHoldServer(t)
			app := limitsApp(t, manyKindConfig(hold.server.URL))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			type result struct {
				out any
				err error
			}
			done := make(chan result, 1)
			go func() {
				var out any
				var err error
				if tool == "service_status" {
					_, out, err = app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "wide"})
				} else {
					_, out, err = app.toolIncidentContext(ctx, nil, incidentIn{ServiceID: "wide"})
				}
				done <- result{out: out, err: err}
			}()
			hold.waitForActive(t, maxCollectionWorkers)
			canceledAt := time.Now()
			cancel()
			var got result
			select {
			case got = <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("the canceled call did not return at once")
			}
			if elapsed := time.Since(canceledAt); elapsed > 2*time.Second {
				t.Fatalf("the canceled call returned after %s", elapsed)
			}
			if got.err != nil {
				t.Fatalf("err=%v, want a structured response", got.err)
			}
			if started := hold.started.Load(); started > int32(maxCollectionWorkers) {
				t.Fatalf("%s started %d source reads after the bound, want at most %d", tool, started, maxCollectionWorkers)
			}
			sources := outcomeSources(t, got.out)
			for _, entry := range manyKindSources {
				found := false
				for _, source := range sources {
					if source.Kind != entry.kind {
						continue
					}
					found = true
					if source.Status != "canceled" || source.Reason != "canceled" {
						t.Fatalf("source %s status=%s reason=%s, want canceled/canceled", source.Kind, source.Status, source.Reason)
					}
				}
				if !found {
					t.Fatalf("source %s is missing from %d outcomes", entry.kind, len(sources))
				}
			}
		})
	}
}

// outcomeSources gives the source outcomes of one scope response.
func outcomeSources(t *testing.T, out any) []struct {
	Kind   string
	Status string
	Reason string
} {
	t.Helper()
	var sources []struct {
		Kind   string
		Status string
		Reason string
	}
	switch value := out.(type) {
	case ServiceStatusOut:
		for _, source := range value.Sources {
			sources = append(sources, struct {
				Kind   string
				Status string
				Reason string
			}{string(source.Kind), source.Status, source.Reason})
		}
	case IncidentContextOut:
		for _, source := range value.Sources {
			sources = append(sources, struct {
				Kind   string
				Status string
				Reason string
			}{string(source.Kind), source.Status, source.Reason})
		}
	default:
		t.Fatalf("unexpected response type %T", out)
	}
	return sources
}
