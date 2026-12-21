// Package redactcheck evaluates redaction rules against sanitized cases.
//
// The package is offline by design. It reads rules and cases from local files
// or standard input, makes no network request, and prints a case identifier or
// a rule index instead of a matched value.
package redactcheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Exit codes returned by Run. They stay stable so that a script can branch on
// them.
const (
	// ExitOK reports that every case passed.
	ExitOK = 0
	// ExitFailed reports that at least one assertion failed.
	ExitFailed = 1
	// ExitError reports a usage, input, or rule error. No case was evaluated.
	ExitError = 2
)

// Limits bound the work of one run. A case file cannot consume unbounded
// memory or time.
const (
	MaxCases      = 512
	MaxRules      = 128
	MaxInputBytes = 64 << 10
	MaxAssertions = 64
	MaxRuleRunes  = 4096
	MaxFileBytes  = 16 << 20
)

// caseID keeps an identifier on one line, so it cannot forge a result line.
var caseID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Rule is one entry of a rules file. The shape matches the redact key of the
// configuration file.
type Rule struct {
	Exact string `json:"exact"`
	Regex string `json:"regex"`
}

// Case is one sanitized test case.
//
// Input holds the hostile text. Removed holds values of which no part may
// survive redaction. Preserved holds benign values that must survive. ExpectRules
// holds rule indices that must match; it proves that a named rule, for example
// a custom regular expression, fires.
type Case struct {
	ID          string   `json:"id"`
	Input       string   `json:"input"`
	Removed     []string `json:"removed"`
	Preserved   []string `json:"preserved"`
	ExpectRules []int    `json:"expect_rules"`
}

// Suite is a cases file.
type Suite struct {
	Version int    `json:"version"`
	Cases   []Case `json:"cases"`
}

// Options selects the local inputs.
type Options struct {
	// CasesPath is a file path, or "-" for standard input. An empty value
	// reads standard input.
	CasesPath string
	// RulesPath is an optional rules file. An empty value uses the built-in
	// rules only.
	RulesPath string
	// Stdin supplies the cases when CasesPath is "-" or empty.
	Stdin io.Reader
}

// Run evaluates the suite and writes the report. It never writes a matched
// value.
func Run(opts Options, stdout, stderr io.Writer) int {
	engine, err := loadEngine(opts.RulesPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %s\n", err)
		return ExitError
	}
	suite, err := loadSuite(opts)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %s\n", err)
		return ExitError
	}
	configured, builtin := engine.RuleCounts()
	_, _ = fmt.Fprintf(stdout, "rules: %d configured, %d built-in\n", configured, builtin)
	failed := 0
	for _, testCase := range suite.Cases {
		problems := checkCase(engine, testCase)
		// A rule can match the identifier itself.
		id, _ := engine.Apply(testCase.ID)
		if len(problems) == 0 {
			_, _ = fmt.Fprintf(stdout, "case %s: ok\n", id)
			continue
		}
		failed++
		_, _ = fmt.Fprintf(stdout, "case %s: FAIL\n", id)
		for _, problem := range problems {
			_, _ = fmt.Fprintf(stdout, "  %s\n", problem)
		}
	}
	_, _ = fmt.Fprintf(stdout, "summary: %d cases, %d passed, %d failed\n",
		len(suite.Cases), len(suite.Cases)-failed, failed)
	if failed > 0 {
		return ExitFailed
	}
	return ExitOK
}

// checkCase gives one human-readable line for each failed assertion. A line
// carries an ordinal and rule indices, never a value.
//
// The server removes control characters before it applies the rules, so the
// check does the same. It reads the redaction mask instead of the output text:
// a value that is only partly redacted is absent from the output, but a part
// of it still leaks.
func checkCase(engine *redaction.Engine, testCase Case) []string {
	input := redaction.SanitizeControl(testCase.Input)
	matched := engine.MatchedRules(input)
	// visible[i] counts the bytes before i that redaction keeps.
	visible := make([]int, len(input)+1)
	for i, redacted := range engine.Mask(input) {
		visible[i+1] = visible[i]
		if !redacted {
			visible[i+1]++
		}
	}
	var problems []string
	for i, value := range testCase.Removed {
		found, leaked, _ := occurrences(input, value, visible)
		if !found {
			problems = append(problems, fmt.Sprintf(
				"removed %d: the value is absent from the input", i+1))
		} else if leaked {
			problems = append(problems, fmt.Sprintf(
				"removed %d: the value survives redaction (rules %s)",
				i+1, formatRules(matched)))
		}
	}
	for i, value := range testCase.Preserved {
		found, _, intact := occurrences(input, value, visible)
		if !found {
			problems = append(problems, fmt.Sprintf(
				"preserved %d: the value is absent from the input", i+1))
		} else if !intact {
			problems = append(problems, fmt.Sprintf(
				"preserved %d: redaction removed the value (rules %s)",
				i+1, formatRules(matched)))
		}
	}
	for i, index := range testCase.ExpectRules {
		if !slices.Contains(matched, index) {
			problems = append(problems, fmt.Sprintf(
				"expected %d: rule %d did not match (rules %s)",
				i+1, index, formatRules(matched)))
		}
	}
	return problems
}

