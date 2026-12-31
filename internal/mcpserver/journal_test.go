package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/docker"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// This file tests the optional in-memory transition journal through the
// collector funnel (RunSource) and the service_status response. It detects a
// journal that records a cache hit as a new observation, that records a
// canceled or failed read, that drops an observed absence, that infers
// history before its start, that survives a restart, or that a response byte
// budget cannot trim.

// journalViewJSON mirrors the journal section of a service_status response.
type journalViewJSON struct {
	StartedAt string `json:"started_at"`
	Entries   []struct {
		ServiceID         string            `json:"service_id"`
		Source            string            `json:"source"`
		SourceID          string            `json:"source_id"`
		Kind              string            `json:"kind"`
		Severity          string            `json:"severity"`
		State             map[string]string `json:"state"`
		Summary           string            `json:"summary"`
		FirstObservedAt   time.Time         `json:"first_observed_at"`
		LastObservedAt    time.Time         `json:"last_observed_at"`
		Untrusted         bool              `json:"untrusted"`
		RedactionsApplied int               `json:"redactions_applied"`
	} `json:"entries"`
	OmittedEntries int    `json:"omitted_entries"`
	EvictedEntries uint64 `json:"evicted_entries"`
	Note           string `json:"note"`
}

// journalSessionCall connects an in-memory MCP session to the app and returns
// a call function that gives the structured content of one tool call.
func journalSessionCall(t *testing.T, app *App) func(name string, args map[string]any) []byte {
	t.Helper()
	server := app.Server()
	t1, t2 := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := server.Connect(ctx, t1, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "journal-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return func(name string, args map[string]any) []byte {
		t.Helper()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.IsError {
			t.Fatalf("%s is error: %+v", name, res.Content)
		}
		return mustJSON(t, res.StructuredContent)
	}
}

// journalDockerItem builds one docker snapshot item for a fake collector.
func journalDockerItem(state string, severity evidence.Severity, at time.Time) evidence.Item {
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   "svc",
		Source:      evidence.SourceDocker,
		SourceID:    "app",
		Kind:        evidence.KindContainer,
		ObservedAt:  at,
		RetrievedAt: at,
		Summary:     "docker container app state=" + state,
		Severity:    severity,
		Attributes: map[string]any{
			"container_name": "app",
			"state":          state,
			"found":          true,
			"snapshot":       true,
		},
		Freshness: evidence.FreshnessLive,
	}
}

// journalDockerAbsentItem builds one docker not-found item for a fake
// collector, like the adapter emits when the container left the list. The
// item carries no snapshot marker.
func journalDockerAbsentItem(at time.Time) evidence.Item {
	return evidence.Item{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   "svc",
		Source:      evidence.SourceDocker,
		SourceID:    "app",
		Kind:        evidence.KindContainer,
		ObservedAt:  at,
		RetrievedAt: at,
		Summary:     "docker container not found in list",
		Severity:    evidence.SeverityUnknown,
		Attributes: map[string]any{
			"container_name": "app",
			"found":          false,
		},
		Freshness: evidence.FreshnessMissing,
	}
}

const journalTestConfig = `version: 1
limits:
  journal_max_entries: 64
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  docker:
    kind: docker
    base_url: https://docker.example.internal
services:
  - id: svc
    sources:
      docker: { source: docker, container_name: app }
`

func TestRunSourceJournalRecordsSnapshotTransitions(t *testing.T) {
	app := appFromConfig(t, journalTestConfig)
	if app.Journal == nil {
		t.Fatal("journal is nil with journal_max_entries set")
	}
	at := time.Now().UTC()
	run := func(item evidence.Item) evidence.SourceOutcome {
		t.Helper()
		outcome, _ := app.RunSource(context.Background(), "docker", evidence.SourceDocker,
			func(context.Context) ([]evidence.Item, error) {
				return []evidence.Item{item}, nil
			})
		return outcome
	}

	if outcome := run(journalDockerItem("running", evidence.SeverityInfo, at)); outcome.Status != "ok" {
		t.Fatalf("outcome status=%q", outcome.Status)
	}
	entries := app.Journal.Entries("svc")
	if len(entries) != 1 {
		t.Fatalf("entries=%d, want 1", len(entries))
	}
	if entries[0].State["state"] != "running" || entries[0].Severity != evidence.SeverityInfo {
		t.Fatalf("entry state=%v severity=%v", entries[0].State, entries[0].Severity)
	}
	if !entries[0].Untrusted {
		t.Fatal("entry lost the untrusted marker")
	}
	if !entries[0].FirstObservedAt.Equal(at) || !entries[0].LastObservedAt.Equal(at) {
		t.Fatalf("entry times=%v..%v, want %v", entries[0].FirstObservedAt, entries[0].LastObservedAt, at)
	}

	// A repeated state extends the one entry.
	later := at.Add(time.Minute)
	run(journalDockerItem("running", evidence.SeverityInfo, later))
	entries = app.Journal.Entries("svc")
	if len(entries) != 1 {
		t.Fatalf("entries=%d after a repeated state, want 1", len(entries))
	}
	if !entries[0].LastObservedAt.Equal(later) {
		t.Fatalf("last_observed_at=%v, want %v", entries[0].LastObservedAt, later)
	}

	// An actual change opens a second entry and closes the first at its last
	// real observation.
	changed := later.Add(time.Minute)
	run(journalDockerItem("exited", evidence.SeverityError, changed))
	entries = app.Journal.Entries("svc")
	if len(entries) != 2 {
		t.Fatalf("entries=%d after a change, want 2", len(entries))
	}
	if !entries[0].LastObservedAt.Equal(later) {
		t.Fatalf("closed entry last_observed_at=%v, want %v", entries[0].LastObservedAt, later)
	}
	if entries[1].State["state"] != "exited" || !entries[1].FirstObservedAt.Equal(changed) {
		t.Fatalf("new entry state=%v first=%v", entries[1].State, entries[1].FirstObservedAt)
	}

	// An item without the snapshot marker is not journaled.
	plain := journalDockerItem("running", evidence.SeverityInfo, changed.Add(time.Minute))
	delete(plain.Attributes, "snapshot")
	run(plain)
	if got := app.Journal.Entries("svc"); len(got) != 2 {
		t.Fatalf("entries=%d after a non-snapshot item, want 2", len(got))
	}
}

func TestRunSourceJournalRecordsObservedAbsence(t *testing.T) {
	app := appFromConfig(t, journalTestConfig)
	if app.Journal == nil {
		t.Fatal("journal is nil with journal_max_entries set")
	}
	at := time.Now().UTC()
	run := func(item evidence.Item) {
		t.Helper()
		outcome, _ := app.RunSource(context.Background(), "docker", evidence.SourceDocker,
			func(context.Context) ([]evidence.Item, error) {
				return []evidence.Item{item}, nil
			})
		if outcome.Status != "ok" {
			t.Fatalf("outcome status=%q", outcome.Status)
		}
	}

	// The object is present, then absent, then present again. The observed
	// absence is a state of its own: it closes the running entry at its last
	// real observation and opens an absence entry.
	run(journalDockerItem("running", evidence.SeverityInfo, at))
	absentAt := at.Add(time.Minute)
	run(journalDockerAbsentItem(absentAt))
	backAt := absentAt.Add(time.Minute)
	run(journalDockerItem("running", evidence.SeverityInfo, backAt))

	entries := app.Journal.Entries("svc")
	if len(entries) != 3 {
		t.Fatalf("entries=%d, want 3 (running, absent, running)", len(entries))
	}
	// The first entry keeps its last real running observation. The journal
	// must not stretch it across the observed absence.
	if !entries[0].LastObservedAt.Equal(at) {
		t.Fatalf("first entry last_observed_at=%v, want %v", entries[0].LastObservedAt, at)
	}
	if entries[1].State["found"] != "false" || entries[1].Severity != evidence.SeverityUnknown {
		t.Fatalf("absence entry state=%v severity=%v", entries[1].State, entries[1].Severity)
	}
	if !entries[1].FirstObservedAt.Equal(absentAt) || !entries[1].LastObservedAt.Equal(absentAt) {
		t.Fatalf("absence entry times=%v..%v, want %v", entries[1].FirstObservedAt, entries[1].LastObservedAt, absentAt)
	}
	if entries[2].State["state"] != "running" || !entries[2].FirstObservedAt.Equal(backAt) {
		t.Fatalf("third entry state=%v first=%v", entries[2].State, entries[2].FirstObservedAt)
	}

	// A repeated absence extends the one absence entry.
	againAt := backAt.Add(time.Minute)
	run(journalDockerAbsentItem(againAt))
	run(journalDockerAbsentItem(againAt.Add(time.Minute)))
	entries = app.Journal.Entries("svc")
	if len(entries) != 4 {
		t.Fatalf("entries=%d after a repeated absence, want 4", len(entries))
	}
	if !entries[3].LastObservedAt.Equal(againAt.Add(time.Minute)) {
		t.Fatalf("absence entry last_observed_at=%v, want %v", entries[3].LastObservedAt, againAt.Add(time.Minute))
	}

	// An observed absence of a source kind without snapshot support is not
	// journaled. The journal covers snapshot sources only.
	other := journalDockerAbsentItem(againAt.Add(2 * time.Minute))
	other.Source = evidence.SourceGatus
	outcome, _ := app.RunSource(context.Background(), "gatus", evidence.SourceGatus,
		func(context.Context) ([]evidence.Item, error) {
			return []evidence.Item{other}, nil
		})
	if outcome.Status != "ok" {
		t.Fatalf("outcome status=%q", outcome.Status)
	}
	if got := app.Journal.Entries("svc"); len(got) != 4 {
		t.Fatalf("entries=%d after a non-snapshot absence, want 4", len(got))
	}
}

