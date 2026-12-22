package config

import (
	"strings"
	"testing"
	"time"
)

const proxmoxConfigHeader = `version: 1
sources:
  pve:
    kind: proxmox
    base_url: https://pve.example.internal:8006/api2/json
services:
  - id: cluster
    sources:
      proxmox:
`

func parseProxmox(t *testing.T, body string) (*Config, error) {
	t.Helper()
	return Parse([]byte(proxmoxConfigHeader + body))
}

func TestProxmoxBindingParses(t *testing.T) {
	cfg, err := parseProxmox(t, `        source: pve
        nodes: [example-a, example-b]
        guests: [101, 102]
        storages: [local]
        max_guests: 50
        max_storages: 4
        task_limit: 20
        task_retention: 48h
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	binding := cfg.Services[0].Sources.Binding("proxmox")
	ref, ok := binding.(ProxmoxRef)
	if !ok {
		t.Fatalf("binding type %T", binding)
	}
	if ref.Source != "pve" {
		t.Fatalf("source %q", ref.Source)
	}
	if strings.Join(ref.Nodes, ",") != "example-a,example-b" {
		t.Fatalf("nodes %v", ref.Nodes)
	}
	if len(ref.Guests) != 2 || ref.Guests[0] != 101 || ref.Guests[1] != 102 {
		t.Fatalf("guests %v", ref.Guests)
	}
	if strings.Join(ref.Storages, ",") != "local" {
		t.Fatalf("storages %v", ref.Storages)
	}
	if ref.MaxGuests != 50 || ref.MaxStorages != 4 || ref.TaskLimit != 20 {
		t.Fatalf("bounds %+v", ref)
	}
	if ref.TaskRetention != 48*time.Hour {
		t.Fatalf("retention %s", ref.TaskRetention)
	}
}

// TestProxmoxBindingDefaults proves that a binding without bounds still has
// bounded reads. The cluster binding is enough: the allowlists are optional.
func TestProxmoxBindingDefaults(t *testing.T) {
	cfg, err := parseProxmox(t, "        source: pve\n")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref, ok := cfg.Services[0].Sources.Binding("proxmox").(ProxmoxRef)
	if !ok {
		t.Fatalf("binding type %T", cfg.Services[0].Sources.Binding("proxmox"))
	}
	if len(ref.Nodes) != 0 || len(ref.Guests) != 0 || len(ref.Storages) != 0 {
		t.Fatalf("allowlists %+v", ref)
	}
	if ref.MaxGuests != proxmoxDefaultMaxGuests {
		t.Fatalf("max guests %d", ref.MaxGuests)
	}
	if ref.MaxStorages != proxmoxDefaultMaxStorages {
		t.Fatalf("max storages %d", ref.MaxStorages)
	}
	if ref.TaskLimit != proxmoxDefaultTaskLimit {
		t.Fatalf("task limit %d", ref.TaskLimit)
	}
	if ref.TaskRetention != proxmoxDefaultTaskRetention {
		t.Fatalf("retention %s", ref.TaskRetention)
	}
}

func TestProxmoxBindingRejectsBadValues(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"unknown source", "        source: other\n", "unknown source other"},
		{"empty source", "        nodes: [example-a]\n", "invalid source reference"},
		{"bad node name", "        source: pve\n        nodes: ['bad name']\n", "must be a node name"},
		{"empty node name", "        source: pve\n        nodes: ['']\n", "must not be empty"},
		{"duplicate node", "        source: pve\n        nodes: [example-a, example-a]\n", "must be unique"},
		{"guest zero", "        source: pve\n        guests: [0]\n", "must be a vmid"},
		{"guest negative", "        source: pve\n        guests: [-4]\n", "must be a vmid"},
		{"duplicate guest", "        source: pve\n        guests: [101, 101]\n", "must be unique"},
		{"empty storage", "        source: pve\n        storages: ['']\n", "must be a storage name"},
		{"bad storage", "        source: pve\n        storages: ['backup/store']\n", "must be a storage name"},
		{"max_guests zero", "        source: pve\n        max_guests: 0\n", "must be between 1 and 1000"},
		{"max_guests high", "        source: pve\n        max_guests: 1001\n", "must be between 1 and 1000"},
		{"max_storages zero", "        source: pve\n        max_storages: 0\n", "must be between 1 and 128"},
		{"task_limit high", "        source: pve\n        task_limit: 201\n", "must be between 1 and 200"},
		{"retention short", "        source: pve\n        task_retention: 1m\n", "must be between 1h0m0s"},
		{"retention long", "        source: pve\n        task_retention: 9000h\n", "must be between 1h0m0s"},
		{"unknown key", "        source: pve\n        node: example-a\n", "unknown key"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := parseProxmox(t, test.body)
			if err == nil {
				t.Fatalf("parse accepted %q", test.body)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error %v, want %q", err, test.want)
			}
		})
	}
}

// TestProxmoxBindingRefusesOtherKind proves that a proxmox binding cannot
// point at a source of another kind.
func TestProxmoxBindingRefusesOtherKind(t *testing.T) {
	text := `version: 1
sources:
  other:
    kind: gatus
    base_url: https://gatus.example.internal
services:
  - id: cluster
    sources:
      proxmox:
        source: other
`
	_, err := Parse([]byte(text))
	if err == nil || !strings.Contains(err.Error(), "want proxmox") {
		t.Fatalf("error %v", err)
	}
}
