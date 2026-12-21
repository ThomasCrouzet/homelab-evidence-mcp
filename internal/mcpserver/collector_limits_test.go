package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
)

// TestSourceLimitReasons pins the operator-visible reasons of the limit and
// retry layers.
func TestSourceLimitReasons(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{name: "rate", err: fmt.Errorf("%w: 100 per minute", httpx.ErrRateLimitExceeded), want: "request_budget_exceeded"},
		{name: "concurrency", err: httpx.ErrConcurrencyLimitExceeded, want: "source_concurrency_limited"},
		{
			name: "retry",
			err:  fmt.Errorf("%w after 3 attempts: %w", httpx.ErrRetryPolicyExhausted, errors.New("upstream status 503")),
			want: "retry_exhausted",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := reasonForError(tc.err); got != tc.want {
				t.Fatalf("reason=%q, want %q", got, tc.want)
			}
		})
	}
}

// TestWithSourceTimeoutKeepsItemsOnExhaustedRetry proves an exhausted retry
// policy reports the reason and keeps the items the call already produced.
func TestExhaustedRetryKeepsPartialEvidence(t *testing.T) {
	app := &App{Cfg: &config.Config{Limits: config.Limits{PerSourceTimeout: time.Second}}}
	item := evidence.Item{
		ID:       "gatus-backup",
		Source:   evidence.SourceGatus,
		SourceID: "backup",
		Kind:     evidence.KindEndpointCheck,
		Summary:  "endpoint reports up",
	}
	outcome, items := app.withSourceTimeout(context.Background(), "gatus", evidence.SourceGatus,
		func(context.Context) ([]evidence.Item, error) {
			return []evidence.Item{item}, fmt.Errorf("%w after 3 attempts", httpx.ErrRetryPolicyExhausted)
		})
	if outcome.Status != "error" {
		t.Fatalf("status=%q, want error", outcome.Status)
	}
	if outcome.Reason != "retry_exhausted" {
		t.Fatalf("reason=%q, want retry_exhausted", outcome.Reason)
	}
	if outcome.Complete {
		t.Fatal("an exhausted retry policy reported a complete read")
	}
	if len(items) != 1 || outcome.ItemCount != 1 {
		t.Fatalf("items=%d item_count=%d, want one kept item", len(items), outcome.ItemCount)
	}
}
