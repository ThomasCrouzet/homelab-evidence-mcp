package mcpserver

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

// reasonEnumOfSchema gives every value of a property named reason in one
// output schema. The server sends this vocabulary to the client, and the SDK
// refuses a response that carries another value.
func reasonEnumOfSchema(schema *jsonschema.Schema, seen map[*jsonschema.Schema]bool, values map[string]bool) {
	if schema == nil || seen[schema] {
		return
	}
	seen[schema] = true
	for name, property := range schema.Properties {
		if name == "reason" {
			for _, value := range property.Enum {
				if text, ok := value.(string); ok {
					values[text] = true
				}
			}
		}
		reasonEnumOfSchema(property, seen, values)
	}
	reasonEnumOfSchema(schema.Items, seen, values)
	for _, definition := range schema.Defs {
		reasonEnumOfSchema(definition, seen, values)
	}
	for _, definition := range schema.Definitions {
		reasonEnumOfSchema(definition, seen, values)
	}
}

// responseReasonEnum gives the reason vocabulary of every response schema.
func responseReasonEnum(t *testing.T) map[string]bool {
	t.Helper()
	values := make(map[string]bool)
	for _, schema := range []*jsonschema.Schema{
		mustOutputSchema[ServiceStatusOut](),
		mustOutputSchema[IncidentContextOut](),
		mustOutputSchema[SearchLogsOut](),
		mustOutputSchema[FailedCronsOut](),
		scopedIncidentSchema(),
	} {
		reasonEnumOfSchema(schema, make(map[*jsonschema.Schema]bool), values)
	}
	return values
}

// adapterReasonPattern matches the reason field of an adapter error.
var adapterReasonPattern = regexp.MustCompile(`reason:\s*"([a-z_]+)"`)

// adapterReasonMethodPattern matches a Reason method that computes its code,
// so the pattern keeps the body of the method alone.
var adapterReasonMethodPattern = regexp.MustCompile(`(?s)func \([^)]*\) Reason\(\) string \{\n(.*?)\n\}`)

// adapterReasonCodePattern matches a returned reason inside a Reason method.
var adapterReasonCodePattern = regexp.MustCompile(`return\s+"([a-z_]+)"`)

// adapterReasonCodes gives every reason that an adapter can report. The
// adapter sources are the source of truth, because reasonForError passes an
// adapter code through without a list of its own.
func adapterReasonCodes(t *testing.T) map[string]bool {
	t.Helper()
	files, err := filepath.Glob("../../internal/adapters/*/*.go")
	if err != nil {
		t.Fatal(err)
	}
	codes := make(map[string]bool)
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range adapterReasonPattern.FindAllStringSubmatch(string(body), -1) {
			codes[match[1]] = true
		}
		for _, method := range adapterReasonMethodPattern.FindAllStringSubmatch(string(body), -1) {
			for _, match := range adapterReasonCodePattern.FindAllStringSubmatch(method[1], -1) {
				codes[match[1]] = true
			}
		}
	}
	if len(codes) == 0 {
		t.Fatal("no adapter reason code found")
	}
	return codes
}

// TestReasonVocabCoversEveryAdapterCode proves that the reason enum of the
// response schemas holds every code that an adapter can report. A missing
// value makes the client reject the whole response.
func TestReasonVocabCoversEveryAdapterCode(t *testing.T) {
	enum := responseReasonEnum(t)
	for _, code := range sortedKeys(adapterReasonCodes(t)) {
		if !enum[code] {
			t.Fatalf("the reason enum does not hold %q, which an adapter can report", code)
		}
	}
	// A reason that the server writes into a response belongs to the enum.
	for _, code := range sortedKeys(serverReasonCodes(t)) {
		if !enum[code] {
			t.Fatalf("the reason enum does not hold %q, which the server writes", code)
		}
	}
}

// sortedKeys gives the keys of a set in order.
func sortedKeys(values map[string]bool) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// serverReasonCodePattern matches a reason that the server writes into an
// outcome, as in Reason: "no_binding".
var serverReasonCodePattern = regexp.MustCompile(`Reason:\s+"([a-z_]+)"`)

// serverReasonCodes gives every reason that the server writes into an outcome.
func serverReasonCodes(t *testing.T) map[string]bool {
	t.Helper()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	codes := make(map[string]bool)
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range serverReasonCodePattern.FindAllStringSubmatch(string(body), -1) {
			codes[match[1]] = true
		}
	}
	return codes
}
