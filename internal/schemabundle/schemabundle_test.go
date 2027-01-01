package schemabundle

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/version"
)

const root = "../../"

// readRoot reads one file of the repository.
func readRoot(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// committedDir gives the directory of the committed bundle of the current
// schema version.
func committedDir() string {
	return filepath.Join(root, "schemas", "v"+version.SchemaVersion)
}

// unsortedSchema mimics the marshaler of the SDK schema type: it emits its
// keys in a fixed order that is not sorted.
type unsortedSchema struct{}

func (unsortedSchema) MarshalJSON() ([]byte, error) {
	return []byte(`{"type": "object", "properties": {"b": {"type": "string"}, "a": {"type": "integer"}}, "additionalProperties": false}`), nil
}

// TestMarshalSchemaSortsKeys checks that marshalSchema writes sorted keys
// whatever the key order of the input marshaler, so a library upgrade that
// reorders keys leaves the bundle unchanged. It also checks that each number
// literal stays exact.
func TestMarshalSchemaSortsKeys(t *testing.T) {
	got, err := marshalSchema(unsortedSchema{})
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "additionalProperties": false,
  "properties": {
    "a": {
      "type": "integer"
    },
    "b": {
      "type": "string"
    }
  },
  "type": "object"
}
`
	if string(got) != want {
		t.Errorf("marshalSchema wrote:\n%s\nwant:\n%s", got, want)
	}
	big, err := marshalSchema(json.RawMessage(`{"maximum": 9007199254740993, "minimum": 1.5}`))
	if err != nil {
		t.Fatal(err)
	}
	wantBig := `{
  "maximum": 9007199254740993,
  "minimum": 1.5
}
`
	if string(big) != wantBig {
		t.Errorf("marshalSchema wrote:\n%s\nwant:\n%s", big, wantBig)
	}
}

// TestDeprecationMarkerProblems checks the tie between the deprecation
// entries and the deprecated markers of the schema files. An entry without a
// marker and a marker without an entry are both problems. The schema file is
// part of the identity of a marker, so two files can mark properties with the
// same name and each needs its own entry, while one file cannot mark two
// properties with the same name. An empty want means that no problem may
// appear.
func TestDeprecationMarkerProblems(t *testing.T) {
	files := map[string][]byte{
		"tools/base/a.output.schema.json": []byte(`{"properties": {"items_note": {"type": "string", "deprecated": true}, "items": {"type": "array"}, "outer": {"properties": {"inner": {"type": "string", "deprecated": true}}}}}`),
		"tools/base/b.output.schema.json": []byte(`{"properties": {"items_note": {"type": "string", "deprecated": true}}}`),
		"config.schema.json":              []byte(`{"properties": {"mode": {"type": "string"}}}`),
		"released.sha256":                 []byte("not json"),
	}
	entry := Deprecation{Schema: "tools/base/a.output.schema.json", Field: "items_note", RemovedIn: "v0.5.0", Migration: "Use items."}
	otherFile := Deprecation{Schema: "tools/base/b.output.schema.json", Field: "items_note", RemovedIn: "v0.5.0", Migration: "Use items."}
	nested := Deprecation{Schema: "tools/base/a.output.schema.json", Field: "inner", RemovedIn: "v0.5.0", Migration: "Use outer."}
	tests := []struct {
		name    string
		entries []Deprecation
		want    string
	}{
		{"no entry and a marker", nil, "no entry"},
		{"matching entries", []Deprecation{entry, otherFile, nested}, ""},
		{"same field name in two files", []Deprecation{entry, otherFile, nested}, ""},
		{"entry without marker", []Deprecation{entry, otherFile, nested, {Schema: "tools/base/a.output.schema.json", Field: "items", RemovedIn: "v0.5.0", Migration: "Use items."}}, "no deprecated marker"},
		{"entry for an unmarked field", []Deprecation{{Schema: "config.schema.json", Field: "mode", RemovedIn: "v0.5.0", Migration: "Use mode."}}, "no deprecated marker"},
		{"entry with the wrong schema file", []Deprecation{entry, otherFile, {Schema: "tools/base/b.output.schema.json", Field: "inner", RemovedIn: "v0.5.0", Migration: "Use outer."}}, "no deprecated marker"},
		{"entry without a schema file", []Deprecation{otherFile, nested, {Field: "items_note", RemovedIn: "v0.5.0", Migration: "Use items."}}, "names no schema file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := strings.Join(DeprecationMarkerProblems(files, tt.entries), "\n")
			if tt.want == "" && report != "" || !strings.Contains(report, tt.want) {
				t.Errorf("want %q, got:\n%s", tt.want, report)
			}
		})
	}
	t.Run("two markers with the same name in one file", func(t *testing.T) {
		dup := map[string][]byte{
			"tools/base/c.output.schema.json": []byte(`{"properties": {"x": {"type": "string", "deprecated": true}, "outer": {"properties": {"x": {"type": "string", "deprecated": true}}}}}`),
		}
		report := strings.Join(DeprecationMarkerProblems(dup, nil), "\n")
		if !strings.Contains(report, "cannot name them apart") {
			t.Errorf("want a duplicate-marker problem, got:\n%s", report)
		}
	})
}

// TestSameToolSet checks that the bundle refuses a pair of configurations
// that advertise different tool names, so a tool that only one configuration
// advertises cannot leave the bundle without a message.
func TestSameToolSet(t *testing.T) {
	schema := toolSchema{input: []byte("{}"), output: []byte("{}")}
	both := map[string]toolSchema{"a": schema, "b": schema}
	if err := sameToolSet(both, map[string]toolSchema{"a": schema, "b": schema}); err != nil {
		t.Errorf("equal tool sets are refused: %v", err)
	}
	if err := sameToolSet(both, map[string]toolSchema{"a": schema}); err == nil ||
		!strings.Contains(err.Error(), "only the base configuration advertises b") {
		t.Errorf("a base-only tool gives %v", err)
	}
	if err := sameToolSet(map[string]toolSchema{"a": schema}, both); err == nil ||
		!strings.Contains(err.Error(), "only the scoped configuration advertises b") {
		t.Errorf("a scoped-only tool gives %v", err)
	}
}

// TestRewriteConfigSchemaID checks that the bundle copy of the configuration
// schema names its own versioned path instead of the repository-root $id, that
// the rewrite changes no other byte, and that it refuses a schema whose $id
// line it cannot find exactly once.
func TestRewriteConfigSchemaID(t *testing.T) {
	root := "{\n" +
		"  \"$schema\": \"https://json-schema.org/draft/2020-12/schema\",\n" +
		"  \"$id\": \"https://example.com/config.schema.json\",\n" +
		"  \"type\": \"object\"\n" +
		"}\n"
	got, err := rewriteConfigSchemaID([]byte(root), "2")
	if err != nil {
		t.Fatal(err)
	}
	wantID := repositoryURL + "/schemas/v2/config.schema.json"
	want := strings.Replace(root, `"$id": "https://example.com/config.schema.json"`, `"$id": "`+wantID+`"`, 1)
	if string(got) != want {
		t.Errorf("the rewrite gave:\n%s\nwant:\n%s", got, want)
	}
	if strings.Contains(string(got), "https://example.com/config.schema.json") {
		t.Error("the copy keeps the repository-root $id")
	}

	// A schema without an $id passes through unchanged.
	plain := []byte("{\"type\": \"object\"}\n")
	again, err := rewriteConfigSchemaID(plain, "2")
	if err != nil || string(again) != string(plain) {
		t.Errorf("a schema without an $id gives %q, %v", again, err)
	}

	// A schema whose $id line appears twice is refused, because the rewrite
	// cannot know which occurrence names the schema.
	twice := []byte(`{"$id": "https://example.com/a", "other": {"$id": "https://example.com/a"}}` + "\n")
	if _, err := rewriteConfigSchemaID(twice, "2"); err == nil {
		t.Error("a schema whose $id line appears twice was accepted")
	}

	// A schema that does not parse is refused.
	if _, err := rewriteConfigSchemaID([]byte("not json"), "2"); err == nil {
		t.Error("a schema that does not parse was accepted")
	}
}

// TestBundleConfigSchemaNamesVersionedID proves that the committed bundle copy
// of the configuration schema names its own versioned path, so a client that
// resolves the copy is not pointed at the mutable repository-root file.
func TestBundleConfigSchemaNamesVersionedID(t *testing.T) {
	id := func(raw []byte) string {
		var head struct {
			ID string `json:"$id"`
		}
		if err := json.Unmarshal(raw, &head); err != nil {
			t.Fatalf("the configuration schema does not parse: %v", err)
		}
		return head.ID
	}
	rootID := id(readRoot(t, "config.schema.json"))
	bundleID := id(readRoot(t, filepath.Join("schemas", "v"+version.SchemaVersion, "config.schema.json")))
	want := repositoryURL + "/schemas/v" + version.SchemaVersion + "/config.schema.json"
	if bundleID != want {
		t.Errorf("the bundle copy names $id %q, want %q", bundleID, want)
	}
	if bundleID == rootID {
		t.Errorf("the bundle copy and the repository-root file share the $id %q", rootID)
	}
}

// TestWriteReleasedDigests checks the recording rule of released.sha256. The
// function writes the file only in a version directory that holds no other
// file, it never rewrites an existing file, and it refuses a non-empty
// directory without the file, so a deletion cannot trigger a regeneration.
func TestWriteReleasedDigests(t *testing.T) {
	files := map[string][]byte{"a.schema.json": []byte("{}\n")}
	t.Run("fresh directory", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "v1")
		written, err := WriteReleasedDigests(dir, files)
		if err != nil {
			t.Fatal(err)
		}
		if !written {
			t.Error("the first call did not write released.sha256")
		}
		raw, err := os.ReadFile(filepath.Join(dir, "released.sha256"))
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != string(ReleasedDigests(files)) {
			t.Errorf("released.sha256 holds %q, want %q", raw, ReleasedDigests(files))
		}
		// A second call never rewrites the file, even when the bundle changed.
		changed := map[string][]byte{"a.schema.json": []byte("{\"x\": 1}\n")}
		written, err = WriteReleasedDigests(dir, changed)
		if err != nil {
			t.Fatal(err)
		}
		if written {
			t.Error("the second call rewrote released.sha256")
		}
		after, err := os.ReadFile(filepath.Join(dir, "released.sha256"))
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != string(raw) {
			t.Error("the second call changed released.sha256")
		}
	})
	t.Run("non-empty directory without digests is refused", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "a.schema.json"), []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		written, err := WriteReleasedDigests(dir, files)
		if err == nil {
			t.Fatal("the call accepted a non-empty directory without released.sha256")
		}
		if written {
			t.Error("the refused call reported a write")
		}
		if _, statErr := os.Stat(filepath.Join(dir, "released.sha256")); !os.IsNotExist(statErr) {
			t.Error("the refused call wrote released.sha256")
		}
	})
}

// TestBundleMatchesCommittedFiles regenerates the bundle and compares it with
// the committed files, byte for byte. The test fails when the code changed a
// schema without a regenerated bundle, and when a committed file has no
// generated counterpart. The recorded digests are not generated, so the walk
// skips them.
func TestBundleMatchesCommittedFiles(t *testing.T) {
	want, err := Files(readRoot(t, "config.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(want) == 0 {
		t.Fatal("the generated bundle is empty")
	}
	dir := committedDir()
	for path, content := range want {
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
		if err != nil {
			t.Errorf("committed bundle misses %s: %v", path, err)
			continue
		}
		if string(raw) != string(content) {
			t.Errorf("committed file %s differs from the generated bundle; run make schema-bundle", path)
		}
	}
	var committed []string
	err = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		committed = append(committed, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range committed {
		if path == "released.sha256" {
			continue
		}
		if _, ok := want[path]; !ok {
			t.Errorf("committed file %s has no generated counterpart", path)
		}
	}
}

// releasedDigestsPins records the SHA-256 of the committed released.sha256
// of each schema version directory. The generator never rewrites the file,
// and this pin refuses a regenerated or edited file: a deletion followed by
// a regeneration would otherwise move the recorded digests without a test
// noticing. A new schema version adds its pin in the same change that adds
// its directory, so a change of the recorded digests stays a reviewed code
// change.
var releasedDigestsPins = map[string]string{
	"v2": "3a837df6fc6b6ffd5edbcb7325cae4e6ec85513f841266fb353eee4b28317063",
}

// TestReleasedDigestsPinned verifies each committed released.sha256 against
// its pin in releasedDigestsPins.
func TestReleasedDigestsPinned(t *testing.T) {
	versionDir := regexp.MustCompile(`^v[0-9]+$`)
	entries, err := os.ReadDir(filepath.Join(root, "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		if !entry.IsDir() || !versionDir.MatchString(entry.Name()) {
			continue
		}
		seen[entry.Name()] = true
		raw, err := os.ReadFile(filepath.Join(root, "schemas", entry.Name(), "released.sha256"))
		if err != nil {
			t.Errorf("schemas/%s has no released.sha256: %v", entry.Name(), err)
			continue
		}
		sum := sha256.Sum256(raw)
		pin, ok := releasedDigestsPins[entry.Name()]
		if !ok {
			t.Errorf("schemas/%s/released.sha256 has no pin; add its SHA-256 %s to releasedDigestsPins", entry.Name(), hex.EncodeToString(sum[:]))
			continue
		}
		if hex.EncodeToString(sum[:]) != pin {
			t.Errorf("schemas/%s/released.sha256 changed; restore it, or bump version.SchemaVersion and add the pin of the new directory", entry.Name())
		}
	}
	for name := range releasedDigestsPins {
		if !seen[name] {
			t.Errorf("releasedDigestsPins names %s, but schemas/%s does not exist", name, name)
		}
	}
}

// TestReleasedDigestsMatch verifies the recorded digests of every schema
// version directory. The generator never rewrites an existing
// released.sha256, so a difference between a recorded digest and its file
// means the schemas changed under an unchanged schema version. The
// correction is a bump of version.SchemaVersion, which creates a new version
// directory, or a restore of the file.
func TestReleasedDigestsMatch(t *testing.T) {
	versionDir := regexp.MustCompile(`^v[0-9]+$`)
	entries, err := os.ReadDir(filepath.Join(root, "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	versions := 0
	for _, entry := range entries {
		if !entry.IsDir() || !versionDir.MatchString(entry.Name()) {
			continue
		}
		versions++
		dir := filepath.Join(root, "schemas", entry.Name())
		raw, err := os.ReadFile(filepath.Join(dir, "released.sha256"))
		if err != nil {
			t.Errorf("schemas/%s has no released.sha256: %v", entry.Name(), err)
			continue
		}
		listed := map[string]string{}
		previous := ""
		lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
		for lineNo, line := range lines {
			if len(line) < 67 || line[64:66] != "  " {
				t.Errorf("schemas/%s/released.sha256 line %d is malformed: %q", entry.Name(), lineNo+1, line)
				continue
			}
			digest, name := line[:64], line[66:]
			if _, err := hex.DecodeString(digest); err != nil {
				t.Errorf("schemas/%s/released.sha256 line %d has a bad digest: %q", entry.Name(), lineNo+1, digest)
				continue
			}
			if name <= previous {
				t.Errorf("schemas/%s/released.sha256 is not sorted at line %d: %q", entry.Name(), lineNo+1, name)
			}
			previous = name
			listed[name] = digest
			data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
			if err != nil {
				t.Errorf("schemas/%s/released.sha256 names a missing file %s", entry.Name(), name)
				continue
			}
			sum := sha256.Sum256(data)
			if hex.EncodeToString(sum[:]) != digest {
				t.Errorf("schemas/%s/%s differs from its recorded digest; bump version.SchemaVersion or restore the file", entry.Name(), name)
			}
		}
		// Every file of the directory is listed, but the digests file itself.
		err = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if info.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if rel == "released.sha256" {
				return nil
			}
			if _, ok := listed[rel]; !ok {
				t.Errorf("schemas/%s/%s is not listed in released.sha256", entry.Name(), rel)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if versions == 0 {
		t.Fatal("no schema version directory under schemas/")
	}
}

// TestDeprecationMarkersMatch checks the deprecation entries of the
// committed manifest against the deprecated markers of the committed schema
// files.
func TestDeprecationMarkersMatch(t *testing.T) {
	dir := committedDir()
	files := map[string][]byte{}
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = raw
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, problem := range DeprecationMarkerProblems(files, manifest.Deprecations) {
		t.Error(problem)
	}
}

// TestManifestIntegrity checks the committed manifest: the schema version,
// the tool coverage, the file hashes, and the shape of each deprecation entry.
func TestManifestIntegrity(t *testing.T) {
	dir := committedDir()
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatalf("the committed bundle has no manifest: %v", err)
	}
	var manifest Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("manifest.json does not parse: %v", err)
	}
	if manifest.SchemaVersion != version.SchemaVersion {
		t.Errorf("manifest schema_version is %q, the code declares %q", manifest.SchemaVersion, version.SchemaVersion)
	}
	if manifest.Hash != "sha256" {
		t.Errorf("manifest hash is %q, want sha256", manifest.Hash)
	}
	wantTools := []string{
		"evidence_capabilities", "failed_crons", "get_evidence", "incident_context",
		"list_services", "search_logs", "service_status",
	}
	var gotTools []string
	for _, tool := range manifest.Tools {
		gotTools = append(gotTools, tool.Name)
		for _, path := range []string{tool.Input, tool.Output, tool.ScopedInput, tool.ScopedOutput} {
			if path == "" {
				continue
			}
			if _, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path))); err != nil {
				t.Errorf("tool %s names a missing schema file %s", tool.Name, path)
			}
		}
	}
	sort.Strings(gotTools)
	if strings.Join(gotTools, ",") != strings.Join(wantTools, ",") {
		t.Errorf("manifest tools are %v, want %v", gotTools, wantTools)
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
	// Every committed file but the manifest and the recorded digests is
	// listed with its hash.
	err = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "manifest.json" || rel == "released.sha256" {
			return nil
		}
		if _, ok := manifest.Files[rel]; !ok {
			t.Errorf("committed file %s is not listed in the manifest", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Each deprecation names its schema file, its field, its removal version,
	// and a migration note.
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
}

// TestRecordedDigestProblems checks the comparison of the generated bundle
// with the recorded digests of a version directory. A matching bundle and a
// directory without released.sha256 have no problem. A changed manifest, a
// changed digest, a recorded file that the bundle no longer holds, a generated schema
// file that the digests do not list, and a malformed line each give one
// problem with the version-bump correction.
func TestRecordedDigestProblems(t *testing.T) {
	files := map[string][]byte{
		"config.schema.json":              []byte("{\"type\": \"object\"}\n"),
		"tools/base/a.output.schema.json": []byte("{\"type\": \"object\"}\n"),
		"manifest.json":                   []byte("{\"schema_version\": \"1\"}\n"),
	}
	line := func(content []byte, path string) string {
		sum := sha256.Sum256(content)
		return hex.EncodeToString(sum[:]) + "  " + path + "\n"
	}
	digests := line(files["config.schema.json"], "config.schema.json") +
		line(files["manifest.json"], "manifest.json") +
		line(files["tools/base/a.output.schema.json"], "tools/base/a.output.schema.json")
	write := func(t *testing.T, content string) string {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "v1")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "released.sha256"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	t.Run("no recorded digests", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "v1")
		if problems := RecordedDigestProblems(dir, files); len(problems) != 0 {
			t.Errorf("a directory without released.sha256 has problems: %v", problems)
		}
	})
	t.Run("matching digests", func(t *testing.T) {
		dir := write(t, digests)
		if problems := RecordedDigestProblems(dir, files); len(problems) != 0 {
			t.Errorf("matching digests have problems: %v", problems)
		}
	})
	t.Run("manifest change alone", func(t *testing.T) {
		dir := write(t, digests)
		changed := map[string][]byte{
			"config.schema.json":              files["config.schema.json"],
			"tools/base/a.output.schema.json": files["tools/base/a.output.schema.json"],
			"manifest.json":                   []byte("{\"schema_version\": \"1\", \"deprecations\": []}\n"),
		}
		problems := RecordedDigestProblems(dir, changed)
		if len(problems) != 1 ||
			!strings.Contains(problems[0], "schemas/v1/manifest.json differs from its recorded digest") {
			t.Errorf("a manifest change alone gives %v, want one problem", problems)
		}
	})
	t.Run("changed digest", func(t *testing.T) {
		dir := write(t, digests)
		changed := map[string][]byte{
			"config.schema.json":              files["config.schema.json"],
			"tools/base/a.output.schema.json": []byte("{\"type\": \"string\"}\n"),
			"manifest.json":                   files["manifest.json"],
		}
		problems := RecordedDigestProblems(dir, changed)
		if len(problems) != 1 ||
			!strings.Contains(problems[0], "schemas/v1/tools/base/a.output.schema.json differs from its recorded digest") ||
			!strings.Contains(problems[0], "bump version.SchemaVersion") {
			t.Errorf("a changed digest gives %v, want one problem with the version-bump correction", problems)
		}
	})
	t.Run("recorded file no longer held", func(t *testing.T) {
		dir := write(t, digests)
		reduced := map[string][]byte{
			"config.schema.json": files["config.schema.json"],
			"manifest.json":      files["manifest.json"],
		}
		problems := RecordedDigestProblems(dir, reduced)
		if len(problems) != 1 || !strings.Contains(problems[0], "no longer holds it") {
			t.Errorf("a recorded file that the bundle no longer holds gives %v, want one problem", problems)
		}
	})
	t.Run("generated file not listed", func(t *testing.T) {
		dir := write(t, line(files["config.schema.json"], "config.schema.json")+
			line(files["manifest.json"], "manifest.json"))
		problems := RecordedDigestProblems(dir, files)
		if len(problems) != 1 || !strings.Contains(problems[0], "schemas/v1/tools/base/a.output.schema.json is not listed in released.sha256") {
			t.Errorf("an unlisted generated file gives %v, want one problem", problems)
		}
	})
	t.Run("malformed line", func(t *testing.T) {
		dir := write(t, "not a digest line\n")
		problems := RecordedDigestProblems(dir, files)
		if len(problems) != 1 || !strings.Contains(problems[0], "malformed") {
			t.Errorf("a malformed line gives %v, want one problem", problems)
		}
	})
}
