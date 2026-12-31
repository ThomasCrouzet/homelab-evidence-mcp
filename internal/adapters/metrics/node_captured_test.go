package metrics

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// TestNodeExporterCapturedFixture replays the captured node_exporter v1.13.1
// page under internal/adapters/upstream/testdata/metrics/node/ through the
// adapter. The fixture holds the bytes of one GET /metrics answer of a
// disposable prom/node-exporter v1.13.1 container, pinned by digest. No line
// was edited and no family was removed; the provenance entry of the file
// states the capture. The read selects four families and proves the exact
// counts, the types, the allowed labels, and that every family outside the
// allowlist stays out of the evidence.
func TestNodeExporterCapturedFixture(t *testing.T) {
	const contentType = "text/plain; version=0.0.4; charset=utf-8; escaping=underscores"
	families := []string{"node_cpu_seconds_total", "node_load1", "node_load5", "go_gc_duration_seconds"}
	labels := []string{"cpu", "mode", "quantile"}

	read := func(t *testing.T, families, labels []string) (Result, *requestLog) {
		t.Helper()
		body := readProfileFixture(t, "node/node-metrics-v1.13.1.txt")
		http, engine, log := profileServer(t, http.StatusOK, contentType, body)
		// No sample budget: the read must keep every selected sample.
		client := &Client{HTTP: http, DestName: "upstream", Redact: engine}
		result, err := client.Read(context.Background(), Request{
			ServiceID: "node",
			Families:  families,
			Labels:    labels,
		})
		if err != nil {
			t.Fatal(err)
		}
		return result, log
	}

	t.Run("selected-families", func(t *testing.T) {
		result, log := read(t, families, labels)
		assertProfileRead(t, result, log, families)
		if result.Format != FormatText004 {
			t.Fatalf("format %q, want %q", result.Format, FormatText004)
		}
		// Exact counts: 128 cpu samples, one sample per load family, and
		// seven summary samples (five quantiles, the sum, and the count).
		if len(result.Items) != 137 {
			t.Fatalf("%d items, want 137", len(result.Items))
		}
		if result.Selected != 137 || result.Discarded != 0 || result.Omitted != 0 || result.Truncated {
			t.Fatalf("selected=%d discarded=%d omitted=%d truncated=%v",
				result.Selected, result.Discarded, result.Omitted, result.Truncated)
		}
		if !result.Complete() {
			t.Fatal("the captured page reads incomplete")
		}
		// The page declares 49 families with one HELP and one TYPE line each.
		if result.FamiliesSeen != 49 {
			t.Fatalf("families seen = %d, want 49", result.FamiliesSeen)
		}

		wantType := map[string]string{
			"node_cpu_seconds_total": "counter",
			"node_load1":             "gauge",
			"node_load5":             "gauge",
			"go_gc_duration_seconds": "summary",
		}
		allowedLabels := map[string]bool{"cpu": true, "mode": true, "quantile": true}
		counts := map[string]int{}
		for _, item := range result.Items {
			family, _ := item.Attributes["family"].(string)
			counts[family]++
			if typ, _ := item.Attributes["type"].(string); typ != wantType[family] {
				t.Fatalf("item %s family %q has type %q, want %q", item.SourceID, family, typ, wantType[family])
			}
			got, _ := item.Attributes["labels"].(map[string]string)
			for name := range got {
				if !allowedLabels[name] {
					t.Fatalf("item %s carries the label %q outside the allowlist", item.SourceID, name)
				}
			}
			switch family {
			case "node_cpu_seconds_total":
				if len(got) != 2 || got["cpu"] == "" || got["mode"] == "" {
					t.Fatalf("cpu item %s keeps labels %v, want cpu and mode", item.SourceID, got)
				}
			case "node_load1", "node_load5":
				if len(got) != 0 {
					t.Fatalf("load item %s keeps labels %v, want none", item.SourceID, got)
				}
			case "go_gc_duration_seconds":
				if strings.HasSuffix(item.SourceID, "_sum") || strings.HasSuffix(item.SourceID, "_count") {
					if len(got) != 0 {
						t.Fatalf("summary item %s keeps labels %v, want none", item.SourceID, got)
					}
				} else if len(got) != 1 || got["quantile"] == "" {
					t.Fatalf("quantile item %s keeps labels %v, want quantile", item.SourceID, got)
				}
			}
		}
		if counts["node_cpu_seconds_total"] != 128 || counts["node_load1"] != 1 ||
			counts["node_load5"] != 1 || counts["go_gc_duration_seconds"] != 7 {
			t.Fatalf("family counts %v, want 128 cpu, 1 load1, 1 load5, 7 summary", counts)
		}

		// Exact values pin the captured bytes.
		if got := sampleValue(t, findSample(t, result.Items, "node_load1", map[string]string{})); got != 15.56 {
			t.Fatalf("node_load1 = %v, want 15.56", got)
		}
		if got := sampleValue(t, findSample(t, result.Items, "node_load5", map[string]string{})); got != 16.3 {
			t.Fatalf("node_load5 = %v, want 16.3", got)
		}
		cpu0idle := map[string]string{"cpu": "0", "mode": "idle"}
		if got := sampleValue(t, findSample(t, result.Items, "node_cpu_seconds_total", cpu0idle)); got != 28438.16 {
			t.Fatalf("cpu 0 idle = %v, want 28438.16", got)
		}
		quantile := map[string]string{"quantile": "0.5"}
		if got := sampleValue(t, findSample(t, result.Items, "go_gc_duration_seconds", quantile)); got != 0 {
			t.Fatalf("gc quantile 0.5 = %v, want 0", got)
		}

		// Every family outside the allowlist stays out of the evidence.
		assertEvidenceOmits(t, result.Items,
			"node_load15", "node_cpu_guest_seconds_total", "node_exporter_build_info",
			"node_scrape_collector_duration_seconds", "node_scrape_collector_success",
			"go_goroutines", "go_info", "go_memstats", "go_threads", "go_sched",
			"process_", "promhttp_")
	})

	t.Run("dropped-labels", func(t *testing.T) {
		// An empty label allowlist drops every label. The build information
		// family carries seven labels, and none of their values may reach
		// the evidence.
		result, log := read(t, []string{"node_exporter_build_info"}, []string{})
		assertProfileRead(t, result, log, []string{"node_exporter_build_info"})
		if len(result.Items) != 1 {
			t.Fatalf("%d items, want 1", len(result.Items))
		}
		item := result.Items[0]
		if got, _ := item.Attributes["labels"].(map[string]string); len(got) != 0 {
			t.Fatalf("the item keeps labels %v, want none", got)
		}
		if dropped, _ := item.Attributes["labels_dropped"].(int); dropped != 7 {
			t.Fatalf("labels_dropped = %v, want 7", dropped)
		}
		if typ, _ := item.Attributes["type"].(string); typ != "gauge" {
			t.Fatalf("type %q, want gauge", typ)
		}
		if got := sampleValue(t, item); got != 1 {
			t.Fatalf("value = %v, want 1", got)
		}
		assertEvidenceOmits(t, result.Items,
			"0192dd896337e6eeb5935024cd5d8aec431caf3a", "go1.27.4", "HEAD", "amd64")
	})
}