func TestRunSourceJournalSkipsCanceledAndFailedReads(t *testing.T) {
	app := appFromConfig(t, journalTestConfig)
	if app.Journal == nil {
		t.Fatal("journal is nil with journal_max_entries set")
	}
	at := time.Now().UTC()

	// A context canceled before the read records nothing.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	outcome, _ := app.RunSource(ctx, "docker", evidence.SourceDocker,
		func(context.Context) ([]evidence.Item, error) {
			return []evidence.Item{journalDockerItem("running", evidence.SeverityInfo, at)}, nil
		})
	if outcome.Status != "canceled" {
		t.Fatalf("status=%q, want canceled", outcome.Status)
	}

	// A read canceled during the collection keeps its partial items but
	// records no transition.
	ctx2, cancel2 := context.WithCancel(context.Background())
	outcome, items := app.RunSource(ctx2, "docker", evidence.SourceDocker,
		func(context.Context) ([]evidence.Item, error) {
			cancel2()
			return []evidence.Item{journalDockerItem("running", evidence.SeverityInfo, at)}, nil
		})
	if outcome.Status != "canceled" {
		t.Fatalf("status=%q, want canceled", outcome.Status)
	}
	if len(items) != 1 {
		t.Fatalf("partial items=%d, want 1 kept", len(items))
	}

	// A failed read records nothing.
	outcome, _ = app.RunSource(context.Background(), "docker", evidence.SourceDocker,
		func(context.Context) ([]evidence.Item, error) {
			return nil, errors.New("upstream broken")
		})
	if outcome.Status != "error" {
		t.Fatalf("status=%q, want error", outcome.Status)
	}

	if got := app.Journal.Entries(""); len(got) != 0 {
		t.Fatalf("entries=%d after canceled and failed reads, want 0", len(got))
	}
}

// journalFlightWaitContext signals the first Done call of a read context.
// The source client makes that call when a coalesced read reaches the wait
// for the in-flight response, so the signal marks the exact point where the
// read committed to wait for the leader instead of fetching its own response.
type journalFlightWaitContext struct {
	context.Context
	once    sync.Once
	waiting chan struct{}
}

func (c *journalFlightWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

// TestRunSourceJournalSharedSourceConcurrentReads pins the rule that two
// services can bind one source and that only one of two concurrent reads
// records. The second read waits for the in-flight response, so its cache
// state is mixed and it records no transition; the journal of its service
// stays empty for that read.
func TestRunSourceJournalSharedSourceConcurrentReads(t *testing.T) {
	// The upstream holds the first response until the test releases it, so
	// the second read of the same source meets the in-flight request.
	var calls atomic.Int32
	arrived := make(chan struct{})
	release := make(chan struct{})
	var arrivedOnce, releaseOnce sync.Once
	openGate := func() { releaseOnce.Do(func() { close(release) }) }
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/containers/json") {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		arrivedOnce.Do(func() { close(arrived) })
		<-release
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"Names": []string{"/app-00"}, "Image": "example/app:1",
			"State": "running", "Status": "Up 2 hours",
		}})
	}))
	t.Cleanup(upstream.Close)
	t.Cleanup(openGate)

	raw := fmt.Sprintf(`version: 1
limits:
  journal_max_entries: 200
  source_cache_ttl: 5m
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  docker:
    kind: docker
    base_url: %s
services:
  - id: svc-a
    sources:
      docker: { source: docker, container_name: app-00 }
  - id: svc-b
    sources:
      docker: { source: docker, container_name: app-00 }
`, upstream.URL)
	clock := &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	app := appFromConfigWithClock(t, raw, clock.Now)
	if app.Journal == nil {
		t.Fatal("journal is nil with journal_max_entries set")
	}

	type readResult struct {
		outcome evidence.SourceOutcome
	}
	guard := func(what string, ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for %s", what)
		}
	}

	// The first read (svc-a) becomes the leader and blocks in the upstream.
	resultA := make(chan readResult, 1)
	go func() {
		outcome, _ := collectDockerStatus(context.Background(), app, "svc-a",
			config.DockerRef{Source: "docker", ContainerName: "app-00"})
		resultA <- readResult{outcome}
	}()
	guard("the leader request to reach the upstream", arrived)

	// The second read (svc-b) meets the in-flight request and waits for it.
	// Its collector wraps the read context, so the test sees the exact point
	// where the read committed to the coalesced wait.
	waiting := make(chan struct{})
	resultB := make(chan readResult, 1)
	go func() {
		outcome, _ := app.RunSource(context.Background(), "docker", evidence.SourceDocker,
			func(ctx context.Context) ([]evidence.Item, error) {
				cli, err := adapterOf[docker.Client](app, evidence.SourceDocker, "docker")
				if err != nil {
					return nil, err
				}
				wrapped := &journalFlightWaitContext{Context: ctx, waiting: waiting}
				return cli.Evidence(wrapped, "svc-b", "app-00")
			})
		resultB <- readResult{outcome}
	}()
	guard("the second read to reach the coalesced wait", waiting)

	openGate()
	a := <-resultA
	b := <-resultB

	if a.outcome.Status != "ok" || b.outcome.Status != "ok" {
		t.Fatalf("statuses=%q/%q, want ok/ok", a.outcome.Status, b.outcome.Status)
	}
	if a.outcome.CacheState != "miss" {
		t.Fatalf("leader cache_state=%q, want miss", a.outcome.CacheState)
	}
	if b.outcome.CacheState != "mixed" {
		t.Fatalf("waiter cache_state=%q, want mixed (one miss plus one coalesced wait)", b.outcome.CacheState)
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls=%d, want 1 shared request for the two reads", calls.Load())
	}
	// Only the leader records. The waiter's service keeps an empty journal
	// for that read, so a short entry list must not read as a quiet service
	// that recorded a transition it never observed.
	entriesA := app.Journal.Entries("svc-a")
	entriesB := app.Journal.Entries("svc-b")
	if len(entriesA) != 1 || len(entriesB) != 0 {
		t.Fatalf("entries svc-a=%d svc-b=%d, want 1 and 0 (only one of the two reads records)",
			len(entriesA), len(entriesB))
	}
	if got := app.Journal.Entries(""); len(got) != 1 {
		t.Fatalf("total entries=%d, want 1", len(got))
	}
	if entriesA[0].State["state"] != "running" {
		t.Fatalf("entry state=%v, want running", entriesA[0].State)
	}
}

// journalDockerFixture serves one docker container list whose state the test
// switches between calls.
func journalDockerFixture(t *testing.T, containers int) (url string, calls *atomic.Int32, setState func(string)) {
	t.Helper()
	var counter atomic.Int32
	var current atomic.Value
	current.Store("running")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/containers/json" {
			http.NotFound(w, r)
			return
		}
		counter.Add(1)
		state := current.Load().(string)
		status := "Up 2 hours"
		if state != "running" {
			status = "Exited (1) 2 minutes ago"
		}
		list := make([]map[string]any, 0, containers)
		for index := 0; index < containers; index++ {
			name := fmt.Sprintf("app-%02d", index)
			list = append(list, map[string]any{
				"Names": []string{"/" + name}, "Image": "example/app:1",
				"State": state, "Status": status,
			})
		}
		_ = json.NewEncoder(w).Encode(list)
	}))
	t.Cleanup(upstream.Close)
	return upstream.URL, &counter, func(state string) { current.Store(state) }
}

