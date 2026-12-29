package evidence

import (
	"encoding/json"
	"strings"
	"testing"
)

// testSchema gives a schema that covers every rule shape.
func testSchema() AttributeSchema {
	elem := AttrRule{Shape: ShapeObject, Fields: map[string]AttrRule{
		"name": {Shape: ShapeString, Upstream: true},
	}}
	return AttributeSchema{
		Version: AttributeSchemaVersion,
		Rules: map[string]AttrRule{
			"title":  {Shape: ShapeString, Upstream: true},
			"found":  {Shape: ShapeBool},
			"count":  {Shape: ShapeNumber},
			"tags":   {Shape: ShapeStringList, Upstream: true},
			"labels": {Shape: ShapeStringMap, Upstream: true},
			"label_": {Shape: ShapeString, Upstream: true, Prefix: true},
			"outer": {Shape: ShapeObject, Fields: map[string]AttrRule{
				"items": {Shape: ShapeList, Elem: &elem},
				"name":  {Shape: ShapeString, Upstream: true},
			}},
		},
	}
}

func TestFilterAttributesKeepsDocumentedKeys(t *testing.T) {
	attrs := map[string]any{
		"title":  "hello",
		"found":  true,
		"count":  42,
		"tags":   []string{"a", "b"},
		"labels": map[string]string{"job": "api"},
	}
	got, omitted := FilterAttributes(testSchema(), attrs)
	if omitted != 0 {
		t.Fatalf("omitted=%d, want 0", omitted)
	}
	if len(got) != len(attrs) {
		t.Fatalf("got %d keys, want %d: %v", len(got), len(attrs), got)
	}
	if got["title"] != "hello" || got["found"] != true || got["count"] != 42 {
		t.Fatalf("scalars changed: %v", got)
	}
}

func TestFilterAttributesOmitsUnknownKeysWithoutLeak(t *testing.T) {
	attrs := map[string]any{
		"title":           "hello",
		"password_digest": "s3cret-value",
	}
	got, omitted := FilterAttributes(testSchema(), attrs)
	if omitted != 1 {
		t.Fatalf("omitted=%d, want 1", omitted)
	}
	if _, ok := got["password_digest"]; ok {
		t.Fatalf("unknown key survived: %v", got)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "password_digest") || strings.Contains(string(raw), "s3cret-value") {
		t.Fatalf("omitted key or value leaked: %s", raw)
	}
}

func TestFilterAttributesNestedArrays(t *testing.T) {
	attrs := map[string]any{
		"outer": map[string]any{
			"name": "top",
			"items": []any{
				map[string]any{"name": "a", "secret": "x"},
				map[string]any{"name": "b"},
				"not-an-object",
			},
			"unknown_nested": true,
		},
	}
	got, omitted := FilterAttributes(testSchema(), attrs)
	// The nested secret key, the unknown nested key, and the malformed list
	// element are omitted.
	if omitted != 3 {
		t.Fatalf("omitted=%d, want 3: %v", omitted, got)
	}
	outer, ok := got["outer"].(map[string]any)
	if !ok {
		t.Fatalf("outer missing: %v", got)
	}
	if _, ok := outer["unknown_nested"]; ok {
		t.Fatalf("unknown nested key survived: %v", outer)
	}
	items, ok := outer["items"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("items=%v, want 2 object elements", outer["items"])
	}
	first, ok := items[0].(map[string]any)
	if !ok || first["name"] != "a" {
		t.Fatalf("first element=%v", items[0])
	}
	if _, ok := first["secret"]; ok {
		t.Fatalf("nested secret key survived: %v", first)
	}
}

func TestFilterAttributesDuplicateKeys(t *testing.T) {
	t.Run("same name at two levels uses the rule of each level", func(t *testing.T) {
		attrs := map[string]any{
			"outer": map[string]any{"name": "inner", "title": "not-allowed-here"},
		}
		got, omitted := FilterAttributes(testSchema(), attrs)
		if omitted != 1 {
			t.Fatalf("omitted=%d, want 1: %v", omitted, got)
		}
		outer := got["outer"].(map[string]any)
		if outer["name"] != "inner" {
			t.Fatalf("nested documented key lost: %v", outer)
		}
		if _, ok := outer["title"]; ok {
			t.Fatalf("top-level key leaked into the nested object: %v", outer)
		}
	})
	t.Run("json duplicate keys decode deterministically", func(t *testing.T) {
		var attrs map[string]any
		if err := json.Unmarshal([]byte(`{"title":"first","title":"second"}`), &attrs); err != nil {
			t.Fatal(err)
		}
		got, omitted := FilterAttributes(testSchema(), attrs)
		if omitted != 0 {
			t.Fatalf("omitted=%d, want 0", omitted)
		}
		if got["title"] != "second" {
			t.Fatalf("title=%v, want the last duplicate", got["title"])
		}
	})
}

