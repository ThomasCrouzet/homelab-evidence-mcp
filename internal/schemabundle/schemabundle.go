// Package schemabundle generates the versioned bundle of the public schemas.
// The bundle holds the configuration schema and every tool input and output
// schema, with a manifest that records the schema version, the hash of each
// file, and the deprecation list. A release tag keeps its own copy of the
// bundle, so the bundle at a tag never changes. The file released.sha256
// records the digest of each schema file of a version directory. The
// generator writes it only in a directory that holds no other file, refuses a
// non-empty directory without it, and never rewrites an existing one, so a
// recorded version stays immutable. RecordedDigestProblems stops the
// generator before any write when the generated bundle would disagree with
// the recorded digests.
package schemabundle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/mcpserver"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/version"
)

// Manifest is the content of manifest.json in the bundle.
type Manifest struct {
	SchemaVersion string            `json:"schema_version"`
	Hash          string            `json:"hash"`
	Tools         []ToolSchemas     `json:"tools"`
	Deprecations  []Deprecation     `json:"deprecations"`
	Files         map[string]string `json:"files"`
}

// ToolSchemas names the schema files of one tool. The scoped files are
// present only when a configuration with a host or a group advertises a
// different schema.
type ToolSchemas struct {
	Name         string `json:"name"`
	Input        string `json:"input"`
	Output       string `json:"output"`
	ScopedInput  string `json:"scoped_input,omitempty"`
	ScopedOutput string `json:"scoped_output,omitempty"`
}

// Deprecation is one deprecated field of the public schema contract.
type Deprecation struct {
	Field     string `json:"field"`
	RemovedIn string `json:"removed_in"`
	Migration string `json:"migration"`
}

// Deprecations lists the deprecated fields of the current schema version.
// Each entry names the field, the release tag that removes it, and the
// migration note that tells a client what to do instead. The documentation
// checks refuse an entry without a removal version or a migration note. An
// entry is valid only when the published schema of the field marks its
// property with "deprecated": true, set where the schemas are built in
// internal/mcpserver. DeprecationMarkerProblems refuses an entry without the
// marker and a marker without an entry.
var Deprecations = []Deprecation{}

// baseConfig and scopedConfig are the minimal configurations that advertise
// the base and the scoped tool schemas. The generator only reads the tool
// list, so the placeholder address receives no request.
const baseConfig = `version: 1
sources:
  gatus:
    kind: gatus
    base_url: http://127.0.0.1:9
services: []
`

const scopedConfig = `version: 1
sources:
  gatus:
    kind: gatus
    base_url: http://127.0.0.1:9
services:
  - id: svc-a
    sources:
      gatus: { source: gatus, endpoint_key: a }
hosts:
  - id: host-main
    members: [svc-a]
`

// toolSchema holds the marshaled input and output schema of one tool.
type toolSchema struct {
	input  []byte
	output []byte
}

// listToolsTimeout bounds the in-memory session that reads the tool schemas,
// so a stuck session cannot hang the generator.
const listToolsTimeout = 2 * time.Minute

