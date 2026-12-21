package httpx

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// limitedSource registers one destination with limits on a manual-clock client.
func limitedSource(t *testing.T, client *LockedClient, name, baseURL string, limits SourceLimits) {
	t.Helper()
	if err := client.RegisterDestination(name, baseURL); err != nil {
		t.Fatal(err)
	}
	if err := client.SetSourceLimits(name, limits); err != nil {
		t.Fatal(err)
	}
}

// TestSourceBudgetIgnoresHeaderSets proves that a second header set does not
// give one source a second budget. Two sources that share a base URL stay
// independent, because each configuration entry owns its limits.
func TestSourceBudgetIgnoresHeaderSets(t *testing.T) {
	server := newRetryServer(t, ok)
	client := newLimitedClient(t, newRetryClock().Now, 0)
	limitedSource(t, client, "a", server.server.URL, SourceLimits{MaxRequestsPerMinute: 1, MaxInFlight: 1})
	limitedSource(t, client, "b", server.server.URL, SourceLimits{MaxRequestsPerMinute: 1, MaxInFlight: 1})
	ctx := context.Background()
	if _, _, err := client.Get(ctx, "a", "/x", map[string]string{"X-Scope": "one"}); err != nil { //nolint:bodyclose // the client closes the body
		t.Fatal(err)
	}
	if _, _, err := client.Get(ctx, "a", "/x", map[string]string{"X-Scope": "two"}); !errors.Is(err, ErrRateLimitExceeded) { //nolint:bodyclose // the client closes the body
		t.Fatalf("second header set err=%v, want ErrRateLimitExceeded", err)
	}
	if _, _, err := client.Get(ctx, "b", "/x", nil); err != nil { //nolint:bodyclose // the client closes the body
		t.Fatalf("a second source on the same base URL: %v", err)
	}
}

// TestRateWindowStartsAtAdmission proves that a queued request enters the
// sliding window when it is sent, not when it joined the queue.
func TestRateWindowStartsAtAdmission(t *testing.T) {
	server := newLimitServer(t)
	clock := newRetryClock()
	client := newLimitedClient(t, clock.Now, time.Hour)
	limitedSource(t, client, "a", server.server.URL, SourceLimits{MaxRequestsPerMinute: 10, MaxInFlight: 1})
	done := make(chan error, 2)
	for _, path := range []string{"/one", "/two"} {
		go func() {
			_, _, err := client.Get(context.Background(), "a", path, nil) //nolint:bodyclose // the client closes the body
			done <- err
		}()
	}
	waitForLimitState(t, "one request upstream and one in the queue", func() bool {
		return client.Stats().Misses == 2 && server.calls.Load() == 1
	})
	time.Sleep(20 * time.Millisecond) // Let the second caller reach the queue.
	clock.Advance(50 * time.Second)
	server.open()
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	clock.Advance(15 * time.Second)
	if _, _, err := client.Get(context.Background(), "a", "/three", nil); err != nil { //nolint:bodyclose // the client closes the body
		t.Fatal(err)
	}
	if got := client.SourceUsage("a").AdmittedInWindow; got != 2 {
		t.Fatalf("admitted=%d, want 2: the queued request was sent 15 seconds ago", got)
	}
}

// TestRetryAfterForms covers both header forms and unusable values.
func TestRetryAfterForms(t *testing.T) {
	clock := newRetryClock()
	client := retryClient(t, clock, 0)
	policy := RetryPolicy{MaxAttempts: 3, BaseDelay: 100 * time.Millisecond, MaxDelay: 5 * time.Second}
	const backoff = 50 * time.Millisecond
	date := func(d time.Duration) string { return clock.Now().Add(d).Format(http.TimeFormat) }
	cases := []struct {
		name   string
		values []string
		want   time.Duration
	}{
		{"seconds", []string{"3"}, 3 * time.Second},
		{"zero", []string{"0"}, backoff},
		{"negative", []string{"-5"}, backoff},
		{"above one hour", []string{"7200"}, 5 * time.Second},
		{"integer overflow", []string{"99999999999999999999999"}, 5 * time.Second},
		{"date", []string{date(4 * time.Second)}, 4 * time.Second},
		{"past date", []string{date(-time.Hour)}, backoff},
		{"distant date", []string{date(400 * 24 * time.Hour)}, 5 * time.Second},
		{"malformed", []string{"soon"}, backoff},
		{"repeated", []string{"3", "4"}, backoff},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, allowed := client.retryDelay(policy, 1, http.Header{"Retry-After": tc.values}, time.Time{})
			if !allowed || got != tc.want {
				t.Fatalf("delay=%v allowed=%v, want %v", got, allowed, tc.want)
			}
		})
	}
}

