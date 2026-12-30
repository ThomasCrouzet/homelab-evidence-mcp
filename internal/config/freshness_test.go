package config

import (
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// freshnessSourceYAML builds a minimal configuration with one gatus source.
// The extra string adds source-level fields under the source entry.
func freshnessSourceYAML(limitsExtra, sourceExtra string) []byte {
	var b strings.Builder
	b.WriteString("version: 1\n")
	if limitsExtra != "" {
		b.WriteString("limits:\n")
		b.WriteString(limitsExtra)
	}
	b.WriteString("sources:\n")
	b.WriteString("  gatus:\n")
	b.WriteString("    kind: gatus\n")
	b.WriteString("    base_url: https://gatus.example.internal\n")
	if sourceExtra != "" {
		b.WriteString(sourceExtra)
	}
	return []byte(b.String())
}

func TestParse_FreshnessProfileDefault(t *testing.T) {
	cfg, err := Parse(freshnessSourceYAML("", ""))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Limits.FreshnessProfile != evidence.ProfileNormal {
		t.Fatalf("default profile=%q, want %q", cfg.Limits.FreshnessProfile, evidence.ProfileNormal)
	}
	normal, _ := evidence.ProfileThresholds(evidence.ProfileNormal)
	if cfg.Limits.FreshnessThresholds != normal {
		t.Fatalf("default thresholds=%+v, want %+v", cfg.Limits.FreshnessThresholds, normal)
	}
	// A source without an override inherits the global profile.
	src := cfg.Sources["gatus"]
	if src.FreshnessProfile != evidence.ProfileNormal {
		t.Fatalf("source profile=%q, want %q", src.FreshnessProfile, evidence.ProfileNormal)
	}
	if src.FreshnessThresholds != normal {
		t.Fatalf("source thresholds=%+v, want %+v", src.FreshnessThresholds, normal)
	}
}

func TestParse_FreshnessProfileGlobal(t *testing.T) {
	cfg, err := Parse(freshnessSourceYAML("  freshness_profile: fast\n", ""))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Limits.FreshnessProfile != evidence.ProfileFast {
		t.Fatalf("global profile=%q, want %q", cfg.Limits.FreshnessProfile, evidence.ProfileFast)
	}
	fast, _ := evidence.ProfileThresholds(evidence.ProfileFast)
	if cfg.Limits.FreshnessThresholds != fast {
		t.Fatalf("global thresholds=%+v, want %+v", cfg.Limits.FreshnessThresholds, fast)
	}
	// The source inherits the global fast profile.
	src := cfg.Sources["gatus"]
	if src.FreshnessProfile != evidence.ProfileFast {
		t.Fatalf("source profile=%q, want %q", src.FreshnessProfile, evidence.ProfileFast)
	}
	if src.FreshnessThresholds != fast {
		t.Fatalf("source thresholds=%+v, want %+v", src.FreshnessThresholds, fast)
	}
}

func TestParse_FreshnessProfileSourceOverride(t *testing.T) {
	cfg, err := Parse(freshnessSourceYAML(
		"  freshness_profile: fast\n",
		"    freshness_profile: slow\n",
	))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Limits.FreshnessProfile != evidence.ProfileFast {
		t.Fatalf("global profile=%q, want fast", cfg.Limits.FreshnessProfile)
	}
	src := cfg.Sources["gatus"]
	if src.FreshnessProfile != evidence.ProfileSlow {
		t.Fatalf("source profile=%q, want slow", src.FreshnessProfile)
	}
	slow, _ := evidence.ProfileThresholds(evidence.ProfileSlow)
	if src.FreshnessThresholds != slow {
		t.Fatalf("source thresholds=%+v, want %+v", src.FreshnessThresholds, slow)
	}
}

func TestParse_FreshnessProfileRejectsUnknown(t *testing.T) {
	for _, tc := range []struct {
		name        string
		limitsExtra string
		sourceExtra string
		wantPath    string
	}{
		{"global unknown", "  freshness_profile: turbo\n", "", "limits.freshness_profile"},
		{"source unknown", "", "    freshness_profile: turbo\n", "sources.gatus.freshness_profile"},
		{"global blank", "  freshness_profile: '  '\n", "", "limits.freshness_profile"},
		{"source blank", "", "    freshness_profile: '  '\n", "sources.gatus.freshness_profile"},
		{"global case", "  freshness_profile: FAST\n", "", "limits.freshness_profile"},
		{"global empty", "  freshness_profile: \"\"\n", "", "limits.freshness_profile"},
		{"source empty", "", "    freshness_profile: \"\"\n", "sources.gatus.freshness_profile"},
		{"global null", "  freshness_profile:\n", "", "limits.freshness_profile"},
		{"source null", "", "    freshness_profile:\n", "sources.gatus.freshness_profile"},
		{"global explicit null", "  freshness_profile: null\n", "", "limits.freshness_profile"},
		{"source explicit null", "", "    freshness_profile: null\n", "sources.gatus.freshness_profile"},
		{"global padded", "  freshness_profile: ' fast'\n", "", "limits.freshness_profile"},
		{"source padded", "", "    freshness_profile: ' fast'\n", "sources.gatus.freshness_profile"},
		{"global non-string", "  freshness_profile: 123\n", "", "limits.freshness_profile"},
		{"source non-string", "", "    freshness_profile: 123\n", "sources.gatus.freshness_profile"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(freshnessSourceYAML(tc.limitsExtra, tc.sourceExtra))
			if err == nil {
				t.Fatal("expected a validation error")
			}
			if !strings.Contains(err.Error(), tc.wantPath) {
				t.Fatalf("error=%v, want path %q", err, tc.wantPath)
			}
		})
	}
}