// occurrences examines each occurrence of value in input. It reports that one
// exists, that one keeps at least one visible byte, and that one keeps all of
// its bytes.
func occurrences(input, value string, visible []int) (found, leaked, intact bool) {
	value = redaction.SanitizeControl(value)
	for start := 0; start+len(value) <= len(input); start++ {
		next := strings.Index(input[start:], value)
		if next < 0 {
			break
		}
		start += next
		kept := visible[start+len(value)] - visible[start]
		found = true
		leaked = leaked || kept > 0
		intact = intact || kept == len(value)
	}
	return found, leaked, intact
}

// formatRules renders rule indices. An empty list stays explicit.
func formatRules(indices []int) string {
	if len(indices) == 0 {
		return "none"
	}
	parts := make([]string, len(indices))
	for i, index := range indices {
		parts[i] = fmt.Sprintf("%d", index)
	}
	return strings.Join(parts, ",")
}

// loadEngine compiles the rules file. An invalid pattern gives an index only,
// because the pattern can contain a secret.
func loadEngine(path string) (*redaction.Engine, error) {
	var fileRules []Rule
	if path != "" {
		if err := decodeFile(path, &fileRules); err != nil {
			return nil, fmt.Errorf("rules: %w", err)
		}
	}
	if len(fileRules) > MaxRules {
		return nil, fmt.Errorf("rules: at most %d rules are allowed", MaxRules)
	}
	rules := make([]redaction.Rule, 0, len(fileRules))
	for i, rule := range fileRules {
		if rule.Exact == "" && rule.Regex == "" {
			return nil, fmt.Errorf("rules: rule %d needs exact or regex", i)
		}
		if utf8.RuneCountInString(rule.Exact) > MaxRuleRunes ||
			utf8.RuneCountInString(rule.Regex) > MaxRuleRunes {
			return nil, fmt.Errorf("rules: rule %d is longer than %d characters", i, MaxRuleRunes)
		}
		if _, err := regexp.Compile(rule.Regex); err != nil {
			return nil, fmt.Errorf("rules: rule %d is not a valid regular expression", i)
		}
		rules = append(rules, redaction.Rule(rule))
	}
	engine, err := redaction.New(rules)
	if err != nil {
		return nil, errors.New("rules: the rules do not compile")
	}
	return engine, nil
}

// loadSuite reads and validates the cases.
func loadSuite(opts Options) (Suite, error) {
	var suite Suite
	var err error
	switch {
	case opts.CasesPath != "" && opts.CasesPath != "-":
		err = decodeFile(opts.CasesPath, &suite)
	case opts.Stdin == nil:
		err = errors.New("standard input is not available")
	default:
		err = decode(opts.Stdin, &suite)
	}
	if err != nil {
		return Suite{}, fmt.Errorf("cases: %w", err)
	}
	return suite, validateSuite(suite)
}

// decodeFile reads one JSON file. An error never names the path.
func decodeFile(path string, target any) error {
	file, err := os.Open(path)
	if err != nil {
		return errors.New("cannot read the file")
	}
	defer func() { _ = file.Close() }()
	return decode(file, target)
}

// decode reads exactly one bounded JSON value with known fields only.
func decode(reader io.Reader, target any) error {
	data, err := io.ReadAll(io.LimitReader(reader, MaxFileBytes+1))
	if err != nil {
		return errors.New("cannot read the file")
	}
	if len(data) > MaxFileBytes {
		return fmt.Errorf("the file is larger than %d bytes", MaxFileBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return errors.New(describeJSONError(err))
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("the file holds data after the JSON value")
	}
	return nil
}

func validateSuite(suite Suite) error {
	if suite.Version != 1 {
		return fmt.Errorf("cases: version must be 1, found %d", suite.Version)
	}
	if len(suite.Cases) == 0 {
		return errors.New("cases: the suite is empty")
	}
	if len(suite.Cases) > MaxCases {
		return fmt.Errorf("cases: at most %d cases are allowed", MaxCases)
	}
	seen := make(map[string]bool, len(suite.Cases))
	for i, testCase := range suite.Cases {
		// An error names the position. The identifier is not safe to print yet.
		slot := fmt.Sprintf("cases: case %d", i)
		if !caseID.MatchString(testCase.ID) {
			return fmt.Errorf("%s needs an id of 1 to 64 letters, digits, dots, underscores, or hyphens", slot)
		}
		if seen[testCase.ID] {
			return fmt.Errorf("%s repeats the id of another case", slot)
		}
		seen[testCase.ID] = true
		if len(testCase.Input) > MaxInputBytes {
			return fmt.Errorf("%s has an input longer than %d bytes", slot, MaxInputBytes)
		}
		assertions := len(testCase.Removed) + len(testCase.Preserved) + len(testCase.ExpectRules)
		if assertions == 0 {
			return fmt.Errorf("%s has no assertion", slot)
		}
		if assertions > MaxAssertions {
			return fmt.Errorf("%s has more than %d assertions", slot, MaxAssertions)
		}
		if slices.Contains(testCase.Removed, "") || slices.Contains(testCase.Preserved, "") {
			return fmt.Errorf("%s has an empty value", slot)
		}
		for j, value := range testCase.Removed {
			if strings.Contains(testCase.ID, value) {
				return fmt.Errorf("%s has an id that holds removed value %d", slot, j+1)
			}
		}
	}
	return nil
}

// describeJSONError gives a position for a syntax error and never echoes the
// text around it.
func describeJSONError(err error) string {
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return fmt.Sprintf("invalid JSON at byte offset %d", syntax.Offset)
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		return fmt.Sprintf("invalid field %q at byte offset %d", typeErr.Field, typeErr.Offset)
	}
	return "invalid JSON"
}
