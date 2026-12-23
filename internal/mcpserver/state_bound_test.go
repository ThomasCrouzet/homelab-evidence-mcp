package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// stateBoundApp serves one check that is down and many paused checks. The down
// check is the first record, so a cut by order drops it first.
func stateBoundApp(t *testing.T, limits string) *App {
	t.Helper()
	t.Setenv("HC_STATE_BOUND_TOKEN", "fixture-token")
	checks := make([]map[string]any, 0, 60)
	for index := range 60 {
		status := "paused"
		if index == 0 {
			status = "down"
		}
		checks = append(checks, map[string]any{
			"name": fmt.Sprintf("check-%03d", index), "slug": fmt.Sprintf("check-%03d", index),
			"status": status, "grace": 60, "tags": "bulk",
			"unique_key": fmt.Sprintf("%032d", index),
		})
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"checks": checks})
	}))
	t.Cleanup(server.Close)
	cfg, err := config.Parse([]byte(fmt.Sprintf(`version: 1
limits:
  source_cache_ttl: 0s
  %s
sources:
  hc:
    kind: healthchecks
    base_url: %s
    token_env: HC_STATE_BOUND_TOKEN
services:
  - id: crons
    sources:
      healthchecks: { source: hc, check_tags: [bulk] }
`, limits, server.URL)))
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	return app
}

// TestStateToolsKeepAFailureThroughABound detects a response bound that drops a
// failed check and keeps healthy or paused checks.
func TestStateToolsKeepAFailureThroughABound(t *testing.T) {
	for name, limits := range map[string]string{
		"item bound": "max_evidence_items: 5",
		"byte bound": "max_incident_response_bytes: 8192",
	} {
		t.Run(name, func(t *testing.T) {
			app := stateBoundApp(t, limits)
			res, out, err := app.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "crons"})
			if err != nil || res.IsError {
				t.Fatalf("service_status: %v %+v", err, res)
			}
			status := out.(ServiceStatusOut)
			requireBoundedFailure(t, "service_status", status.Items, status.Truncated, status.OmittedItems)

			res, out, err = app.toolFailedCrons(context.Background(), nil, failedCronsIn{Duration: "1h"})
			if err != nil || res.IsError {
				t.Fatalf("failed_crons: %v %+v", err, res)
			}
			crons := out.(FailedCronsOut)
			requireBoundedFailure(t, "failed_crons", crons.Items, crons.Truncated, crons.OmittedItems)
		})
	}
}

func requireBoundedFailure(t *testing.T, tool string, items []evidence.Item, truncated bool, omitted int) {
	t.Helper()
	if !truncated || len(items) == 0 || len(items) >= 60 {
		t.Fatalf("%s: items=%d truncated=%v, so the bound did not apply", tool, len(items), truncated)
	}
	if len(items)+omitted != 60 {
		t.Errorf("%s: items=%d omitted_items=%d, want a total of 60", tool, len(items), omitted)
	}
	for _, item := range items {
		if item.Severity == evidence.SeverityError {
			return
		}
	}
	t.Errorf("%s: the bound dropped the check that is down and kept %d other checks", tool, len(items))
}

// TestDropMildestKeepsTheEvidenceOrder detects a byte trim that returns the kept
// items in severity order, that drops a failure, or that loses an item from the
// count.
func TestDropMildestKeepsTheEvidenceOrder(t *testing.T) {
	items := trimFixture(12)
	items[1].Severity = evidence.SeverityError
	items[4].Severity = evidence.SeverityWarning
	items[6].Severity = evidence.SeverityCritical
	kept, dropped := dropMildest(items, 4096)
	if dropped == 0 || len(kept) < 4 || len(kept)+dropped != len(items) {
		t.Fatalf("kept %d dropped %d, so the case did not apply", len(kept), dropped)
	}
	failures := 0
	for index, item := range kept {
		if index > 0 && !kept[index-1].ObservedAt.Before(item.ObservedAt) {
			t.Fatalf("the kept items lost the evidence order: %s", itemIDs(kept))
		}
		if item.Severity != evidence.SeverityInfo {
			failures++
		}
	}
	if failures != 3 {
		t.Fatalf("kept %d of 3 unhealthy items: %s", failures, itemIDs(kept))
	}
}