// journalDockerPresenceFixture serves one docker container list whose
// presence the test switches between calls. An empty list makes the adapter
// report the observed absence of the bound container.
func journalDockerPresenceFixture(t *testing.T) (url string, calls *atomic.Int32, setPresent func(bool)) {
	t.Helper()
	var counter atomic.Int32
	var present atomic.Bool
	present.Store(true)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/containers/json" {
			http.NotFound(w, r)
			return
		}
		counter.Add(1)
		list := make([]map[string]any, 0, 1)
		if present.Load() {
			list = append(list, map[string]any{
				"Names": []string{"/app-00"}, "Image": "example/app:1",
				"State": "running", "Status": "Up 2 hours",
			})
		}
		_ = json.NewEncoder(w).Encode(list)
	}))
	t.Cleanup(upstream.Close)
	return upstream.URL, &counter, func(p bool) { present.Store(p) }
}

func journalFixtureConfig(url, extraLimits string) string {
	return fmt.Sprintf(`version: 1
limits:
  journal_max_entries: 200
  source_cache_ttl: 5m
  per_source_timeout: 30s
  total_timeout: 60s
%s
sources:
  docker:
    kind: docker
    base_url: %s
services:
  - id: svc
    sources:
      docker: { source: docker, container_name: app-00 }
`, extraLimits, url)
}

// serviceStatusJournal decodes the journal section of a service_status
// response. A nil journal means the response carries no journal key.
func serviceStatusJournal(t *testing.T, raw []byte) *journalViewJSON {
	t.Helper()
	var probe map[string]json.RawMessage
	executableE2EDecode(t, raw, &probe)
	if _, ok := probe["journal"]; !ok {
		return nil
	}
	var body struct {
		Journal *journalViewJSON `json:"journal"`
	}
	executableE2EDecode(t, raw, &body)
	return body.Journal
}

func TestServiceStatusJournalCacheHitAddsNoTransition(t *testing.T) {
	url, calls, setState := journalDockerFixture(t, 1)
	clock := &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	app := appFromConfigWithClock(t, journalFixtureConfig(url, ""), clock.Now)
	call := journalSessionCall(t, app)

	first := serviceStatusJournal(t, call("service_status", map[string]any{"service_id": "svc"}))
	if first == nil {
		t.Fatal("first response has no journal section")
	}
	if len(first.Entries) != 1 {
		t.Fatalf("first entries=%d, want 1", len(first.Entries))
	}
	if first.Entries[0].State["state"] != "running" {
		t.Fatalf("first entry state=%v", first.Entries[0].State)
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls=%d, want 1", calls.Load())
	}
	lastObserved := first.Entries[0].LastObservedAt

	// The second call inside the source cache TTL is a cache hit. It must not
	// extend the entry and must not open a duplicate one.
	second := serviceStatusJournal(t, call("service_status", map[string]any{"service_id": "svc"}))
	if second == nil {
		t.Fatal("second response has no journal section")
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls=%d after the cached read, want 1 (cache hit)", calls.Load())
	}
	if len(second.Entries) != 1 {
		t.Fatalf("entries=%d after a cache hit, want 1 (no duplicate transition)", len(second.Entries))
	}
	if !second.Entries[0].LastObservedAt.Equal(lastObserved) {
		t.Fatalf("cache hit moved last_observed_at %v -> %v", lastObserved, second.Entries[0].LastObservedAt)
	}

	// After the TTL and a real state change, a fresh read records the change.
	clock.Advance(10 * time.Minute)
	setState("exited")
	third := serviceStatusJournal(t, call("service_status", map[string]any{"service_id": "svc"}))
	if third == nil {
		t.Fatal("third response has no journal section")
	}
	if calls.Load() != 2 {
		t.Fatalf("upstream calls=%d after the TTL, want 2", calls.Load())
	}
	if len(third.Entries) != 2 {
		t.Fatalf("entries=%d after a real change, want 2", len(third.Entries))
	}
	if third.Entries[1].State["state"] != "exited" {
		t.Fatalf("new entry state=%v, want exited", third.Entries[1].State)
	}
	if !third.Entries[0].LastObservedAt.Equal(lastObserved) {
		t.Fatalf("closed entry last_observed_at=%v, want %v", third.Entries[0].LastObservedAt, lastObserved)
	}
}

func TestServiceStatusJournalObservedAbsence(t *testing.T) {
	url, calls, setPresent := journalDockerPresenceFixture(t)
	clock := &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	app := appFromConfigWithClock(t, journalFixtureConfig(url, ""), clock.Now)
	call := journalSessionCall(t, app)

	// 12:00: the container is running.
	first := serviceStatusJournal(t, call("service_status", map[string]any{"service_id": "svc"}))
	if first == nil || len(first.Entries) != 1 {
		t.Fatalf("first journal=%+v, want one running entry", first)
	}
	if first.Entries[0].State["state"] != "running" {
		t.Fatalf("first entry state=%v", first.Entries[0].State)
	}

	// 12:10: the container left the list. The response reports the observed
	// absence, and the journal records it as its own entry. The running entry
	// closes at its last real observation.
	clock.Advance(10 * time.Minute)
	setPresent(false)
	rawAbsent := call("service_status", map[string]any{"service_id": "svc"})
	var absentBody struct {
		Items []struct {
			Attributes map[string]any `json:"attributes"`
		} `json:"items"`
	}
	executableE2EDecode(t, rawAbsent, &absentBody)
	if len(absentBody.Items) != 1 || absentBody.Items[0].Attributes["found"] != false {
		t.Fatalf("absent response items=%+v, want one item with found=false", absentBody.Items)
	}
	second := serviceStatusJournal(t, rawAbsent)
	if second == nil || len(second.Entries) != 2 {
		t.Fatalf("second journal=%+v, want two entries (running, absent)", second)
	}
	if second.Entries[1].State["found"] != "false" || second.Entries[1].Severity != "unknown" {
		t.Fatalf("absence entry state=%v severity=%v", second.Entries[1].State, second.Entries[1].Severity)
	}
	if !second.Entries[0].LastObservedAt.Equal(first.Entries[0].LastObservedAt) {
		t.Fatalf("absence moved the closed entry last_observed_at %v -> %v",
			first.Entries[0].LastObservedAt, second.Entries[0].LastObservedAt)
	}

	// 12:20: the container is running again. The journal holds three entries,
	// and the first entry still ends at its last real running observation.
	clock.Advance(10 * time.Minute)
	setPresent(true)
	third := serviceStatusJournal(t, call("service_status", map[string]any{"service_id": "svc"}))
	if third == nil || len(third.Entries) != 3 {
		t.Fatalf("third journal=%+v, want three entries (running, absent, running)", third)
	}
	if third.Entries[2].State["state"] != "running" {
		t.Fatalf("third entry state=%v, want running", third.Entries[2].State)
	}
	if !third.Entries[0].LastObservedAt.Equal(first.Entries[0].LastObservedAt) {
		t.Fatalf("first entry last_observed_at=%v, want %v (no stretch across the absence)",
			third.Entries[0].LastObservedAt, first.Entries[0].LastObservedAt)
	}
	if calls.Load() != 3 {
		t.Fatalf("upstream calls=%d, want 3 fresh reads", calls.Load())
	}
}

func TestServiceStatusJournalRestartReportsNewStart(t *testing.T) {
	url, _, setState := journalDockerFixture(t, 1)
	startA := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	clockA := &fakeClock{now: startA}
	appA := appFromConfigWithClock(t, journalFixtureConfig(url, ""), clockA.Now)
	callA := journalSessionCall(t, appA)

	firstA := serviceStatusJournal(t, callA("service_status", map[string]any{"service_id": "svc"}))
	if firstA == nil || len(firstA.Entries) != 1 {
		t.Fatalf("app A first journal=%+v", firstA)
	}
	// App A observes a real change, so its journal holds two entries.
	clockA.Advance(10 * time.Minute)
	setState("exited")
	secondA := serviceStatusJournal(t, callA("service_status", map[string]any{"service_id": "svc"}))
	if secondA == nil || len(secondA.Entries) != 2 {
		t.Fatalf("app A second journal=%+v", secondA)
	}

	// A restart builds a new process with a new journal.
	startB := startA.Add(time.Hour)
	clockB := &fakeClock{now: startB}
	appB := appFromConfigWithClock(t, journalFixtureConfig(url, ""), clockB.Now)
	callB := journalSessionCall(t, appB)
	firstB := serviceStatusJournal(t, callB("service_status", map[string]any{"service_id": "svc"}))
	if firstB == nil {
		t.Fatal("app B response has no journal section")
	}
	if firstB.StartedAt == firstA.StartedAt {
		t.Fatalf("restart kept started_at=%q", firstB.StartedAt)
	}
	wantStartB := startB.UTC().Format(time.RFC3339Nano)
	if firstB.StartedAt != wantStartB {
		t.Fatalf("started_at=%q, want the new process start %q", firstB.StartedAt, wantStartB)
	}
	// The new journal holds only what the new process observed: one entry,
	// not the three entries of the earlier process.
	if len(firstB.Entries) != 1 {
		t.Fatalf("app B entries=%d, want 1 (a restart clears the journal)", len(firstB.Entries))
	}
}

