package mcpserver

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/prometheus"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// freshnessTestApp builds an app with one gatus source that has the given profile.
func freshnessTestApp(t *testing.T, profile string) *App {
	t.Helper()
	raw := []byte(`version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
`)
	if profile != "" {
		raw = []byte(`version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    freshness_profile: ` + profile + `
`)
	}
	cfg, err := config.Parse(raw)
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	app, err := newAppWithClock(builtinCatalog(), cfg,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		audit.New(io.Discard), nil)
	if err != nil {
		t.Fatalf("newAppWithClock: %v", err)
	}
	return app
}

func TestRunSourceRecomputesFreshnessWithSourceProfile(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	t.Run("default profile keeps current thresholds", func(t *testing.T) {
		app := freshnessTestApp(t, "")
		// An age of 1 minute is live under the normal profile (2m live bound).
		item := evidence.Item{
			ID: "ev-1", Source: evidence.SourceGatus, Kind: evidence.KindEndpointCheck,
			ObservedAt: now.Add(-time.Minute), RetrievedAt: now,
			Freshness:  evidence.FreshnessLive,
			Attributes: map[string]any{"found": true},
		}
		_, items := app.RunSource(context.Background(), "gatus", evidence.SourceGatus,
			func(context.Context) ([]evidence.Item, error) {
				return []evidence.Item{item}, nil
			})
		if len(items) != 1 {
			t.Fatalf("items=%d", len(items))
		}
		if items[0].Freshness != evidence.FreshnessLive {
			t.Fatalf("freshness=%v, want live", items[0].Freshness)
		}
		if items[0].SourceFreshness != evidence.FreshnessLive {
			t.Fatalf("source_freshness=%v, want live", items[0].SourceFreshness)
		}
	})

	t.Run("fast profile narrows the live window", func(t *testing.T) {
		app := freshnessTestApp(t, "fast")
		// An age of 1 minute is recent under the fast profile (30s live bound),
		// but the adapter computed live with the default thresholds.
		item := evidence.Item{
			ID: "ev-2", Source: evidence.SourceGatus, Kind: evidence.KindEndpointCheck,
			ObservedAt: now.Add(-time.Minute), RetrievedAt: now,
			Freshness:  evidence.FreshnessLive,
			Attributes: map[string]any{"found": true},
		}
		_, items := app.RunSource(context.Background(), "gatus", evidence.SourceGatus,
			func(context.Context) ([]evidence.Item, error) {
				return []evidence.Item{item}, nil
			})
		if len(items) != 1 {
			t.Fatalf("items=%d", len(items))
		}
		if items[0].Freshness != evidence.FreshnessRecent {
			t.Fatalf("freshness=%v, want recent under fast profile", items[0].Freshness)
		}
		if items[0].SourceFreshness != evidence.FreshnessRecent {
			t.Fatalf("source_freshness=%v, want recent", items[0].SourceFreshness)
		}
	})

	t.Run("slow profile widens the recent window", func(t *testing.T) {
		app := freshnessTestApp(t, "slow")
		// An age of 20 minutes is stale under the normal profile (15m recent
		// bound), but recent under the slow profile (1h recent bound).
		item := evidence.Item{
			ID: "ev-3", Source: evidence.SourceGatus, Kind: evidence.KindEndpointCheck,
			ObservedAt: now.Add(-20 * time.Minute), RetrievedAt: now,
			Freshness:  evidence.FreshnessStale,
			Attributes: map[string]any{"found": true},
		}
		_, items := app.RunSource(context.Background(), "gatus", evidence.SourceGatus,
			func(context.Context) ([]evidence.Item, error) {
				return []evidence.Item{item}, nil
			})
		if len(items) != 1 {
			t.Fatalf("items=%d", len(items))
		}
		if items[0].Freshness != evidence.FreshnessRecent {
			t.Fatalf("freshness=%v, want recent under slow profile", items[0].Freshness)
		}
	})

	t.Run("slow profile widens the future tolerance", func(t *testing.T) {
		app := freshnessTestApp(t, "slow")
		// The adapter computed unknown with the normal profile, because the
		// source time leads the read clock by 3 minutes, beyond the normal 2m
		// future tolerance. The slow profile allows 5m, so the effective
		// verdict is live. RunSource must reclassify this unknown.
		adapterVerdict := evidence.ComputeFreshness(now.Add(3*time.Minute), now)
		if adapterVerdict != evidence.FreshnessUnknown {
			t.Fatalf("adapter verdict=%v, want unknown under normal profile", adapterVerdict)
		}
		item := evidence.Item{
			ID: "ev-7", Source: evidence.SourceGatus, Kind: evidence.KindEndpointCheck,
			ObservedAt: now.Add(3 * time.Minute), RetrievedAt: now,
			Freshness:  adapterVerdict,
			Attributes: map[string]any{"found": true, "source_time_known": true},
		}
		_, items := app.RunSource(context.Background(), "gatus", evidence.SourceGatus,
			func(context.Context) ([]evidence.Item, error) {
				return []evidence.Item{item}, nil
			})
		if items[0].Freshness != evidence.FreshnessLive {
			t.Fatalf("freshness=%v, want live under slow profile future tolerance", items[0].Freshness)
		}
	})

	t.Run("future-dated deliberate unknown stays unknown", func(t *testing.T) {
		// A lead of 30 seconds is inside the normal 2m future tolerance, so
		// the normal profile would call the item live. An adapter that sets
		// unknown anyway states that the source time cannot date the event,
		// like a Prometheus metric sample does. No profile may rewrite that
		// category, so the default profile and the slow profile both keep it.
		for _, profile := range []string{"", "slow"} {
			app := freshnessTestApp(t, profile)
			item := evidence.Item{
				ID: "ev-9", Source: evidence.SourceGatus, Kind: evidence.KindEndpointCheck,
				ObservedAt: now.Add(30 * time.Second), RetrievedAt: now,
				Freshness:  evidence.FreshnessUnknown,
				Attributes: map[string]any{"found": true},
			}
			_, items := app.RunSource(context.Background(), "gatus", evidence.SourceGatus,
				func(context.Context) ([]evidence.Item, error) {
					return []evidence.Item{item}, nil
				})
			if items[0].Freshness != evidence.FreshnessUnknown {
				t.Fatalf("profile %q: freshness=%v, want unknown preserved", profile, items[0].Freshness)
			}
		}
	})

	t.Run("fast profile narrows the future tolerance", func(t *testing.T) {
		app := freshnessTestApp(t, "fast")
		// The adapter computed live with the normal profile, because the lead
		// of 1 minute is within the normal 2m future tolerance. The fast
		// profile allows only 30s, so the effective verdict is unknown.
		adapterVerdict := evidence.ComputeFreshness(now.Add(time.Minute), now)
		if adapterVerdict != evidence.FreshnessLive {
			t.Fatalf("adapter verdict=%v, want live under normal profile", adapterVerdict)
		}
		item := evidence.Item{
			ID: "ev-8", Source: evidence.SourceGatus, Kind: evidence.KindEndpointCheck,
			ObservedAt: now.Add(time.Minute), RetrievedAt: now,
			Freshness:  adapterVerdict,
			Attributes: map[string]any{"found": true, "source_time_known": true},
		}
		_, items := app.RunSource(context.Background(), "gatus", evidence.SourceGatus,
			func(context.Context) ([]evidence.Item, error) {
				return []evidence.Item{item}, nil
			})
		if items[0].Freshness != evidence.FreshnessUnknown {
			t.Fatalf("freshness=%v, want unknown under fast profile future tolerance", items[0].Freshness)
		}
	})

	t.Run("deliberate unknown is preserved", func(t *testing.T) {
		app := freshnessTestApp(t, "fast")
		// The adapter set unknown deliberately (for example a collection-derived
		// time that must not imply recency). The recomputation must not override it.
		item := evidence.Item{
			ID: "ev-4", Source: evidence.SourceGatus, Kind: evidence.KindEndpointCheck,
			ObservedAt: now.Add(-time.Minute), RetrievedAt: now,
			Freshness:  evidence.FreshnessUnknown,
			Attributes: map[string]any{"found": true},
		}
		_, items := app.RunSource(context.Background(), "gatus", evidence.SourceGatus,
			func(context.Context) ([]evidence.Item, error) {
				return []evidence.Item{item}, nil
			})
		if items[0].Freshness != evidence.FreshnessUnknown {
			t.Fatalf("freshness=%v, want unknown preserved", items[0].Freshness)
		}
	})

	t.Run("deliberate missing is preserved", func(t *testing.T) {
		app := freshnessTestApp(t, "fast")
		item := evidence.Item{
			ID: "ev-5", Source: evidence.SourceGatus, Kind: evidence.KindEndpointCheck,
			ObservedAt: now.Add(-time.Minute), RetrievedAt: now,
			Freshness:  evidence.FreshnessMissing,
			Attributes: map[string]any{"found": false},
		}
		_, items := app.RunSource(context.Background(), "gatus", evidence.SourceGatus,
			func(context.Context) ([]evidence.Item, error) {
				return []evidence.Item{item}, nil
			})
		if items[0].Freshness != evidence.FreshnessMissing {
			t.Fatalf("freshness=%v, want missing preserved", items[0].Freshness)
		}
	})

	t.Run("zero observed_at is not recomputed", func(t *testing.T) {
		app := freshnessTestApp(t, "fast")
		item := evidence.Item{
			ID: "ev-6", Source: evidence.SourceGatus, Kind: evidence.KindEndpointCheck,
			RetrievedAt: now,
			Freshness:   evidence.FreshnessUnknown,
			Attributes:  map[string]any{"found": true},
		}
		_, items := app.RunSource(context.Background(), "gatus", evidence.SourceGatus,
			func(context.Context) ([]evidence.Item, error) {
				return []evidence.Item{item}, nil
			})
		if items[0].Freshness != evidence.FreshnessUnknown {
			t.Fatalf("freshness=%v, want unknown for zero observed_at", items[0].Freshness)
		}
	})
}

