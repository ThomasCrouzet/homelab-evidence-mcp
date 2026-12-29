package evidence

import (
	"testing"
	"time"
)

// TestCachePreservesAllowlistDecisions stores an item after the allowlist
// filtered it, and reads it back. The cache read must keep the same
// attributes and the same omission count.
func TestCachePreservesAllowlistDecisions(t *testing.T) {
	schema := AttributeSchema{
		Version: AttributeSchemaVersion,
		Rules: map[string]AttrRule{
			"state": {Shape: ShapeString, Upstream: true},
			"found": {Shape: ShapeBool},
		},
	}
	item := Item{
		ID:         "ev-1",
		Source:     SourceDocker,
		Kind:       KindContainer,
		ObservedAt: time.Now().UTC(),
		Attributes: map[string]any{
			"state":  "running",
			"found":  true,
			"secret": "do-not-store",
		},
	}
	filtered, omitted := FilterAttributes(schema, item.Attributes)
	item.Attributes = filtered
	item.AttributesOmitted = omitted

	cache := NewCache(time.Minute, 16, DefaultCacheMaxBytes)
	cache.Put(item)

	got, ok := cache.Get("ev-1")
	if !ok {
		t.Fatal("cache miss")
	}
	if got.AttributesOmitted != 1 {
		t.Fatalf("AttributesOmitted=%d, want 1", got.AttributesOmitted)
	}
	if len(got.Attributes) != 2 || got.Attributes["state"] != "running" || got.Attributes["found"] != true {
		t.Fatalf("attributes changed across the cache: %v", got.Attributes)
	}
	if _, ok := got.Attributes["secret"]; ok {
		t.Fatalf("omitted key reached the cache read: %v", got.Attributes)
	}
	// A cache read gives a defensive copy. A mutation of the read item must
	// not change the stored item.
	got.Attributes["state"] = "mutated"
	again, ok := cache.Get("ev-1")
	if !ok {
		t.Fatal("cache miss on the second read")
	}
	if again.Attributes["state"] != "running" {
		t.Fatalf("stored item changed through a read copy: %v", again.Attributes)
	}
	if again.AttributesOmitted != 1 {
		t.Fatalf("AttributesOmitted=%d on the second read, want 1", again.AttributesOmitted)
	}
}