func TestServiceStatusJournalDisabledByDefault(t *testing.T) {
	url, _, _ := journalDockerFixture(t, 1)
	raw := fmt.Sprintf(`version: 1
limits:
  source_cache_ttl: 5m
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  docker:
    kind: docker
    base_url: %s
services:
  - id: svc
    sources:
      docker: { source: docker, container_name: app-00 }
`, url)
	app := appFromConfig(t, raw)
	if app.Journal != nil {
		t.Fatal("journal is enabled without journal_max_entries")
	}
	call := journalSessionCall(t, app)

	// The service_status response carries no journal key.
	raw1 := call("service_status", map[string]any{"service_id": "svc"})
	if j := serviceStatusJournal(t, raw1); j != nil {
		t.Fatalf("disabled journal appears in the response: %+v", j)
	}

	// The capabilities response carries no journal stats, and its limits name
	// the disabled journal bound.
	raw2 := call("evidence_capabilities", map[string]any{})
	var caps map[string]json.RawMessage
	executableE2EDecode(t, raw2, &caps)
	if _, ok := caps["journal"]; ok {
		t.Fatalf("disabled journal appears in capabilities: %s", caps["journal"])
	}
	var limits struct {
		Limits   map[string]any `json:"limits"`
		Features []string       `json:"features"`
	}
	executableE2EDecode(t, raw2, &limits)
	if v, ok := limits.Limits["journal_max_entries"]; !ok || v != float64(0) {
		t.Fatalf("limits journal_max_entries=%v, want 0", limits.Limits["journal_max_entries"])
	}
	// The strict parser rejects a zero byte budget, so a disabled journal
	// reports no journal_max_bytes key: every reported limit value must
	// round-trip into a configuration.
	if v, ok := limits.Limits["journal_max_bytes"]; ok {
		t.Fatalf("limits journal_max_bytes=%v while the journal is disabled, want the key absent", v)
	}
	// The feature word appears only while the configuration enables the
	// journal.
	if slices.Contains(limits.Features, "transition_journal") {
		t.Fatalf("features %v name transition_journal while the journal is disabled", limits.Features)
	}
}

func TestCapabilitiesJournalStats(t *testing.T) {
	url, _, _ := journalDockerFixture(t, 1)
	clock := &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	app := appFromConfigWithClock(t, journalFixtureConfig(url, ""), clock.Now)
	call := journalSessionCall(t, app)
	// One collection, so the stats count one entry.
	_ = call("service_status", map[string]any{"service_id": "svc"})

	raw := call("evidence_capabilities", map[string]any{})
	var caps struct {
		Journal *struct {
			StartedAt  string `json:"started_at"`
			Entries    int    `json:"entries"`
			MaxEntries int    `json:"max_entries"`
			MaxBytes   int64  `json:"max_bytes"`
			Evictions  uint64 `json:"evictions"`
		} `json:"journal"`
		Limits   map[string]any `json:"limits"`
		Features []string       `json:"features"`
	}
	executableE2EDecode(t, raw, &caps)
	if caps.Journal == nil {
		t.Fatal("capabilities have no journal stats while enabled")
	}
	if caps.Journal.MaxEntries != 200 {
		t.Fatalf("max_entries=%d, want 200", caps.Journal.MaxEntries)
	}
	if caps.Journal.Entries != 1 {
		t.Fatalf("entries=%d, want 1", caps.Journal.Entries)
	}
	if caps.Journal.StartedAt != clock.Now().UTC().Format(time.RFC3339Nano) {
		t.Fatalf("started_at=%q, want %q", caps.Journal.StartedAt, clock.Now().UTC().Format(time.RFC3339Nano))
	}
	if v := caps.Limits["journal_max_entries"]; v != float64(200) {
		t.Fatalf("limits journal_max_entries=%v, want 200", v)
	}
	if v := caps.Limits["journal_max_bytes"]; v != float64(evidence.DefaultJournalMaxBytes) {
		t.Fatalf("limits journal_max_bytes=%v, want %d", v, evidence.DefaultJournalMaxBytes)
	}
	// A client that discovers features by word sees the enabled journal.
	if !slices.Contains(caps.Features, "transition_journal") {
		t.Fatalf("features %v omit transition_journal while the journal is enabled", caps.Features)
	}
}

func TestServiceStatusJournalResponseTrimming(t *testing.T) {
	url, _, setState := journalDockerFixture(t, 1)
	clock := &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	// The smallest accepted response budget forces the trim.
	app := appFromConfigWithClock(t, journalFixtureConfig(url, "  max_incident_response_bytes: 8192\n"), clock.Now)
	call := journalSessionCall(t, app)

	type statusBody struct {
		Items               []json.RawMessage `json:"items"`
		OmittedItems        int               `json:"omitted_items"`
		ByteBudget          int               `json:"byte_budget"`
		ByteSize            int               `json:"byte_size"`
		ByteBudgetTruncated bool              `json:"byte_budget_truncated"`
		Truncated           bool              `json:"truncated"`
		DeliveryComplete    bool              `json:"delivery_complete"`
	}

	// Each round advances past the source cache TTL and flips the state, so
	// every call records one new entry. The last response carries a journal
	// view of 24 entries that the byte budget cannot hold with the items.
	var raw []byte
	for round := 0; round < 24; round++ {
		clock.Advance(10 * time.Minute)
		if round%2 == 1 {
			setState("exited")
		} else {
			setState("running")
		}
		raw = call("service_status", map[string]any{"service_id": "svc"})
	}

	var body statusBody
	executableE2EDecode(t, raw, &body)
	journal := serviceStatusJournal(t, raw)
	if journal == nil {
		t.Fatal("response has no journal section")
	}
	if body.ByteSize > body.ByteBudget {
		t.Fatalf("byte_size=%d exceeds budget=%d", body.ByteSize, body.ByteBudget)
	}
	// The trim drops journal entries only. The response delivered every
	// retrieved item, so the item-scoped loss flags stay clear and the journal
	// loss shows only in omitted_entries.
	if body.OmittedItems != 0 {
		t.Fatalf("omitted_items=%d, want 0 (the trim dropped journal entries only)", body.OmittedItems)
	}
	if len(body.Items) != 1 {
		t.Fatalf("items=%d, want the one retrieved item delivered", len(body.Items))
	}
	if body.ByteBudgetTruncated || body.Truncated || !body.DeliveryComplete {
		t.Fatalf("trim flags: byte_budget_truncated=%v truncated=%v delivery_complete=%v, want false false true",
			body.ByteBudgetTruncated, body.Truncated, body.DeliveryComplete)
	}
	// Every recorded entry is accounted for: retained in the response or
	// counted in omitted_entries.
	all := app.Journal.Entries("svc")
	if len(all) != 24 {
		t.Fatalf("journal entries=%d, want 24", len(all))
	}
	if len(journal.Entries)+journal.OmittedEntries != len(all) {
		t.Fatalf("retained=%d omitted=%d total=%d: entries lost silently",
			len(journal.Entries), journal.OmittedEntries, len(all))
	}
	if journal.OmittedEntries == 0 {
		t.Fatal("the byte budget trimmed no journal entry")
	}
	// The trim drops the oldest entries first: the retained entries are the
	// newest suffix of the journal.
	if len(journal.Entries) > 0 {
		suffix := all[len(all)-len(journal.Entries):]
		for index := range suffix {
			if !journal.Entries[index].FirstObservedAt.Equal(suffix[index].FirstObservedAt) ||
				journal.Entries[index].SourceID != suffix[index].SourceID {
				t.Fatalf("retained entry %d is not the newest suffix", index)
			}
		}
	}
}

// journalGatusFixture serves one gatus status list with one endpoint. The
// result timestamp follows the test clock, so the item stays fresh.
func journalGatusFixture(t *testing.T, clock *fakeClock) string {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/endpoints/statuses" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"name": "api", "key": "api",
			"results": []map[string]any{{
				"success": true, "status": 200,
				"timestamp": clock.Now().Add(-time.Minute).Format(time.RFC3339),
			}},
		}})
	}))
	t.Cleanup(upstream.Close)
	return upstream.URL
}