// TestRunSourceKeepsDeliberateUnknownFutureSample proves that a Prometheus
// metric sample keeps the deliberate unknown freshness that the adapter set,
// when its evaluation time leads the read clock inside the normal future
// tolerance. The scraped sample can be older than the evaluation time by the
// lookback delta, so the lead does not date the sample. The recompute in
// RunSource must not rewrite the category to live, under the default profile
// or under a wider one.
func TestRunSourceKeepsDeliberateUnknownFutureSample(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile string
	}{
		{name: "default profile", profile: ""},
		{name: "slow profile", profile: "slow"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The fixture stamps every response 30 seconds ahead of the
			// request, so the evaluation time leads the read clock inside
			// the normal 2m future tolerance on each read.
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/query" {
					http.NotFound(w, r)
					return
				}
				ahead := time.Now().UTC().Add(30 * time.Second).Unix()
				_, _ = fmt.Fprintf(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"__name__":"up","job":"api"},"value":[%d,"1"]}]}}`, ahead)
			}))
			defer upstream.Close()

			profileLine := ""
			if tc.profile != "" {
				profileLine = "    freshness_profile: " + tc.profile + "\n"
			}
			raw := fmt.Sprintf(`version: 1
sources:
  prom:
    kind: prometheus
    base_url: %s
