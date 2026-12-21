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

// retryClock is a manual clock. The Wait seam advances it instead of sleeping.
type retryClock struct {
	mu    sync.Mutex
	now   time.Time
	waits []time.Duration
}

func newRetryClock() *retryClock {
	return &retryClock{now: time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)}
}

func (c *retryClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *retryClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// Wait records the delay and moves the clock, so a test never sleeps.
func (c *retryClock) Wait(_ context.Context, delay time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.waits = append(c.waits, delay)
	c.now = c.now.Add(delay)
	return nil
}

func (c *retryClock) recordedWaits() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]time.Duration, len(c.waits))
	copy(out, c.waits)
	return out
}

// retryServer answers with a scripted sequence. The last entry repeats.
type retryServer struct {
	server *httptest.Server
	calls  atomic.Int32
	script []func(w http.ResponseWriter, r *http.Request)
}

func newRetryServer(t *testing.T, script ...func(w http.ResponseWriter, r *http.Request)) *retryServer {
	t.Helper()
	rs := &retryServer{script: script}
	rs.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		index := int(rs.calls.Add(1)) - 1
		if index >= len(rs.script) {
			index = len(rs.script) - 1
		}
		rs.script[index](w, r)
	}))
	t.Cleanup(rs.server.Close)
	return rs
}