// journalCursorConfig builds a two-source configuration whose item selection
// omits one retrieved item, so the response carries a cursor page. A
// journalEntries value of 0 disables the journal.
func journalCursorConfig(dockerURL, gatusURL string, budget, journalEntries int) string {
	return fmt.Sprintf(`version: 1
limits:
  journal_max_entries: %d
  max_evidence_items: 1
  max_incident_response_bytes: %d
  source_cache_ttl: 5m
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  docker:
    kind: docker
    base_url: %s
  gatus:
    kind: gatus
    base_url: %s
services:
  - id: svc
    sources:
      docker: { source: docker, container_name: app-00 }
      gatus: { source: gatus, endpoint_key: api }
`, journalEntries, budget, dockerURL, gatusURL)
}

// journalTrimFacts holds the item-scoped facts of one service_status response.
type journalTrimFacts struct {
	items               int
	omittedItems        int
	byteSize            int
	byteBudget          int
	byteBudgetTruncated bool
}

// journalTrimRun calls service_status 24 times against the two-source
// fixtures. Each call advances past the source cache TTL and flips the
// container state, so every call records one journal entry. It returns the
// facts of the last response and its journal section.
func journalTrimRun(t *testing.T, budget, journalEntries int) (journalTrimFacts, *journalViewJSON) {
	t.Helper()
	dockerURL, _, setState := journalDockerFixture(t, 1)
	clock := &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	gatusURL := journalGatusFixture(t, clock)
	app := appFromConfigWithClock(t, journalCursorConfig(dockerURL, gatusURL, budget, journalEntries), clock.Now)
	call := journalSessionCall(t, app)
	var raw []byte
	for round := 0; round < 24; round++ {
		clock.Advance(10 * time.Minute)
		if round%2 == 1 {
			setState("exited")
		} else {
			setState("running")
		}
		raw = call("service_status", map[string]any{"service_id": "svc"})
	}
	var body struct {
		Items               []json.RawMessage `json:"items"`
		OmittedItems        int               `json:"omitted_items"`
		ByteSize            int               `json:"byte_size"`
		ByteBudget          int               `json:"byte_budget"`
		ByteBudgetTruncated bool              `json:"byte_budget_truncated"`
	}
	executableE2EDecode(t, raw, &body)
	return journalTrimFacts{
		items:               len(body.Items),
		omittedItems:        body.OmittedItems,
		byteSize:            body.ByteSize,
		byteBudget:          body.ByteBudget,
		byteBudgetTruncated: body.ByteBudgetTruncated,
	}, serviceStatusJournal(t, raw)
}

// TestServiceStatusJournalTrimBeforeItemsWithCursor detects a response byte
// budget that keeps journal entries and drops retrieved items when a cursor
// page exists. The cursor fields join the measured payload, so the budget
// check repeats inside the cursor fixpoint. The journal is supplementary
// context: the fixpoint must trim its oldest entries before it drops an item.
func TestServiceStatusJournalTrimBeforeItemsWithCursor(t *testing.T) {
	// Each budget lets the call without the journal deliver its retained item
	// with slack, while a full journal of 24 entries fills the rest of the
	// budget. The cursor fields then decide which section gives way.
	for _, budget := range []int{22528, 24576, 26624} {
		t.Run(fmt.Sprintf("budget_%d", budget), func(t *testing.T) {
			reference, refJournal := journalTrimRun(t, budget, 0)
			if refJournal != nil {
				t.Fatal("journal_max_entries: 0 produced a journal section")
			}
			// The reference delivers its retained item. A budget that cannot
			// hold the item even without the journal proves nothing here.
			if reference.items != 1 || reference.omittedItems != 1 || reference.byteBudgetTruncated {
				t.Fatalf("reference facts=%+v, want one delivered item, one omitted item, no budget trim", reference)
			}

			enabled, journal := journalTrimRun(t, budget, 200)
			if journal == nil {
				t.Fatal("enabled call has no journal section")
			}
			// The journal must not cost the response a retrieved item that
			// the same call without the journal delivers.
			if enabled.omittedItems != reference.omittedItems {
				t.Fatalf("omitted_items=%d, want %d like the call without the journal (items=%d, byte_budget_truncated=%v)",
					enabled.omittedItems, reference.omittedItems, enabled.items, enabled.byteBudgetTruncated)
			}
			if enabled.byteBudgetTruncated != reference.byteBudgetTruncated {
				t.Fatalf("byte_budget_truncated=%v, want %v like the call without the journal",
					enabled.byteBudgetTruncated, reference.byteBudgetTruncated)
			}
			if enabled.items != reference.items {
				t.Fatalf("items=%d, want %d like the call without the journal", enabled.items, reference.items)
			}
			if enabled.byteSize > enabled.byteBudget {
				t.Fatalf("byte_size=%d exceeds budget=%d", enabled.byteSize, enabled.byteBudget)
			}
			// The budget pressure shows up in the journal section instead:
			// every recorded entry is retained or counted, and the trim
			// removed entries rather than items.
			all := 24
			if len(journal.Entries)+journal.OmittedEntries != all {
				t.Fatalf("retained=%d omitted=%d total=%d: entries lost silently",
					len(journal.Entries), journal.OmittedEntries, all)
			}
			if journal.OmittedEntries == 0 && len(journal.Entries) != all {
				t.Fatal("entries are missing without an omitted_entries count")
			}
		})
	}
}

func TestRunSourceJournalReportsRedactions(t *testing.T) {
	app := appFromConfig(t, journalTestConfig)
	if app.Journal == nil {
		t.Fatal("journal is nil with journal_max_entries set")
	}
	at := time.Now().UTC()
	item := journalDockerItem("running", evidence.SeverityInfo, at)
	// The summary carries a credential that the built-in rules redact. The
	// item already reports the redactions of the adapter pass on its fields.
	item.Summary = "docker container app state=running token=secretvalue123"
	item.RedactionsApplied = 2
	outcome, _ := app.RunSource(context.Background(), "docker", evidence.SourceDocker,
		func(context.Context) ([]evidence.Item, error) {
			return []evidence.Item{item}, nil
		})
	if outcome.Status != "ok" {
		t.Fatalf("outcome status=%q", outcome.Status)
	}
	entries := app.Journal.Entries("svc")
	if len(entries) != 1 {
		t.Fatalf("entries=%d, want 1", len(entries))
	}
	entry := entries[0]
	if strings.Contains(entry.Summary, "secretvalue123") {
		t.Fatalf("entry summary keeps the credential: %q", entry.Summary)
	}
	if !strings.Contains(entry.Summary, "[REDACTED]") {
		t.Fatalf("entry summary shows no redaction marker: %q", entry.Summary)
	}
	// The entry reports the redactions of the evidence it derives from (2)
	// plus the redactions of the journal pass on the summary (1), like the
	// item reports its own count.
	if entry.RedactionsApplied != 3 {
		t.Fatalf("redactions_applied=%d, want 3 (2 inherited + 1 journal pass)", entry.RedactionsApplied)
	}
}

func TestServiceStatusJournalReportsEvictedEntries(t *testing.T) {
	url, _, setState := journalDockerFixture(t, 1)
	clock := &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	// A bound of two entries evicts the oldest entry on every new transition.
	raw := fmt.Sprintf(`version: 1
limits:
  journal_max_entries: 2
  source_cache_ttl: 5m
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  docker:
    kind: docker
    base_url: %s
services:
  - id: svc
    sources:
      docker: { source: docker, container_name: app-00 }
`, url)
	app := appFromConfigWithClock(t, raw, clock.Now)
	call := journalSessionCall(t, app)

	var journal *journalViewJSON
	for round := 0; round < 4; round++ {
		clock.Advance(10 * time.Minute)
		if round%2 == 1 {
			setState("exited")
		} else {
			setState("running")
		}
		journal = serviceStatusJournal(t, call("service_status", map[string]any{"service_id": "svc"}))
	}
	// Four observed transitions against a bound of two entries: the journal
	// holds the two newest entries and evicted the two oldest. A reader must
	// not mistake the short entry list for a quiet service.
	if journal == nil {
		t.Fatal("response has no journal section")
	}
	if journal.EvictedEntries != 2 {
		t.Fatalf("evicted_entries=%d, want 2", journal.EvictedEntries)
	}
	if len(journal.Entries) != 2 {
		t.Fatalf("retained entries=%d, want the bound 2", len(journal.Entries))
	}
	if journal.OmittedEntries != 0 {
		t.Fatalf("omitted_entries=%d, want 0 (the response budget trimmed nothing)", journal.OmittedEntries)
	}

	// The capabilities stats report the same evictions in their global count.
	raw2 := call("evidence_capabilities", map[string]any{})
	var caps struct {
		Journal *struct {
			Evictions uint64 `json:"evictions"`
		} `json:"journal"`
	}
	executableE2EDecode(t, raw2, &caps)
	if caps.Journal == nil {
		t.Fatal("capabilities have no journal stats while enabled")
	}
	if caps.Journal.Evictions != 2 {
		t.Fatalf("capabilities evictions=%d, want 2", caps.Journal.Evictions)
	}
}

