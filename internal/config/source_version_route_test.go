package config

import (
	"fmt"
	"strings"
	"testing"
)

// The version route is an opt-in fixed GET path. The parser refuses a route
// that could change the destination, the method, or the credential scope of
// the request.
func TestParseSourceVersionRoute(t *testing.T) {
	base := `
version: 1
sources:
  app:
    kind: gatus
    base_url: https://gatus.example.internal
%s
services:
  - id: app
    sources:
      gatus: { source: app, endpoint_key: app }
`
	valid := []string{
		"    version_route: /api/v1/status/buildinfo",
		"    version_route: /version",
		"    version_route: /api/health",
		"    version_route: \"/control/status\"",
	}
	for _, line := range valid {
		cfg, err := Parse([]byte(fmt.Sprintf(base, line)))
		if err != nil {
			t.Fatalf("valid route %q: %v", line, err)
		}
		want := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "version_route:"))
		want = strings.Trim(want, `"`)
		if cfg.Sources["app"].VersionRoute != want {
			t.Fatalf("route %q parsed as %q", line, cfg.Sources["app"].VersionRoute)
		}
	}
	// A source without the field keeps an empty route, so the doctor sends no
	// version request. An explicitly empty value is the same absence, like
	// token_file.
	for _, line := range []string{"", "    version_route: \"\""} {
		cfg, err := Parse([]byte(fmt.Sprintf(base, line)))
		if err != nil {
			t.Fatalf("absent route %q: %v", line, err)
		}
		if cfg.Sources["app"].VersionRoute != "" {
			t.Fatalf("absent route %q parsed as %q", line, cfg.Sources["app"].VersionRoute)
		}
	}
	invalid := map[string]string{
		"only spaces":      "    version_route: \"   \"",
		"no leading slash": "    version_route: api/v1/status",
		"absolute URL":     "    version_route: https://other.example.internal/version",
		"double slash":     "    version_route: //other.example.internal/version",
		"query string":     "    version_route: /version?full=true",
		"fragment":         "    version_route: /version#details",
		"whitespace":       "    version_route: /api/v1 status",
		"dot segment":      "    version_route: /api/../version",
		"backslash":        `    version_route: "/api\\version"`,
		"too long":         "    version_route: /" + strings.Repeat("a", 1024),
	}
	for name, line := range invalid {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(fmt.Sprintf(base, line))); err == nil {
				t.Fatalf("route %q was accepted", line)
			}
		})
	}
}

// TestVersionRoute_SchemaRuntimeParity gives the same version_route values to
// the runtime parser and to config.schema.json. A difference lets an editor
// accept a value that --validate refuses, or the reverse. The null case is a
// documented gap: the runtime reads a null value as an absent key, and the
// schema rejects the null type.
func TestVersionRoute_SchemaRuntimeParity(t *testing.T) {
	resolved := resolveAuthSchema(t)
	base := `version: 1
sources:
  app:
    kind: gatus
    base_url: https://gatus.example.internal
%s
services:
  - id: app
    sources:
      gatus: { source: app, endpoint_key: app }
`
	cases := []struct {
		name          string
		line          string
		wantRuntimeOK bool
		wantSchemaOK  bool
	}{
		{name: "absent", line: "", wantRuntimeOK: true, wantSchemaOK: true},
		{name: "empty", line: `    version_route: ""`, wantRuntimeOK: true, wantSchemaOK: true},
		{name: "simple path", line: "    version_route: /version", wantRuntimeOK: true, wantSchemaOK: true},
		{name: "buildinfo path", line: "    version_route: /loki/api/v1/status/buildinfo", wantRuntimeOK: true, wantSchemaOK: true},
		{name: "root path", line: "    version_route: /", wantRuntimeOK: true, wantSchemaOK: true},
		{name: "trailing slash", line: "    version_route: /api/", wantRuntimeOK: true, wantSchemaOK: true},
		{name: "interior empty segment", line: "    version_route: /api//v1", wantRuntimeOK: true, wantSchemaOK: true},
		{name: "three dot segment", line: "    version_route: /a/.../b", wantRuntimeOK: true, wantSchemaOK: true},
		{name: "dot prefix segment", line: "    version_route: /.well-known/status", wantRuntimeOK: true, wantSchemaOK: true},
		{name: "dot suffix segment", line: "    version_route: /v1..0/status", wantRuntimeOK: true, wantSchemaOK: true},
		{name: "maximum length", line: "    version_route: /" + strings.Repeat("a", 1023), wantRuntimeOK: true, wantSchemaOK: true},
		{name: "blank", line: `    version_route: "   "`, wantRuntimeOK: false, wantSchemaOK: false},
		{name: "leading space", line: `    version_route: " /version"`, wantRuntimeOK: false, wantSchemaOK: false},
		{name: "trailing space", line: `    version_route: "/version "`, wantRuntimeOK: false, wantSchemaOK: false},
		{name: "no leading slash", line: "    version_route: api/v1", wantRuntimeOK: false, wantSchemaOK: false},
		{name: "absolute URL", line: "    version_route: https://other.example.internal/version", wantRuntimeOK: false, wantSchemaOK: false},
		{name: "double slash", line: "    version_route: //other.example.internal/version", wantRuntimeOK: false, wantSchemaOK: false},
		{name: "query string", line: "    version_route: /version?full=true", wantRuntimeOK: false, wantSchemaOK: false},
		{name: "fragment", line: "    version_route: /version#details", wantRuntimeOK: false, wantSchemaOK: false},
		{name: "space", line: `    version_route: "/api/v1 status"`, wantRuntimeOK: false, wantSchemaOK: false},
		{name: "tab", line: `    version_route: "/api\tv1"`, wantRuntimeOK: false, wantSchemaOK: false},
		{name: "non-breaking space", line: "    version_route: \"/api\u00A0v1\"", wantRuntimeOK: false, wantSchemaOK: false},
		{name: "wide space", line: "    version_route: \"/api\u2000v1\"", wantRuntimeOK: false, wantSchemaOK: false},
		{name: "backslash", line: `    version_route: "/api\\version"`, wantRuntimeOK: false, wantSchemaOK: false},
		{name: "control character", line: `    version_route: "/api\x01v1"`, wantRuntimeOK: false, wantSchemaOK: false},
		{name: "dot segment middle", line: "    version_route: /api/../version", wantRuntimeOK: false, wantSchemaOK: false},
		{name: "dot segment end", line: "    version_route: /api/..", wantRuntimeOK: false, wantSchemaOK: false},
		{name: "single dot segment", line: "    version_route: /api/./version", wantRuntimeOK: false, wantSchemaOK: false},
		{name: "only dot segments", line: "    version_route: /..", wantRuntimeOK: false, wantSchemaOK: false},
		{name: "too long", line: "    version_route: /" + strings.Repeat("a", 1024), wantRuntimeOK: false, wantSchemaOK: false},
		// Documented gap: the runtime reads the null value as an absent key,
		// and the schema rejects the null type.
		{name: "null", line: "    version_route:", wantRuntimeOK: true, wantSchemaOK: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(fmt.Sprintf(base, tc.line))
			if _, err := Parse(raw); (err == nil) != tc.wantRuntimeOK {
				t.Errorf("runtime error=%v, want accepted=%v", err, tc.wantRuntimeOK)
			}
			if err := validateSchema(resolved, raw); (err == nil) != tc.wantSchemaOK {
				t.Errorf("schema error=%v, want accepted=%v", err, tc.wantSchemaOK)
			}
		})
	}
}
