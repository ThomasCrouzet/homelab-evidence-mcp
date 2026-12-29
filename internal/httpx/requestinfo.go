package httpx

import (
	"context"
	"sync"
	"time"
)

type requestInfoKey struct{}

type noStoreKey struct{}

// WithoutStore keeps the responses of a context out of the source cache. Use it
// for a body that holds a value that must not stay in memory after the read.
func WithoutStore(ctx context.Context) context.Context {
	return context.WithValue(ctx, noStoreKey{}, true)
}

func storeDisabled(ctx context.Context) bool {
	disabled, _ := ctx.Value(noStoreKey{}).(bool)
	return disabled
}

// RequestInfo records source cache use for one collection. It is optional and
// never changes observation timestamps.
type RequestInfo struct {
	mu              sync.Mutex
	requests        int
	hits            int
	misses          int
	coalesced       int
	disabled        bool
	oldestCollected time.Time
}

// WithRequestInfo attaches a recorder to the context.
func WithRequestInfo(ctx context.Context) (context.Context, *RequestInfo) {
	info := &RequestInfo{}
	return context.WithValue(ctx, requestInfoKey{}, info), info
}

func requestInfoFrom(ctx context.Context) *RequestInfo {
	info, _ := ctx.Value(requestInfoKey{}).(*RequestInfo)
	return info
}

func (i *RequestInfo) recordHit(collectedAt time.Time) {
	if i == nil {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.requests++
	i.hits++
	if !collectedAt.IsZero() && (i.oldestCollected.IsZero() || collectedAt.Before(i.oldestCollected)) {
		i.oldestCollected = collectedAt
	}
}

func (i *RequestInfo) recordMiss() {
	if i == nil {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.requests++
	i.misses++
}

func (i *RequestInfo) recordCoalesced(collectedAt time.Time) {
	if i == nil {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.requests++
	i.coalesced++
	if !collectedAt.IsZero() && (i.oldestCollected.IsZero() || collectedAt.Before(i.oldestCollected)) {
		i.oldestCollected = collectedAt
	}
}

// recordMissTime records the collection time of a fresh response. With a
// mixed hit and miss collection, it gives the age of the oldest page.
func (i *RequestInfo) recordMissTime(collectedAt time.Time) {
	if i == nil {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if !collectedAt.IsZero() && (i.oldestCollected.IsZero() || collectedAt.Before(i.oldestCollected)) {
		i.oldestCollected = collectedAt
	}
}

func (i *RequestInfo) recordDisabled() {
	if i == nil {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.disabled = true
}

// OldestCollected gives the collection time of the oldest response this read
// used, from the source cache record. A fresh response records its own
// collection time, and a cache hit records the time of the cached entry. It is
// zero when the read used no response. A collector evaluates a time-dependent
// verdict at this time, so a cache hit keeps the verdict of the original
// collection.
func (i *RequestInfo) OldestCollected() time.Time {
	if i == nil {
		return time.Time{}
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.oldestCollected
}

// Snapshot gives a stable cache state and the age of the oldest snapshot used.
func (i *RequestInfo) Snapshot() (string, int64) {
	if i == nil {
		return "", 0
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	// A read without a collection time has no age. The zero time is not an
	// old snapshot.
	var ageS int64
	if !i.oldestCollected.IsZero() {
		age := time.Since(i.oldestCollected)
		if age > 0 {
			ageS = int64(age / time.Second)
		}
	}
	switch {
	case i.requests == 0 && i.disabled:
		return "disabled", 0
	case i.requests == 0:
		return "", 0
	case i.hits == i.requests:
		return "hit", ageS
	case i.misses == i.requests:
		return "miss", ageS
	case i.coalesced == i.requests:
		return "coalesced", ageS
	default:
		return "mixed", ageS
	}
}