func TestParse_SourceCacheTTLDefault(t *testing.T) {
	cfg, err := Parse(freshnessSourceYAML("", ""))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// Without an override, the source inherits the global source_cache_ttl.
	if cfg.Sources["gatus"].CacheTTL != cfg.Limits.SourceCacheTTL {
		t.Fatalf("source CacheTTL=%v, want global %v",
			cfg.Sources["gatus"].CacheTTL, cfg.Limits.SourceCacheTTL)
	}
	if cfg.Sources["gatus"].CacheTTLSet {
		t.Fatal("CacheTTLSet=true, want false for an absent cache_ttl")
	}
	if cfg.Limits.SourceCacheTTL != 15*time.Second {
		t.Fatalf("default source_cache_ttl=%v, want 15s", cfg.Limits.SourceCacheTTL)
	}
}

func TestParse_SourceCacheTTLOverride(t *testing.T) {
	cfg, err := Parse(freshnessSourceYAML("", "    cache_ttl: 30s\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Sources["gatus"].CacheTTL != 30*time.Second {
		t.Fatalf("source CacheTTL=%v, want 30s", cfg.Sources["gatus"].CacheTTL)
	}
	if !cfg.Sources["gatus"].CacheTTLSet {
		t.Fatal("CacheTTLSet=false, want true for an explicit cache_ttl")
	}
	// The global value is unchanged.
	if cfg.Limits.SourceCacheTTL != 15*time.Second {
		t.Fatalf("global source_cache_ttl=%v, want 15s", cfg.Limits.SourceCacheTTL)
	}
}

func TestParse_SourceCacheTTLZeroDisables(t *testing.T) {
	cfg, err := Parse(freshnessSourceYAML("", "    cache_ttl: 0s\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Sources["gatus"].CacheTTL != 0 {
		t.Fatalf("source CacheTTL=%v, want 0 (disabled)", cfg.Sources["gatus"].CacheTTL)
	}
	if !cfg.Sources["gatus"].CacheTTLSet {
		t.Fatal("CacheTTLSet=false, want true for an explicit cache_ttl: 0s")
	}
}

func TestParse_SourceCacheTTLRejectsInvalid(t *testing.T) {
	for _, tc := range []struct {
		name        string
		sourceExtra string
		wantPath    string
	}{
		{"negative", "    cache_ttl: -5s\n", "sources.gatus.cache_ttl"},
		{"excessive", "    cache_ttl: 10m\n", "sources.gatus.cache_ttl"},
		{"invalid duration", "    cache_ttl: soon\n", "sources.gatus.cache_ttl"},
		{"blank", "    cache_ttl: '  '\n", "sources.gatus.cache_ttl"},
		{"empty", "    cache_ttl: \"\"\n", "sources.gatus.cache_ttl"},
		{"null", "    cache_ttl:\n", "sources.gatus.cache_ttl"},
		{"explicit null", "    cache_ttl: null\n", "sources.gatus.cache_ttl"},
		{"padded", "    cache_ttl: ' 30s'\n", "sources.gatus.cache_ttl"},
		{"non-string", "    cache_ttl: 123\n", "sources.gatus.cache_ttl"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(freshnessSourceYAML("", tc.sourceExtra))
			if err == nil {
				t.Fatal("expected a validation error")
			}
			if !strings.Contains(err.Error(), tc.wantPath) {
				t.Fatalf("error=%v, want path %q", err, tc.wantPath)
			}
		})
	}
}

func TestParse_SourceCacheTTLBoundedByGlobalMax(t *testing.T) {
	// The per-source override cannot exceed the global hard maximum of 5m,
	// even when the global value is lower.
	cfg, err := Parse(freshnessSourceYAML("  source_cache_ttl: 15s\n", "    cache_ttl: 5m\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Sources["gatus"].CacheTTL != 5*time.Minute {
		t.Fatalf("source CacheTTL=%v, want 5m", cfg.Sources["gatus"].CacheTTL)
	}
	// 5m plus one second exceeds the global hard maximum.
	_, err = Parse(freshnessSourceYAML("", "    cache_ttl: 5m1s\n"))
	if err == nil {
		t.Fatal("expected a validation error for 5m1s")
	}
	if !strings.Contains(err.Error(), "sources.gatus.cache_ttl") {
		t.Fatalf("error=%v, want sources.gatus.cache_ttl", err)
	}
}
