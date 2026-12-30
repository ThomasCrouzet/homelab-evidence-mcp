package docscheck

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The Makefile test targets stop the stdio E2E suite with a -skip pattern.
// go test prints no line for a test that the pattern stops, so a pattern
// wider than the stdio suite silences other tests without a failure. The
// tests of this file fail when a -skip pattern of the Makefile matches a
// test outside the stdio E2E suite.

const makefilePath = "../../Makefile"

var (
	makefileSkipPattern = regexp.MustCompile(`-skip '([^']+)'`)
	testFuncName        = regexp.MustCompile(`(?m)^func ((?:Test|Fuzz|Example)\w*)\s*\(`)
)

// splitPattern splits a go test pattern on its unbracketed slashes, as the
// go tool does.
func splitPattern(pattern string) []string {
	var parts []string
	depth := 0
	start := 0
	for index, r := range pattern {
		switch r {
		case '[':
			depth++
		case ']':
			depth--
		case '/':
			if depth == 0 {
				parts = append(parts, pattern[start:index])
				start = index + 1
			}
		}
	}
	return append(parts, pattern[start:])
}

// patternSkips reports whether a go test -skip pattern stops the test name.
// Each pattern element must match the corresponding name element. The name
// elements beyond the pattern stay unconstrained, as the go tool defines.
func patternSkips(t *testing.T, pattern, name string) bool {
	t.Helper()
	patternParts := splitPattern(pattern)
	nameParts := strings.Split(name, "/")
	if len(patternParts) > len(nameParts) {
		return false
	}
	for index, part := range patternParts {
		re, err := regexp.Compile(part)
		if err != nil {
			t.Fatalf("the -skip pattern %q does not compile: %v", pattern, err)
		}
		if !re.MatchString(nameParts[index]) {
			return false
		}
	}
	return true
}

// repoTestNames returns the names of the test, fuzz, and example functions
// of every test file that the go tool reads. It skips the directories that
// the go tool ignores.
func repoTestNames(t *testing.T) []string {
	t.Helper()
	const root = "../../"
	var names []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path == root {
				return nil
			}
			name := entry.Name()
			if name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") ||
				name == "bin" || name == "dist" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, match := range testFuncName.FindAllSubmatch(data, -1) {
			names = append(names, string(match[1]))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// TestMakefileSkipPatternsStopOnlyStdio proves that no -skip pattern of the
// Makefile stops a test outside the stdio E2E suite. The suite names its
// tests with the TestStdio prefix. A matched name outside that prefix is a
// silent loss, because go test prints no line for a test it does not start.
func TestMakefileSkipPatternsStopOnlyStdio(t *testing.T) {
	data, err := os.ReadFile(makefilePath)
	if err != nil {
		t.Fatal(err)
	}
	matches := makefileSkipPattern.FindAllStringSubmatch(string(data), -1)
	if len(matches) == 0 {
		t.Fatal("the Makefile holds no -skip pattern")
	}
	names := repoTestNames(t)
	if len(names) == 0 {
		t.Fatal("no test function found in the repository")
	}
	for _, match := range matches {
		pattern := match[1]
		for _, name := range names {
			if patternSkips(t, pattern, name) && !strings.HasPrefix(name, "TestStdio") {
				t.Errorf("the -skip pattern %q stops %s outside the stdio E2E suite", pattern, name)
			}
		}
	}
}