// journalDockerAliasFixture serves one docker container list whose container
// carries a canonical name and an alias. A binding that selects the alias
// resolves through the second name, so the present item carries the canonical
// name and the absence item carries the configured selector. An empty list
// makes the adapter report the observed absence of the bound container.
func journalDockerAliasFixture(t *testing.T) (url string, setPresent func(bool)) {
	t.Helper()
	var present atomic.Bool
	present.Store(true)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/containers/json" {
			http.NotFound(w, r)
			return
		}
		list := make([]map[string]any, 0, 1)
		if present.Load() {
			list = append(list, map[string]any{
				"Names": []string{"/app-00", "/app-alias"}, "Image": "example/app:1",
				"State": "running", "Status": "Up 2 hours",
			})
		}
		_ = json.NewEncoder(w).Encode(list)
	}))
	t.Cleanup(upstream.Close)
	return upstream.URL, func(p bool) { present.Store(p) }
}

// TestServiceStatusJournalAbsenceClosesAliasedBinding detects a journal that
// keys an object on the display identity of the item. A binding that resolves
// through a second name produces a present item under the canonical name and
// an absence item under the configured selector. The observed absence must
// close the open entry of the same binding, not open an entry under a second
// object key that leaves the first entry stretch across the absence.
func TestServiceStatusJournalAbsenceClosesAliasedBinding(t *testing.T) {
	url, setPresent := journalDockerAliasFixture(t)
	clock := &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	raw := fmt.Sprintf(`version: 1
limits:
  journal_max_entries: 200
  source_cache_ttl: 5m
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  docker:
    kind: docker
    base_url: %s
services:
  - id: svc
    sources:
      docker: { source: docker, container_name: app-alias }
`, url)
	app := appFromConfigWithClock(t, raw, clock.Now)
	call := journalSessionCall(t, app)

	// 12:00: the binding resolves through the alias. The present item
	// carries the canonical name of the container.
	first := serviceStatusJournal(t, call("service_status", map[string]any{"service_id": "svc"}))
	if first == nil || len(first.Entries) != 1 {
		t.Fatalf("first journal=%+v, want one running entry", first)
	}
	if first.Entries[0].SourceID != "app-00" || first.Entries[0].State["state"] != "running" {
		t.Fatalf("first entry=%+v, want source_id app-00 with state running", first.Entries[0])
	}

	// 12:10: the container left the list. The absence item carries the
	// configured selector. The absence must close the open entry of the same
	// binding instead of opening an entry under a second object key.
	clock.Advance(10 * time.Minute)
	setPresent(false)
	second := serviceStatusJournal(t, call("service_status", map[string]any{"service_id": "svc"}))
	if second == nil || len(second.Entries) != 2 {
		t.Fatalf("second journal=%+v, want two entries (running, absent)", second)
	}
	if second.Entries[1].State["found"] != "false" {
		t.Fatalf("absence entry state=%v, want found=false", second.Entries[1].State)
	}
	if !second.Entries[0].LastObservedAt.Equal(first.Entries[0].LastObservedAt) {
		t.Fatalf("absence moved the closed entry last_observed_at %v -> %v",
			first.Entries[0].LastObservedAt, second.Entries[0].LastObservedAt)
	}

	// 12:20: the container is running again. The journal holds three entries,
	// and the first entry still ends at its last real running observation. No
	// state stretches across the observed absence.
	clock.Advance(10 * time.Minute)
	setPresent(true)
	third := serviceStatusJournal(t, call("service_status", map[string]any{"service_id": "svc"}))
	if third == nil || len(third.Entries) != 3 {
		t.Fatalf("third journal=%+v, want three entries (running, absent, running)", third)
	}
	if third.Entries[2].State["state"] != "running" {
		t.Fatalf("third entry state=%v, want running", third.Entries[2].State)
	}
	if !third.Entries[0].LastObservedAt.Equal(first.Entries[0].LastObservedAt) {
		t.Fatalf("first entry last_observed_at=%v, want %v (no stretch across the absence)",
			third.Entries[0].LastObservedAt, first.Entries[0].LastObservedAt)
	}
}

// journalBeszelHostFixture serves one beszel systems collection whose row
// carries a name and a host. A binding that selects the host resolves through
// the second identity tier, so the present item carries the row name and the
// absence item carries the configured selector. An empty collection makes the
// adapter report the observed absence of the bound system.
func journalBeszelHostFixture(t *testing.T) (url string, setPresent func(bool)) {
	t.Helper()
	var present atomic.Bool
	present.Store(true)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/collections/systems/records" {
			http.NotFound(w, r)
			return
		}
		items := make([]map[string]any, 0, 1)
		if present.Load() {
			items = append(items, map[string]any{
				"id": "rec000000000001", "name": "sys-00", "host": "host-alias", "status": "up",
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"page": 1, "perPage": 200, "totalPages": 1, "items": items,
		})
	}))
	t.Cleanup(upstream.Close)
	return upstream.URL, func(p bool) { present.Store(p) }
}

// TestServiceStatusJournalAbsenceClosesHostBoundSystem detects the same
// second-name keying fault as the docker alias case, in the beszel collector.
func TestServiceStatusJournalAbsenceClosesHostBoundSystem(t *testing.T) {
	url, setPresent := journalBeszelHostFixture(t)
	clock := &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	raw := fmt.Sprintf(`version: 1
limits:
  journal_max_entries: 200
  source_cache_ttl: 5m
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  beszel:
    kind: beszel
    base_url: %s
services:
  - id: svc
    sources:
      beszel: { source: beszel, system_name: host-alias }
`, url)
	app := appFromConfigWithClock(t, raw, clock.Now)
	call := journalSessionCall(t, app)

	// 12:00: the binding resolves through the host tier. The present item
	// carries the row name of the system.
	first := serviceStatusJournal(t, call("service_status", map[string]any{"service_id": "svc"}))
	if first == nil || len(first.Entries) != 1 {
		t.Fatalf("first journal=%+v, want one up entry", first)
	}
	if first.Entries[0].SourceID != "sys-00" || first.Entries[0].State["status"] != "up" {
		t.Fatalf("first entry=%+v, want source_id sys-00 with status up", first.Entries[0])
	}

	// 12:10: the system left the collection. The absence must close the open
	// entry of the same binding.
	clock.Advance(10 * time.Minute)
	setPresent(false)
	second := serviceStatusJournal(t, call("service_status", map[string]any{"service_id": "svc"}))
	if second == nil || len(second.Entries) != 2 {
		t.Fatalf("second journal=%+v, want two entries (up, absent)", second)
	}
	if second.Entries[1].State["found"] != "false" {
		t.Fatalf("absence entry state=%v, want found=false", second.Entries[1].State)
	}
	if !second.Entries[0].LastObservedAt.Equal(first.Entries[0].LastObservedAt) {
		t.Fatalf("absence moved the closed entry last_observed_at %v -> %v",
			first.Entries[0].LastObservedAt, second.Entries[0].LastObservedAt)
	}

	// 12:20: the system is up again. Three entries, and no stretch across the
	// observed absence.
	clock.Advance(10 * time.Minute)
	setPresent(true)
	third := serviceStatusJournal(t, call("service_status", map[string]any{"service_id": "svc"}))
	if third == nil || len(third.Entries) != 3 {
		t.Fatalf("third journal=%+v, want three entries (up, absent, up)", third)
	}
	if third.Entries[2].State["status"] != "up" {
		t.Fatalf("third entry state=%v, want up", third.Entries[2].State)
	}
	if !third.Entries[0].LastObservedAt.Equal(first.Entries[0].LastObservedAt) {
		t.Fatalf("first entry last_observed_at=%v, want %v (no stretch across the absence)",
			third.Entries[0].LastObservedAt, first.Entries[0].LastObservedAt)
	}
}