func status(code int) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{}`))
	}
}

func ok(w http.ResponseWriter, r *http.Request) {
	_, _ = w.Write([]byte(`{"ok":true}`))
}

// retryClient builds a client with a fixed jitter of one half, a manual clock,
// and the given limits.
func retryClient(t *testing.T, clock *retryClock, jitter float64) *LockedClient {
	t.Helper()
	client := NewLockedClient(Options{
		Timeout: 4 * time.Second,
		Now:     clock.Now,
		Jitter:  func() float64 { return jitter },
		Wait:    clock.Wait,
	})
	return client
}

// TestRetryDisabledByDefault proves a transient status stays a plain response
// when no retry block is configured.
func TestRetryDisabledByDefault(t *testing.T) {
	server := newRetryServer(t, status(http.StatusServiceUnavailable), ok)
	clock := newRetryClock()
	client := retryClient(t, clock, 0)
	if err := client.RegisterDestination("a", server.server.URL); err != nil {
		t.Fatal(err)
	}
	if err := client.SetSourceLimits("a", SourceLimits{MaxRequestsPerMinute: 100, MaxInFlight: 2}); err != nil {
		t.Fatal(err)
	}
	resp, _, err := client.Get(context.Background(), "a", "/checks", nil) //nolint:bodyclose // the client closes the body
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status=%d, want 503", resp.StatusCode)
	}
	if got := server.calls.Load(); got != 1 {
		t.Fatalf("upstream requests=%d, want 1 without a retry policy", got)
	}
}

// TestRetryRecoversAndBacksOff proves the attempt count, the doubling backoff,
// and the recovery after two transient failures.
func TestRetryRecoversAndBacksOff(t *testing.T) {
	server := newRetryServer(t, status(http.StatusServiceUnavailable), status(http.StatusBadGateway), ok)
	clock := newRetryClock()
	client := retryClient(t, clock, 0)
	if err := client.RegisterDestination("a", server.server.URL); err != nil {
		t.Fatal(err)
	}
	if err := client.SetSourceLimits("a", SourceLimits{
		MaxRequestsPerMinute: 100,
		MaxInFlight:          2,
		Retry: RetryPolicy{
			MaxAttempts: 3,
			BaseDelay:   100 * time.Millisecond,
			MaxDelay:    400 * time.Millisecond,
		},
	}); err != nil {
		t.Fatal(err)
	}
	resp, _, err := client.Get(context.Background(), "a", "/checks", nil) //nolint:bodyclose // the client closes the body
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d, want 200", resp.StatusCode)
	}
	if got := server.calls.Load(); got != 3 {
		t.Fatalf("upstream requests=%d, want 3", got)
	}
	waits := clock.recordedWaits()
	if len(waits) != 2 {
		t.Fatalf("waits=%v, want two waits", waits)
	}
	// The jitter source returns 0, so each wait is half of the step.
	if waits[0] != 50*time.Millisecond || waits[1] != 100*time.Millisecond {
		t.Fatalf("waits=%v, want 50ms then 100ms", waits)
	}
}

// TestRetryDelayIsBoundedAndJittered proves the cap and the jitter range.
func TestRetryDelayIsBoundedAndJittered(t *testing.T) {
	clock := newRetryClock()
	low := retryClient(t, clock, 0)
	high := retryClient(t, clock, 0.999999)
	policy := RetryPolicy{MaxAttempts: 5, BaseDelay: 300 * time.Millisecond, MaxDelay: 500 * time.Millisecond}

	lowDelay, ok := low.retryDelay(policy, 1, nil, time.Time{})
	if !ok || lowDelay != 150*time.Millisecond {
		t.Fatalf("low delay=%v ok=%v, want 150ms", lowDelay, ok)
	}
	highDelay, ok := high.retryDelay(policy, 1, nil, time.Time{})
	if !ok || highDelay <= 150*time.Millisecond || highDelay > 300*time.Millisecond {
		t.Fatalf("high delay=%v ok=%v, want a value up to 300ms", highDelay, ok)
	}
	// Step three doubles past the cap, so the wait stops at max_delay.
	capped, ok := high.retryDelay(policy, 4, nil, time.Time{})
	if !ok || capped > 500*time.Millisecond {
		t.Fatalf("capped delay=%v ok=%v, want at most 500ms", capped, ok)
	}
}

// TestRetryHonorsRetryAfterCapped proves a Retry-After value raises the wait and
// stays under max_delay.
func TestRetryHonorsRetryAfterCapped(t *testing.T) {
	clock := newRetryClock()
	client := retryClient(t, clock, 0)
	policy := RetryPolicy{MaxAttempts: 3, BaseDelay: 100 * time.Millisecond, MaxDelay: 2 * time.Second}
	header := http.Header{}
	header.Set("Retry-After", "600")
	got, allowed := client.retryDelay(policy, 1, header, time.Time{})
	if !allowed {
		t.Fatalf("retryDelay rejected a Retry-After of 600 seconds")
	}
	if got != 2*time.Second {
		t.Fatalf("delay=%v, want the 2s cap", got)
	}
}

// TestRetryStopsOnTotalBudget proves the total time budget ends the retries.
func TestRetryStopsOnTotalBudget(t *testing.T) {
	server := newRetryServer(t, status(http.StatusServiceUnavailable))
	clock := newRetryClock()
	client := retryClient(t, clock, 0)
	if err := client.RegisterDestination("a", server.server.URL); err != nil {
		t.Fatal(err)
	}
	if err := client.SetSourceLimits("a", SourceLimits{
		MaxRequestsPerMinute: 100,
		MaxInFlight:          2,
		Retry: RetryPolicy{
			MaxAttempts:  5,
			BaseDelay:    300 * time.Millisecond,
			MaxDelay:     300 * time.Millisecond,
			TotalTimeout: 400 * time.Millisecond,
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.Get(context.Background(), "a", "/checks", nil); !errors.Is(err, ErrRetryPolicyExhausted) { //nolint:bodyclose // the client closes the body
		t.Fatalf("err=%v, want ErrRetryPolicyExhausted", err)
	}
	if got := server.calls.Load(); got != 3 {
		t.Fatalf("upstream requests=%d, want 3: the fourth wait would pass the 400ms budget", got)
	}
	waits := clock.recordedWaits()
	if len(waits) != 2 {
		t.Fatalf("waits=%v, want no third wait that would pass the budget", waits)
	}
	for _, wait := range waits {
		if wait != 150*time.Millisecond {
			t.Fatalf("wait=%v, want 150ms", wait)
		}
	}
}

// TestRetryAttemptLimit proves the attempt ceiling and the reported reason.
func TestRetryAttemptLimit(t *testing.T) {
	server := newRetryServer(t, status(http.StatusTooManyRequests))
	clock := newRetryClock()
	client := retryClient(t, clock, 0)
	if err := client.RegisterDestination("a", server.server.URL); err != nil {
		t.Fatal(err)
	}
	if err := client.SetSourceLimits("a", SourceLimits{
		MaxRequestsPerMinute: 100,
		MaxInFlight:          2,
		Retry: RetryPolicy{
			MaxAttempts: 3,
			BaseDelay:   50 * time.Millisecond,
			MaxDelay:    100 * time.Millisecond,
		},
	}); err != nil {
		t.Fatal(err)
	}
	_, _, err := client.Get(context.Background(), "a", "/checks", nil) //nolint:bodyclose
	if !errors.Is(err, ErrRetryPolicyExhausted) {
		t.Fatalf("err=%v, want ErrRetryPolicyExhausted", err)
	}
	if got := server.calls.Load(); got != 3 {
		t.Fatalf("upstream requests=%d, want 3", got)
	}
	if usage := client.SourceUsage("a"); usage.AdmittedInWindow != 3 {
		t.Fatalf("admitted=%d, want 3: every attempt spends one rate slot", usage.AdmittedInWindow)
	}
}

// TestRetrySkipsPermanentStatuses proves a permanent response is not repeated.
func TestRetrySkipsPermanentStatuses(t *testing.T) {
	for _, code := range []int{
		http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
		http.StatusNotFound, http.StatusUnprocessableEntity,
	} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			server := newRetryServer(t, status(code), ok)
			clock := newRetryClock()
			client := retryClient(t, clock, 0)
			if err := client.RegisterDestination("a", server.server.URL); err != nil {
				t.Fatal(err)
			}
			if err := client.SetSourceLimits("a", SourceLimits{
				MaxRequestsPerMinute: 100,
				MaxInFlight:          2,
				Retry: RetryPolicy{
					MaxAttempts: 3,
					BaseDelay:   50 * time.Millisecond,
					MaxDelay:    100 * time.Millisecond,
				},
			}); err != nil {
				t.Fatal(err)
			}
			resp, _, err := client.Get(context.Background(), "a", "/checks", nil) //nolint:bodyclose // the client closes the body
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			if resp.StatusCode != code {
				t.Fatalf("status=%d, want %d", resp.StatusCode, code)
			}
			if got := server.calls.Load(); got != 1 {
				t.Fatalf("upstream requests=%d, want 1 for a permanent status", got)
			}
		})
	}
}

// TestRetryRepeatsATransportFailure proves a reset connection is repeated.
func TestRetryRepeatsATransportFailure(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				t.Fatal("the test server does not support hijacking")
			}
			conn, _, err := hijacker.Hijack()
			if err != nil {
				t.Fatalf("hijack: %v", err)
			}
			_ = conn.Close()
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	clock := newRetryClock()
	client := retryClient(t, clock, 0)
	if err := client.RegisterDestination("a", server.URL); err != nil {
		t.Fatal(err)
	}
	if err := client.SetSourceLimits("a", SourceLimits{
		MaxRequestsPerMinute: 100,
		MaxInFlight:          2,
		Retry: RetryPolicy{
			MaxAttempts: 2,
			BaseDelay:   20 * time.Millisecond,
			MaxDelay:    40 * time.Millisecond,
		},
	}); err != nil {
		t.Fatal(err)
	}
	resp, _, err := client.Get(context.Background(), "a", "/checks", nil) //nolint:bodyclose // the client closes the body
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("status=%d, want 200 after the retry", resp.StatusCode)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("upstream requests=%d, want 2", got)
	}
}

// TestRetrySpendsSourceBudget proves a retry cannot exceed the rate limit.
func TestRetrySpendsSourceBudget(t *testing.T) {
	server := newRetryServer(t, status(http.StatusServiceUnavailable))
	clock := newRetryClock()
	client := retryClient(t, clock, 0)
	if err := client.RegisterDestination("a", server.server.URL); err != nil {
		t.Fatal(err)
	}
	if err := client.SetSourceLimits("a", SourceLimits{
		MaxRequestsPerMinute: 2,
		MaxInFlight:          2,
		Retry: RetryPolicy{
			MaxAttempts: 4,
			BaseDelay:   20 * time.Millisecond,
			MaxDelay:    40 * time.Millisecond,
		},
	}); err != nil {
		t.Fatal(err)
	}
	_, _, err := client.Get(context.Background(), "a", "/checks", nil) //nolint:bodyclose
	if !errors.Is(err, ErrRateLimitExceeded) {
		t.Fatalf("err=%v, want ErrRateLimitExceeded on the third attempt", err)
	}
	if got := server.calls.Load(); got != 2 {
		t.Fatalf("upstream requests=%d, want 2: the rate limit stops the retry", got)
	}
}

// TestRetryCanceledDeadlineIsNotRepeated proves a caller deadline stops at once.
func TestRetryCanceledDeadlineIsNotRepeated(t *testing.T) {
	server := newRetryServer(t, status(http.StatusServiceUnavailable), ok)
	clock := newRetryClock()
	client := retryClient(t, clock, 0)
	if err := client.RegisterDestination("a", server.server.URL); err != nil {
		t.Fatal(err)
	}
	if err := client.SetSourceLimits("a", SourceLimits{
		MaxRequestsPerMinute: 100,
		MaxInFlight:          2,
		Retry: RetryPolicy{
			MaxAttempts: 3,
			BaseDelay:   1 * time.Millisecond,
			MaxDelay:    2 * time.Millisecond,
		},
	}); err != nil {
		t.Fatal(err)
	}
	// A canceled caller sends nothing and does not enter the retry loop.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := client.Get(ctx, "a", "/checks", nil); !errors.Is(err, context.Canceled) { //nolint:bodyclose
		t.Fatalf("err=%v, want context.Canceled", err)
	}
	if got := server.calls.Load(); got != 0 {
		t.Fatalf("upstream requests=%d, want 0 after cancellation", got)
	}
}
