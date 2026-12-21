package config

import (
	"strings"
	"testing"
)

// TestParse_DoesNotPrintMisplacedSecret detects a configuration error that
// repeats a secret written in the place of a key or a name. Each error must
// keep the position.
func TestParse_DoesNotPrintMisplacedSecret(t *testing.T) {
	const secret = "hunter2-S3cretValue"
	const source = "version: 1\nsources:\n  g:\n    kind: gatus\n    base_url: http://x.invalid\n"
	const service = source + "services:\n  - id: a\n    sources:\n"
	cases := []struct {
		name string
		text string
		want []string
	}{
		{"top-level key", source + "SECRET: 1\n",
			[]string{"line 6: unknown key at the top level", "permitted keys: version, limits, audit"}},
		{"limits key", source + "limits:\n  SECRET: 1\n",
			[]string{"line 7: unknown key in limits", "max_scope_members"}},
		{"source key", source + "    SECRET: x\n",
			[]string{"line 6: unknown key in sources.g", "kind, base_url"}},
		{"retry key", source + "    retry:\n      SECRET: 1\n",
			[]string{"line 7: unknown key in sources.g.retry", "max_attempts"}},
		{"binding kind", service + "      SECRET: {source: g}\n",
			[]string{"line 9: unknown key in services[0].sources", "gatus, docker"}},
		{"binding key", service + "      gatus:\n        source: g\n        SECRET: 1\n",
			[]string{"line 11: unknown key in services[0].sources.gatus", "source, endpoint_key"}},
		{"host key", source + "hosts:\n  - id: h\n    SECRET: []\n",
			[]string{"line 8: unknown key in hosts[0]", "id, display_name, members"}},
		{"group key", source + "dependency_groups:\n  - id: h\n    SECRET: []\n",
			[]string{"line 8: unknown key in dependency_groups[0]", "dependency"}},
		{"key with a line break", source + "\"zz\\nSECRET not found in type config.x\": 1\n",
			[]string{"line 6: unknown key at the top level"}},
		{"key below an invalid source name", "version: 1\nsources:\n  SECRET:\n    kind: gatus\n    SECRET: 1\n",
			[]string{"line 5: unknown key in sources.[REDACTED]"}},
		{"source name", "version: 1\nsources:\n  SECRET:\n    kind: gatus\n    base_url: http://x.invalid\n",
			[]string{"sources: line 3: invalid source name", "must match"}},
		{"duplicate unknown key", source + "SECRET: 1\nSECRET: 2\n",
			[]string{"line 7: mapping key [REDACTED] at the top level already defined at line 6"}},
		{"duplicate header name", source + "    headers:\n      SECRET: a\n      SECRET: b\n",
			[]string{"line 8: mapping key [REDACTED] in sources.g.headers already defined at line 7"}},
		{"header name", source + "    headers:\n      SECRET: \"a\\nb\"\n",
			[]string{"sources.g.headers.[REDACTED]: line 7: invalid header value"}},
		{"service id", source + "services:\n  - id: SECRET\n", []string{"services[0].id"}},
		{"host id", source + "hosts:\n  - id: SECRET\n", []string{"hosts[0].id"}},
		{"group id", source + "dependency_groups:\n  - id: SECRET\n", []string{"dependency_groups[0].id"}},
		{"member id", source + "hosts:\n  - id: h\n    members: [SECRET]\n", []string{"hosts[0].members[0]"}},
		{"source reference", service + "      gatus: {source: SECRET, endpoint_key: a}\n",
			[]string{"services[0].sources.gatus.source"}},
		{"map key of a second document", source + "---\n? [SECRET]\n: 1\n", []string{"invalid map key"}},
		{"anchor in its own value", source + "---\nx: &SECRET [*SECRET]\n", []string{"anchor [REDACTED] value contains itself"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(strings.ReplaceAll(tc.text, "SECRET", secret)))
			if err == nil {
				t.Fatal("the configuration was accepted")
			}
			text := err.Error()
			if strings.Contains(text, "hunter2") || strings.Contains(text, "S3cret") {
				t.Errorf("the error repeats the secret: %s", text)
			}
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Errorf("error=%q does not contain %q", text, want)
				}
			}
		})
	}
}

// TestParse_KeepsValidNamesInErrors detects a redaction that hides the
// position of an ordinary mistake.
func TestParse_KeepsValidNamesInErrors(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"duplicate source name", "version: 1\nsources:\n  main: {kind: gatus}\n  main: {kind: gatus}\n",
			`line 4: mapping key "main" already defined at line 3`},
		{"duplicate known key", "version: 1\nsources: {}\nsources: {}\n",
			`line 3: mapping key "sources" already defined at line 2`},
		{"header", "version: 1\nsources:\n  main:\n    kind: gatus\n    base_url: http://x.invalid\n    headers: {X-Forwarded-Uri: a}\n",
			"sources.main.headers.X-Forwarded-Uri: reserved header name"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.text))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error=%v, want %q", err, tc.want)
			}
		})
	}
}
