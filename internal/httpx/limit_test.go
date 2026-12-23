package httpx

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// limitServer counts requests and records the peak concurrency of a handler.
type limitServer struct {
	server *httptest.Server
	calls  atomic.Int32
	active atomic.Int32
	peak   atomic.Int32

	mu      sync.Mutex
	release chan struct{}
}

func newLimitServer(t *testing.T) *limitServer {
	t.Helper()
	s := &limitServer{release: make(chan struct{})}
	s.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := s.active.Add(1)
		for {
			old := s.peak.Load()
			if current <= old || s.peak.CompareAndSwap(old, current) {
				break
			}
		}
		s.calls.Add(1)
		s.mu.Lock()
		gate := s.release
		s.mu.Unlock()
		<-gate
		s.active.Add(-1)
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(s.server.Close)
	t.Cleanup(s.open)
	return s
}

// open releases every blocked handler. It is safe to call more than once.
func (s *limitServer) open() {
	s.mu.Lock()
	defer s.mu.Unlock()
	select {
	case <-s.release:
	default:
		close(s.release)
	}
}

func newLimitedClient(t *testing.T, clock func() time.Time, cacheTTL time.Duration) *LockedClient {
	t.Helper()
	client := NewLockedClient(Options{Timeout: 4 * time.Second, CacheTTL: cacheTTL, Now: clock})
	return client
}

// waitForLimitState waits for a condition without a fixed sleep.
func waitForLimitState(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestUsagePrunesTheWindow detects admissions that are outside the sliding
// minute and still counted.
func TestUsagePrunesTheWindow(t *testing.T) {
	clock := newRetryClock()
	l := newSourceLimiter(SourceLimits{MaxRequestsPerMinute: 5, MaxInFlight: 2}, clock.Now)
	for range 3 {
		release, err := l.acquire(context.Background())
		if err != nil {
			t.Fatalf("acquire: %v", err)
		}
		release()
	}
	if _, admitted := l.usage(); admitted != 3 {
		t.Fatalf("admitted = %d, want 3 in the window", admitted)
	}
	clock.Advance(2 * time.Minute)
	inFlight, admitted := l.usage()
	if inFlight != 0 || admitted != 0 {
		t.Fatalf("usage after two minutes = (%d, %d), want (0, 0)", inFlight, admitted)
	}
}

// TestRateCeilingPerSource proves the sliding-minute ceiling of one source and
// the independence of another source on the same client.
func TestRateCeilingPerSource(t *testing.T) {
	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer fast.Close()
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer slow.Close()

	clock := newRetryClock()
	client := newLimitedClient(t, clock.Now, 0)
	for name, raw := range map[string]string{"a": slow.URL, "b": fast.URL} {
		if err := client.RegisterDestination(name, raw); err != nil {
			t.Fatal(err)
		}
	}
	if err := client.SetSourceLimits("a", SourceLimits{MaxRequestsPerMinute: 2, MaxInFlight: 4}); err != nil {
		t.Fatal(err)
	}
	if err := client.SetSourceLimits("b", SourceLimits{MaxRequestsPerMinute: 2, MaxInFlight: 4}); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	for attempt := 1; attempt <= 2; attempt++ {
		if _, _, err := client.Get(ctx, "a", "/checks", nil); err != nil { //nolint:bodyclose // the client closes the body
			t.Fatalf("source a request %d: %v", attempt, err)
		}
	}
	if _, _, err := client.Get(ctx, "a", "/checks", nil); !errors.Is(err, ErrRateLimitExceeded) { //nolint:bodyclose // the client closes the body
		t.Fatalf("third request err=%v, want ErrRateLimitExceeded", err)
	}
	if usage := client.SourceUsage("a"); usage.AdmittedInWindow != 2 || usage.InFlight != 0 {
		t.Fatalf("source a usage=%+v, want two admitted and no slot held", usage)
	}
	// The saturated source must not affect an unrelated source.
	if _, _, err := client.Get(ctx, "b", "/checks", nil); err != nil { //nolint:bodyclose // the client closes the body
		t.Fatalf("source b request: %v", err)
	}
	clock.Advance(61 * time.Second)
	if _, _, err := client.Get(ctx, "a", "/checks", nil); err != nil { //nolint:bodyclose // the client closes the body
		t.Fatalf("source a request after the window: %v", err)
	}
}

// TestConcurrencyCeilingPerSource proves the in-flight ceiling of one source.
func TestConcurrencyCeilingPerSource(t *testing.T) {
	server := newLimitServer(t)
	clock := newRetryClock()
	// The cache is active so the miss counter shows both callers reached the
	// request path. Two different paths cannot coalesce.
	client := newLimitedClient(t, clock.Now, time.Hour)
	if err := client.RegisterDestination("a", server.server.URL); err != nil {
		t.Fatal(err)
	}
	if err := client.SetSourceLimits("a", SourceLimits{MaxRequestsPerMinute: 100, MaxInFlight: 1}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, path := range []string{"/one", "/two"} {
		wg.Add(1)
		go func(path string) {
			defer wg.Done()
			_, _, err := client.Get(context.Background(), "a", path, nil) //nolint:bodyclose // the client closes the body
			errs <- err
		}(path)
	}
	waitForLimitState(t, "both callers and the first upstream request", func() bool {
		return client.Stats().Misses >= 2 && server.calls.Load() >= 1
	})
	if got := server.calls.Load(); got != 1 {
		t.Fatalf("upstream requests=%d, want 1 while the only slot is busy", got)
	}
	if usage := client.SourceUsage("a"); usage.InFlight != 1 {
		t.Fatalf("in flight=%d, want 1", usage.InFlight)
	}
	server.open()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("request: %v", err)
		}
	}
	if got := server.peak.Load(); got != 1 {
		t.Fatalf("peak concurrency=%d, want 1", got)
	}
	if got := server.calls.Load(); got != 2 {
		t.Fatalf("upstream requests=%d, want 2", got)
	}
	if usage := client.SourceUsage("a"); usage.InFlight != 0 {
		t.Fatalf("in flight after the requests=%d, want 0", usage.InFlight)
	}
}

