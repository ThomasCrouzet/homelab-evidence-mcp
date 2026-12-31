package main

import (
	"strings"
	"testing"
)

// TestRunRefusesMissingFlags proves that the command refuses a call without
// the flags that name the candidate, and that it prints the usage.
func TestRunRefusesMissingFlags(t *testing.T) {
	var stderr strings.Builder
	if code := run(nil, &stderr); code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "usage:") {
		t.Errorf("stderr %q does not print the usage", stderr.String())
	}
}

// TestRunRefusesBadInput proves that the command exits 1 when the generator
// refuses the options, and that the error reaches stderr.
func TestRunRefusesBadInput(t *testing.T) {
	var stderr strings.Builder
	code := run([]string{
		"--dist", t.TempDir(),
		"--output", t.TempDir() + "/out.json",
		"--version", "1.2.3",
		"--revision", "not-a-revision",
		"--created", "2026-12-31T08:34:13Z",
	}, &stderr)
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "sbom:") {
		t.Errorf("stderr %q does not name the command", stderr.String())
	}
}

// TestRunRefusesBadCreated proves that the command refuses a creation time
// that is not an RFC 3339 timestamp.
func TestRunRefusesBadCreated(t *testing.T) {
	var stderr strings.Builder
	code := run([]string{
		"--dist", t.TempDir(),
		"--output", t.TempDir() + "/out.json",
		"--version", "1.2.3",
		"--revision", strings.Repeat("a", 40),
		"--created", "yesterday",
	}, &stderr)
	if code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
}