%sservices:
  - id: app
    sources:
      prometheus:
        source: prom
        queries:
          - name: api_up
            query: up{job="api"}
        metrics: [up]
        labels: [job]
        step: 1m
        retention: 24h
`, upstream.URL, profileLine)
			cfg, err := config.Parse([]byte(raw))
			if err != nil {
				t.Fatalf("config.Parse: %v", err)
			}
			app, err := newAppWithClock(builtinCatalog(), cfg,
				slog.New(slog.NewTextHandler(io.Discard, nil)),
				audit.New(io.Discard), nil)
			if err != nil {
				t.Fatalf("newAppWithClock: %v", err)
			}
			ref := cfg.Services[0].Sources.Binding("prometheus").(config.PrometheusRef)

			// The adapter alone reports unknown, because the evaluation time
			// cannot bound the scraped sample.
			client, err := adapterOf[prometheus.Client](app, prometheus.Kind, "prom")
			if err != nil {
				t.Fatal(err)
			}
			direct, err := client.Snapshot(context.Background(), "app", ref)
			if err != nil {
				t.Fatalf("Snapshot: %v", err)
			}
			if len(direct.Items) != 1 {
				t.Fatalf("direct items=%d", len(direct.Items))
			}
			if direct.Items[0].Freshness != evidence.FreshnessUnknown {
				t.Fatalf("adapter freshness=%q, want unknown", direct.Items[0].Freshness)
			}

			// RunSource must keep that category.
			_, items := collectPrometheusSnapshot(context.Background(), app, "app", ref)
			if len(items) != 1 {
				t.Fatalf("collected items=%d", len(items))
			}
			if items[0].Freshness != evidence.FreshnessUnknown {
				t.Fatalf("post-RunSource freshness=%q, want unknown preserved", items[0].Freshness)
			}
		})
	}
}

func TestNewAppPerSourceCacheTTL(t *testing.T) {
	t.Run("source with matching TTL shares the global client", func(t *testing.T) {
		raw := []byte(`version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