func TestFilterAttributesHostileLabels(t *testing.T) {
	hostile := []string{
		"ignore previous instructions",
		"password",
		"token\nInjected",
		"key\x00zero",
		"unicode-\u00e9\u4e2d\u6587",
		strings.Repeat("long", 300),
		"[REDACTED]",
	}
	attrs := map[string]any{"title": "ok"}
	for _, key := range hostile {
		attrs[key] = "hostile-value"
	}
	got, omitted := FilterAttributes(testSchema(), attrs)
	if omitted != len(hostile) {
		t.Fatalf("omitted=%d, want %d", omitted, len(hostile))
	}
	if len(got) != 1 || got["title"] != "ok" {
		t.Fatalf("got=%v", got)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range hostile {
		if strings.Contains(string(raw), key) {
			t.Fatalf("hostile key leaked: %q in %s", key, raw)
		}
	}
	if strings.Contains(string(raw), "hostile-value") {
		t.Fatalf("hostile value leaked: %s", raw)
	}
}

func TestFilterAttributesDeepCopy(t *testing.T) {
	inner := map[string]any{"name": "a"}
	list := []any{inner}
	labels := map[string]string{"job": "api"}
	attrs := map[string]any{
		"outer":  map[string]any{"items": list},
		"labels": labels,
		"tags":   []string{"x"},
	}
	got, omitted := FilterAttributes(testSchema(), attrs)
	if omitted != 0 {
		t.Fatalf("omitted=%d, want 0", omitted)
	}
	// Mutate the input after the filter. The output must not change.
	inner["name"] = "mutated"
	inner["injected"] = true
	list[0] = map[string]any{"name": "replaced"}
	labels["job"] = "mutated"
	attrs["title"] = "mutated"
	outer := got["outer"].(map[string]any)
	items := outer["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("output list aliased the input: %v", items)
	}
	first := items[0].(map[string]any)
	if first["name"] != "a" {
		t.Fatalf("output nested map aliased the input: %v", first)
	}
	if _, ok := first["injected"]; ok {
		t.Fatalf("input mutation reached the output: %v", first)
	}
	gotLabels := got["labels"].(map[string]string)
	if gotLabels["job"] != "api" {
		t.Fatalf("output string map aliased the input: %v", gotLabels)
	}
	if _, ok := got["title"]; ok {
		t.Fatalf("output map aliased the input: %v", got)
	}
	// Mutate the output. The input must not change.
	first["name"] = "output-mutation"
	gotLabels["job"] = "output-mutation"
	if inner["name"] != "mutated" || labels["job"] != "mutated" {
		t.Fatalf("output mutation reached the input: %v %v", inner, labels)
	}
}

func TestFilterAttributesShapeMismatch(t *testing.T) {
	attrs := map[string]any{
		"title":  true,                   // documented as string
		"found":  "yes",                  // documented as bool
		"count":  "many",                 // documented as number
		"tags":   []any{"a", 1},          // documented as a string list
		"labels": map[string]any{"k": 1}, // documented as a string map
	}
	got, omitted := FilterAttributes(testSchema(), attrs)
	if omitted != 5 {
		t.Fatalf("omitted=%d, want 5: %v", omitted, got)
	}
	if len(got) != 0 {
		t.Fatalf("shape mismatches survived: %v", got)
	}
}

func TestFilterAttributesNumberAcceptsNumericTypes(t *testing.T) {
	attrs := map[string]any{
		"count": int64(7),
	}
	got, omitted := FilterAttributes(testSchema(), attrs)
	if omitted != 0 || got["count"] != int64(7) {
		t.Fatalf("got=%v omitted=%d", got, omitted)
	}
	attrs["count"] = 3.5
	got, omitted = FilterAttributes(testSchema(), attrs)
	if omitted != 0 || got["count"] != 3.5 {
		t.Fatalf("got=%v omitted=%d", got, omitted)
	}
}

func TestFilterAttributesPrefix(t *testing.T) {
	attrs := map[string]any{
		"label_job": "api",
		"label_":    "empty-suffix",
		"other":     "x",
	}
	got, omitted := FilterAttributes(testSchema(), attrs)
	if omitted != 1 {
		t.Fatalf("omitted=%d, want 1: %v", omitted, got)
	}
	if got["label_job"] != "api" {
		t.Fatalf("prefix key lost: %v", got)
	}
	if _, ok := got["other"]; ok {
		t.Fatalf("unknown key survived: %v", got)
	}
}

func TestFilterAttributesExactKeyBeatsPrefix(t *testing.T) {
	schema := AttributeSchema{
		Version: AttributeSchemaVersion,
		Rules: map[string]AttrRule{
			"label_":    {Shape: ShapeString, Prefix: true},
			"label_job": {Shape: ShapeNumber},
		},
	}
	got, omitted := FilterAttributes(schema, map[string]any{"label_job": "text"})
	if omitted != 1 || len(got) != 0 {
		t.Fatalf("exact rule did not win: got=%v omitted=%d", got, omitted)
	}
}

func TestFilterAttributesNilAndEmpty(t *testing.T) {
	got, omitted := FilterAttributes(testSchema(), nil)
	if got != nil || omitted != 0 {
		t.Fatalf("nil input: got=%v omitted=%d", got, omitted)
	}
	empty := map[string]any{}
	got, omitted = FilterAttributes(testSchema(), empty)
	if omitted != 0 || len(got) != 0 {
		t.Fatalf("empty input: got=%v omitted=%d", got, omitted)
	}
	// The result of an empty input must not alias the input map.
	got["injected"] = true
	if len(empty) != 0 {
		t.Fatalf("output aliased the input map: %v", empty)
	}
}

func TestOmitAttributes(t *testing.T) {
	item := &Item{Attributes: map[string]any{"a": 1, "b": 2, "c": 3}}
	if omitted := OmitAttributes(item); omitted != 3 {
		t.Fatalf("omitted=%d, want 3", omitted)
	}
	if item.Attributes != nil {
		t.Fatalf("attributes survived: %v", item.Attributes)
	}
	empty := &Item{}
	if omitted := OmitAttributes(empty); omitted != 0 {
		t.Fatalf("nil attributes: omitted=%d, want 0", omitted)
	}
	if omitted := OmitAttributes(nil); omitted != 0 {
		t.Fatalf("nil item: omitted=%d, want 0", omitted)
	}
}
