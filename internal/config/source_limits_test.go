package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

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
		{name: "defaults", wantRate: 100, wantFlight: 8},
		{name: "global default changed", limits: "  max_concurrent_source_requests: 2", wantRate: 100, wantFlight: 2},
		{name: "source rate override", source: "    max_requests_per_minute: 7", wantRate: 7, wantFlight: 8},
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
			if src.Retry.Enabled() {
				t.Fatalf("retries are enabled without a retry block: %+v", src.Retry)
			}
		})
	}
}

// TestParse_RetryPolicy proves the retry bounds, the defaults, and the off
// default.
func TestParse_RetryPolicy(t *testing.T) {
	source := `    retry:
      max_attempts: 3
      base_delay: 50ms
      max_delay: 400ms
      total_timeout: 1500ms`
	cfg, err := Parse(sourceLimitConfig("", source))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	policy := cfg.Sources["gatus"].Retry
	if !policy.Enabled() || policy.MaxAttempts != 3 {
		t.Fatalf("policy=%+v, want three attempts", policy)
	}
	if policy.BaseDelay != 50*time.Millisecond || policy.MaxDelay != 400*time.Millisecond {
		t.Fatalf("policy=%+v, want the configured delays", policy)
	}
	if policy.TotalTimeout != 1500*time.Millisecond {
		t.Fatalf("policy=%+v, want the configured total time", policy)
	}

	defaults, err := Parse(sourceLimitConfig("", "    retry:\n      max_attempts: 2"))
	if err != nil {
		t.Fatalf("Parse defaults: %v", err)
	}
	got := defaults.Sources["gatus"].Retry
	if got.BaseDelay != defaultRetryBaseDelay || got.MaxDelay != defaultRetryMaxDelay || got.TotalTimeout != defaultRetryTotalTimeout {
		t.Fatalf("defaults=%+v, want the documented retry defaults", got)
	}
}

// TestParse_RetryPolicyRejectsUnboundedValues proves the policy stays bounded.
func TestParse_RetryPolicyRejectsUnboundedValues(t *testing.T) {
	cases := []struct {
		name  string
		block string
		field string
	}{
		{name: "one attempt", block: "    retry:\n      max_attempts: 1", field: "sources.gatus.retry.max_attempts"},
		{name: "too many attempts", block: "    retry:\n      max_attempts: 9", field: "max_attempts"},
		{name: "slow base", block: "    retry:\n      max_attempts: 2\n      base_delay: 30s", field: "base_delay"},
		{name: "slow total", block: "    retry:\n      max_attempts: 2\n      total_timeout: 5m", field: "total_timeout"},
		{name: "delay below base", block: "    retry:\n      max_attempts: 2\n      base_delay: 1s\n      max_delay: 100ms", field: "max_delay"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(sourceLimitConfig("", tc.block))
			if err == nil {
				t.Fatalf("Parse accepted %q", tc.block)
			}
			if !strings.Contains(err.Error(), tc.field) {
				t.Fatalf("error %q does not name %s", err, tc.field)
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
		{limits: "  max_concurrent_sources: 16"},
		{source: "    max_requests_per_minute: 7"},
		{source: "    max_concurrent_requests: 3"},
		{source: "    retry:\n      max_attempts: 3\n      base_delay: 50ms\n      max_delay: 400ms\n      total_timeout: 1500ms"},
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
		{source: "    retry:\n      max_attempts: 1"},
		{source: "    retry:\n      max_attempts: 6"},
		{limits: "  max_concurrent_sources: 65"},
	}
	for _, tc := range rejected {
		if err := validate(tc.limits, tc.source); err == nil {
			t.Fatalf("schema accepted limits=%q source=%q", tc.limits, tc.source)
		}
	}
}

// TestParse_MaxConcurrentSources proves the default, the accepted range, and
// the rejection of out-of-range values for limits.max_concurrent_sources.
func TestParse_MaxConcurrentSources(t *testing.T) {
	cases := []struct {
		name   string
		limits string
		want   int
		field  string
	}{
		{name: "default", want: DefaultMaxConcurrentSources},
		{name: "explicit zero uses default", limits: "  max_concurrent_sources: 0", want: DefaultMaxConcurrentSources},
		{name: "minimum", limits: "  max_concurrent_sources: 1", want: 1},
		{name: "maximum", limits: "  max_concurrent_sources: 64", want: 64},
		{name: "custom", limits: "  max_concurrent_sources: 16", want: 16},
		{name: "negative", limits: "  max_concurrent_sources: -1", field: "limits.max_concurrent_sources"},
		{name: "above maximum", limits: "  max_concurrent_sources: 65", field: "limits.max_concurrent_sources"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Parse(sourceLimitConfig(tc.limits, ""))
			if tc.field != "" {
				if err == nil {
					t.Fatalf("Parse accepted limits=%q", tc.limits)
				}
				if !strings.Contains(err.Error(), tc.field) {
					t.Fatalf("error %q does not name %s", err, tc.field)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if cfg.Limits.MaxConcurrentSources != tc.want {
				t.Fatalf("MaxConcurrentSources=%d, want %d", cfg.Limits.MaxConcurrentSources, tc.want)
			}
		})
	}
}
