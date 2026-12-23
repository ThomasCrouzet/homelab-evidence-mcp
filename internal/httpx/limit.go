package httpx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrRateLimitExceeded reports that a source used its whole sliding-minute request
// budget. The rejected request sent nothing upstream.
var ErrRateLimitExceeded = errors.New("source request budget exceeded")

// ErrConcurrencyLimitExceeded reports that a source reached its in-flight ceiling and
// no slot became free before the caller deadline. The rejected request sent
// nothing upstream.
var ErrConcurrencyLimitExceeded = errors.New("source concurrency limit reached")

// ErrRetryPolicyExhausted reports that an opt-in retry policy used every attempt or
// the whole retry time budget without a usable response.
var ErrRetryPolicyExhausted = errors.New("source retry policy exhausted")

// LimitReached reports that the source limits or the retry policy ended a
// request. Another path on the same source meets the same limit, so an adapter
// must not try its fallback paths.
func LimitReached(err error) bool {
	return errors.Is(err, ErrRateLimitExceeded) ||
		errors.Is(err, ErrConcurrencyLimitExceeded) ||
		errors.Is(err, ErrRetryPolicyExhausted)
}

// maxRetryAfterSeconds bounds a Retry-After wait before the retry policy caps
// it. It stops an oversized value from overflowing a duration.
const maxRetryAfterSeconds = 3600

// SourceLimits bounds real upstream requests for one source. A cache hit and a
// coalesced wait use no slot.
type SourceLimits struct {
	// MaxRequestsPerMinute bounds admitted requests in a sliding minute. Zero
	// removes the rate ceiling.
	MaxRequestsPerMinute int
	// MaxInFlight bounds concurrent upstream requests for the source. Zero
	// removes the concurrency ceiling.
	MaxInFlight int
	// Retry is off when MaxAttempts is smaller than 2.
	Retry RetryPolicy
}

// RetryPolicy bounds opt-in retries of transient GET failures. Every attempt
// counts toward the source rate and in-flight limits.
type RetryPolicy struct {
	// MaxAttempts is the total attempt count, including the first request.
	MaxAttempts int
	// BaseDelay is the first backoff step. Later steps double it.
	BaseDelay time.Duration
	// MaxDelay caps one backoff step, a Retry-After wait, and the jitter sum.
	MaxDelay time.Duration
	// TotalTimeout bounds the waits and the repeated attempts, measured from
	// the start of the first attempt. The caller deadline alone bounds the
	// first attempt. Zero leaves the caller deadline as the only bound.
	TotalTimeout time.Duration
}

// Enabled reports whether the policy allows more than one attempt.
func (p RetryPolicy) Enabled() bool { return p.MaxAttempts > 1 }

// withDefaults fills the fallback values for an enabled policy.
func (p RetryPolicy) withDefaults() RetryPolicy {
	if p.BaseDelay <= 0 {
		p.BaseDelay = 200 * time.Millisecond
	}
	if p.MaxDelay < p.BaseDelay {
		p.MaxDelay = 2 * time.Second
		if p.MaxDelay < p.BaseDelay {
			p.MaxDelay = p.BaseDelay
		}
	}
	return p
}

// sourceLimiter holds the rate window, the in-flight counter and the retry
// policy of one source. Each source has an independent limiter, so a saturated
// source cannot hold a slot that another source needs.
type sourceLimiter struct {
	mu       sync.Mutex
	limits   SourceLimits
	now      func() time.Time
	sem      chan struct{}
	recent   []time.Time
	inFlight int
}

func newSourceLimiter(limits SourceLimits, now func() time.Time) *sourceLimiter {
	limits.Retry = limits.Retry.withDefaults()
	l := &sourceLimiter{limits: limits, now: now}
	if limits.MaxInFlight > 0 {
		l.sem = make(chan struct{}, limits.MaxInFlight)
	}
	return l
}

// acquire reserves one in-flight slot and one rate slot for one real request.
// The caller must call the returned release function after the attempt ends.
// A rate rejection releases the in-flight slot before it returns.
func (l *sourceLimiter) acquire(ctx context.Context) (func(), error) {
	if l == nil {
		return func() {}, nil
	}
	if l.sem != nil {
		select {
		case l.sem <- struct{}{}:
		case <-ctx.Done():
			return nil, fmt.Errorf("%w (%d in flight): %w", ErrConcurrencyLimitExceeded, l.limits.MaxInFlight, ctx.Err())
		}
	}
	// Read the clock after the queue wait. The window counts send times.
	now := l.now()
	l.mu.Lock()
	l.pruneLocked(now)
	if limit := l.limits.MaxRequestsPerMinute; limit > 0 && len(l.recent) >= limit {
		l.mu.Unlock()
		l.releaseSlot()
		return nil, fmt.Errorf("%w (%d per minute)", ErrRateLimitExceeded, limit)
	}
	l.recent = append(l.recent, now)
	l.inFlight++
	l.mu.Unlock()
	return l.release, nil
}

func (l *sourceLimiter) release() {
	l.mu.Lock()
	if l.inFlight > 0 {
		l.inFlight--
	}
	l.mu.Unlock()
	l.releaseSlot()
}

func (l *sourceLimiter) releaseSlot() {
	if l.sem != nil {
		<-l.sem
	}
}

