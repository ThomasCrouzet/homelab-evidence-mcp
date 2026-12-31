package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// A snapshot window read serves the current state of the source. It does not
// enumerate the requested window, so it never proves the window from the
// source dates of its records. These tests pin that rule through the
// incident_context response of the snapshot-only kinds.

// metricsWindowApp gives an app with one metrics binding. The server answers
// every request with the given exposition body.
func metricsWindowApp(t *testing.T, body string) *App {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	raw := `version: 1
limits:
  default_window: 1h
  max_incident_window: 72h
  max_evidence_items: 20
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  prom:
    kind: metrics
    base_url: ` + server.URL + `
services:
  - id: app
    display_name: App
    sources:
      metrics:
        source: prom
        families: [node_load1]
        labels: [instance]
`
	cfg, err := config.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	return app
}

// metricsOutcomeOf gives the metrics source outcome of one incident_context
// response.
func metricsOutcomeOf(t *testing.T, bundle IncidentContextOut) evidence.SourceOutcome {
	t.Helper()
	for _, source := range bundle.Sources {
		if source.Kind == "metrics" {
			return source
		}
	}
	t.Fatalf("no metrics outcome in %+v", bundle.Sources)
	return evidence.SourceOutcome{}
}

// A sample that carries a source timestamp proves no part of the requested
// window, even when the sample lies inside it. The exposition holds the
// current value of each sample and no history, so the read did not enumerate
// the window.
func TestIncidentContextMetricsSnapshotWindowCoverage(t *testing.T) {
	stamp := time.Now().UTC().Add(-10 * time.Minute).UnixMilli()
	app := metricsWindowApp(t, fmt.Sprintf("# TYPE node_load1 gauge\nnode_load1 1.42 %d\n", stamp))
	_, out, err := app.toolIncidentContext(context.Background(), nil, incidentIn{ServiceID: "app", Duration: "1h"})
	if err != nil {
		t.Fatal(err)
	}
	source := metricsOutcomeOf(t, out.(IncidentContextOut))
	if source.ItemCount != 1 {
		t.Fatalf("item_count=%d, want the one sample to stay visible", source.ItemCount)
	}
	if !source.CoverageUnknown {
		t.Fatalf("a snapshot exposition claims a proven interval: %+v", source)
	}
	if source.CoverageReason != evidence.CoverageReasonRetentionLimited {
		t.Fatalf("coverage_reason=%q, want %q", source.CoverageReason, evidence.CoverageReasonRetentionLimited)
	}
	if source.CoveredStart != nil || source.CoveredEnd != nil {
		t.Fatalf("a snapshot exposition claims a covered interval: %+v", source)
	}
	// The mark that carries the read type stays out of the wire format.
	encoded, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte("SnapshotWindow")) {
		t.Fatalf("the wire format leaks the internal mark: %s", encoded)
	}
}

// A sample without a source timestamp keeps the collection time of the read.
// The snapshot read still proves that instant, which the server dated itself.
func TestIncidentContextMetricsSnapshotWindowCollectionInstant(t *testing.T) {
	app := metricsWindowApp(t, "# TYPE node_load1 gauge\nnode_load1 1.42\n")
	_, out, err := app.toolIncidentContext(context.Background(), nil, incidentIn{ServiceID: "app", Duration: "1h"})
	if err != nil {
		t.Fatal(err)
	}
	bundle := out.(IncidentContextOut)
	source := metricsOutcomeOf(t, bundle)
	if source.CoverageUnknown {
		t.Fatalf("a collection dated sample proves its instant: %+v", source)
	}
	if source.CoveredStart == nil || source.CoveredEnd == nil {
		t.Fatalf("no covered instant in %+v", source)
	}
	if !source.CoveredStart.Equal(*source.CoveredEnd) {
		t.Fatalf("covered %v..%v, want one instant", source.CoveredStart, source.CoveredEnd)
	}
	if source.CoveredStart.Before(bundle.RequestedStart) || source.CoveredStart.After(bundle.RequestedEnd.Add(30*time.Second)) {
		t.Fatalf("covered instant %v outside the requested window %v..%v",
			source.CoveredStart, bundle.RequestedStart, bundle.RequestedEnd)
	}
}

// A scrutiny summary holds the last collector date of each disk. A window that
// holds the current time keeps the record whatever its date, but the date
// proves no part of the window, also when it lies before the window start.
func TestIncidentContextScrutinySnapshotWindowCoverage(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	const disk = "00000000-0000-4000-8000-000000000101"
	summary := scrutinySummaryWithDates(t, map[string]time.Time{disk: now.Add(-2 * time.Hour)})
	health, err := os.ReadFile(filepath.Join("..", "adapters", "upstream", "testdata", "scrutiny", "health-ok-v0.11.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	fixture := newScrutinyFixture(t, summary, health)

	raw := `version: 1
limits:
  default_window: 1h
  max_incident_window: 72h
  max_evidence_items: 20
  per_source_timeout: 30s
  total_timeout: 60s
sources:
  scr:
    kind: "scrutiny"
    base_url: ` + fixture.server.URL + `
services:
  - id: nas
    display_name: NAS
    sources:
      scrutiny:
        source: scr
        stale_after: 24h
        disks:
          - scrutiny_uuid: "` + disk + `"
            label: "pool-healthy"
`
	cfg, err := config.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	_, out, err := app.toolIncidentContext(context.Background(), nil, incidentIn{ServiceID: "nas", Duration: "1h"})
	if err != nil {
		t.Fatal(err)
	}
	bundle := out.(IncidentContextOut)
	var source evidence.SourceOutcome
	for _, candidate := range bundle.Sources {
		if candidate.Kind == "scrutiny" {
			source = candidate
		}
	}
	if source.Kind != "scrutiny" {
		t.Fatalf("no scrutiny outcome in %+v", bundle.Sources)
	}
	if source.ItemCount != 1 {
		t.Fatalf("item_count=%d, want the disk record to stay visible with its collector date", source.ItemCount)
	}
	if !source.CoverageUnknown {
		t.Fatalf("a snapshot read claims a proven interval: %+v", source)
	}
	if source.CoverageReason != evidence.CoverageReasonRetentionLimited {
		t.Fatalf("coverage_reason=%q, want %q", source.CoverageReason, evidence.CoverageReasonRetentionLimited)
	}
	if source.CoveredStart != nil || source.CoveredEnd != nil {
		t.Fatalf("a snapshot read claims a covered interval: %+v", source)
	}
}
