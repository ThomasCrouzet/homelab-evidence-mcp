package httpx

import (
	"context"
	"errors"
	"fmt"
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
	// TotalTimeout bounds the elapsed time across all attempts. Zero leaves
	// the caller deadline as the only bound.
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
// policy of one source credential. Each source has an independent limiter, so a
// saturated source cannot hold a slot that another source needs.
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
	now := l.now()
	if l.sem != nil {
		select {
		case l.sem <- struct{}{}:
		case <-ctx.Done():
			return nil, fmt.Errorf("%w (%d in flight): %w", ErrConcurrencyLimitExceeded, l.limits.MaxInFlight, ctx.Err())
		}
	}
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
	return l.inFlight, len(l.recent)
}

// SourceUsage describes the current limit usage of one destination, summed
// across its credentials.
type SourceUsage struct {
	InFlight             int `json:"in_flight"`
	AdmittedInWindow     int `json:"admitted_in_window"`
	MaxInFlight          int `json:"max_in_flight"`
	MaxRequestsPerMinute int `json:"max_requests_per_minute"`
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
	if c.limits == nil {
		c.limits = make(map[string]SourceLimits)
	}
	c.limits[destName] = limits
	prefix := destName + "\n"
	for key := range c.limiters {
		if strings.HasPrefix(key, prefix) {
			delete(c.limiters, key)
		}
	}
	return nil
}

// limiterFor gives the limiter of one source credential. It returns nil when
// the destination has no limits, so an unconfigured client keeps its behavior.
func (c *LockedClient) limiterFor(destName string, headers map[string]string) *sourceLimiter {
	c.limitsMu.Lock()
	defer c.limitsMu.Unlock()
	limits, ok := c.limits[destName]
	if !ok {
		return nil
	}
	// The credentials can have different upstream quotas, so the limiter key
	// matches the cache and flight key parts.
	key := destName + "\n" + headerFingerprint(headers, c.cacheKey[:])
	if existing, ok := c.limiters[key]; ok {
		return existing
	}
	if c.limiters == nil {
		c.limiters = make(map[string]*sourceLimiter)
	}
	limiter := newSourceLimiter(limits, c.clock)
	c.limiters[key] = limiter
	return limiter
}

// SourceUsage reports the current limit usage of one destination. It returns a
// zero value when the destination has no limits.
func (c *LockedClient) SourceUsage(destName string) SourceUsage {
	c.limitsMu.Lock()
	limits, ok := c.limits[destName]
	if !ok {
		c.limitsMu.Unlock()
		return SourceUsage{}
	}
	prefix := destName + "\n"
	limiters := make([]*sourceLimiter, 0, len(c.limiters))
	for key, limiter := range c.limiters {
		if strings.HasPrefix(key, prefix) {
			limiters = append(limiters, limiter)
		}
	}
	c.limitsMu.Unlock()
	usage := SourceUsage{
		MaxInFlight:          limits.MaxInFlight,
		MaxRequestsPerMinute: limits.MaxRequestsPerMinute,
	}
	for _, limiter := range limiters {
		inFlight, admitted := limiter.usage()
		usage.InFlight += inFlight
		usage.AdmittedInWindow += admitted
	}
	return usage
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

// transientNetError reports a network failure that a retry can repeat. A caller
// deadline, a canceled context, and a rejected redirect are not transient.
func transientNetError(ctx context.Context, err error) bool {
	if err == nil || ctx.Err() != nil {
		return false
	}
	if errors.Is(err, errRedirectsDisabled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var netErr interface{ Timeout() bool }
	if errors.As(err, &netErr) {
		return true
	}
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "connection reset"),
		strings.Contains(message, "connection refused"),
		strings.Contains(message, "broken pipe"),
		strings.Contains(message, "unexpected eof"),
		strings.Contains(message, "server closed idle connection"):
		return true
	}
	return false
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
	if wait, ok := parseRetryAfter(header, c.clock()); ok {
		if wait > limit {
			wait = limit
		}
		if wait > delay {
			delay = wait
		}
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
// form. An unusable value is absent.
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
	if seconds, err := strconv.ParseInt(raw, 10, 64); err == nil {
		if seconds < 0 || seconds > maxRetryAfterSeconds {
			return 0, false
		}
		return time.Duration(seconds) * time.Second, true
	}
	at, err := http.ParseTime(raw)
	if err != nil {
		return 0, false
	}
	wait := at.Sub(now)
	if wait < 0 {
		return 0, true
	}
	if wait > maxRetryAfterSeconds*time.Second {
		return 0, false
	}
	return wait, true
}

// retryExhausted marks the end of a retry policy. It keeps the final cause.
func retryExhausted(attempts int, last error) error {
	if last == nil {
		return fmt.Errorf("%w after %d attempts", ErrRetryPolicyExhausted, attempts)
	}
	return fmt.Errorf("%w after %d attempts: %w", ErrRetryPolicyExhausted, attempts, last)
}