// TestRunSourceJournalSkipsUncoveredSnapshotKind detects a journal that
// records a snapshot item of a source kind without stable state attributes.
// The journal covers the snapshot kinds that journalStateAttrs names, and it
// fails closed for every other kind, even when an item carries the snapshot
// marker.
func TestRunSourceJournalSkipsUncoveredSnapshotKind(t *testing.T) {
	app := appFromConfig(t, journalTestConfig)
	if app.Journal == nil {
		t.Fatal("journal is nil with journal_max_entries set")
	}
	at := time.Now().UTC()
	item := journalDockerItem("running", evidence.SeverityInfo, at)
	item.Source = evidence.SourceGatus
	item.Kind = evidence.KindEndpointCheck
	outcome, _ := app.RunSource(context.Background(), "gatus", evidence.SourceGatus,
		func(context.Context) ([]evidence.Item, error) {
			return []evidence.Item{item}, nil
		})
	if outcome.Status != "ok" {
		t.Fatalf("outcome status=%q", outcome.Status)
	}
	if got := app.Journal.Entries("svc"); len(got) != 0 {
		t.Fatalf("entries=%d after an uncovered snapshot kind, want 0: %+v", len(got), got)
	}
}

// TestJournalObservationFailsClosedForUncoveredKind detects a
// journalObservation that journals a snapshot item of a source kind without
// stable state attributes. The attribute schema of the production path strips
// the snapshot marker of an uncovered kind before the observation, so this
// test calls the derivation directly: the derivation itself must fail closed,
// because a future schema or adapter change must not open the journal to a
// kind whose state attributes are undefined.
func TestJournalObservationFailsClosedForUncoveredKind(t *testing.T) {
	app := appFromConfig(t, journalTestConfig)
	if app.Journal == nil {
		t.Fatal("journal is nil with journal_max_entries set")
	}
	at := time.Now().UTC()
	item := journalDockerItem("running", evidence.SeverityInfo, at)
	item.Source = evidence.SourceGatus
	item.Kind = evidence.KindEndpointCheck
	if _, ok := app.journalObservation("gatus", evidence.SourceGatus, item); ok {
		t.Fatal("journalObservation accepted a snapshot item of an uncovered kind")
	}
	// A covered kind still derives an observation.
	if _, ok := app.journalObservation("docker", evidence.SourceDocker, journalDockerItem("running", evidence.SeverityInfo, at)); !ok {
		t.Fatal("journalObservation refused a snapshot item of a covered kind")
	}
}

// TestServiceStatusJournalEmptySectionCostsNoBudget detects a journal section
// that costs response budget while it holds no entry. The fixed part of the
// section (started_at and the note) cannot be trimmed, so an enabled journal
// with no entry must not appear in the response at all: the same call with
// the journal disabled and with the journal enabled but empty must deliver
// the same items under the same budget. The long display name tunes the
// response near the smallest accepted budget, so the fixed section cost
// decides whether the one retrieved item fits.
func TestServiceStatusJournalEmptySectionCostsNoBudget(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	url := journalGatusFixture(t, clock)
	configText := func(journalEntries int) string {
		return fmt.Sprintf(`version: 1
limits:
  journal_max_entries: %d
  max_incident_response_bytes: 8192
  source_cache_ttl: 5m
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  gatus:
    kind: gatus
    base_url: %s
services:
  - id: svc
    display_name: %s
    sources:
      gatus: { source: gatus, endpoint_key: api }
`, journalEntries, url, strings.Repeat("d", 256))
	}
	type facts struct {
		items               int
		omittedItems        int
		byteSize            int
		byteBudgetTruncated bool
		hasJournal          bool
	}
	callFacts := func(app *App) facts {
		t.Helper()
		call := journalSessionCall(t, app)
		raw := call("service_status", map[string]any{"service_id": "svc"})
		var body struct {
			Items               []json.RawMessage `json:"items"`
			OmittedItems        int               `json:"omitted_items"`
			ByteSize            int               `json:"byte_size"`
			ByteBudgetTruncated bool              `json:"byte_budget_truncated"`
		}
		executableE2EDecode(t, raw, &body)
		var probe map[string]json.RawMessage
		executableE2EDecode(t, raw, &probe)
		_, hasJournal := probe["journal"]
		return facts{
			items:               len(body.Items),
			omittedItems:        body.OmittedItems,
			byteSize:            body.ByteSize,
			byteBudgetTruncated: body.ByteBudgetTruncated,
			hasJournal:          hasJournal,
		}
	}

	// The gatus item carries no snapshot marker and no found=false attribute,
	// so an enabled journal records no entry for this service. The disabled
	// call delivers its one item under the smallest accepted budget.
	disabled := callFacts(appFromConfigWithClock(t, configText(0), clock.Now))
	if disabled.items != 1 || disabled.omittedItems != 0 || disabled.byteBudgetTruncated {
		t.Fatalf("disabled facts=%+v, want one delivered item under the calibrated budget", disabled)
	}
	if disabled.hasJournal {
		t.Fatal("disabled journal appears in the response")
	}
	if disabled.byteSize > 8192 {
		t.Fatalf("disabled byte_size=%d exceeds the budget 8192: the fixture lost its tuning", disabled.byteSize)
	}

	// The enabled journal holds no entry for this service. Its section must
	// not appear, and the response must deliver what the disabled call
	// delivers under the same budget.
	enabled := callFacts(appFromConfigWithClock(t, configText(16), clock.Now))
	if enabled.hasJournal {
		t.Fatal("enabled journal with no entry appears in the response")
	}
	if enabled.items != disabled.items || enabled.omittedItems != disabled.omittedItems ||
		enabled.byteBudgetTruncated != disabled.byteBudgetTruncated {
		t.Fatalf("enabled facts=%+v differ from disabled facts=%+v: the empty journal section cost budget",
			enabled, disabled)
	}
}

// TestTrimJournalToBudgetKeepsLargestFittingSuffix detects a response trim
// that drops more journal entries than the byte budget needs. The trim must
// keep the largest suffix of entries that fits: every dropped entry is
// counted, and adding back the newest dropped entry would exceed the budget.
func TestTrimJournalToBudgetKeepsLargestFittingSuffix(t *testing.T) {
	at := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	entries := make([]evidence.JournalEntry, 0, 10)
	for index := 0; index < 10; index++ {
		summary := "small state summary"
		if index == 0 {
			// The oldest entry is much larger than the average, so an
			// average-based chunk estimate drops too many entries.
			summary = strings.Repeat("large oldest entry summary ", 40)
		}
		observedAt := at.Add(time.Duration(index) * time.Minute)
		entries = append(entries, evidence.JournalEntry{
			ServiceID:       "svc",
			Source:          evidence.SourceDocker,
			SourceID:        fmt.Sprintf("app-%02d", index),
			Kind:            evidence.KindContainer,
			Severity:        evidence.SeverityInfo,
			State:           map[string]string{"state": "running"},
			Summary:         summary,
			FirstObservedAt: observedAt,
			LastObservedAt:  observedAt,
		})
	}
	newOut := func(budget int, kept []evidence.JournalEntry, omitted int) *ServiceStatusOut {
		return &ServiceStatusOut{
			ServiceID:  "svc",
			ByteBudget: budget,
			Journal: &JournalOut{
				StartedAt:      at.Format(time.RFC3339Nano),
				Entries:        kept,
				OmittedEntries: omitted,
				Note:           journalNote,
			},
		}
	}
	// Calibrate the budget so the largest fitting suffix is entries[1:]: the
	// response without the oldest entry fits exactly. The digit widths of
	// byte_budget and byte_size join the measured payload, so the calibration
	// repeats until the size settles.
	budget := 1 << 20
	for iteration := 0; iteration < 8; iteration++ {
		out := newOut(budget, slices.Clone(entries[1:]), 1)
		size := finalizeServiceStatusSize(out)
		if size == budget {
			break
		}
		budget = size
	}
	out := newOut(budget, slices.Clone(entries), 0)
	if finalizeServiceStatusSize(out) <= budget {
		t.Fatal("the full entry list fits the calibrated budget: the trim has nothing to do")
	}

	trimJournalToBudget(out)
	journal := out.Journal
	if len(journal.Entries)+journal.OmittedEntries != len(entries) {
		t.Fatalf("retained=%d omitted=%d total=%d: entries lost silently",
			len(journal.Entries), journal.OmittedEntries, len(entries))
	}
	if finalizeServiceStatusSize(out) > budget {
		t.Fatalf("byte_size=%d exceeds budget=%d after the trim", out.ByteSize, budget)
	}
	// The retained entries are a suffix of the original list.
	suffix := entries[len(entries)-len(journal.Entries):]
	for index := range suffix {
		if journal.Entries[index].SourceID != suffix[index].SourceID {
			t.Fatalf("retained entry %d source_id=%q, want the suffix entry %q",
				index, journal.Entries[index].SourceID, suffix[index].SourceID)
		}
	}
	// Maximality: adding back the newest dropped entry would exceed the
	// budget. An average-based chunk estimate violates this when the oldest
	// entries are larger than the average.
	if journal.OmittedEntries > 0 {
		newest := entries[journal.OmittedEntries-1]
		probe := newOut(budget, append([]evidence.JournalEntry{newest}, journal.Entries...), journal.OmittedEntries-1)
		if size := finalizeServiceStatusSize(probe); size <= budget {
			t.Fatalf("the trim dropped entry %q although the response fits with it (size=%d budget=%d): over-drop",
				newest.SourceID, size, budget)
		}
	}
}