// TestRetryClassifiesTransportFailures proves which failures use a second
// attempt. The wait count shows a repeat, because each repeat waits first.
func TestRetryClassifiesTransportFailures(t *testing.T) {
	tlsServer := httptest.NewUnstartedServer(http.HandlerFunc(ok))
	tlsServer.Config.ErrorLog = log.New(io.Discard, "", 0)
	tlsServer.StartTLS()
	defer tlsServer.Close()
	partial := newRetryServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("short"))
	})
	closed := httptest.NewServer(http.HandlerFunc(ok))
	closedURL := closed.URL
	closed.Close()
	_, loopback, _ := net.ParseCIDR("127.0.0.0/8")
	_, other, _ := net.ParseCIDR("192.0.2.0/24")

	cases := []struct {
		name    string
		url     string
		allowed []*net.IPNet
		repeats bool
	}{
		{name: "untrusted certificate", url: tlsServer.URL},
		{name: "address policy", url: closedURL, allowed: []*net.IPNet{other}},
		{name: "refused", url: closedURL, repeats: true},
		{name: "refused with an address policy", url: closedURL, allowed: []*net.IPNet{loopback}, repeats: true},
		{name: "early end of the body", url: partial.server.URL, repeats: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clock := newRetryClock()
			client := NewLockedClient(Options{Timeout: 4 * time.Second, Now: clock.Now, Wait: clock.Wait, AllowedCIDRs: tc.allowed})
			limitedSource(t, client, "a", tc.url, SourceLimits{Retry: RetryPolicy{MaxAttempts: 2}})
			_, _, err := client.Get(context.Background(), "a", "/x", nil) //nolint:bodyclose // the client closes the body
			if err == nil {
				t.Fatal("the request succeeded")
			}
			if repeated := len(clock.recordedWaits()) == 1; repeated != tc.repeats {
				t.Fatalf("repeated=%v, want %v (err=%v)", repeated, tc.repeats, err)
			}
			if exhausted := errors.Is(err, ErrRetryPolicyExhausted); exhausted != tc.repeats {
				t.Fatalf("exhausted=%v, want %v (err=%v)", exhausted, tc.repeats, err)
			}
		})
	}
}

// TestRetryTotalTimeoutStopsARunningRepeat proves that a repeat which hangs
// ends at total_timeout and not at the longer caller deadline.
func TestRetryTotalTimeoutStopsARunningRepeat(t *testing.T) {
	server := newRetryServer(t, status(http.StatusServiceUnavailable), func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	client := newLimitedClient(t, nil, 0)
	limitedSource(t, client, "a", server.server.URL, SourceLimits{
		MaxInFlight: 1,
		Retry:       RetryPolicy{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: time.Millisecond, TotalTimeout: 500 * time.Millisecond},
	})
	_, _, err := client.Get(context.Background(), "a", "/x", nil) //nolint:bodyclose // the client closes the body
	if !errors.Is(err, ErrRetryPolicyExhausted) || !strings.Contains(err.Error(), "503") {
		t.Fatalf("err=%v, want an exhausted policy that keeps the last status", err)
	}
	if got := client.SourceUsage("a").InFlight; got != 0 {
		t.Fatalf("in flight=%d, want 0", got)
	}
}

// TestCanceledCallersReleaseSlots proves that a leader canceled in its backoff
// and a caller canceled in the queue keep no slot, and that a coalesced waiter
// then completes the read.
func TestCanceledCallersReleaseSlots(t *testing.T) {
	server := newRetryServer(t, status(http.StatusServiceUnavailable), ok)
	inBackoff := make(chan struct{})
	var waits atomic.Int32
	client := NewLockedClient(Options{Timeout: 4 * time.Second, CacheTTL: time.Hour, Wait: func(ctx context.Context, _ time.Duration) error {
		if waits.Add(1) == 1 {
			close(inBackoff)
		}
		<-ctx.Done()
		return ctx.Err()
	}})
	limitedSource(t, client, "a", server.server.URL, SourceLimits{MaxInFlight: 1, Retry: RetryPolicy{MaxAttempts: 2}})
	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	defer cancelLeader()
	leader, waiter := make(chan error, 1), make(chan error, 1)
	get := func(ctx context.Context, out chan<- error) {
		_, _, err := client.Get(ctx, "a", "/x", nil) //nolint:bodyclose // the client closes the body
		out <- err
	}
	go get(leaderCtx, leader)
	<-inBackoff
	if got := client.SourceUsage("a").InFlight; got != 0 {
		t.Fatalf("in flight during the backoff=%d, want 0", got)
	}
	go get(context.Background(), waiter)
	waitForLimitState(t, "the waiter to join", func() bool { return client.Stats().Misses == 2 })
	cancelLeader()
	if err := <-leader; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader err=%v, want context.Canceled", err)
	}
	if err := <-waiter; err != nil {
		t.Fatalf("waiter err=%v, want the second response", err)
	}

	held := newLimitServer(t)
	limitedSource(t, client, "b", held.server.URL, SourceLimits{MaxInFlight: 1})
	holder := make(chan error, 1)
	go func() {
		_, _, err := client.Get(context.Background(), "b", "/hold", nil) //nolint:bodyclose // the client closes the body
		holder <- err
	}()
	waitForLimitState(t, "the slot to be busy", func() bool { return held.calls.Load() == 1 })
	queuedCtx, cancelQueued := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancelQueued()
	if _, _, err := client.Get(queuedCtx, "b", "/queued", nil); !errors.Is(err, ErrConcurrencyLimitExceeded) { //nolint:bodyclose // the client closes the body
		t.Fatalf("queued err=%v, want ErrConcurrencyLimitExceeded", err)
	}
	held.open()
	if err := <-holder; err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.Get(context.Background(), "b", "/after", nil); err != nil { //nolint:bodyclose // the client closes the body
		t.Fatalf("the slot stayed busy: %v", err)
	}
}