`)
		cfg, err := config.Parse(raw)
		if err != nil {
			t.Fatalf("config.Parse: %v", err)
		}
		app, err := newAppWithClock(builtinCatalog(), cfg,
			slog.New(slog.NewTextHandler(io.Discard, nil)),
			audit.New(io.Discard), nil)
		if err != nil {
			t.Fatalf("newAppWithClock: %v", err)
		}
		if len(app.SourceClients) != 0 {
			t.Fatalf("SourceClients=%d, want 0 (shared client)", len(app.SourceClients))
		}
	})

	t.Run("source with different TTL gets a dedicated client", func(t *testing.T) {
		raw := []byte(`version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    cache_ttl: 30s
`)
		cfg, err := config.Parse(raw)
		if err != nil {
			t.Fatalf("config.Parse: %v", err)
		}
		app, err := newAppWithClock(builtinCatalog(), cfg,
			slog.New(slog.NewTextHandler(io.Discard, nil)),
			audit.New(io.Discard), nil)
		if err != nil {
			t.Fatalf("newAppWithClock: %v", err)
		}
		if len(app.SourceClients) != 1 {
			t.Fatalf("SourceClients=%d, want 1 (dedicated client)", len(app.SourceClients))
		}
	})

	t.Run("source with zero TTL gets a dedicated client", func(t *testing.T) {
		raw := []byte(`version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    cache_ttl: 0s
`)
		cfg, err := config.Parse(raw)
		if err != nil {
			t.Fatalf("config.Parse: %v", err)
		}
		app, err := newAppWithClock(builtinCatalog(), cfg,
			slog.New(slog.NewTextHandler(io.Discard, nil)),
			audit.New(io.Discard), nil)
		if err != nil {
			t.Fatalf("newAppWithClock: %v", err)
		}
		if len(app.SourceClients) != 1 {
			t.Fatalf("SourceClients=%d, want 1 (dedicated client for disabled cache)", len(app.SourceClients))
		}
	})
}

// gatusCacheTestApp builds an app with one gatus source against the given
// fixture, the given global and per-source cache TTLs, and the given clock.
// It returns the app and the binding of the service.
func gatusCacheTestApp(t *testing.T, upstream *httptest.Server, globalTTL, sourceTTL string, now func() time.Time) (*App, config.GatusRef) {
	t.Helper()
	raw := fmt.Sprintf(`version: 1
limits:
  source_cache_ttl: %s
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  gatus:
    kind: gatus
    base_url: %s
    cache_ttl: %s
services:
  - id: app
    sources:
      gatus: { source: gatus, endpoint_key: api }
