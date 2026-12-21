package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"gopkg.in/yaml.v3"
)

// sourceLimitConfig builds a one-source configuration with optional limits and
// per-source lines.
func sourceLimitConfig(limits, source string) []byte {
	limitsBlock := ""
	if limits != "" {
		limitsBlock = fmt.Sprintf("limits:\n%s\n", limits)
	}
	return []byte(fmt.Sprintf(`version: 1
%ssources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
%s
services:
  - id: app
    sources:
      gatus: { source: gatus, endpoint_key: app }
`, limitsBlock, source))
}

// TestParse_PerSourceConcurrencyEffectiveLimit proves the new default, the
// per-source override, and the inheritance from the global limit.
func TestParse_PerSourceConcurrencyEffectiveLimit(t *testing.T) {
	cases := []struct {
		name       string
		limits     string
		source     string
		wantRate   int
		wantFlight int
		field      string
	}{
		{name: "defaults", wantRate: 100, wantFlight: 4},
		{name: "global default changed", limits: "  max_concurrent_source_requests: 2", wantRate: 100, wantFlight: 2},
		{name: "source rate override", source: "    max_requests_per_minute: 7", wantRate: 7, wantFlight: 4},
		{name: "source flight override", limits: "  max_concurrent_source_requests: 2", source: "    max_concurrent_requests: 3", wantRate: 100, wantFlight: 3},
		{
			name:   "source rate above range",
			source: "    max_requests_per_minute: 1001",
			field:  "sources.gatus.max_requests_per_minute",
		},
		{
			name:   "source flight above range",
			source: "    max_concurrent_requests: 65",
			field:  "sources.gatus.max_concurrent_requests",
		},
		{
			name:   "global flight above range",
			limits: "  max_concurrent_source_requests: 65",
			field:  "limits.max_concurrent_source_requests",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse(sourceLimitConfig(tc.limits, tc.source))
			if tc.field != "" {
				if err == nil {
					t.Fatalf("Parse accepted limits=%q source=%q", tc.limits, tc.source)
				}
				if !strings.Contains(err.Error(), tc.field) {
					t.Fatalf("error %q does not name %s", err, tc.field)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			src := cfg.Sources["gatus"]
			if src.MaxRequestsPerMinute != tc.wantRate {
				t.Fatalf("effective rate=%d, want %d", src.MaxRequestsPerMinute, tc.wantRate)
			}
			if src.MaxConcurrentRequests != tc.wantFlight {
				t.Fatalf("effective in flight=%d, want %d", src.MaxConcurrentRequests, tc.wantFlight)
			}
		})
	}
}

// TestConfigSchema_SourceLimitFields detects drift between the schema and the
// parser for the per-source limits and the retry block.
func TestConfigSchema_SourceLimitFields(t *testing.T) {
	schemaRaw, err := os.ReadFile("../../config.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(schemaRaw, &schema); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatalf("schema does not resolve: %v", err)
	}
	validate := func(limits, source string) error {
		raw := sourceLimitConfig(limits, source)
		var doc any
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		asJSON, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		var value any
		if err := json.Unmarshal(asJSON, &value); err != nil {
			t.Fatal(err)
		}
		return resolved.Validate(value)
	}
	accepted := []struct{ limits, source string }{
		{limits: "  max_concurrent_source_requests: 4"},
		{source: "    max_requests_per_minute: 7"},
		{source: "    max_concurrent_requests: 3"},
	}
	for _, tc := range accepted {
		if err := validate(tc.limits, tc.source); err != nil {
			t.Fatalf("schema rejected limits=%q source=%q: %v", tc.limits, tc.source, err)
		}
	}
	rejected := []struct{ limits, source string }{
		{limits: "  max_concurrent_source_requests: 65"},
		{source: "    max_requests_per_minute: 1001"},
		{source: "    max_concurrent_requests: 65"},
	}
	for _, tc := range rejected {
		if err := validate(tc.limits, tc.source); err == nil {
			t.Fatalf("schema accepted limits=%q source=%q", tc.limits, tc.source)
		}
	}
}