// journalLongNameFixture serves one docker container list whose single
// container carries a long name. The long name and a long service display
// name tune the response near the smallest accepted byte budget.
func journalLongNameFixture(t *testing.T, containerName string) string {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/containers/json" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"Names": []string{"/" + containerName}, "Image": "example/app:1",
			"State": "running", "Status": "Up 2 hours",
		}})
	}))
	t.Cleanup(upstream.Close)
	return upstream.URL
}

// TestServiceStatusJournalTrimmedSectionCostsNoItem detects a journal section
// whose fixed floor costs a retrieved item after the byte budget trimmed all
// its entries. The budget trims the journal entries before it trims items,
// but the section floor (started_at, omitted_entries, and the note) cannot be
// trimmed. When the floor alone pushes the response over the budget, the item
// loop drops a retrieved item that the same call without the journal
// delivers. The journal is supplementary context: it must not cost a
// retrieved item, so the response drops the whole section when the floor does
// not fit.
func TestServiceStatusJournalTrimmedSectionCostsNoItem(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	containerName := strings.Repeat("c", 70)
	url := journalLongNameFixture(t, containerName)
	configText := func(journalEntries, budget int, displayName string) string {
		return fmt.Sprintf(`version: 1
limits:
  journal_max_entries: %d
  max_incident_response_bytes: %d
  max_evidence_items: 200
  source_cache_ttl: 5m
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  docker:
    kind: docker
    base_url: %s
services:
  - id: svc
    display_name: %s
    sources:
      docker: { source: docker, container_name: %s }
`, journalEntries, budget, url, displayName, containerName)
	}
	type facts struct {
		items               int
		omittedItems        int
		byteSize            int
		byteBudget          int
		byteBudgetTruncated bool
		deliveryComplete    bool
		hasJournal          bool
	}
	callFacts := func(app *App) facts {
		t.Helper()
		call := journalSessionCall(t, app)
		raw := call("service_status", map[string]any{"service_id": "svc"})
		var body struct {
			Items               []json.RawMessage `json:"items"`
			OmittedItems        int               `json:"omitted_items"`
			ByteSize            int               `json:"byte_size"`
			ByteBudget          int               `json:"byte_budget"`
			ByteBudgetTruncated bool              `json:"byte_budget_truncated"`
			DeliveryComplete    bool              `json:"delivery_complete"`
		}
		executableE2EDecode(t, raw, &body)
		var probe map[string]json.RawMessage
		executableE2EDecode(t, raw, &probe)
		_, hasJournal := probe["journal"]
		return facts{
			items:               len(body.Items),
			omittedItems:        body.OmittedItems,
			byteSize:            body.ByteSize,
			byteBudget:          body.ByteBudget,
			byteBudgetTruncated: body.ByteBudgetTruncated,
			deliveryComplete:    body.DeliveryComplete,
			hasJournal:          hasJournal,
		}
	}

	// Calibrate the display name so the disabled response reaches at least
	// the smallest accepted budget of 8192 bytes. The budget of the test is
	// the exact size of the disabled response: any journal section byte then
	// pushes the response over the budget.
	displayName := strings.Repeat("d", 200)
	var disabled facts
	for attempt := 0; attempt < 12; attempt++ {
		app := appFromConfigWithClock(t, configText(0, 1<<20, displayName), clock.Now)
		disabled = callFacts(app)
		if disabled.byteSize >= 8192 {
			break
		}
		// Grow the display name by the missing bytes plus a margin.
		missing := 8192 - disabled.byteSize
		displayName += strings.Repeat("d", missing+64)
	}
	if disabled.byteSize < 8192 {
		t.Fatalf("disabled byte_size=%d never reached the minimum budget 8192: the fixture lost its tuning", disabled.byteSize)
	}
	if disabled.items != 1 || disabled.omittedItems != 0 || disabled.byteBudgetTruncated {
		t.Fatalf("disabled facts=%+v with a large budget, want one delivered item", disabled)
	}

	// Set the budget to the exact size of the disabled response. The disabled
	// call delivers its one item at the exact budget.
	budget := disabled.byteSize
	appDisabled := appFromConfigWithClock(t, configText(0, budget, displayName), clock.Now)
	reference := callFacts(appDisabled)
	if reference.items != 1 || reference.omittedItems != 0 || reference.byteBudgetTruncated || !reference.deliveryComplete {
		t.Fatalf("reference facts=%+v at the exact budget, want one delivered item with delivery_complete", reference)
	}
	if reference.hasJournal {
		t.Fatal("disabled journal appears in the response")
	}

	// The enabled call records one journal entry. The byte budget trims the
	// entry, but the section floor must not cost the retrieved item: the
	// enabled call delivers the same item as the disabled call.
	appEnabled := appFromConfigWithClock(t, configText(64, budget, displayName), clock.Now)
	enabled := callFacts(appEnabled)
	if enabled.byteSize > enabled.byteBudget {
		t.Fatalf("enabled byte_size=%d exceeds budget=%d", enabled.byteSize, enabled.byteBudget)
	}
	if enabled.items != reference.items || enabled.omittedItems != reference.omittedItems ||
		enabled.byteBudgetTruncated != reference.byteBudgetTruncated ||
		enabled.deliveryComplete != reference.deliveryComplete {
		t.Fatalf("enabled facts=%+v differ from reference facts=%+v: the trimmed journal section cost a retrieved item",
			enabled, reference)
	}
}

// TestRunSourceJournalReportsSummaryTruncation detects a journal entry that
// cannot state that its summary was cut at the journal size bound. The journal
// pass applies redaction.ApplyAndTruncate at 256 bytes, like the item pass
// reports its own truncation in Item.Truncated. An entry whose summary the
// journal pass cut must carry the same marker.
func TestRunSourceJournalReportsSummaryTruncation(t *testing.T) {
	app := appFromConfig(t, journalTestConfig)
	if app.Journal == nil {
		t.Fatal("journal is nil with journal_max_entries set")
	}
	at := time.Now().UTC()

	// A summary longer than the journal bound of 256 bytes. The item pass
	// already truncated its own fields, so Item.Truncated is false: only the
	// journal pass cuts this summary.
	item := journalDockerItem("running", evidence.SeverityInfo, at)
	item.Summary = strings.Repeat("s", 300)
	item.Truncated = false
	outcome, _ := app.RunSource(context.Background(), "docker", evidence.SourceDocker,
		func(context.Context) ([]evidence.Item, error) {
			return []evidence.Item{item}, nil
		})
	if outcome.Status != "ok" {
		t.Fatalf("outcome status=%q", outcome.Status)
	}
	entries := app.Journal.Entries("svc")
	if len(entries) != 1 {
		t.Fatalf("entries=%d, want 1", len(entries))
	}
	entry := entries[0]
	if len(entry.Summary) > 256 {
		t.Fatalf("entry summary is %d bytes, want at most 256 after the journal pass", len(entry.Summary))
	}
	if !entry.Truncated {
		t.Fatal("entry.Truncated is false although the journal pass cut the summary at 256 bytes")
	}

	// A short summary is not cut, and the entry reports no truncation.
	app2 := appFromConfig(t, journalTestConfig)
	// The item time follows the construction of app2, because the journal
	// records no observation that reports a time before its start.
	at2 := time.Now().UTC()
	short := journalDockerItem("running", evidence.SeverityInfo, at2)
	short.Summary = "docker container app state=running"
	short.Truncated = false
	outcome, _ = app2.RunSource(context.Background(), "docker", evidence.SourceDocker,
		func(context.Context) ([]evidence.Item, error) {
			return []evidence.Item{short}, nil
		})
	if outcome.Status != "ok" {
		t.Fatalf("outcome status=%q", outcome.Status)
	}
	entries = app2.Journal.Entries("svc")
	if len(entries) != 1 {
		t.Fatalf("entries=%d, want 1", len(entries))
	}
	if entries[0].Truncated {
		t.Fatal("entry.Truncated is true although the journal pass cut nothing")
	}
}
