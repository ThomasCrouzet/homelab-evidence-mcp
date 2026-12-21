package config

import (
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// hiddenName replaces an unknown key or an invalid name in an error. An
// operator can write a secret in that place by mistake.
const hiddenName = "[REDACTED]"

// maxYAMLErrorBytes bounds the text of one YAML error. It holds the permitted
// keys of the largest block.
const maxYAMLErrorBytes = 2000

var (
	yamlScalarRe       = regexp.MustCompile("(?s)!\\S*\\s+('[^']*'|\"[^\"]*\"|`.*?`( into))")
	yamlAnchorRe       = regexp.MustCompile(`(?s)anchor '.*'( referenced| value contains itself)`)
	yamlMapKeyRe       = regexp.MustCompile(`(?s)invalid map key: .*`)
	yamlUnknownFieldRe = regexp.MustCompile(`(?s)^line (\d+): field (.*) not found in type (\S+)$`)
	yamlDuplicateKeyRe = regexp.MustCompile(`(?s)^line (\d+): mapping key (".*") already defined at line (\d+)$`)
	// plainHeaderRe matches a header name of plain words. Another valid header
	// name can be a misplaced secret.
	plainHeaderRe = regexp.MustCompile(`^[A-Za-z]{1,20}(-[A-Za-z]{1,20}){0,5}$`)
)

// yamlKey is one mapping key of the document. Path names the mapping that holds
// the key. It contains only known keys, valid source names, and list positions.
type yamlKey struct {
	line int
	name string
	path string
}

// yamlKeys lists the keys of the first document. It finds the position of a key
// that an error must not repeat. An unreadable document gives no keys.
type yamlKeys []yamlKey

func readYAMLKeys(raw []byte) yamlKeys {
	var document yaml.Node
	if err := yaml.Unmarshal(raw, &document); err != nil || len(document.Content) == 0 {
		return nil
	}
	known := map[string]bool{}
	for _, keys := range permittedKeys() {
		for _, key := range keys {
			known[key] = true
		}
	}
	var found yamlKeys
	var walk func(node *yaml.Node, path string)
	walk = func(node *yaml.Node, path string) {
		switch node.Kind {
		case yaml.SequenceNode:
			for index, entry := range node.Content {
				walk(entry, fmt.Sprintf("%s[%d]", path, index))
			}
		case yaml.MappingNode:
			for index := 0; index+1 < len(node.Content); index += 2 {
				key := node.Content[index]
				found = append(found, yamlKey{key.Line, key.Value, path})
				name := hiddenName
				if known[key.Value] || path == "sources" && sourceNameRe.MatchString(key.Value) {
					name = key.Value
				}
				walk(node.Content[index+1], strings.TrimPrefix(path+"."+name, "."))
			}
		}
	}
	walk(document.Content[0], "")
	return found
}

// position gives the mapping that holds the key at the line.
func (k yamlKeys) position(line int, name string) (string, bool) {
	for _, key := range k {
		if key.line == line && key.name == name {
			return key.path, true
		}
	}
	return "", false
}

// line gives the line of a key in the mapping at the path as a message prefix.
func (k yamlKeys) line(path, name string) string {
	for _, key := range k {
		if key.path == path && key.name == name {
			return fmt.Sprintf("line %d: ", key.line)
		}
	}
	return ""
}

// headerError places a header problem. It repeats only a plain header name.
func (k yamlKeys) headerError(source, header, message string) ValidationError {
	path := "sources." + source + ".headers"
	if plainHeaderRe.MatchString(header) {
		return ValidationError{path + "." + header, message}
	}
	return ValidationError{path + "." + hiddenName, k.line(path, header) + message}
}

// permittedKeys gives the YAML keys of each configuration block by the type
// name that a decoder error contains.
func permittedKeys() map[string][]string {
	keys := map[string][]string{"config.fileServiceSources": BindingKinds()}
	blocks := []any{
		fileConfig{}, fileLimits{}, fileAudit{}, fileTLS{}, fileSource{}, fileRetry{},
		fileService{}, fileHost{}, fileDependencyGroup{}, fileRedact{},
	}
	for _, kind := range BindingKinds() {
		blocks = append(blocks, bindingCodecs[kind].NewFileBinding())
	}
	for _, block := range blocks {
		blockType := reflect.Indirect(reflect.ValueOf(block)).Type()
		for index := range blockType.NumField() {
			key, _, _ := strings.Cut(blockType.Field(index).Tag.Get("yaml"), ",")
			keys[blockType.String()] = append(keys[blockType.String()], key)
		}
	}
	return keys
}

// yamlErrorText describes a YAML error without an unknown key, an invalid name,
// an anchor, or a value of the document.
func yamlErrorText(err error, raw []byte) string {
	text := err.Error()
	var typeErr *yaml.TypeError
	if errors.As(err, &typeErr) {
		keys, permitted := readYAMLKeys(raw), permittedKeys()
		lines := make([]string, len(typeErr.Errors))
		for index, line := range typeErr.Errors {
			lines[index] = keys.describe(line, permitted)
		}
		text = "yaml: unmarshal errors:\n  " + strings.Join(lines, "\n  ")
	}
	text = yamlScalarRe.ReplaceAllString(text, "!!value "+hiddenName+"$2")
	text = strings.TrimSuffix(yamlAnchorRe.ReplaceAllString(text, "anchor "+hiddenName+"$1"), " referenced")
	text = yamlMapKeyRe.ReplaceAllString(text, "invalid map key")
	if eng, buildErr := redaction.New(nil); buildErr == nil {
		text, _ = eng.Apply(text)
	}
	text = redaction.SanitizeControl(text)
	text, _ = redaction.Truncate(text, maxYAMLErrorBytes)
	return text
}

// describe rewrites one decoder error that repeats a key. It removes a block
// from permitted after it lists the keys, so one error lists them once.
func (k yamlKeys) describe(text string, permitted map[string][]string) string {
	where := func(line, name string) (path, place string) {
		number, _ := strconv.Atoi(line)
		path, ok := k.position(number, name)
		switch {
		case !ok:
			return path, ""
		case path == "":
			return path, " at the top level"
		}
		return path, " in " + path
	}
	if match := yamlUnknownFieldRe.FindStringSubmatch(text); match != nil {
		_, place := where(match[1], match[2])
		text = fmt.Sprintf("line %s: unknown key%s", match[1], place)
		if keys := permitted[match[3]]; len(keys) > 0 {
			delete(permitted, match[3])
			text += "; permitted keys: " + strings.Join(keys, ", ")
		}
		return text
	}
	if match := yamlDuplicateKeyRe.FindStringSubmatch(text); match != nil {
		name, err := strconv.Unquote(match[2])
		if err != nil {
			return fmt.Sprintf("line %s: mapping key already defined at line %s", match[1], match[3])
		}
		path, place := where(match[1], name)
		if path == "sources" && sourceNameRe.MatchString(name) {
			return text
		}
		for _, keys := range permittedKeys() {
			for _, key := range keys {
				if key == name {
					return text
				}
			}
		}
		return fmt.Sprintf("line %s: mapping key %s%s already defined at line %s", match[1], hiddenName, place, match[3])
	}
	return text
}
