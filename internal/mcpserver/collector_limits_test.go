package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

const emptyLokiResult = `{"status":"success","data":{"resultType":"streams","result":[]}}`

func limitsApp(t *testing.T, text string) *App {
	t.Helper()
	cfg, err := config.Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	return app
}

// lokiServices declares services that each read one selector of source loki.
func lokiServices(count int) string {
	var out strings.Builder
	for index := range count {
		fmt.Fprintf(&out, "  - id: svc-%d\n    sources:\n      loki: { source: loki, selector: '{app=\"a%d\"}', retention: 24h }\n", index, index)
	}
	return out.String()
}

// TestEightReadsOfOneSourceRunTogether detects a default ceiling below the
// eight concurrent reads that one source served before per-source limits. A
// lower default makes slow reads queue inside the source deadline and time out.
func TestEightReadsOfOneSourceRunTogether(t *testing.T) {
	var active atomic.Int32
	all := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if active.Add(1) == 8 {
			close(all)
		}
		select {
		case <-all:
			_, _ = w.Write([]byte(emptyLokiResult))
		case <-r.Context().Done():
		}
	}))
	defer server.Close()
	app := limitsApp(t, "version: 1\nlimits:\n  per_source_timeout: 30s\n  total_timeout: 60s\nsources:\n  loki:\n    kind: loki\n    base_url: "+
		server.URL+"\nservices:\n"+lokiServices(8))
	source := app.Doctor(context.Background()).Sources[0]
	if source.Status != "ok" || len(source.Bindings) != 8 {
		t.Fatalf("source=%+v, want eight answered bindings", source)
	}
}

// TestSaturatedSourceDoesNotBlockAnotherSource fills every slot of one source
// and its queue, then reads an unrelated source.
func TestSaturatedSourceDoesNotBlockAnotherSource(t *testing.T) {
	var blocked atomic.Int32
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		blocked.Add(1)
		<-release
		_, _ = w.Write([]byte(emptyLokiResult))
	}))
	defer slow.Close()
	fast := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	}))
	defer fast.Close()
	app := limitsApp(t, "version: 1\nlimits:\n  per_source_timeout: 30s\n  total_timeout: 60s\nsources:\n  loki:\n    kind: loki\n    base_url: "+
		slow.URL+"\n  gatus:\n    kind: gatus\n    base_url: "+fast.URL+"\nservices:\n"+lokiServices(12)+
		"  - id: other\n    sources:\n      gatus: { source: gatus, endpoint_key: x }\n")
	var wg sync.WaitGroup
	defer wg.Wait()
	defer close(release)
	now := time.Now().UTC()
	for _, service := range app.Cfg.Services {
		ref, ok := service.Sources.Binding("loki").(config.LokiRef)
		if !ok {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			collectLoki(context.Background(), app, service.ID, ref, now.Add(-time.Minute), now, "", "", 1)
		}()
	}
	deadline := time.Now().Add(10 * time.Second)
	for blocked.Load() < 8 {
		if time.Now().After(deadline) {
			t.Fatalf("blocked=%d, want a saturated source", blocked.Load())
		}
		time.Sleep(2 * time.Millisecond)
	}
	// The slow source stays blocked for 30 s. A read that waits behind it must
	// fail, so this limit is shorter.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	outcome, _ := collectGatusStatus(ctx, app, "other", config.GatusRef{Source: "gatus", EndpointKey: "x"})
	if outcome.Status != "ok" {
		t.Fatalf("unrelated source outcome=%+v, want ok", outcome)
	}
}

// TestQueueTimeoutReportsConcurrencyReason proves that a read which found no
// free slot names the limit. A plain timeout reason would blame the source.
func TestQueueTimeoutReportsConcurrencyReason(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/hold") {
			entered <- struct{}{}
			<-release
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	defer server.Close()
	defer close(release)
	for _, kind := range []string{"gatus", "beszel", "docker"} {
		t.Run(kind, func(t *testing.T) {
			app := limitsApp(t, "version: 1\nlimits:\n  per_source_timeout: 200ms\n  max_concurrent_source_requests: 1\nsources:\n  src:\n    kind: "+
				kind+"\n    base_url: "+server.URL+"\n")
			go func() {
				_, _, _ = app.HTTP.Get(context.Background(), "src", "/hold", nil) //nolint:bodyclose // the client closes the body
			}()
			<-entered
			var outcome evidence.SourceOutcome
			switch kind {
			case "gatus":
				outcome, _ = collectGatusStatus(context.Background(), app, "s", config.GatusRef{Source: "src", EndpointKey: "x"})
			case "beszel":
				outcome, _ = collectBeszel(context.Background(), app, "s", config.BeszelRef{Source: "src", SystemName: "x"})
			case "docker":
				outcome, _ = collectDockerStatus(context.Background(), app, "s", config.DockerRef{Source: "src", ContainerName: "x"})
			}
			if outcome.Status != "timeout" || outcome.Reason != "source_concurrency_limited" || outcome.Complete {
				t.Fatalf("outcome=%+v, want timeout with source_concurrency_limited", outcome)
			}
		})
	}
}

