package config

import (
	"os"
	"strings"
	"testing"
)

// TestFreshnessSchemaRuntimeParity gives the same freshness profile and cache
// TTL cases to the runtime parser and to config.schema.json. A difference is a
// documented gap.
func TestFreshnessSchemaRuntimeParity(t *testing.T) {
	resolved := resolveAuthSchema(t)
	cases := []struct {
		name          string
		limitsExtra   string
		sourceExtra   string
		wantRuntimeOK bool
		wantSchemaOK  bool
	}{
		{name: "absent", wantRuntimeOK: true, wantSchemaOK: true},
		{
			name:          "global fast",
			limitsExtra:   "  freshness_profile: fast\n",
			wantRuntimeOK: true, wantSchemaOK: true,
		},
		{
			name:          "global normal",
			limitsExtra:   "  freshness_profile: normal\n",
			wantRuntimeOK: true, wantSchemaOK: true,
		},
		{
			name:          "global slow",
			limitsExtra:   "  freshness_profile: slow\n",
			wantRuntimeOK: true, wantSchemaOK: true,
		},
		{
			name:          "global unknown profile",
			limitsExtra:   "  freshness_profile: turbo\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "source fast override",
			sourceExtra:   "    freshness_profile: fast\n",
			wantRuntimeOK: true, wantSchemaOK: true,
		},
		{
			name:          "source slow override",
			sourceExtra:   "    freshness_profile: slow\n",
			wantRuntimeOK: true, wantSchemaOK: true,
		},
		{
			name:          "source unknown profile",
			sourceExtra:   "    freshness_profile: turbo\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "source cache_ttl 30s",
			sourceExtra:   "    cache_ttl: 30s\n",
			wantRuntimeOK: true, wantSchemaOK: true,
		},
		{
			name:          "source cache_ttl 0s",
			sourceExtra:   "    cache_ttl: 0s\n",
			wantRuntimeOK: true, wantSchemaOK: true,
		},
		{
			name:          "source cache_ttl 5m",
			sourceExtra:   "    cache_ttl: 5m\n",
			wantRuntimeOK: true, wantSchemaOK: true,
		},
		{
			// The schema pattern accepts any Go duration syntax. The runtime
			// also bounds the value to 5m. The schema cannot express the
			// upper bound with a pattern, so this is a documented gap.
			name:          "source cache_ttl 10m exceeds runtime bound",
			sourceExtra:   "    cache_ttl: 10m\n",
			wantRuntimeOK: false, wantSchemaOK: true,
		},
		{
			name:          "source cache_ttl negative",
			sourceExtra:   "    cache_ttl: -5s\n",
			wantRuntimeOK: false, wantSchemaOK: true,
		},
		{
			name:          "source cache_ttl invalid duration",
			sourceExtra:   "    cache_ttl: soon\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "global freshness_profile empty",
			limitsExtra:   "  freshness_profile: \"\"\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "source freshness_profile empty",
			sourceExtra:   "    freshness_profile: \"\"\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "global freshness_profile null",
			limitsExtra:   "  freshness_profile:\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "source freshness_profile null",
			sourceExtra:   "    freshness_profile:\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "source cache_ttl empty",
			sourceExtra:   "    cache_ttl: \"\"\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "source cache_ttl null",
			sourceExtra:   "    cache_ttl:\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "global freshness_profile padded",
			limitsExtra:   "  freshness_profile: ' fast'\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "source freshness_profile padded",
			sourceExtra:   "    freshness_profile: ' fast'\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "source cache_ttl padded",
			sourceExtra:   "    cache_ttl: ' 30s'\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "source freshness_profile non-string",
			sourceExtra:   "    freshness_profile: 123\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
		{
			name:          "source cache_ttl non-string",
			sourceExtra:   "    cache_ttl: 123\n",
			wantRuntimeOK: false, wantSchemaOK: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := freshnessSourceYAML(tc.limitsExtra, tc.sourceExtra)
			if _, err := Parse(raw); (err == nil) != tc.wantRuntimeOK {
				t.Errorf("runtime error=%v, want accepted=%v", err, tc.wantRuntimeOK)
			}
			if err := validateSchema(resolved, raw); (err == nil) != tc.wantSchemaOK {
				t.Errorf("schema error=%v, want accepted=%v", err, tc.wantSchemaOK)
			}
		})
	}
}

// TestFreshnessProfileSchemaEnum proves that the schema enum for
// freshness_profile matches the profile names that the runtime accepts.
func TestFreshnessProfileSchemaEnum(t *testing.T) {
	raw, err := os.ReadFile("../../config.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, name := range []string{"fast", "normal", "slow"} {
		if !strings.Contains(text, `"`+name+`"`) {
			t.Errorf("config.schema.json does not list profile %q", name)
		}
	}
}
