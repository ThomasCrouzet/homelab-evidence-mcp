package docscheck

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

// TestSourcePages keeps one page for each adapter. The configuration example
// of each page must pass the configuration parser.
func TestSourcePages(t *testing.T) {
	block := regexp.MustCompile("(?s)## Configure\n.*?```yaml\n(.*?)```")
	variable := regexp.MustCompile(`(?m)^\s+\w+_env: (\w+)$`)
	names := map[string]string{
		"adguardhome": "adguard-home", "homeassistant": "home-assistant",
		"proxmoxbackup": "proxmox-backup", "uptimekuma": "uptime-kuma",
	}
	want := map[string]bool{}
	for _, adapter := range repository(t).adapters {
		page := adapter
		if name, ok := names[adapter]; ok {
			page = name
		}
		want[page+".md"] = true
		t.Run(page, func(t *testing.T) {
			raw, err := os.ReadFile(root + "docs/sources/" + page + ".md")
			if err != nil {
				t.Fatal(err)
			}
			match := block.FindStringSubmatch(string(raw))
			if match == nil {
				t.Fatal("no configuration example")
			}
			for _, env := range variable.FindAllStringSubmatch(match[1], -1) {
				t.Setenv(env[1], "synthetic-value-for-the-parser")
			}
			parsed, err := config.Parse([]byte("version: 1\n" + match[1]))
			if err != nil {
				t.Fatal(err)
			}
			if len(parsed.Sources) != 1 || len(parsed.Services) != 1 {
				t.Fatalf("sources=%d services=%d", len(parsed.Sources), len(parsed.Services))
			}
		})
	}
	entries, err := os.ReadDir(root + "docs/sources")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".md") && !want[entry.Name()] {
			t.Errorf("docs/sources/%s has no adapter", entry.Name())
		}
	}
}