func (l *sourceLimiter) pruneLocked(now time.Time) {
	cutoff := now.Add(-time.Minute)
	kept := l.recent[:0]
	for _, at := range l.recent {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	l.recent = kept
}

func (l *sourceLimiter) retryPolicy() RetryPolicy { return l.limits.Retry }

func (l *sourceLimiter) usage() (inFlight, admitted int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Count only the admissions inside the sliding minute.
	l.pruneLocked(l.now())
	return l.inFlight, len(l.recent)
}

// SourceUsage describes the current limit usage of one destination.
type SourceUsage struct {
	InFlight         int
	AdmittedInWindow int
}

// SetSourceLimits sets the rate, concurrency and retry limits of one
// destination. Call it at startup, after RegisterDestination. A later call
// gives the destination a new empty window and in-flight counter.
func (c *LockedClient) SetSourceLimits(destName string, limits SourceLimits) error {
	c.mu.RLock()
	_, ok := c.destinations[destName]
	c.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: %s", errUnknownDest, destName)
	}
	c.limitsMu.Lock()
	defer c.limitsMu.Unlock()
	c.limiters[destName] = newSourceLimiter(limits, c.clock)
	return nil
}

// limiterFor gives the limiter of one destination. The key is the destination
// name alone, so a second header set cannot give a source a second budget. It
// returns nil when the destination has no limits.
func (c *LockedClient) limiterFor(destName string) *sourceLimiter {
	c.limitsMu.Lock()
	defer c.limitsMu.Unlock()
	return c.limiters[destName]
}

// SourceUsage reports the current limit usage of one destination. It returns a
// zero value when the destination has no limits.
func (c *LockedClient) SourceUsage(destName string) SourceUsage {
	limiter := c.limiterFor(destName)
	if limiter == nil {
		return SourceUsage{}
	}
	inFlight, admitted := limiter.usage()
	return SourceUsage{InFlight: inFlight, AdmittedInWindow: admitted}
}

// retryableStatus reports the status codes that a retry policy may repeat. It
// never includes 401, 403, or a permanent client error.
func retryableStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout, http.StatusTooManyRequests,
		http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// errAllAddressesFailed reports that every permitted address refused the dial.
var errAllAddressesFailed = errors.New("all permitted destination addresses failed")

// transientNetError reports a network failure that a retry can repeat: a
// timeout, a failed dial, a reset connection, or an early end of the response.
// The end of the caller context, a rejected redirect, a rejected address, and a
// certificate failure are not transient.
func transientNetError(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	// url.Error implements net.Error for every failure, so only its Timeout
	// result is a signal.
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return dnsErr.IsTemporary
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		// A TLS alert uses the "remote error" and "local error" operations.
		return opErr.Op == "dial" || opErr.Op == "read" || opErr.Op == "write"
	}
	return errors.Is(err, errAllAddressesFailed) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// retryDelay gives the wait before the next attempt. It applies exponential
// backoff, jitter, a Retry-After floor capped by MaxDelay, and the total time
// budget. A false result means the wait would pass the budget.
func (c *LockedClient) retryDelay(policy RetryPolicy, attempt int, header http.Header, deadline time.Time) (time.Duration, bool) {
	base := policy.BaseDelay
	if base <= 0 {
		base = 200 * time.Millisecond
	}
	limit := policy.MaxDelay
	if limit < base {
		limit = base
	}
	step := base
	for index := 1; index < attempt; index++ {
		if step >= limit {
			step = limit
			break
		}
		step *= 2
	}
	if step > limit {
		step = limit
	}
	// Full jitter in the range from half the step to the whole step, so retries
	// from different sources do not align.
	fraction := c.jitterFraction()
	if fraction < 0 {
		fraction = 0
	}
	if fraction >= 1 {
		fraction = 0.999999
	}
	delay := time.Duration(float64(step) * (0.5 + 0.5*fraction))
	if delay <= 0 {
		delay = step / 2
	}
	if wait, ok := parseRetryAfter(header, c.clock()); ok && wait > delay {
		delay = wait
	}
	if delay > limit {
		delay = limit
	}
	if !deadline.IsZero() && !c.clock().Add(delay).Before(deadline) {
		return 0, false
	}
	return delay, true
}

// parseRetryAfter reads one Retry-After value in delta-seconds or HTTP-date
// form. A value above one hour gives one hour. An unusable value is absent.
func parseRetryAfter(header http.Header, now time.Time) (time.Duration, bool) {
	if header == nil {
		return 0, false
	}
	values := header.Values("Retry-After")
	if len(values) != 1 {
		return 0, false
	}
	raw := strings.TrimSpace(values[0])
	if raw == "" {
		return 0, false
	}
	// ParseInt gives the nearest limit for a value out of range.
	if seconds, err := strconv.ParseInt(raw, 10, 64); err == nil || errors.Is(err, strconv.ErrRange) {
		if seconds < 0 {
			return 0, false
		}
		return time.Duration(min(seconds, maxRetryAfterSeconds)) * time.Second, true
	}
	at, err := http.ParseTime(raw)
	if err != nil {
		return 0, false
	}
	return min(max(at.Sub(now), 0), maxRetryAfterSeconds*time.Second), true
}

// retryExhausted marks the end of a retry policy. It keeps the final cause.
func retryExhausted(attempts int, last error) error {
	if last == nil {
		return fmt.Errorf("%w after %d attempts", ErrRetryPolicyExhausted, attempts)
	}
	return fmt.Errorf("%w after %d attempts: %w", ErrRetryPolicyExhausted, attempts, last)
}
