package mcpserver

import (
	"context"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

func TestFilterCurrentSnapshots(t *testing.T) {
	end := time.Date(2026, 7, 25, 12, 0, 0, 0, time.UTC)
	start := end.Add(-time.Hour)
	items := []evidence.Item{
		{SourceID: "old", ObservedAt: start.Add(-time.Second)},
		{SourceID: "inside", ObservedAt: end.Add(-time.Minute)},
		{SourceID: "request-delay", ObservedAt: end.Add(20 * time.Second)},
		{SourceID: "future", ObservedAt: end.Add(31 * time.Second)},
	}
	got := filterCurrentSnapshots(items, start, end)
	if len(got) != 2 || got[0].SourceID != "inside" || got[1].SourceID != "request-delay" {
		t.Fatalf("got=%+v", got)
	}
	for _, item := range got {
		if item.WindowStart == nil || item.WindowEnd == nil {
			t.Fatalf("window missing: %+v", item)
		}
	}
}

func TestSourceErrorOutcomeDistinguishesCancellation(t *testing.T) {
	app := &App{}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	outcome := app.sourceErrorOutcome(canceledCtx, canceledCtx, "source", evidence.SourceGatus, context.Canceled, time.Now())
	if outcome.Status != "canceled" {
		t.Fatalf("canceled=%+v", outcome)
	}

	deadlineCtx, stop := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer stop()
	outcome = app.sourceErrorOutcome(deadlineCtx, deadlineCtx, "source", evidence.SourceGatus, context.DeadlineExceeded, time.Now())
	if outcome.Status != "timeout" {
		t.Fatalf("deadline=%+v", outcome)
	}

	outcome = app.sourceErrorOutcome(context.Background(), context.Background(), "source", evidence.SourceGatus, context.Canceled, time.Now())
	if outcome.Status != "error" {
		t.Fatalf("plain error=%+v", outcome)
	}
}

func TestWithSourceTimeoutSkipsCanceledWork(t *testing.T) {
	app := &App{
		Cfg: &config.Config{Limits: config.Limits{PerSourceTimeout: time.Second}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	outcome, items := app.withSourceTimeout(ctx, "source", evidence.SourceGatus, func(context.Context) ([]evidence.Item, error) {
		called = true
		return nil, nil
	})
	if called || len(items) != 0 || outcome.Status != "canceled" {
		t.Fatalf("called=%v items=%d outcome=%+v", called, len(items), outcome)
	}
}

// TestWithSourceTimeoutDoesNotHoldAGlobalSlot proves a stuck source does not
// hold a shared slot that another source needs. Each source enforces its own
// limit in httpx.
func TestWithSourceTimeoutDoesNotHoldAGlobalSlot(t *testing.T) {
	app := &App{Cfg: &config.Config{Limits: config.Limits{PerSourceTimeout: 2 * time.Second}}}
	releaseSlow := make(chan struct{})
	slowStarted := make(chan struct{})
	slowDone := make(chan struct{})
	go func() {
		defer close(slowDone)
		_, _ = app.withSourceTimeout(context.Background(), "slow", evidence.SourceGatus, func(context.Context) ([]evidence.Item, error) {
			close(slowStarted)
			<-releaseSlow
			return nil, nil
		})
	}()
	select {
	case <-slowStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the slow source did not start")
	}

	fastDone := make(chan evidence.SourceOutcome, 1)
	go func() {
		outcome, _ := app.withSourceTimeout(context.Background(), "fast", evidence.SourceBeszel, func(context.Context) ([]evidence.Item, error) {
			return nil, nil
		})
		fastDone <- outcome
	}()
	select {
	case outcome := <-fastDone:
		if outcome.Status != "ok" {
			t.Fatalf("the unrelated source outcome is %+v", outcome)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("an unrelated source waited for the stuck source")
	}
	close(releaseSlow)
	select {
	case <-slowDone:
	case <-time.After(5 * time.Second):
		t.Fatal("the stuck source did not return after release")
	}
}

func TestHistoricalSnapshotWindowsSkipUpstream(t *testing.T) {
	app := &App{Cfg: &config.Config{Limits: config.Limits{PerSourceTimeout: time.Second}}}
	past := time.Now().UTC().Add(-2 * time.Hour)
	end := past.Add(time.Hour)
	ctx := context.Background()
	cases := []struct {
		name    string
		collect func() (evidence.SourceOutcome, []evidence.Item)
	}{
		{name: "docker", collect: func() (evidence.SourceOutcome, []evidence.Item) {
			return app.collectDockerWindow(ctx, "svc", &config.DockerRef{Source: "docker"}, past, end)
		}},
		{name: "beszel", collect: func() (evidence.SourceOutcome, []evidence.Item) {
			return app.collectBeszelWindow(ctx, "svc", &config.BeszelRef{Source: "beszel"}, past, end)
		}},
		{name: "healthchecks snapshot", collect: func() (evidence.SourceOutcome, []evidence.Item) {
			return app.collectHCWindow(ctx, "svc", &config.HealthchecksRef{Source: "hc"}, past, end)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outcome, items := tc.collect()
			if outcome.Reason != "unsupported_history" || outcome.Complete || len(items) != 0 {
				t.Fatalf("outcome=%+v items=%d", outcome, len(items))
			}
			if outcome.Status != "ok" {
				t.Fatalf("status=%s", outcome.Status)
			}
		})
	}
}

func TestMarkBeszelCollectionReasons(t *testing.T) {
	cases := []struct {
		attrs  map[string]any
		reason string
	}{
		{attrs: map[string]any{"mixed_page_age": true}, reason: "mixed_page_age"},
		{attrs: map[string]any{"pagination_overlap": true}, reason: "pagination_overlap"},
		{attrs: map[string]any{"pagination_unverified": true}, reason: "pagination_unverified"},
	}
	for _, tc := range cases {
		outcome := evidence.SourceOutcome{Status: "ok", Complete: true}
		markBeszelCollection(&outcome, []evidence.Item{{Attributes: tc.attrs}})
		if outcome.Reason != tc.reason || outcome.Complete {
			t.Fatalf("attrs=%v outcome=%+v", tc.attrs, outcome)
		}
	}
	// Overlap has priority over mixed age.
	outcome := evidence.SourceOutcome{Status: "ok", Complete: true}
	markBeszelCollection(&outcome, []evidence.Item{{Attributes: map[string]any{
		"mixed_page_age": true, "pagination_overlap": true,
	}}})
	if outcome.Reason != "pagination_overlap" {
		t.Fatalf("priority=%s", outcome.Reason)
	}
}
