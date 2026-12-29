package evidence

import (
	"reflect"
	"strings"
)

// AttributeSchemaVersion is the version of the attribute schemas that this
// build enforces. A schema change that removes or renames a key, or that
// changes a value shape, is a breaking change and needs a new version with a
// major release. An added key is additive and keeps the version.
const AttributeSchemaVersion = 1

// AttrShape is the permitted value shape of one attribute key.
type AttrShape int

const (
	// ShapeString permits a string value.
	ShapeString AttrShape = iota
	// ShapeBool permits a boolean value.
	ShapeBool
	// ShapeNumber permits any integer or floating-point value.
	ShapeNumber
	// ShapeStringList permits a list whose elements are all strings.
	ShapeStringList
	// ShapeStringMap permits a map whose values are all strings. The keys are
	// dynamic, such as label names that the adapter already allowlisted.
	ShapeStringMap
	// ShapeObject permits a nested map filtered by the Fields of the rule.
	ShapeObject
	// ShapeList permits a list whose elements are filtered by the Elem rule.
	ShapeList
)

// AttrRule is the contract of one attribute key.
type AttrRule struct {
	Shape AttrShape
	// Upstream marks a value that the upstream source controls. A false value
	// marks a server-derived field, such as a count or a coverage marker.
	// The filter never reads this field. It is descriptive metadata for the
	// provenance column of the attribute schema tables, not an enforced rule.
	Upstream bool
	// Prefix allows every key that starts with the rule key. The rest of the
	// key is dynamic, such as a label name after "label_". An exact key
	// always wins over a prefix rule.
	Prefix bool
	// Fields gives the nested rules of a ShapeObject value.
	Fields map[string]AttrRule
	// Elem gives the element rule of a ShapeList value.
	Elem *AttrRule
}

// AttributeSchema is the versioned contract of the attributes of one evidence
// kind of one source kind.
type AttributeSchema struct {
	Version int
	Rules   map[string]AttrRule
}

// FilterAttributes applies one schema to an attribute map. It returns a deep
// copy that holds only the documented keys with documented value shapes, and
// the number of omitted keys. An omitted key is counted once, whatever its
// depth. The result never names an omitted key or value, so a caller can
// report the count without printing sensitive data. The result shares no
// mutable state with the input.
func FilterAttributes(schema AttributeSchema, attrs map[string]any) (map[string]any, int) {
	if attrs == nil {
		return nil, 0
	}
	out := make(map[string]any, len(attrs))
	omitted := 0
	for key, value := range attrs {
		rule, ok := lookupRule(schema.Rules, key)
		if !ok {
			omitted++
			continue
		}
		kept, count, ok := filterValue(rule, value)
		if !ok {
			omitted++
			continue
		}
		out[key] = kept
		omitted += count
	}
	return out, omitted
}

// lookupRule gives the rule of one key. An exact key wins over a prefix rule.
// Among the prefix rules, the longest matching prefix wins.
func lookupRule(rules map[string]AttrRule, key string) (AttrRule, bool) {
	if rule, ok := rules[key]; ok {
		return rule, true
	}
	best := ""
	var found AttrRule
	for candidate, rule := range rules {
		if !rule.Prefix || !strings.HasPrefix(key, candidate) {
			continue
		}
		if len(candidate) > len(best) {
			best = candidate
			found = rule
		}
	}
	if best == "" {
		return AttrRule{}, false
	}
	return found, true
}

// filterValue checks one value against its rule. It returns the deep-copied
// value, the number of nested omissions, and whether the value keeps its key.
func filterValue(rule AttrRule, value any) (any, int, bool) {
	switch rule.Shape {
	case ShapeString:
		if _, ok := value.(string); !ok {
			return nil, 0, false
		}
		return value, 0, true
	case ShapeBool:
		if _, ok := value.(bool); !ok {
			return nil, 0, false
		}
		return value, 0, true
	case ShapeNumber:
		if !isNumber(value) {
			return nil, 0, false
		}
		return value, 0, true
	case ShapeStringList:
		return filterStringList(value)
	case ShapeStringMap:
		return filterStringMap(value)
	case ShapeObject:
		return filterObject(rule.Fields, value)
	case ShapeList:
		return filterList(rule, value)
	}
	return nil, 0, false
}

// isNumber reports an integer or floating-point value of any width.
func isNumber(value any) bool {
	if value == nil {
		return false
	}
	switch reflect.TypeOf(value).Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	}
	return false
}

// filterStringList keeps a list whose elements are all strings.
func filterStringList(value any) (any, int, bool) {
	switch list := value.(type) {
	case []string:
		out := make([]string, len(list))
		copy(out, list)
		return out, 0, true
	case []any:
		out := make([]any, 0, len(list))
		for _, element := range list {
			text, ok := element.(string)
			if !ok {
				return nil, 0, false
			}
			out = append(out, text)
		}
		return out, 0, true
	}
	return nil, 0, false
}

// filterStringMap keeps a map whose values are all strings. The keys stay
// dynamic, because the adapter allowlisted them before the map was built.
func filterStringMap(value any) (any, int, bool) {
	switch m := value.(type) {
	case map[string]string:
		out := make(map[string]string, len(m))
		for key, element := range m {
			out[key] = element
		}
		return out, 0, true
	case map[string]any:
		out := make(map[string]string, len(m))
		for key, element := range m {
			text, ok := element.(string)
			if !ok {
				return nil, 0, false
			}
			out[key] = text
		}
		return out, 0, true
	}
	return nil, 0, false
}

// filterObject filters a nested map by the Fields of its rule.
func filterObject(fields map[string]AttrRule, value any) (any, int, bool) {
	var attrs map[string]any
	switch m := value.(type) {
	case map[string]any:
		attrs = m
	case map[string]string:
		attrs = make(map[string]any, len(m))
		for key, element := range m {
			attrs[key] = element
		}
	default:
		return nil, 0, false
	}
	filtered, omitted := FilterAttributes(AttributeSchema{Rules: fields}, attrs)
	return filtered, omitted, true
}

// filterList filters each element of a list by the Elem rule of its rule. An
// element that does not match the element shape is omitted and counted.
func filterList(rule AttrRule, value any) (any, int, bool) {
	if rule.Elem == nil {
		return nil, 0, false
	}
	rv := reflect.ValueOf(value)
	if !rv.IsValid() || (rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array) {
		return nil, 0, false
	}
	out := make([]any, 0, rv.Len())
	omitted := 0
	for index := 0; index < rv.Len(); index++ {
		kept, count, ok := filterValue(*rule.Elem, rv.Index(index).Interface())
		if !ok {
			omitted++
			continue
		}
		out = append(out, kept)
		omitted += count
	}
	return out, omitted, true
}

// OmitAttributes removes every attribute of the item and returns the number
// of omitted top-level keys. The count never names a key or a value. The
// function takes no schema: the caller calls it for an item whose source kind
// or evidence kind has no registered schema.
func OmitAttributes(item *Item) int {
	if item == nil || item.Attributes == nil {
		return 0
	}
	omitted := len(item.Attributes)
	item.Attributes = nil
	return omitted
}
