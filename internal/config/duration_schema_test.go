package config

import (
	"encoding/json"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// durationPattern reports if a schema pattern describes a Go duration value.
// Each duration pattern names at least one time unit and starts with an
// optional sign. Another pattern, such as a host name or a CIDR, is not a
// duration pattern.
func durationPattern(pattern string) bool {
	return strings.HasPrefix(pattern, "^[-+]?") && strings.Contains(pattern, "m|h") ||
		strings.Contains(pattern, "(ms|s)")
}

// schemaPatterns walks the JSON Schema and returns each pattern under its
// property path. The walk keeps every duration pattern, also one that a later
// source adds.
func schemaPatterns(t *testing.T, value any, path string, out map[string]string) {
	t.Helper()
	switch node := value.(type) {
	case map[string]any:
		if raw, ok := node["pattern"].(string); ok && durationPattern(raw) {
			out[path] = raw
		}
		for key, child := range node {
			schemaPatterns(t, child, path+"/"+key, out)
		}
	case []any:
		for index, child := range node {
			schemaPatterns(t, child, path+"/"+strconv.Itoa(index), out)
		}
	}
}

func loadDurationPatterns(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile("../../config.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	patterns := map[string]string{}
	schemaPatterns(t, schema, "", patterns)
	if len(patterns) == 0 {
		t.Fatal("no duration pattern found in config.schema.json")
	}
	return patterns
}

// TestDurationPatternsMatchParser proves that each duration pattern of the
// JSON Schema accepts the values that time.ParseDuration accepts and refuses
// the others. The parser is the reference: the schema must not mark a valid
// configuration as an error, and must not accept a value that fails
// validation. The test reads the pattern from config.schema.json, so an edit
// of one side alone fails. TestDurationPatternMatchesParserOnShortStrings
// proves the same rule on every short string of the duration alphabet.
func TestDurationPatternsMatchParser(t *testing.T) {
	patterns := loadDurationPatterns(t)
	tests := []struct {
		value string
		valid bool
	}{
		{"0", true},
		{"+0", true},
		{"-0", true},
		{"200ms", true},
		{"1.5s", true},
		{"0.5s", true},
		{".5s", true},
		{"1.s", true},
		{"1h30m", true},
		{"2m45.5s", true},
		{"10000us", true},
		{"1µs", true},
		{"1μs", true},
		{"720h", true},
		{"-1.5h", true},
		{"10ms", true},
		{"", false},
		{"5", false},
		{"1.5", false},
		{"1d", false},
		{"ms", false},
		{"s", false},
		{"1 m", false},
		{" 1s", false},
		{"1s ", false},
		{"1h 30m", false},
		{"1.5S", false},
		{"1e3ms", false},
		{"++1s", false},
		{"1h30", false},
		{"10ms garbage", false},
		{"00", false},
		{"000", false},
		{"1s0", false},
		{"0h0", false},
		{"0.0s", true},
		{"0s", true},
		{"-.5s", true},
	}
	for path, raw := range patterns {
		pattern, err := regexp.Compile(raw)
		if err != nil {
			t.Errorf("%s: invalid pattern %q: %v", path, raw, err)
			continue
		}
		for _, tc := range tests {
			_, parseErr := time.ParseDuration(tc.value)
			parserValid := parseErr == nil
			schemaValid := pattern.MatchString(tc.value)
			if schemaValid != parserValid || parserValid != tc.valid {
				t.Errorf("%s value %q: schema=%v parser=%v want=%v pattern=%s",
					path, tc.value, schemaValid, parserValid, tc.valid, raw)
			}
		}
	}
}

// TestDurationPatternMatchesParserOnShortStrings proves the rule of
// TestDurationPatternsMatchParser on every string of one to five characters
// from the alphabet of a duration. It catches a shape that the table misses,
// for example a second leading zero.
func TestDurationPatternMatchesParserOnShortStrings(t *testing.T) {
	patterns := loadDurationPatterns(t)
	const alphabet = "01.+-smh"
	for name, pattern := range patterns {
		compiled, err := regexp.Compile(pattern)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		checked, mismatches := 0, 0
		var failures []string
		level := []string{""}
		for length := 1; length <= 5; length++ {
			next := make([]string, 0, len(level)*len(alphabet))
			for _, prefix := range level {
				for _, letter := range alphabet {
					next = append(next, prefix+string(rune(letter)))
				}
			}
			level = next
			for _, value := range level {
				_, parseErr := time.ParseDuration(value)
				parserValid := parseErr == nil
				schemaValid := compiled.MatchString(value)
				checked++
				if schemaValid != parserValid {
					mismatches++
					if len(failures) < 10 {
						failures = append(failures, strconv.Quote(value)+" schema="+
							strconv.FormatBool(schemaValid)+" parser="+strconv.FormatBool(parserValid))
					}
				}
			}
		}
		if mismatches > 0 {
			t.Errorf("%s: the schema and the parser differ on %d of %d short strings: %s",
				name, mismatches, checked, strings.Join(failures, ", "))
		}
	}
}

// TestDurationPatternsUseOneSyntax proves that the schema documents one
// duration syntax for each duration field and that the syntax has no
// whole-second restriction.
func TestDurationPatternsUseOneSyntax(t *testing.T) {
	patterns := loadDurationPatterns(t)
	var first, firstName string
	for name, pattern := range patterns {
		if firstName == "" {
			first, firstName = pattern, name
			continue
		}
		if pattern != first {
			t.Errorf("duration syntax differs: %s has %q, %s has %q", firstName, first, name, pattern)
		}
	}
	if strings.Contains(first, "(ms|s)") && !strings.Contains(first, "ns|us") {
		t.Errorf("duration pattern %q accepts whole milliseconds or seconds only", first)
	}
}

// TestDurationRangeIsUnchanged proves that the schema still states the same
// accepts and that the parser still enforces the same bounds. A wider syntax
// pattern must not widen the accepted range.
func TestDurationRangeIsUnchanged(t *testing.T) {
	raw, err := os.ReadFile("../../config.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, statement := range []string{
		"Use 10ms through 5s. The default is 200ms.",
		"Use 10ms through 30s and at least base_delay. The default is 1500ms.",
		"Use 100ms through 30s. The default is 2s.",
	} {
		if !strings.Contains(text, statement) {
			t.Errorf("config.schema.json does not state the retry range %q", statement)
		}
	}
	var value time.Duration
	tests := []struct {
		raw  string
		want string
	}{
		{"1.5s", ""},
		{"10ms", ""},
		{"5s", ""},
		{"9ms", "must be between 10ms and 5s"},
		{"5001ms", "must be between 10ms and 5s"},
		{"1h", "must be between 10ms and 5s"},
	}
	for _, tc := range tests {
		got := parseBoundedDuration(tc.raw, &value, 10*time.Millisecond, 5*time.Second)
		if got != tc.want {
			t.Errorf("parseBoundedDuration(%q)=%q, want %q", tc.raw, got, tc.want)
		}
	}
}
