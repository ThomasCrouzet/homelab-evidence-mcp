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

// TestLokiRetentionSchemaRuntimeParity gives the same retention cases to the
// runtime parser and to config.schema.json. A pattern cannot bound the sum of
// the duration components, so the schema still accepts a positive duration
// outside 1h through 8760h, and it rejects a value with surrounding spaces
// that the runtime trims. The description states the range, and the runtime
// refuses an out-of-range value at startup with an error that names the
// field. These differences are documented gaps, not failures.
func TestLokiRetentionSchemaRuntimeParity(t *testing.T) {
	resolved := resolveAuthSchema(t)
	cases := []struct {
		name          string
		config        []byte
		wantRuntimeOK bool
		wantSchemaOK  bool
	}{
		{name: "absent", config: lokiSelectorConfig(`{container="app"}`), wantRuntimeOK: true, wantSchemaOK: true},
		{name: "minimum", config: lokiRetentionConfig(`"1h"`), wantRuntimeOK: true, wantSchemaOK: true},
		{name: "maximum", config: lokiRetentionConfig(`"8760h"`), wantRuntimeOK: true, wantSchemaOK: true},
		{name: "ordinary", config: lokiRetentionConfig(`"24h"`), wantRuntimeOK: true, wantSchemaOK: true},
		{name: "minutes", config: lokiRetentionConfig(`"90m"`), wantRuntimeOK: true, wantSchemaOK: true},
		{name: "compound", config: lokiRetentionConfig(`"1h30m"`), wantRuntimeOK: true, wantSchemaOK: true},
		{name: "fraction", config: lokiRetentionConfig(`"1.5h"`), wantRuntimeOK: true, wantSchemaOK: true},
		{name: "leading plus", config: lokiRetentionConfig(`"+1h"`), wantRuntimeOK: true, wantSchemaOK: true},
		{name: "bare zero", config: lokiRetentionConfig(`"0"`), wantRuntimeOK: false, wantSchemaOK: false},
		{name: "negative", config: lokiRetentionConfig(`"-1h"`), wantRuntimeOK: false, wantSchemaOK: false},
		{name: "negative zero", config: lokiRetentionConfig(`"-0"`), wantRuntimeOK: false, wantSchemaOK: false},
		{name: "plus zero", config: lokiRetentionConfig(`"+0"`), wantRuntimeOK: false, wantSchemaOK: false},
		{name: "not a duration", config: lokiRetentionConfig(`"soon"`), wantRuntimeOK: false, wantSchemaOK: false},
		{
			// Documented gap: a pattern cannot bound the sum of the
			// components, so the schema accepts a positive duration below 1h.
			name: "below the minimum", config: lokiRetentionConfig(`".5h"`), wantRuntimeOK: false, wantSchemaOK: true,
		},
		{
			// Documented gap: the same bound, stated in minutes.
			name: "below the minimum in minutes", config: lokiRetentionConfig(`"30m"`), wantRuntimeOK: false, wantSchemaOK: true,
		},
		{
			// Documented gap: a zero component with a unit sums to zero.
			name: "zero hours", config: lokiRetentionConfig(`"0h"`), wantRuntimeOK: false, wantSchemaOK: true,
		},
		{
			// Documented gap: the schema accepts a duration above 8760h.
			name: "above the maximum", config: lokiRetentionConfig(`"9000h"`), wantRuntimeOK: false, wantSchemaOK: true,
		},
		{
			// Documented gap: the runtime trims surrounding spaces, and the
			// schema pattern rejects them.
			name: "surrounding spaces", config: lokiRetentionConfig(`" 24h"`), wantRuntimeOK: true, wantSchemaOK: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse(tc.config); (err == nil) != tc.wantRuntimeOK {
				t.Errorf("runtime error=%v, want accepted=%v", err, tc.wantRuntimeOK)
			}
			if err := validateSchema(resolved, tc.config); (err == nil) != tc.wantSchemaOK {
				t.Errorf("schema error=%v, want accepted=%v", err, tc.wantSchemaOK)
			}
		})
	}
}