// Files generates the bundle and returns each file path with its content.
// The paths are relative to the bundle directory. The configSchema argument
// is the content of config.schema.json at the repository root. The project
// version is not an input: the bundle of a schema version does not change
// when the project version changes.
func Files(configSchema []byte) (map[string][]byte, error) {
	variants := []struct {
		name   string
		config string
	}{
		{"base", baseConfig},
		{"scoped", scopedConfig},
	}
	byVariant := make(map[string]map[string]toolSchema, len(variants))
	for _, variant := range variants {
		tools, err := listToolSchemas(variant.config)
		if err != nil {
			return nil, fmt.Errorf("%s variant: %w", variant.name, err)
		}
		byVariant[variant.name] = tools
	}
	base := byVariant["base"]
	scoped := byVariant["scoped"]
	names := make([]string, 0, len(base))
	for name := range base {
		names = append(names, name)
	}
	sort.Strings(names)

	files := map[string][]byte{"config.schema.json": append([]byte(nil), configSchema...)}
	manifest := Manifest{
		SchemaVersion: version.SchemaVersion,
		Hash:          "sha256",
		Deprecations:  Deprecations,
		Files:         map[string]string{},
	}
	for _, name := range names {
		entry := ToolSchemas{
			Name:   name,
			Input:  "tools/base/" + name + ".input.schema.json",
			Output: "tools/base/" + name + ".output.schema.json",
		}
		files[entry.Input] = base[name].input
		files[entry.Output] = base[name].output
		// A scoped file exists only when the scoped advertisement differs,
		// so the bundle holds no duplicate of a base schema.
		if !bytes.Equal(base[name].input, scoped[name].input) {
			entry.ScopedInput = "tools/scoped/" + name + ".input.schema.json"
			files[entry.ScopedInput] = scoped[name].input
		}
		if !bytes.Equal(base[name].output, scoped[name].output) {
			entry.ScopedOutput = "tools/scoped/" + name + ".output.schema.json"
			files[entry.ScopedOutput] = scoped[name].output
		}
		manifest.Tools = append(manifest.Tools, entry)
	}
	for path, content := range files {
		digest := sha256.Sum256(content)
		manifest.Files[path] = hex.EncodeToString(digest[:])
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	files["manifest.json"] = append(raw, '\n')
	return files, nil
}

// ReleasedDigests returns the content of released.sha256 for a generated
// bundle. It records the digest of each schema file, one line per file in
// the form that shasum -c reads: the hex digest, two spaces, and the path
// relative to the version directory, sorted by path. The manifest is not a
// schema file, so it is not listed: it is derived from Deprecations, and
// TestBundleMatchesCommittedFiles compares it with the generated bundle byte
// for byte. A deprecation entry still needs a new schema version, because
// its required "deprecated": true marker changes a recorded schema file.
func ReleasedDigests(files map[string][]byte) []byte {
	paths := make([]string, 0, len(files))
	for path := range files {
		if path == "manifest.json" {
			continue
		}
		paths = append(paths, path)
	}
	sort.Strings(paths)
	var out bytes.Buffer
	for _, path := range paths {
		digest := sha256.Sum256(files[path])
		fmt.Fprintf(&out, "%s  %s\n", hex.EncodeToString(digest[:]), path)
	}
	return out.Bytes()
}

// WriteReleasedDigests records the digests of the schema files of one version
// directory. It writes released.sha256 only when the directory holds no other
// file: a non-empty directory without released.sha256 means that the recorded
// digests were deleted, so the function refuses and leaves the directory
// untouched. It never rewrites an existing released.sha256. It reports
// whether it wrote the file.
func WriteReleasedDigests(dir string, files map[string][]byte) (bool, error) {
	digestsPath := filepath.Join(dir, "released.sha256")
	if _, err := os.Stat(digestsPath); err == nil {
		return false, nil
	} else if !os.IsNotExist(err) {
		return false, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if len(entries) > 0 {
		name := filepath.Join("schemas", filepath.Base(dir))
		return false, fmt.Errorf("%s holds files but no released.sha256; restore the recorded digests or bump version.SchemaVersion", name)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	if err := os.WriteFile(digestsPath, ReleasedDigests(files), 0o644); err != nil {
		return false, err
	}
	return true, nil
}

// RecordedDigestProblems returns one problem for each difference between the
// recorded digests of a version directory and the generated bundle. The
// generator stops on a problem before any write, so it never writes a
// directory that disagrees with released.sha256: the correction is a bump of
// version.SchemaVersion or a restore of the file. The manifest is not
// recorded, so a manifest change alone is not a problem. A directory without
// released.sha256 holds no recorded digest, so it has no problem.
func RecordedDigestProblems(dir string, files map[string][]byte) []string {
	name := filepath.Join("schemas", filepath.Base(dir))
	raw, err := os.ReadFile(filepath.Join(dir, "released.sha256"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return []string{fmt.Sprintf("%s: %v", filepath.Join(name, "released.sha256"), err)}
	}
	recorded := map[string]string{}
	var problems []string
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	for lineNo, line := range lines {
		if line == "" {
			continue
		}
		if len(line) < 67 || line[64:66] != "  " {
			problems = append(problems, fmt.Sprintf("%s line %d is malformed; restore the recorded digests or bump version.SchemaVersion", filepath.Join(name, "released.sha256"), lineNo+1))
			continue
		}
		digest, path := line[:64], line[66:]
		if _, err := hex.DecodeString(digest); err != nil {
			problems = append(problems, fmt.Sprintf("%s line %d has a bad digest; restore the recorded digests or bump version.SchemaVersion", filepath.Join(name, "released.sha256"), lineNo+1))
			continue
		}
		recorded[path] = digest
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return problems
	}
	for path, digest := range recorded {
		content, ok := files[path]
		if !ok {
			problems = append(problems, fmt.Sprintf("%s is recorded in released.sha256 but the generated bundle no longer holds it; bump version.SchemaVersion or restore the file", filepath.Join(name, filepath.FromSlash(path))))
			continue
		}
		sum := sha256.Sum256(content)
		if hex.EncodeToString(sum[:]) != digest {
			problems = append(problems, fmt.Sprintf("%s differs from its recorded digest; bump version.SchemaVersion or restore the file", filepath.Join(name, filepath.FromSlash(path))))
		}
	}
	for path := range files {
		if path == "manifest.json" {
			continue
		}
		if _, ok := recorded[path]; !ok {
			problems = append(problems, fmt.Sprintf("%s is not listed in released.sha256; bump version.SchemaVersion or restore the file", filepath.Join(name, filepath.FromSlash(path))))
		}
	}
	sort.Strings(problems)
	return problems
}

// DeprecationMarkerProblems checks the deprecation entries against the
// deprecated markers of the schema files. The published schema of a
// deprecated field marks its property with "deprecated": true. Each entry
// must name a marked property, and each marked property must have an entry,
// so a deprecation never lacks a removal version or a migration note, and an
// entry never names a field that the schemas do not mark. files maps a
// bundle-relative path to its content; a file that is not JSON is skipped.
func DeprecationMarkerProblems(files map[string][]byte, entries []Deprecation) []string {
	marked := map[string]string{}
	for path, content := range files {
		var value any
		if err := json.Unmarshal(content, &value); err != nil {
			continue
		}
		collectDeprecatedMarkers(value, path, marked)
	}
	var problems []string
	for _, entry := range entries {
		if _, ok := marked[entry.Field]; !ok {
			problems = append(problems, "deprecation of "+entry.Field+" has no deprecated marker in the schema files")
		}
	}
	for field, path := range marked {
		found := false
		for _, entry := range entries {
			if entry.Field == field {
				found = true
				break
			}
		}
		if !found {
			problems = append(problems, path+" marks "+field+" as deprecated, but the manifest has no entry for it")
		}
	}
	sort.Strings(problems)
	return problems
}

// collectDeprecatedMarkers records the name of each property that a schema
// marks with "deprecated": true. It walks every object and array, so a
// nested property counts too.
func collectDeprecatedMarkers(value any, path string, marked map[string]string) {
	switch node := value.(type) {
	case map[string]any:
		if properties, ok := node["properties"].(map[string]any); ok {
			for name, schema := range properties {
				if property, ok := schema.(map[string]any); ok {
					if deprecated, ok := property["deprecated"].(bool); ok && deprecated {
						marked[name] = path
					}
				}
			}
		}
		for _, child := range node {
			collectDeprecatedMarkers(child, path, marked)
		}
	case []any:
		for _, child := range node {
			collectDeprecatedMarkers(child, path, marked)
		}
	}
}

// listToolSchemas builds the server of one minimal configuration and reads
// the tool schemas that it advertises over an in-memory session. The read
// goes through the same wire path as a client, so the bundle holds exactly
// what the server publishes.
func listToolSchemas(configText string) (map[string]toolSchema, error) {
	cfg, err := config.Parse([]byte(configText))
	if err != nil {
		return nil, err
	}
	app, err := mcpserver.NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		return nil, err
	}
	server := app.Server()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithTimeout(context.Background(), listToolsTimeout)
	defer cancel()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = serverSession.Close() }()
	client := mcp.NewClient(&mcp.Implementation{Name: "schema-bundle", Version: "1"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = session.Close() }()
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		return nil, err
	}
	tools := make(map[string]toolSchema, len(list.Tools))
	for _, tool := range list.Tools {
		input, err := marshalSchema(tool.InputSchema)
		if err != nil {
			return nil, fmt.Errorf("%s input schema: %w", tool.Name, err)
		}
		output, err := marshalSchema(tool.OutputSchema)
		if err != nil {
			return nil, fmt.Errorf("%s output schema: %w", tool.Name, err)
		}
		tools[tool.Name] = toolSchema{input: input, output: output}
	}
	return tools, nil
}

// marshalSchema writes one schema as indented JSON with sorted keys and a
// trailing newline. The round trip through any makes the key order come from
// encoding/json, which sorts map keys, and not from the marshaler of the
// schema type, so a library upgrade that reorders keys leaves the bundle
// unchanged. UseNumber keeps each number literal as it was.
func marshalSchema(schema any) ([]byte, error) {
	raw, err := json.Marshal(schema)
	if err != nil {
		return nil, err
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	indented, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(indented, '\n'), nil
}
