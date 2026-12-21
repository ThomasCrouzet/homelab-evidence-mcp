package config

import (
	"strings"
	"testing"
)

// scopeConfigBase gives a minimal configuration with one service.
func scopeConfigBase(extra string) string {
	return `version: 1
sources:
  gatus-main:
    kind: gatus
    base_url: https://gatus.example.invalid
services:
  - id: svc-a
    sources:
      gatus:
        source: gatus-main
        endpoint_key: a
  - id: svc-b
    sources:
      gatus:
        source: gatus-main
        endpoint_key: b
` + extra
}

// TestScopeConfigurationErrors detects each documented validation error and its
// path.
func TestScopeConfigurationErrors(t *testing.T) {
	cases := []struct {
		name  string
		extra string
		want  []string
	}{
		{
			name: "unknown member",
			extra: `hosts:
  - id: host-main
    members: [svc-a, svc-absent]
`,
			want: []string{"hosts[0].members[1]", "unknown member"},
		},
		{
			name: "duplicate member",
			extra: `hosts:
  - id: host-main
    members: [svc-a, svc-a]
`,
			want: []string{"hosts[0].members[1]", "duplicate member"},
		},
		{
			name: "duplicate host id",
			extra: `hosts:
  - id: host-main
    members: [svc-a]
  - id: host-main
    members: [svc-b]
`,
			want: []string{"hosts[1].id", "duplicate host id"},
		},
		{
			name: "host id reused from a service",
			extra: `hosts:
  - id: svc-a
    members: [svc-b]
`,
			want: []string{"hosts[0].id", "already used by a service"},
		},
		{
			name: "group id reused from a host",
			extra: `hosts:
  - id: host-main
    members: [svc-a]
dependency_groups:
  - id: host-main
    dependency: svc-b
    members: [svc-a]
`,
			want: []string{"dependency_groups[0].id", "already used by a host"},
		},
		{
			name: "invalid host id",
			extra: `hosts:
  - id: Host Main
    members: [svc-a]
`,
			want: []string{"hosts[0].id", "must match"},
		},
		{
			name: "member count over the hard limit",
			extra: `hosts:
  - id: host-main
    members: [` + strings.Repeat("svc-a, ", 64) + `svc-a]
`,
			want: []string{"hosts[0].members", "at most 64"},
		},
		{
			name: "missing dependency",
			extra: `dependency_groups:
  - id: shared-dns
    members: [svc-a]
`,
			want: []string{"dependency_groups[0].dependency", "required"},
		},
		{
			name: "blank dependency",
			extra: `dependency_groups:
  - id: shared-dns
    dependency: "  "
    members: [svc-a]
`,
			want: []string{"dependency_groups[0].dependency", "required"},
		},
		{
			name: "unknown host key",
			extra: `hosts:
  - id: host-main
    member: [svc-a]
`,
			want: []string{"unknown key in hosts[0]", "permitted keys: id, display_name, members"},
		},
		{
			name: "max scope members over the range",
			extra: `limits:
  max_scope_members: 65
hosts:
  - id: host-main
    members: [svc-a]
`,
			want: []string{"limits.max_scope_members", "at most 64"},
		},
		{
			name: "max scope members below the range",
			extra: `limits:
  max_scope_members: -1
hosts:
  - id: host-main
    members: [svc-a]
`,
			want: []string{"limits.max_scope_members", "positive"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(scopeConfigBase(tc.extra)))
			if err == nil {
				t.Fatalf("the configuration was accepted")
			}
			text := err.Error()
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Fatalf("error=%q does not contain %q", text, want)
				}
			}
		})
	}
}
