package mcpserver

import (
	"fmt"
	"testing"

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
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := reasonForError(tc.err); got != tc.want {
				t.Fatalf("reason=%q, want %q", got, tc.want)
			}
		})
	}
}
