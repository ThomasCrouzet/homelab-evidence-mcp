package docscheck

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/metrics"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

// profileExample holds one parsed evidence profile example of the metrics
// source page.
type profileExample struct {
	source   string
	families []string
	labels   []string
}

// loadMetricProfileExamples parses each YAML example of the evidence profiles
// section of docs/sources/metrics.md and returns the allowlists of each.
func loadMetricProfileExamples(t *testing.T) []profileExample {
	t.Helper()
	raw, err := os.ReadFile(root + "docs/sources/metrics.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	start := strings.Index(text, "\n## Evidence profiles")
	if start < 0 {
		t.Fatal("docs/sources/metrics.md has no evidence profiles section")
	}
	section := text[start:]
	if end := strings.Index(section[1:], "\n## "); end >= 0 {
		section = section[:end+1]
	}
	block := regexp.MustCompile("(?s)```yaml\n(.*?)```")
	variable := regexp.MustCompile(`(?m)^\s+\w+_env: (\w+)$`)
	matches := block.FindAllStringSubmatch(section, -1)
	if len(matches) == 0 {
		t.Fatal("the evidence profiles section has no configuration example")
	}
	examples := make([]profileExample, 0, len(matches))
	for index, match := range matches {
		example := match[1]
		if !strings.Contains(example, "families:") || !strings.Contains(example, "labels:") {
			t.Fatalf("example %d misses a mandatory allowlist", index)
		}
		for _, env := range variable.FindAllStringSubmatch(example, -1) {
			t.Setenv(env[1], "synthetic-value-for-the-parser")
		}
		parsed, err := config.Parse([]byte("version: 1\n" + example))
		if err != nil {
			t.Fatalf("example %d does not parse: %v", index, err)
		}
		if len(parsed.Sources) != 1 || len(parsed.Services) != 1 {
			t.Fatalf("example %d has sources=%d services=%d", index, len(parsed.Sources), len(parsed.Services))
		}
		binding := parsed.Services[0].Sources.Binding("metrics")
		ref, ok := binding.(config.MetricsRef)
		if !ok {
			t.Fatalf("example %d has no metrics binding", index)
		}
		source := ""
		for name := range parsed.Sources {
			source = name
		}
		examples = append(examples, profileExample{
			source:   source,
			families: ref.Families,
			labels:   ref.Labels,
		})
	}
	return examples
}

// TestMetricProfileExamples loads each evidence profile example of the
// metrics source page. Every example must pass the configuration parser, keep
// one source and one service, and state both mandatory allowlists.
func TestMetricProfileExamples(t *testing.T) {
	examples := loadMetricProfileExamples(t)
	if len(examples) == 0 {
		t.Fatal("no evidence profile example found")
	}
}

// TestMetricProfileAllowlistsMatchDocs proves that the documented allowlists
// of each evidence profile equal the profile allowlists of the metrics
// package, so the page and the tests cannot drift apart.
func TestMetricProfileAllowlistsMatchDocs(t *testing.T) {
	examples := loadMetricProfileExamples(t)
	profiles := map[string]struct {
		families []string
		labels   []string
	}{
		"zfs": {metrics.ZFSProfileFamilies, metrics.ZFSProfileLabels},
		"nut": {metrics.NUTProfileFamilies, metrics.NUTProfileLabels},
	}
	seen := make(map[string]bool, len(profiles))
	for _, example := range examples {
		profile, ok := profiles[example.source]
		if !ok {
			t.Fatalf("example for source %q has no known profile allowlist", example.source)
		}
		seen[example.source] = true
		if !slices.Equal(example.families, profile.families) {
			t.Fatalf("source %q documents families %v, the profile allowlist is %v", example.source, example.families, profile.families)
		}
		if !slices.Equal(example.labels, profile.labels) {
			t.Fatalf("source %q documents labels %v, the profile allowlist is %v", example.source, example.labels, profile.labels)
		}
	}
	for source := range profiles {
		if !seen[source] {
			t.Fatalf("the page has no example for the %q profile", source)
		}
	}
}

// TestMetricProfileFamiliesInFixtures proves that each documented family of
// each evidence profile occurs in at least one committed fixture, so a
// documented family that no exporter page carries cannot pass every gate.
func TestMetricProfileFamiliesInFixtures(t *testing.T) {
	examples := loadMetricProfileExamples(t)
	fixtureDir := root + "internal/adapters/upstream/testdata/metrics"
	for _, example := range examples {
		dir := filepath.Join(fixtureDir, example.source)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("cannot read the fixture directory of %q: %v", example.source, err)
		}
		var bodies []string
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".txt") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			bodies = append(bodies, string(raw))
		}
		if len(bodies) == 0 {
			t.Fatalf("the fixture directory of %q has no fixture", example.source)
		}
		for _, family := range example.families {
			found := false
			for _, body := range bodies {
				if strings.Contains(body, family+"{") || strings.Contains(body, family+" ") {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("no fixture of %q carries the documented family %q", example.source, family)
			}
		}
	}
}
