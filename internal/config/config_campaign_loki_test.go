package config

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func lokiSelectorConfig(selector string) []byte {
	return []byte(fmt.Sprintf(`version: 1
sources:
  loki:
    kind: loki
    base_url: https://loki.example.internal
services:
  - id: svc
    sources:
      loki: { source: loki, selector: '%s' }
`, selector))
}

func lokiRetentionConfig(retention string) []byte {
	return []byte(fmt.Sprintf(`version: 1
sources:
  loki:
    kind: loki
    base_url: https://loki.example.internal
services:
  - id: svc
    sources:
      loki: { source: loki, selector: '{container="app"}', retention: %s }
`, retention))
}

// TestParse_RejectsDuplicateLokiEqualityLabels detects configuration
// validation that accepts two equality matchers for the same label.
func TestParse_RejectsDuplicateLokiEqualityLabels(t *testing.T) {
	rejected := []string{
		`{container="frontend",container="backend"}`,
		`{container="frontend",container="frontend"}`,
		`{app="one",container="two",app="three"}`,
	}
	for _, selector := range rejected {
		t.Run(selector, func(t *testing.T) {
			_, err := Parse(lokiSelectorConfig(selector))
			if err == nil {
				t.Fatalf("Parse accepted %s", selector)
			}
			if !strings.Contains(err.Error(), "services[0].sources.loki.selector") {
				t.Fatalf("error %q does not name the selector field", err)
			}
			for _, leaked := range []string{"frontend", "backend", "container", "app", "one", "two", "three"} {
				if strings.Contains(err.Error(), leaked) {
					t.Fatalf("error %q exposes selector content %q", err, leaked)
				}
			}
		})
	}
	accepted := []string{
		`{app="x",host="y"} |= "error"`,
		`{container="api"}`,
	}
	for _, selector := range accepted {
		t.Run(selector, func(t *testing.T) {
			if _, err := Parse(lokiSelectorConfig(selector)); err != nil {
				t.Fatalf("Parse rejected %s: %v", selector, err)
			}
		})
	}
}

// TestParse_LokiRetention validates the optional retention field of a Loki
// binding. A blank value keeps the zero retention, and a bounded duration is
// accepted.
func TestParse_LokiRetention(t *testing.T) {
	// No retention key keeps the zero value.
	cfg, err := Parse(lokiSelectorConfig(`{container="app"}`))
	if err != nil {
		t.Fatal(err)
	}
	ref, ok := cfg.Services[0].Sources.Binding("loki").(LokiRef)
	if !ok {
		t.Fatalf("binding type %T, want LokiRef", cfg.Services[0].Sources.Binding("loki"))
	}
	if ref.Retention != 0 {
		t.Fatalf("retention %s, want zero without the key", ref.Retention)
	}

	// A valid retention parses.
	cfg, err = Parse(lokiRetentionConfig("24h"))
	if err != nil {
		t.Fatal(err)
	}
	ref, ok = cfg.Services[0].Sources.Binding("loki").(LokiRef)
	if !ok {
		t.Fatalf("binding type %T, want LokiRef", cfg.Services[0].Sources.Binding("loki"))
	}
	if ref.Retention != 24*time.Hour {
		t.Fatalf("retention %s, want 24h", ref.Retention)
	}

	// Invalid and out-of-range values are rejected.
	for _, raw := range []string{"soon", "30m", "9000h"} {
		t.Run(raw, func(t *testing.T) {
			_, err := Parse(lokiRetentionConfig(raw))
			if err == nil {
				t.Fatalf("Parse accepted retention %s", raw)
			}
			if !strings.Contains(err.Error(), "retention") {
				t.Fatalf("error %q does not name the retention field", err)
			}
		})
	}
}
