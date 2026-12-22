package config

import (
	"strings"
	"testing"
)

const uptimeKumaConfigHeader = `version: 1
sources:
  kuma:
    kind: uptime_kuma
    base_url: http://127.0.0.1:9
services:
  - id: app
    sources:
      uptime_kuma:
`

func parseUptimeKuma(t *testing.T, body string) (*Config, error) {
	t.Helper()
	return Parse([]byte(uptimeKumaConfigHeader + body))
}

func TestUptimeKumaBindingParses(t *testing.T) {
	cfg, err := parseUptimeKuma(t, `        source: kuma
        slug: public-status
        monitors:
          - api
          - "2"
`)
	if err != nil {
		t.Fatal(err)
	}
	ref, ok := cfg.Services[0].Sources.Binding("uptime_kuma").(UptimeKumaRef)
	if !ok {
		t.Fatalf("binding type %T", cfg.Services[0].Sources.Binding("uptime_kuma"))
	}
	if ref.Source != "kuma" || ref.Slug != "public-status" || len(ref.Monitors) != 2 || ref.Monitors[0] != "api" || ref.Monitors[1] != "2" {
		t.Fatalf("ref %+v", ref)
	}
}

func TestUptimeKumaBindingRejectsBadValues(t *testing.T) {
	tests := map[string]struct {
		body string
		want string
	}{
		"no slug":       {"        source: kuma\n        monitors: [api]\n", "slug"},
		"bad slug":      {"        source: kuma\n        slug: a/b\n        monitors: [api]\n", "slug"},
		"upper slug":    {"        source: kuma\n        slug: Public\n        monitors: [api]\n", "slug"},
		"no monitors":   {"        source: kuma\n        slug: page\n", "monitors"},
		"empty monitor": {"        source: kuma\n        slug: page\n        monitors: ['   ']\n", "monitors"},
		"control":       {"        source: kuma\n        slug: page\n        monitors: [\"api\\tpart\"]\n", "control"},
		"duplicate":     {"        source: kuma\n        slug: page\n        monitors: [api, api]\n", "repeat"},
		"wrong source":  {"        source: other\n        slug: page\n        monitors: [api]\n", "source"},
		"unknown key":   {"        source: kuma\n        slug: page\n        monitors: [api]\n        extra: value\n", "unknown key"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := parseUptimeKuma(t, test.body)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error %v, want %q", err, test.want)
			}
		})
	}
}

func TestUptimeKumaBindingBoundsMonitors(t *testing.T) {
	lines := make([]string, uptimeKumaMaxMonitors)
	for i := range lines {
		lines[i] = "          - m" + strings.Repeat("x", 1+i%30) + string(rune('a'+i/30))
	}
	body := "        source: kuma\n        slug: page\n        monitors:\n" + strings.Join(lines, "\n") + "\n"
	cfg, err := parseUptimeKuma(t, body)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(cfg.Services[0].Sources.Binding("uptime_kuma").(UptimeKumaRef).Monitors); got != uptimeKumaMaxMonitors {
		t.Fatalf("got %d", got)
	}
	lines = append(lines, "          - overflow")
	body = "        source: kuma\n        slug: page\n        monitors:\n" + strings.Join(lines, "\n") + "\n"
	if _, err := parseUptimeKuma(t, body); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("error %v", err)
	}
	long := strings.Repeat("x", uptimeKumaMaxMonitorRunes+1)
	body = "        source: kuma\n        slug: page\n        monitors: [" + long + "]\n"
	if _, err := parseUptimeKuma(t, body); err == nil || !strings.Contains(err.Error(), "256") {
		t.Fatalf("error %v", err)
	}
}
