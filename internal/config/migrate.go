package config

import (
	"bytes"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// MigrationChange is one explained difference between the input document and
// the current schema form. Action is "change" when the migration edited the
// document and "note" when it only explains an older form that it keeps. The
// text fields name configuration paths and identifiers only. They never hold
// a configured value, because a value can be a misplaced secret.
type MigrationChange struct {
	Action string
	Code   string
	Path   string
	Note   string
}

// Migrate validates raw and gives the current schema form of the document
// with the explained differences. It normalizes three values to the form
// that the parser stores: the source kind, the base_url, and the docker
// api_version. It keeps every other value as it is, including each _env and
// _file reference, even where the parser trims the value when it reads it.
// It reads no environment variable and no referenced file, so a secret never
// reaches the output. The returned document re-parses to the same
// configuration as the input.
func Migrate(raw []byte) ([]byte, []MigrationChange, error) {
	if _, err := Parse(raw); err != nil {
		return nil, nil, err
	}
	var node yaml.Node
	if err := yaml.Unmarshal(raw, &node); err != nil {
		return nil, nil, fmt.Errorf("migrate: decode: %w", err)
	}
	root := &node
	if node.Kind == yaml.DocumentNode && len(node.Content) > 0 {
		root = node.Content[0]
	}
	var changes []MigrationChange
	sources := mappingValue(root, "sources")
	if sources != nil && sources.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(sources.Content); i += 2 {
			name := sources.Content[i].Value
			src := sources.Content[i+1]
			if src.Kind != yaml.MappingNode {
				continue
			}
			base := "sources." + name
			normalize := func(key, code, note string, fn func(string) string) {
				value := mappingValue(src, key)
				if value == nil || value.Kind != yaml.ScalarNode {
					return
				}
				normalized := fn(value.Value)
				if normalized == value.Value {
					return
				}
				value.Value = normalized
				// A zero style and a string tag let the emitter choose the
				// plain form, so the normalized value reads like the rest of
				// the file. The original tag can name a number, for example
				// the float tag of an unprefixed api_version.
				value.Style = 0
				value.Tag = "!!str"
				changes = append(changes, MigrationChange{
					Action: "change", Code: code, Path: base + "." + key, Note: note,
				})
			}
			normalize("kind", "kind_normalized",
				"normalized to the lowercase trimmed form that the parser uses",
				func(v string) string { return strings.ToLower(strings.TrimSpace(v)) })
			normalize("base_url", "base_url_normalized",
				"normalized to the trimmed form without a trailing slash",
				func(v string) string { return strings.TrimRight(strings.TrimSpace(v), "/") })
			normalize("api_version", "api_version_normalized",
				"normalized to the trimmed v-prefixed form that the parser uses",
				func(v string) string {
					trimmed := strings.TrimSpace(v)
					if normalized := strings.TrimPrefix(trimmed, "v"); dockerVersionRe.MatchString(normalized) {
						return "v" + normalized
					}
					return trimmed
				})
			for _, key := range []string{"token_env", "token_file", "token_header"} {
				if mappingValue(src, key) != nil {
					changes = append(changes, MigrationChange{
						Action: "note", Code: "legacy_token_fields", Path: base,
						Note: "token_env, token_file, or token_header is present; the auth block is the current authentication form; the migration keeps the reference and does not resolve it",
					})
					break
				}
			}
		}
	}
	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)
	if err := encoder.Encode(&node); err != nil {
		return nil, nil, fmt.Errorf("migrate: encode: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return nil, nil, fmt.Errorf("migrate: encode: %w", err)
	}
	doc := buf.Bytes()
	if _, err := Parse(doc); err != nil {
		return nil, nil, fmt.Errorf("migrate: migrated document does not validate: %w", err)
	}
	return doc, changes, nil
}

// MigrateFile reads one configuration file with the rules of LoadFile and
// migrates it. It resolves no credential.
func MigrateFile(path string) ([]byte, []MigrationChange, error) {
	raw, err := readConfigFile(path)
	if err != nil {
		return nil, nil, err
	}
	return Migrate(raw)
}

// mappingValue gives the value node of one key in a mapping node, or nil when
// the node is not a mapping or the key is absent.
func mappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}
