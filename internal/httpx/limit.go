package httpx

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// ErrRateLimitExceeded reports that a source used its whole sliding-minute request
// budget. The rejected request sent nothing upstream.
var ErrRateLimitExceeded = errors.New("source request rate limit exceeded")

// ErrConcurrencyLimitExceeded reports that a source reached its in-flight ceiling and
// no slot became free before the caller deadline. The rejected request sent
// nothing upstream.
var ErrConcurrencyLimitExceeded = errors.New("source concurrency limit reached")

// SourceLimits bounds real upstream requests for one source. A cache hit and a
// coalesced wait use no slot.
type SourceLimits struct {
	// MaxRequestsPerMinute bounds admitted requests in a sliding minute. Zero
	// removes the rate ceiling.
	MaxRequestsPerMinute int
	// MaxInFlight bounds concurrent upstream requests for the source. Zero
	// removes the concurrency ceiling.
	MaxInFlight int
}

// sourceLimiter holds the rate window and the in-flight counter of one source
// credential. Each source has an independent limiter, so a
// saturated source cannot hold a slot that another source needs.
type sourceLimiter struct {
	mu       sync.Mutex
	limits   SourceLimits
	sem      chan struct{}
	recent   []time.Time
	inFlight int
}

func newSourceLimiter(limits SourceLimits) *sourceLimiter {
	l := &sourceLimiter{limits: limits}
	if limits.MaxInFlight > 0 {
		l.sem = make(chan struct{}, limits.MaxInFlight)
	}
	return l
}

// acquire reserves one in-flight slot and one rate slot for one real request.
// The caller must call the returned release function after the attempt ends.
// A rate rejection releases the in-flight slot before it returns.
func (l *sourceLimiter) acquire(ctx context.Context, now time.Time) (func(), error) {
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
	l.mu.Lock()
	l.pruneLocked(now)
	if limit := l.limits.MaxRequestsPerMinute; limit > 0 && len(l.recent) >= limit {
		l.mu.Unlock()
		l.releaseSlot()
		return nil, fmt.Errorf("%w: %d per minute", ErrRateLimitExceeded, limit)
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

// SetSourceLimits sets the rate and concurrency limits of one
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
	limiter := newSourceLimiter(limits)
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
