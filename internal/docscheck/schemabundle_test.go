package docscheck

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/version"
)

// This file checks the published schema bundle and the pages that describe
// it. The regeneration check stays in internal/schemabundle: a test of the
// server package imports this package, so this package cannot import the
// server package or the bundle generator without an import cycle.

// bundleManifest is the part of manifest.json that the documentation checks
// read.
type bundleManifest struct {
	SchemaVersion string            `json:"schema_version"`
	Deprecations  []bundleEntry     `json:"deprecations"`
	Files         map[string]string `json:"files"`
}

// bundleEntry is one deprecation entry of the manifest. The schema file is
// part of the identity of the field, because two schema files can hold
// properties with the same name.
type bundleEntry struct {
	Schema    string `json:"schema"`
	Field     string `json:"field"`
	RemovedIn string `json:"removed_in"`
	Migration string `json:"migration"`
}

// readPage reads one page of the repository for the bundle checks.
func readPage(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// deprecationDocProblems returns one problem for each deprecation entry that
// the compatibility page does not document. The page must name the field and
// the removal version on one line, so a version that appears only in a policy
// example does not satisfy the check, and a field name that only prefixes a
// longer name does not either. The page must also name the migration note;
// the note can wrap over lines, so the check reads the joined text.
func deprecationDocProblems(page string, entries []bundleEntry) []string {
	var problems []string
	// The joined text keeps a migration note that a line break wraps
	// comparable with the manifest entry.
	flat := strings.Join(strings.Fields(page), " ")
	for _, entry := range entries {
		field := regexp.MustCompile(`\b` + regexp.QuoteMeta(entry.Field) + `\b`)
		version := regexp.MustCompile(`\b` + regexp.QuoteMeta(entry.RemovedIn) + `\b`)
		named := false
		for _, line := range strings.Split(page, "\n") {
			if field.MatchString(line) && version.MatchString(line) {
				named = true
				break
			}
		}
		if !named {
			problems = append(problems, "docs/api-compatibility.md does not name the deprecated field "+entry.Field+" and its removal version "+entry.RemovedIn+" on one line")
		}
		if !strings.Contains(flat, strings.Join(strings.Fields(entry.Migration), " ")) {
			problems = append(problems, "docs/api-compatibility.md does not name the migration note of "+entry.Field)
		}
	}
	return problems
}

// TestDeprecationDocProblems checks the deprecation mention rule against
// synthetic pages. A removal version that appears only in a policy example
// does not document an entry: the page must name the field and the version
// on one line. An empty want means that no problem may appear.
func TestDeprecationDocProblems(t *testing.T) {
	entry := bundleEntry{Field: "items_note", RemovedIn: "v0.5.0", Migration: "Use items instead."}
	policy := "## Deprecation policy\n\n" +
		"- The removal version is a release tag, for example `v0.5.0`. The field\n" +
		"  works in every release before that tag and is absent from it.\n"
	row := "- `items_note`: removed in `v0.5.0`. Use items instead.\n"
	tests := []struct {
		name    string
		page    string
		entries []bundleEntry
		want    string
	}{
		{"no entry", policy, nil, ""},
		{"policy example only", policy, []bundleEntry{entry}, "one line"},
		{"field and version on one line", policy + row, []bundleEntry{entry}, ""},
		{"field and version on separate lines", policy + "- `items_note` stays.\n- Removed in `v0.5.0`.\nUse items instead.\n", []bundleEntry{entry}, "one line"},
		{"field name inside a longer name", policy + "- `items_note_extra`: removed in `v0.5.0`. Use items instead.\n", []bundleEntry{entry}, "one line"},
		{"wrapped migration note", policy + "- `items_note`: removed in `v0.5.0`. Use items\n  instead.\n", []bundleEntry{entry}, ""},
		{"missing migration note", policy + "- `items_note`: removed in `v0.5.0`.\n", []bundleEntry{entry}, "migration note"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := strings.Join(deprecationDocProblems(tt.page, tt.entries), "\n")
			if tt.want == "" && report != "" || !strings.Contains(report, tt.want) {
				t.Errorf("want %q, got:\n%s", tt.want, report)
			}
		})
	}
}

