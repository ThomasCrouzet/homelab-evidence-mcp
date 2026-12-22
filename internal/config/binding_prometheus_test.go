package config

import (
	"strings"
	"testing"
	"time"
)

const prometheusConfigHeader = `version: 1
sources:
  prom:
    kind: prometheus
    base_url: http://127.0.0.1:9090
services:
  - id: app
    sources:
      prometheus:
`

func parsePrometheus(t *testing.T, body string) (*Config, error) {
	t.Helper()
	return Parse([]byte(prometheusConfigHeader + body))
}

func TestPrometheusBindingParses(t *testing.T) {
	cfg, err := parsePrometheus(t, `        source: prom
        queries:
          - name: api_up
            query: up{job="api"}
            warning_below: 1
          - name: api_rate
            query: rate(http_requests_total{job="api"}[5m])
        metrics: [up, http_requests_total]
        labels: [job, instance]
        step: 30s
        retention: 720h
        series_limit: 3
        sample_limit: 5
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	binding := cfg.Services[0].Sources.Binding("prometheus")
	ref, ok := binding.(PrometheusRef)
	if !ok {
		t.Fatalf("binding type %T", binding)
	}
	if ref.Source != "prom" {
		t.Fatalf("source %q", ref.Source)
	}
	if len(ref.Queries) != 2 {
		t.Fatalf("queries %d", len(ref.Queries))
	}
	if ref.Queries[0].Name != "api_up" || ref.Queries[0].Expression != `up{job="api"}` {
		t.Fatalf("query %+v", ref.Queries[0])
	}
	if ref.Queries[0].WarningBelow == nil || *ref.Queries[0].WarningBelow != 1 {
		t.Fatalf("warning_below %v", ref.Queries[0].WarningBelow)
	}
	if ref.Queries[1].WarningBelow != nil {
		t.Fatalf("second query has a threshold: %v", *ref.Queries[1].WarningBelow)
	}
	if strings.Join(ref.Metrics, ",") != "up,http_requests_total" {
		t.Fatalf("metrics %v", ref.Metrics)
	}
	if strings.Join(ref.Labels, ",") != "job,instance" {
		t.Fatalf("labels %v", ref.Labels)
	}
	if ref.Step != 30*time.Second || ref.Retention != 720*time.Hour {
		t.Fatalf("step %s retention %s", ref.Step, ref.Retention)
	}
	if ref.SeriesLimit != 3 || ref.SampleLimit != 5 {
		t.Fatalf("series %d sample %d", ref.SeriesLimit, ref.SampleLimit)
	}
}

func TestPrometheusBindingDefaults(t *testing.T) {
	cfg, err := parsePrometheus(t, `        source: prom
        queries:
          - name: api_up
            query: up
        metrics: [up]
        labels: [job]
        step: 1m
        retention: 24h
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref := cfg.Services[0].Sources.Binding("prometheus").(PrometheusRef)
	if ref.SeriesLimit != 100 || ref.SampleLimit != 100 {
		t.Fatalf("defaults series %d sample %d", ref.SeriesLimit, ref.SampleLimit)
	}
}

func TestPrometheusBindingLabelAllowlistBound(t *testing.T) {
	labels := make([]string, 32)
	for i := range labels {
		labels[i] = "label_" + string(rune('a'+i%26)) + string(rune('a'+i/26))
	}
	body := `        source: prom
        queries:
          - name: api_up
            query: up
        metrics: [up]
        labels: [` + strings.Join(labels, ", ") + `]
        step: 1m
        retention: 24h
`
	if _, err := parsePrometheus(t, body); err != nil {
		t.Fatalf("32 labels: %v", err)
	}
	body = strings.Replace(body, "labels: [", "labels: [one, ", 1)
	if _, err := parsePrometheus(t, body); err == nil || !strings.Contains(err.Error(), "labels") {
		t.Fatalf("33 labels: %v", err)
	}
}

func TestPrometheusBindingRejectsBadInput(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"no source", `        queries:
          - name: api_up
            query: up
        metrics: [up]
        labels: [job]
        step: 1m
        retention: 24h
`, "source"},
		{"no queries", `        source: prom
        metrics: [up]
        labels: [job]
        step: 1m
        retention: 24h
`, "queries"},
		{"empty query name", `        source: prom
        queries:
          - name: " "
            query: up
        metrics: [up]
        labels: [job]
        step: 1m
        retention: 24h
`, "name"},
		{"empty expression", `        source: prom
        queries:
          - name: api_up
            query: " "
        metrics: [up]
        labels: [job]
        step: 1m
        retention: 24h
`, "query"},
		{"duplicate query name", `        source: prom
        queries:
          - name: api_up
            query: up
          - name: api_up
            query: up{job="api"}
        metrics: [up]
        labels: [job]
        step: 1m
        retention: 24h
`, "name"},
		{"control in expression", "        source: prom\n        queries:\n          - name: api_up\n            query: \"up\\u0000\"\n        metrics: [up]\n        labels: [job]\n        step: 1m\n        retention: 24h\n", "query"},
		{"no metrics", `        source: prom
        queries:
          - name: api_up
            query: up
        labels: [job]
        step: 1m
        retention: 24h
`, "metrics"},
		{"bad metric name", `        source: prom
        queries:
          - name: api_up
            query: up
        metrics: ["up; drop"]
        labels: [job]
        step: 1m
        retention: 24h
`, "metrics"},
		{"no labels", `        source: prom
        queries:
          - name: api_up
            query: up
        metrics: [up]
        step: 1m
        retention: 24h
`, "labels"},
		{"reserved label", `        source: prom
        queries:
          - name: api_up
            query: up
        metrics: [up]
        labels: [__name__]
        step: 1m
        retention: 24h
`, "labels"},
		{"bad step", `        source: prom
        queries:
          - name: api_up
            query: up
        metrics: [up]
        labels: [job]
        step: 0s
        retention: 24h
`, "step"},
		{"long step", `        source: prom
        queries:
          - name: api_up
            query: up
        metrics: [up]
        labels: [job]
        step: 48h
        retention: 24h
`, "step"},
		{"short retention", `        source: prom
        queries:
          - name: api_up
            query: up
        metrics: [up]
        labels: [job]
        step: 1m
        retention: 1m
`, "retention"},
		{"series limit zero", `        source: prom
        queries:
          - name: api_up
            query: up
        metrics: [up]
        labels: [job]
        step: 1m
        retention: 24h
        series_limit: 0
`, "series_limit"},
		{"unknown key", `        source: prom
        queries:
          - name: api_up
            query: up
        metrics: [up]
        labels: [job]
        step: 1m
        retention: 24h
        matcher: up
`, "unknown key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parsePrometheus(t, tc.body)
			if err == nil {
				t.Fatalf("accepted a bad binding")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v does not name %q", err, tc.want)
			}
		})
	}
}

func TestPrometheusBindingRuleAllowlist(t *testing.T) {
	const base = `        source: prom
        queries: [{name: api_up, query: up}]
        metrics: [up]
        labels: [job]
        step: 1m
        retention: 24h
`
	cfg, err := parsePrometheus(t, base+"        rules: [ApiDown, 'job:up:sum']\n")
	if err != nil {
		t.Fatal(err)
	}
	ref := cfg.Services[0].Sources.Binding("prometheus").(PrometheusRef)
	if strings.Join(ref.Rules, ",") != "ApiDown,job:up:sum" {
		t.Fatalf("rules %v", ref.Rules)
	}
	for name, rules := range map[string]string{
		"empty name":     "['']",
		"padded name":    "[' ApiDown']",
		"repeated name":  "[ApiDown, ApiDown]",
		"too long":       "[" + strings.Repeat("a", 129) + "]",
		"too many names": "[" + strings.Repeat("a,", 64) + "b]",
	} {
		if _, err := parsePrometheus(t, base+"        rules: "+rules+"\n"); err == nil || !strings.Contains(err.Error(), "prometheus.rules") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
