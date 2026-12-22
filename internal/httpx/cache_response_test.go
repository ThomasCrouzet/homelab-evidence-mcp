package httpx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestCacheHitKeepsTheContentType detects a cache hit without the media type.
// An adapter that selects its parser from it would refuse the second read.
func TestCacheHitKeepsTheContentType(t *testing.T) {
	const want = "text/plain; version=0.0.4"
	client, requests := cacheResponseClient(t, want)
	for read := range 2 {
		resp, _, err := client.Get(context.Background(), "d", "/", nil) //nolint:bodyclose
		if err != nil {
			t.Fatal(err)
		}
		if got := resp.Header.Get("Content-Type"); got != want {
			t.Errorf("read %d: content type %q, want %q", read, got, want)
		}
	}
	if *requests != 1 {
		t.Errorf("%d requests, want 1", *requests)
	}
}

// TestWithoutStoreLeavesNoCacheEntry detects a sensitive body that stays in the
// source cache after the read.
func TestWithoutStoreLeavesNoCacheEntry(t *testing.T) {
	client, requests := cacheResponseClient(t, "application/json")
	ctx, info := WithRequestInfo(WithoutStore(context.Background()))
	for range 2 {
		if _, _, err := client.Get(ctx, "d", "/", nil); err != nil { //nolint:bodyclose
			t.Fatal(err)
		}
	}
	if stats := client.Stats(); stats.Size != 0 || stats.Bytes != 0 || *requests != 2 {
		t.Errorf("stats %+v after %d requests, want an empty cache and 2 requests", stats, *requests)
	}
	if state, _ := info.Snapshot(); state != "miss" {
		t.Errorf("cache state %q, want miss", state)
	}
}

func cacheResponseClient(t *testing.T, contentType string) (*LockedClient, *int) {
	t.Helper()
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write([]byte("body\n"))
	}))
	t.Cleanup(server.Close)
	client := NewLockedClient(Options{Timeout: 2 * time.Second, CacheTTL: time.Minute})
	if err := client.RegisterDestination("d", server.URL); err != nil {
		t.Fatal(err)
	}
	return client, &requests
}
