package mcpserver

import (
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"testing"
)

func dig(t *testing.T, v any, path ...string) any {
	t.Helper()
	cur := v
	for _, key := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("%v: not an object", path)
		}
		cur, ok = m[key]
		if !ok {
			t.Fatalf("%v: key %q is missing", path, key)
		}
	}
	return cur
}

func keysOf(t *testing.T, v any, path ...string) []string {
	t.Helper()
	m, ok := dig(t, v, path...).(map[string]any)
	if !ok {
		t.Fatalf("%v: not an object", path)
	}
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func stringsOf(t *testing.T, v any, path ...string) []string {
	t.Helper()
	raw, ok := dig(t, v, path...).([]any)
	if !ok {
		t.Fatalf("%v: not an array", path)
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		text, ok := item.(string)
		if !ok {
			t.Fatalf("%v: not a string list", path)
		}
		out = append(out, text)
	}
	sort.Strings(out)
	return out
}

// TestConfigSchemaListsEveryRegisteredKind fails when a registered kind has no
// entry in config.schema.json, or when the schema keeps an unregistered kind.
func TestConfigSchemaListsEveryRegisteredKind(t *testing.T) {
	raw, err := os.ReadFile("../../config.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(builtinCatalog().Kinds()))
	for _, kind := range builtinCatalog().Kinds() {
		names = append(names, string(kind.Name))
	}
	sort.Strings(names)

	got := keysOf(t, doc, "properties", "services", "items", "properties", "sources", "properties")
	if !reflect.DeepEqual(got, names) {
		t.Fatalf("schema binding kinds %v, registered kinds %v", got, names)
	}
	allow := stringsOf(t, doc, "properties", "sources", "additionalProperties", "properties", "kind", "enum")
	if !reflect.DeepEqual(allow, names) {
		t.Fatalf("schema kind enum %v, registered kinds %v", allow, names)
	}
}

// TestServiceSchemaExposesEverySourceShape fails when the binding shape of a
// registered kind and the keys of its strict parser are different.
func TestServiceSchemaExposesEverySourceShape(t *testing.T) {
	raw, err := os.ReadFile("../../config.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for _, kind := range builtinCatalog().Kinds() {
		path := []string{"properties", "services", "items", "properties", "sources", "properties", string(kind.Name)}
		shape, ok := dig(t, doc, path...).(map[string]any)
		if !ok {
			t.Fatalf("kind %s: no schema entry", kind.Name)
		}
		if shape["additionalProperties"] != false {
			t.Fatalf("kind %s: unknown keys are allowed", kind.Name)
		}
		required, ok := shape["required"].([]any)
		if !ok || len(required) == 0 {
			t.Fatalf("kind %s: no required key", kind.Name)
		}
		next := append(append([]string{}, path...), "properties")
		props := keysOf(t, doc, next...)
		var keys []string
		for _, field := range reflect.VisibleFields(reflect.TypeOf(kind.Binding.NewFileBinding()).Elem()) {
			keys = append(keys, field.Tag.Get("yaml"))
		}
		sort.Strings(keys)
		if !reflect.DeepEqual(props, keys) {
			t.Fatalf("kind %s: schema keys %v, parser keys %v", kind.Name, props, keys)
		}
	}
}
