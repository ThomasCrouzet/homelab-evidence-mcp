package config

import (
	"strings"
	"testing"
	"time"
)

const proxmoxBackupConfigHeader = `version: 1
sources:
  pbs:
    kind: proxmox_backup
    base_url: https://pbs.example.internal:8007/api2/json
services:
  - id: backups
    sources:
      proxmox_backup:
`

func parseProxmoxBackup(t *testing.T, body string) (*Config, error) {
	t.Helper()
	return Parse([]byte(proxmoxBackupConfigHeader + body))
}

func TestProxmoxBackupBindingParses(t *testing.T) {
	cfg, err := parseProxmoxBackup(t, `        source: pbs
        datastore: store-a
        node: node-a
        task_limit: 25
        task_window: 48h
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref, ok := cfg.Services[0].Sources.Binding("proxmox_backup").(ProxmoxBackupRef)
	if !ok {
		t.Fatalf("binding type %T", cfg.Services[0].Sources.Binding("proxmox_backup"))
	}
	if ref.Source != "pbs" || ref.Datastore != "store-a" || ref.Node != "node-a" {
		t.Fatalf("binding %+v", ref)
	}
	if ref.TaskLimit != 25 || ref.TaskWindow != 48*time.Hour {
		t.Fatalf("limits %d %s", ref.TaskLimit, ref.TaskWindow)
	}
}

func TestProxmoxBackupBindingDefaults(t *testing.T) {
	cfg, err := parseProxmoxBackup(t, `        source: pbs
        datastore: store-a
`)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ref := cfg.Services[0].Sources.Binding("proxmox_backup").(ProxmoxBackupRef)
	if ref.Node != "localhost" {
		t.Fatalf("node %q", ref.Node)
	}
	if ref.TaskLimit != 100 || ref.TaskWindow != 168*time.Hour {
		t.Fatalf("defaults %d %s", ref.TaskLimit, ref.TaskWindow)
	}
}

func TestProxmoxBackupBindingBoundsAccepted(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"limit 1", "        source: pbs\n        datastore: store-a\n        task_limit: 1\n"},
		{"limit 200", "        source: pbs\n        datastore: store-a\n        task_limit: 200\n"},
		{"window 1m", "        source: pbs\n        datastore: store-a\n        task_window: 1m\n"},
		{"window 720h", "        source: pbs\n        datastore: store-a\n        task_window: 720h\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseProxmoxBackup(t, tc.body); err != nil {
				t.Fatalf("parse: %v", err)
			}
		})
	}
}

func TestProxmoxBackupBindingBounds(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"missing datastore", "        source: pbs\n", ".datastore"},
		{"bad datastore", "        source: pbs\n        datastore: ../store\n", ".datastore"},
		{"bad node", "        source: pbs\n        datastore: store-a\n        node: a/b\n", ".node"},
		{"limit zero", "        source: pbs\n        datastore: store-a\n        task_limit: 0\n", ".task_limit"},
		{"limit over", "        source: pbs\n        datastore: store-a\n        task_limit: 201\n", ".task_limit"},
		{"window under", "        source: pbs\n        datastore: store-a\n        task_window: 30s\n", ".task_window"},
		{"window over", "        source: pbs\n        datastore: store-a\n        task_window: 721h\n", ".task_window"},
		{"unknown key", "        source: pbs\n        datastore: store-a\n        extra: value\n", "unknown key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseProxmoxBackup(t, tc.body)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want %q", err, tc.want)
			}
		})
	}
}
