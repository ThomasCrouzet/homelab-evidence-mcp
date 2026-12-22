package config

import (
	"strings"
	"testing"
	"time"
)

const grafanaConfigHeader = `version: 1
sources:
  gr:
    kind: grafana
    base_url: http://grafana.example.internal:3000
services:
  - id: api
    sources:
      grafana:
`

func parseGrafana(t *testing.T, body string) (*Config, error) {
	t.Helper()
	return Parse([]byte(grafanaConfigHeader + body))
}

func TestGrafanaBindingParses(t *testing.T) {
	cfg, err := parseGrafana(t, `        source: gr
        tags:
          - env:prod
          - deploy
        dashboard_uid: ops-overview
        type: alert
        include_text: true
        limit: 50
        max_window: 24h
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref, ok := cfg.Services[0].Sources.Binding("grafana").(GrafanaRef)
	if !ok {
		t.Fatalf("binding type %T", cfg.Services[0].Sources.Binding("grafana"))
	}
	if ref.Source != "gr" || ref.DashboardUID != "ops-overview" || ref.Type != "alert" ||
		!ref.IncludeText || ref.Limit != 50 || ref.MaxWindow != 24*time.Hour {
		t.Fatalf("binding %+v", ref)
	}
	if len(ref.Tags) != 2 || ref.Tags[0] != "env:prod" || ref.Tags[1] != "deploy" {
		t.Fatalf("tags %v", ref.Tags)
	}
}

func TestGrafanaBindingDefaultsAndScopes(t *testing.T) {
	cfg, err := parseGrafana(t, `        source: gr
        tags: [deploy]
`)
	if err != nil {
		t.Fatalf("parse tags scope: %v", err)
	}
	ref := cfg.Services[0].Sources.Binding("grafana").(GrafanaRef)
	if ref.Limit != grafanaDefaultLimit || ref.MaxWindow != grafanaDefaultWindow || ref.IncludeText || ref.Type != "" {
		t.Fatalf("defaults %+v", ref)
	}
	cfg, err = parseGrafana(t, `        source: gr
        dashboard_uid: ops-overview
`)
	if err != nil {
		t.Fatalf("parse dashboard scope: %v", err)
	}
	ref = cfg.Services[0].Sources.Binding("grafana").(GrafanaRef)
	if ref.DashboardUID != "ops-overview" || len(ref.Tags) != 0 {
		t.Fatalf("dashboard scope %+v", ref)
	}
}

func TestGrafanaBindingRequiresScope(t *testing.T) {
	for _, body := range []string{
		"        source: gr\n",
		"        source: gr\n        tags: []\n",
		"        source: gr\n        dashboard_uid: \"  \"\n",
	} {
		if _, err := parseGrafana(t, body); err == nil || !strings.Contains(err.Error(), "tags") {
			t.Fatalf("scope error %v for %q", err, body)
		}
	}
}

func TestGrafanaBindingBounds(t *testing.T) {
	manyTags := make([]string, grafanaMaxTags+1)
	for index := range manyTags {
		manyTags[index] = "        - tag" + string(rune('a'+index))
	}
	longTag := strings.Repeat("t", grafanaMaxTagRunes+1)
	cases := []struct {
		name string
		body string
		want string
	}{
		{"missing source", "        tags: [deploy]\n", ".source"},
		{"wrong source kind", "        source: gr\n        tags: [deploy]\n        max_window: 30s\n", ".max_window"},
		{"too many tags", "        source: gr\n        tags:\n" + strings.Join(manyTags, "\n") + "\n", ".tags"},
		{"long tag", "        source: gr\n        tags: [" + longTag + "]\n", ".tags"},
		{"duplicate tag", "        source: gr\n        tags: [deploy, deploy]\n", ".tags"},
		{"control tag", "        source: gr\n        tags: [\"bad\\u0007tag\"]\n", ".tags"},
		{"bad dashboard uid", "        source: gr\n        tags: [deploy]\n        dashboard_uid: bad/uid\n", ".dashboard_uid"},
		{"bad type", "        source: gr\n        tags: [deploy]\n        type: other\n", ".type"},
		{"limit zero", "        source: gr\n        tags: [deploy]\n        limit: 0\n", ".limit"},
		{"limit high", "        source: gr\n        tags: [deploy]\n        limit: 201\n", ".limit"},
		{"window short", "        source: gr\n        tags: [deploy]\n        max_window: 30s\n", ".max_window"},
		{"window long", "        source: gr\n        tags: [deploy]\n        max_window: 721h\n", ".max_window"},
		{"unknown key", "        source: gr\n        tags: [deploy]\n        extra: value\n", "unknown key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseGrafana(t, tc.body)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want %q", err, tc.want)
			}
		})
	}
}

func TestGrafanaBindingBoundsAccepted(t *testing.T) {
	manyTags := make([]string, grafanaMaxTags)
	for index := range manyTags {
		manyTags[index] = "        - tag" + string(rune('a'+index))
	}
	cfg, err := parseGrafana(t, "        source: gr\n        tags:\n"+strings.Join(manyTags, "\n")+
		"\n        limit: 200\n        max_window: 720h\n")
	if err != nil {
		t.Fatalf("parse at bounds: %v", err)
	}
	ref := cfg.Services[0].Sources.Binding("grafana").(GrafanaRef)
	if len(ref.Tags) != grafanaMaxTags || ref.Limit != grafanaMaxLimit || ref.MaxWindow != grafanaMaxWindow {
		t.Fatalf("binding at bounds %+v", ref)
	}
	cfg, err = parseGrafana(t, "        source: gr\n        tags: [deploy]\n        limit: 1\n        max_window: 1m\n")
	if err != nil {
		t.Fatalf("parse at minimums: %v", err)
	}
	ref = cfg.Services[0].Sources.Binding("grafana").(GrafanaRef)
	if ref.Limit != 1 || ref.MaxWindow != grafanaMinWindow {
		t.Fatalf("binding at minimums %+v", ref)
	}
}