// TestExhaustedRetryStopsPathFallback proves that max_attempts bounds one read
// for the adapters that try more than one route.
func TestExhaustedRetryStopsPathFallback(t *testing.T) {
	for _, kind := range []string{"gatus", "beszel"} {
		t.Run(kind, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer server.Close()
			app := limitsApp(t, "version: 1\nsources:\n  src:\n    kind: "+kind+"\n    base_url: "+server.URL+
				"\n    retry: { max_attempts: 2, base_delay: 10ms, max_delay: 10ms }\n")
			var outcome evidence.SourceOutcome
			if kind == "gatus" {
				outcome, _ = collectGatusStatus(context.Background(), app, "s", config.GatusRef{Source: "src", EndpointKey: "x"})
			} else {
				outcome, _ = collectBeszel(context.Background(), app, "s", config.BeszelRef{Source: "src", SystemName: "x"})
			}
			if outcome.Status != "error" || outcome.Reason != "retry_exhausted" {
				t.Fatalf("outcome=%+v, want retry_exhausted", outcome)
			}
			if got := calls.Load(); got != 2 {
				t.Fatalf("upstream requests=%d, want max_attempts=2", got)
			}
		})
	}
}

// TestExhaustedRetryKeepsPartialEvidence proves that a Healthchecks history
// read keeps the transitions of one check when the retries of another check
// are exhausted, and that the outcome names the exhausted policy.
func TestExhaustedRetryKeepsPartialEvidence(t *testing.T) {
	now := time.Now().UTC()
	good, bad := strings.Repeat("a", 32), strings.Repeat("b", 32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, good):
			_, _ = fmt.Fprintf(w, `[{"timestamp":%q,"up":0}]`, now.Add(-10*time.Minute).Format(time.RFC3339))
		case strings.Contains(r.URL.Path, bad):
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			_, _ = fmt.Fprintf(w, `{"checks":[{"name":"one","slug":"one","tags":"ops","status":"up","unique_key":%q},{"name":"two","slug":"two","tags":"ops","status":"up","unique_key":%q}]}`, good, bad)
		}
	}))
	defer server.Close()
	t.Setenv("HC_LIMITS_TOKEN", "limits-token")
	app := limitsApp(t, "version: 1\nsources:\n  hc:\n    kind: healthchecks\n    base_url: "+server.URL+
		"\n    token_env: HC_LIMITS_TOKEN\n    retry: { max_attempts: 2, base_delay: 10ms, max_delay: 10ms }\n")
	ref := config.HealthchecksRef{Source: "hc", CheckTags: []string{"ops"}, HistoryMode: "transitions"}
	outcome, items := collectHCWindow(context.Background(), app, "s", ref, now.Add(-time.Hour), now)
	if len(items) != 1 || outcome.ItemCount != 1 {
		t.Fatalf("items=%d outcome=%+v, want the transition of the healthy check", len(items), outcome)
	}
	if outcome.Reason != "retry_exhausted" || outcome.Complete || outcome.FailedChecks != 1 {
		t.Fatalf("outcome=%+v, want incomplete coverage with retry_exhausted", outcome)
	}
	// Without a kept item the read is an error with the same reason.
	ref = config.HealthchecksRef{Source: "hc", CheckUniqueKey: bad, HistoryMode: "transitions"}
	outcome, _ = collectHCWindow(context.Background(), app, "s", ref, now.Add(-time.Hour), now)
	if outcome.Status != "error" || outcome.Reason != "retry_exhausted" {
		t.Fatalf("outcome=%+v, want an error with retry_exhausted", outcome)
	}
}

// TestCapabilitiesKeepConcurrencyMeaning proves that max_concurrent_sources
// keeps its value and that the per-source ceiling has its own field.
func TestCapabilitiesKeepConcurrencyMeaning(t *testing.T) {
	app := limitsApp(t, "version: 1\nlimits:\n  max_concurrent_source_requests: 3\nsources:\n  gatus:\n    kind: gatus\n    base_url: http://127.0.0.1:1\n")
	_, out, err := app.toolCapabilities(context.Background(), nil, emptyIn{})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Limits map[string]any `json:"limits"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if got := decoded.Limits["max_concurrent_sources"]; got != float64(8) {
		t.Fatalf("max_concurrent_sources=%v, want 8", got)
	}
	if got := decoded.Limits["max_concurrent_source_requests"]; got != float64(3) {
		t.Fatalf("max_concurrent_source_requests=%v, want 3", got)
	}
}