`, globalTTL, upstream.URL, sourceTTL)
	cfg, err := config.Parse([]byte(raw))
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	app, err := newAppWithClock(builtinCatalog(), cfg,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		audit.New(io.Discard), now)
	if err != nil {
		t.Fatalf("newAppWithClock: %v", err)
	}
	ref, ok := cfg.Services[0].Sources.Binding("gatus").(config.GatusRef)
	if !ok {
		t.Fatalf("binding type %T, want config.GatusRef", cfg.Services[0].Sources.Binding("gatus"))
	}
	return app, ref
}

// gatusCacheFixture answers the gatus status route with one valid result and
// counts every upstream call. The headers map sets extra response headers.
func gatusCacheFixture(t *testing.T, calls *atomic.Int32, headers map[string]string) *httptest.Server {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/endpoints/statuses" {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		for key, value := range headers {
			w.Header().Set(key, value)
		}
		observed := time.Now().UTC().Truncate(time.Second).Add(-40 * time.Second)
		_, _ = fmt.Fprintf(w, `[{"name":"api","key":"api","results":[{"success":true,"status":200,"timestamp":%q}]}]`,
			observed.Format(time.RFC3339))
	}))
	t.Cleanup(upstream.Close)
	return upstream
}

// TestPerSourceCacheTTLSetsTheCacheLifetime proves that a per-source
// cache_ttl sets the lifetime of the source response cache for that source,
// against the global TTL. The test advances its own clock, so no read sleeps
// to cross a TTL boundary. A read 20s after the collection must hit, because
// the global 15s TTL would have expired by then. A read at 30s must still
// hit, and a read one nanosecond later must miss. Together the reads pin the
// lifetime to the configured 30s.
func TestPerSourceCacheTTLSetsTheCacheLifetime(t *testing.T) {
	var calls atomic.Int32
	upstream := gatusCacheFixture(t, &calls, nil)
	clock := &fakeClock{now: time.Now().UTC()}
	app, ref := gatusCacheTestApp(t, upstream, "15s", "30s", clock.Now)
	read := func() evidence.SourceOutcome {
		t.Helper()
		outcome, _ := collectGatusStatus(context.Background(), app, "app", ref)
		return outcome
	}

	if outcome := read(); outcome.CacheState != "miss" {
		t.Fatalf("first read cache_state=%q, want miss", outcome.CacheState)
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls=%d, want 1", calls.Load())
	}

	// The global TTL is 15s, so a client with the global TTL would miss here.
	clock.Advance(20 * time.Second)
	if outcome := read(); outcome.CacheState != "hit" {
		t.Fatalf("read at 20s cache_state=%q, want hit under the 30s source TTL", outcome.CacheState)
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls=%d, want 1 (the 20s read is a cache hit)", calls.Load())
	}

	// At exactly 30s the entry is still valid, so the lifetime reaches 30s.
	clock.Advance(10 * time.Second)
	if outcome := read(); outcome.CacheState != "hit" {
		t.Fatalf("read at 30s cache_state=%q, want hit at the TTL boundary", outcome.CacheState)
	}

	// One nanosecond later the entry has expired, so the lifetime is 30s and
	// no larger value.
	clock.Advance(time.Nanosecond)
	if outcome := read(); outcome.CacheState != "miss" {
		t.Fatalf("read at 30s+1ns cache_state=%q, want miss after the TTL", outcome.CacheState)
	}
	if calls.Load() != 2 {
		t.Fatalf("upstream calls=%d, want 2 after the TTL expired", calls.Load())
	}
}

// TestPerSourceCacheTTLObeysUpstreamAge proves that an upstream Age header
// shortens the lifetime that a per-source cache_ttl gives. The fixture answers
// with max-age=60 and Age=45, so the remaining upstream freshness is 15s. The
// global TTL is 5s and the per-source TTL is 30s. A read 10s after the
// collection must hit, because the global TTL would have expired by then. A
// read 16s after it must miss, because the plain 30s TTL would still hit.
func TestPerSourceCacheTTLObeysUpstreamAge(t *testing.T) {
	var calls atomic.Int32
	upstream := gatusCacheFixture(t, &calls, map[string]string{
		"Cache-Control": "max-age=60",
		"Age":           "45",
	})
	clock := &fakeClock{now: time.Now().UTC()}
	app, ref := gatusCacheTestApp(t, upstream, "5s", "30s", clock.Now)
	read := func() evidence.SourceOutcome {
		t.Helper()
		outcome, _ := collectGatusStatus(context.Background(), app, "app", ref)
		return outcome
	}

	if outcome := read(); outcome.CacheState != "miss" {
		t.Fatalf("first read cache_state=%q, want miss", outcome.CacheState)
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls=%d, want 1", calls.Load())
	}

	// The global TTL is 5s, so only the per-source client can hit here. The
	// stored lifetime is 15s, because Age subtracts from max-age.
	clock.Advance(10 * time.Second)
	if outcome := read(); outcome.CacheState != "hit" {
		t.Fatalf("read at 10s cache_state=%q, want hit under the per-source TTL", outcome.CacheState)
	}
	if calls.Load() != 1 {
		t.Fatalf("upstream calls=%d, want 1 (the 10s read is a cache hit)", calls.Load())
	}

	// At 16s the aged entry has expired, while a plain 30s TTL would still hit.
	clock.Advance(6 * time.Second)
	if outcome := read(); outcome.CacheState != "miss" {
		t.Fatalf("read at 16s cache_state=%q, want miss after the aged lifetime", outcome.CacheState)
	}
	if calls.Load() != 2 {
		t.Fatalf("upstream calls=%d, want 2 after the aged lifetime expired", calls.Load())
	}
}

// TestCapabilitiesReportsEffectiveFreshness protects the wire contract of the
// freshness fields in evidence_capabilities. The global profile is slow, the
// gatus source overrides it with fast and a 30s cache TTL, and the loki source
// inherits every global value. The durations render as Go duration strings.
func TestCapabilitiesReportsEffectiveFreshness(t *testing.T) {
	raw := []byte(`version: 1