// TestSchemaBundleDocumentation checks the committed bundle of the current
// schema version and the pages that describe it.
func TestSchemaBundleDocumentation(t *testing.T) {
	dir := filepath.Join(root, "schemas", "v"+version.SchemaVersion)
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("the schema bundle of version %s is missing: %v", version.SchemaVersion, err)
	}
	var manifest bundleManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("manifest.json does not parse: %v", err)
	}
	if manifest.SchemaVersion != version.SchemaVersion {
		t.Errorf("manifest schema_version is %q, the code declares %q", manifest.SchemaVersion, version.SchemaVersion)
	}
	for path, sum := range manifest.Files {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
		if err != nil {
			t.Errorf("manifest names a missing file %s", path)
			continue
		}
		digest := sha256.Sum256(data)
		if hex.EncodeToString(digest[:]) != sum {
			t.Errorf("manifest hash of %s does not match the file", path)
		}
	}
	semver := regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
	for _, entry := range manifest.Deprecations {
		if entry.Schema == "" {
			t.Error("a deprecation entry has no schema file")
		}
		if entry.Field == "" {
			t.Error("a deprecation entry has no field")
		}
		if !semver.MatchString(entry.RemovedIn) {
			t.Errorf("deprecation of %s has removal version %q, want a release tag", entry.Field, entry.RemovedIn)
		}
		if strings.TrimSpace(entry.Migration) == "" {
			t.Errorf("deprecation of %s has no migration note", entry.Field)
		}
	}

	// The compatibility page states the deprecation policy and names each
	// deprecated field with its removal version and its migration note.
	compatibility := readPage(t, "docs/api-compatibility.md")
	for _, want := range []string{"Deprecation policy", "removal version", "migration note"} {
		if !strings.Contains(compatibility, want) {
			t.Errorf("docs/api-compatibility.md does not state the deprecation policy term %q", want)
		}
	}
	for _, problem := range deprecationDocProblems(compatibility, manifest.Deprecations) {
		t.Error(problem)
	}
	// The page holds the section that receives one line per deprecated
	// field, and it states that no field is deprecated while the manifest
	// lists no entry.
	if !strings.Contains(compatibility, "## Deprecated fields") {
		t.Error("docs/api-compatibility.md holds no Deprecated fields section")
	}
	if len(manifest.Deprecations) == 0 {
		flat := strings.Join(strings.Fields(compatibility), " ")
		if !strings.Contains(flat, "No field of the public schema contract is deprecated") {
			t.Error("docs/api-compatibility.md does not state that no field is deprecated")
		}
	}

	// The release page names the bundle of the current schema version, the
	// schema page names the schema_version field, and the checklist names the
	// regeneration command.
	if status := readPage(t, "docs/release-status.md"); !strings.Contains(status, "schemas/v"+version.SchemaVersion) {
		t.Errorf("docs/release-status.md does not name the bundle directory schemas/v%s", version.SchemaVersion)
	}
	if page := readPage(t, "docs/tool-output-schemas.md"); !strings.Contains(page, "schema_version") {
		t.Error("docs/tool-output-schemas.md does not name the schema_version field")
	}
	// The coverage section states that the scoped test reads the base files
	// for the tools that hold no scoped file, so the page matches the test.
	if page := readPage(t, "docs/tool-output-schemas.md"); !strings.Contains(page, "no scoped file") {
		t.Error("docs/tool-output-schemas.md does not state the base fallback of the scoped test")
	}
	for _, page := range []string{"docs/api-compatibility.md", "docs/tool-output-schemas.md"} {
		if text := readPage(t, page); !strings.Contains(text, "schemas/v"+version.SchemaVersion) {
			t.Errorf("%s does not name the bundle directory schemas/v%s", page, version.SchemaVersion)
		}
	}
	checklist := readPage(t, "docs/release-checklist.md")
	if !strings.Contains(checklist, "make schema-bundle") {
		t.Error("docs/release-checklist.md does not name the make schema-bundle command")
	}
	if !strings.Contains(checklist, "schemas/v"+version.SchemaVersion) {
		t.Errorf("docs/release-checklist.md does not name the bundle directory schemas/v%s", version.SchemaVersion)
	}
}