// TestCacheHitAndCoalescedWaitTakeNoUpstreamSlot proves a warm hit and a
// coalesced wait consume no rate slot and no in-flight slot.
func TestCacheHitAndCoalescedWaitTakeNoUpstreamSlot(t *testing.T) {
	server := newLimitServer(t)
	clock := newRetryClock()
	client := newLimitedClient(t, clock.Now, time.Hour)
	if err := client.RegisterDestination("a", server.server.URL); err != nil {
		t.Fatal(err)
	}
	if err := client.SetSourceLimits("a", SourceLimits{MaxRequestsPerMinute: 1, MaxInFlight: 1}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for index := 0; index < 2; index++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := client.Get(context.Background(), "a", "/checks", nil) //nolint:bodyclose // the client closes the body
			errs <- err
		}()
	}
	waitForLimitState(t, "both callers to reach the request path", func() bool {
		return client.Stats().Misses >= 2
	})
	server.open()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("coalesced request: %v", err)
		}
	}
	if got := server.calls.Load(); got != 1 {
		t.Fatalf("upstream requests=%d, want 1 for two coalesced callers", got)
	}
	if got := client.Stats().Coalesced; got != 1 {
		t.Fatalf("coalesced=%d, want 1", got)
	}
	// A warm cache hit needs no slot, so the one-slot budget still allows it.
	if _, _, err := client.Get(context.Background(), "a", "/checks", nil); err != nil { //nolint:bodyclose // the client closes the body
		t.Fatalf("warm cache hit: %v", err)
	}
	if got := server.calls.Load(); got != 1 {
		t.Fatalf("upstream requests=%d, want 1 after a warm cache hit", got)
	}
	if usage := client.SourceUsage("a"); usage.AdmittedInWindow != 1 {
		t.Fatalf("admitted=%d, want 1: a cache hit and a coalesced wait spend no slot", usage.AdmittedInWindow)
	}
}

// TestSetSourceLimitsRejectsUnknownDestination proves a wiring mistake shows.
func TestSetSourceLimitsRejectsUnknownDestination(t *testing.T) {
	client := NewLockedClient(Options{})
	if err := client.SetSourceLimits("missing", SourceLimits{MaxRequestsPerMinute: 1}); !errors.Is(err, errUnknownDest) {
		t.Fatalf("err=%v, want errUnknownDest", err)
	}
}