limits:
  freshness_profile: slow
  source_cache_ttl: 15s
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    freshness_profile: fast
    cache_ttl: 30s
  loki:
    kind: loki
    base_url: https://loki.example.internal
`)
	cfg, err := config.Parse(raw)
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	app, err := newAppWithClock(builtinCatalog(), cfg,
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		audit.New(io.Discard), nil)
	if err != nil {
		t.Fatalf("newAppWithClock: %v", err)
	}
	_, out, err := app.toolCapabilities(context.Background(), nil, emptyIn{})
	if err != nil {
		t.Fatalf("toolCapabilities: %v", err)
	}
	caps, ok := out.(CapabilitiesOut)
	if !ok {
		t.Fatalf("output type %T, want CapabilitiesOut", out)
	}
	for key, want := range map[string]string{
		"freshness_profile":          "slow",
		"freshness_live_max_age":     "15m0s",
		"freshness_recent_max_age":   "1h0m0s",
		"freshness_future_tolerance": "5m0s",
		"source_cache_ttl":           "15s",
	} {
		if caps.Limits[key] != want {
			t.Errorf("limits[%q]=%v, want %q", key, caps.Limits[key], want)
		}
	}
	wantRows := []AdapterRow{
		{
			Name: "gatus", Kind: evidence.SourceGatus,
			FreshnessProfile: "fast", FreshnessLiveMaxAge: "30s",
			FreshnessRecentMaxAge: "2m0s", FreshnessFutureTolerance: "30s",
			CacheTTL: "30s",
		},
		{
			Name: "loki", Kind: evidence.SourceLoki,
			FreshnessProfile: "slow", FreshnessLiveMaxAge: "15m0s",
			FreshnessRecentMaxAge: "1h0m0s", FreshnessFutureTolerance: "5m0s",
			CacheTTL: "15s",
		},
	}
	if len(caps.AdaptersActive) != len(wantRows) {
		t.Fatalf("adapters_active has %d rows, want %d", len(caps.AdaptersActive), len(wantRows))
	}
	for index, want := range wantRows {
		if caps.AdaptersActive[index] != want {
			t.Errorf("adapters_active[%d]=%+v, want %+v", index, caps.AdaptersActive[index], want)
		}
	}
}
