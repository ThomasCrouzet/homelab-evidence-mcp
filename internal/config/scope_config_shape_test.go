package config

import (
	"strings"
	"testing"
)

// TestScopeConfigurationParses detects the optional host and dependency-group
// records, their default values, and the member limit.
func TestScopeConfigurationParses(t *testing.T) {
	cfg, err := Parse([]byte(scopeConfigBase(`hosts:
  - id: host-main
    display_name: Main host
    members: [svc-a, svc-b]
  - id: host-empty
    members: []
dependency_groups:
  - id: shared-dns
    display_name: Shared DNS
    dependency: svc-a
    members: [svc-a]
  - id: upstream-dns
    dependency: external-resolver
    members: []
`)))
	if err != nil {
		t.Fatalf("a valid scope configuration failed: %v", err)
	}
	if len(cfg.Hosts) != 2 || len(cfg.Groups) != 2 {
		t.Fatalf("hosts=%d groups=%d", len(cfg.Hosts), len(cfg.Groups))
	}
	if cfg.Hosts[0].ID != "host-main" || cfg.Hosts[0].DisplayName != "Main host" {
		t.Fatalf("unexpected host: %+v", cfg.Hosts[0])
	}
	if got := strings.Join(cfg.Hosts[0].Members, ","); got != "svc-a,svc-b" {
		t.Fatalf("host members=%q", got)
	}
	if cfg.Hosts[1].DisplayName != "host-empty" {
		t.Fatalf("the display name does not default to the id: %+v", cfg.Hosts[1])
	}
	if len(cfg.Hosts[1].Members) != 0 {
		t.Fatalf("the empty host has members: %+v", cfg.Hosts[1])
	}
	if cfg.Groups[0].Dependency != "svc-a" || cfg.Groups[1].Dependency != "external-resolver" {
		t.Fatalf("unexpected dependencies: %+v %+v", cfg.Groups[0], cfg.Groups[1])
	}
	if cfg.Limits.MaxScopeMembers != DefaultMaxScopeMembers {
		t.Fatalf("max_scope_members=%d, want the default %d", cfg.Limits.MaxScopeMembers, DefaultMaxScopeMembers)
	}
}

// TestScopeMemberLimitRange detects the documented maximum of the member limit.
func TestScopeMemberLimitRange(t *testing.T) {
	cfg, err := Parse([]byte(scopeConfigBase(`limits:
  max_scope_members: 64
hosts:
  - id: host-main
    members: [svc-a]
`)))
	if err != nil {
		t.Fatalf("the maximum member limit failed: %v", err)
	}
	if cfg.Limits.MaxScopeMembers != 64 {
		t.Fatalf("max_scope_members=%d", cfg.Limits.MaxScopeMembers)
	}
}
