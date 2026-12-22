package config

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// metricsDocument gives valid metrics and gatus sources and one service with
// the given metrics binding.
func metricsDocument(binding string) []byte {
	return []byte(`version: 1
sources:
  prom: {kind: metrics, base_url: "http://127.0.0.1:9"}
  gatus: {kind: gatus, base_url: "http://127.0.0.1:9"}
services:
  - id: app
    display_name: App
    sources:
      metrics: ` + binding + `
`)
}

// TestMetricsBindingShape proves the family and label allowlists reach the
// registry binding.
func TestMetricsBindingShape(t *testing.T) {
	cfg, err := Parse(metricsDocument(`{source: prom, families: [node_load1, node_memory_MemAvailable_bytes], labels: [instance, job]}`))
	if err != nil {
		t.Fatal(err)
	}
	binding := cfg.Services[0].Sources.Binding("metrics")
	want := MetricsRef{
		Source:   "prom",
		Families: []string{"node_load1", "node_memory_MemAvailable_bytes"},
		Labels:   []string{"instance", "job"},
	}
	if !reflect.DeepEqual(binding, want) {
		t.Fatalf("binding %+v, want %+v", binding, want)
	}
}

// TestMetricsBindingAllowsEmptyLabelAllowlist proves that an operator can drop
// every label with an explicit empty list.
func TestMetricsBindingAllowsEmptyLabelAllowlist(t *testing.T) {
	cfg, err := Parse(metricsDocument(`{source: prom, families: [node_load1], labels: []}`))
	if err != nil {
		t.Fatal(err)
	}
	binding, ok := cfg.Services[0].Sources.Binding("metrics").(MetricsRef)
	if !ok {
		t.Fatalf("binding %T", cfg.Services[0].Sources.Binding("metrics"))
	}
	if binding.Labels == nil || len(binding.Labels) != 0 {
		t.Fatalf("labels %#v", binding.Labels)
	}
}

// TestMetricsBindingErrors pins the operator-facing messages.
func TestMetricsBindingErrors(t *testing.T) {
	manyFamilies := make([]string, 0, maxMetricsFamilies+1)
	for index := range maxMetricsFamilies + 1 {
		manyFamilies = append(manyFamilies, fmt.Sprintf("family_%d", index))
	}
	manyLabels := make([]string, 0, maxMetricsLabels+1)
	for index := range maxMetricsLabels + 1 {
		manyLabels = append(manyLabels, fmt.Sprintf("label_%d", index))
	}
	tests := map[string]struct{ binding, want string }{
		"missing source":     {`{families: [node_load1], labels: [instance]}`, "services[0].sources.metrics.source: invalid source reference"},
		"missing families":   {`{source: prom, labels: [instance]}`, "services[0].sources.metrics.families: required"},
		"empty families":     {`{source: prom, families: [], labels: [instance]}`, "must name at least one family"},
		"bad family name":    {`{source: prom, families: ["node-load"], labels: [instance]}`, "must be a metric family name"},
		"too many families":  {fmt.Sprintf(`{source: prom, families: [%s], labels: [instance]}`, strings.Join(manyFamilies, ", ")), fmt.Sprintf("must name at most %d families", maxMetricsFamilies)},
		"repeated family":    {`{source: prom, families: [node_load1, node_load1], labels: [instance]}`, "must not repeat node_load1"},
		"missing labels":     {`{source: prom, families: [node_load1]}`, "services[0].sources.metrics.labels: required"},
		"bad label name":     {`{source: prom, families: [node_load1], labels: ["my-label"]}`, "must be a label name"},
		"too many labels":    {fmt.Sprintf(`{source: prom, families: [node_load1], labels: [%s]}`, strings.Join(manyLabels, ", ")), fmt.Sprintf("must name at most %d labels", maxMetricsLabels)},
		"repeated label":     {`{source: prom, families: [node_load1], labels: [job, job]}`, "must not repeat job"},
		"wrong source kind":  {`{source: gatus, families: [node_load1], labels: [instance]}`, "source gatus is kind gatus, want metrics"},
		"unknown key":        {`{source: prom, families: [node_load1], labels: [instance], query: up}`, "unknown key"},
		"source with spaces": {`{source: " prom", families: [node_load1], labels: [instance]}`, "source"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Parse(metricsDocument(test.binding))
			if err == nil {
				t.Fatal("the binding was accepted")
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error %q, want %q", err.Error(), test.want)
			}
		})
	}
}