// bundleClaimPatterns lists the false claims about the schema bundle that no
// scanned text may state. The bundle publishes the configuration schema and
// every tool input and output schema, not the attribute schemas, which keep
// their own version. A deprecation entry needs a new public schema version,
// because its required marker changes a recorded schema file, so the manifest
// of a published version directory cannot gain an entry under the same
// version. The pattern list names the known claim forms. It guards those
// forms, and it is not a proof over every phrasing.
var bundleClaimPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bpublishes every schema\b`),
	regexp.MustCompile(`(?i)\b(?:manifest|deprecation list)\b[^.]*\bcan gain\b[^.]*\bentr(?:y|ies)\b[^.]*\bunder the same\b[^.]*\bversion\b`),
}

// bundleClaimProblems returns one problem for each false claim about the
// schema bundle in the text. The rule joins the non-empty lines of a
// paragraph into one text before it matches, so a claim that a line break
// wraps stays visible. It decides each paragraph alone.
func bundleClaimProblems(name, text string) []string {
	var problems []string
	lines := strings.Split(text, "\n")
	for first := 0; first < len(lines); {
		if strings.TrimSpace(lines[first]) == "" {
			first++
			continue
		}
		last := first
		for last < len(lines) && strings.TrimSpace(lines[last]) != "" {
			last++
		}
		paragraph := strings.Join(lines[first:last], " ")
		for _, pattern := range bundleClaimPatterns {
			for _, match := range pattern.FindAllString(paragraph, -1) {
				problems = append(problems, name+": states a false claim about the schema bundle: "+strings.TrimSpace(match))
			}
		}
		first = last
	}
	return problems
}

// bundleClaimTexts reads the texts that state the schema bundle policy and
// that the rule scans: the documentation pages, the bundle readme, and the
// generator source whose comments state the deprecation policy. The site
// pages are generated from docs/ by site/scripts/sync-docs.mjs, so the rule
// scans their source pages. CHANGELOG.md is a historical record that quotes
// claim forms, so it stays out.
func bundleClaimTexts(t *testing.T) map[string]string {
	t.Helper()
	texts := map[string]string{}
	for _, path := range []string{"schemas/README.md", "internal/schemabundle/schemabundle.go"} {
		texts[path] = readPage(t, path)
	}
	err := filepath.Walk(filepath.Join(root, "docs"), func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		texts[filepath.ToSlash(rel)] = string(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return texts
}

// TestBundleClaimsInPages refuses a false claim about the schema bundle in
// each text that states the bundle policy, and requires the corrected
// statements in the pages that carry them.
func TestBundleClaimsInPages(t *testing.T) {
	var problems []string
	for name, text := range bundleClaimTexts(t) {
		problems = append(problems, bundleClaimProblems(name, text)...)
	}
	if len(problems) != 0 {
		t.Fatal(strings.Join(problems, "\n"))
	}
	flat := func(page string) string {
		return strings.Join(strings.Fields(readPage(t, page)), " ")
	}
	if text := flat("docs/tool-output-schemas.md"); !strings.Contains(text, "publishes every tool input and output schema and the configuration schema") {
		t.Error("docs/tool-output-schemas.md does not state the bundle coverage")
	}
	for _, page := range []string{"docs/api-compatibility.md", "schemas/README.md"} {
		if text := flat(page); !strings.Contains(text, "needs a new public schema version") {
			t.Errorf("%s does not state the public schema version that a deprecation entry needs", page)
		}
	}
	if text := flat("docs/attribute-schemas.md"); !strings.Contains(text, "attribute schema version") {
		t.Error("docs/attribute-schemas.md does not name the attribute schema version")
	}
}

// TestBundleClaimProblems proves the rule against synthetic texts. Each false
// claim form gives a problem, including a claim that a line break or a comment
// marker wraps. The corrected statements give no problem. An empty want means
// that no problem may appear.
func TestBundleClaimProblems(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
	}{
		{"same-version manifest entry", "The manifest can gain a deprecation entry under the same version.", "false claim"},
		{"same-version list entry", "The deprecation list can gain an entry under the same schema version.", "false claim"},
		{"wrapped false claim", "The manifest can gain a deprecation entry under the same\nversion, because a deprecated field keeps its type.", "false claim"},
		{"comment-wrapped false claim", "// schema file, so it is not listed: the deprecation list can gain an entry\n// under the same schema version, per the deprecation policy.", "false claim"},
		{"every schema", "The versioned bundle at schemas/v1/ publishes every schema.", "false claim"},
		{"corrected coverage", "The bundle publishes every tool input and output schema and the configuration schema.", ""},
		{"corrected deprecation", "A deprecation entry needs a new public schema version, because its marker changes a recorded schema file.", ""},
		{"entry joins the new manifest", "The entry joins the manifest of the new version directory.", ""},
		{"deprecation policy", "A deprecated field keeps its type and its behavior until its removal version.", ""},
		{"attribute version", "The attribute schemas keep their own version.", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := strings.Join(bundleClaimProblems("mutant.md", tt.text), "\n")
			if tt.want == "" && report != "" || !strings.Contains(report, tt.want) {
				t.Errorf("want %q, got:\n%s", tt.want, report)
			}
		})
	}
}
