package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/schemabundle"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/version"
)

// TestFindRoot checks the root resolution. The walk starts at the working
// directory and stops at the directory that holds both go.mod and
// config.schema.json, so it works under -trimpath, where runtime.Caller
// returns a module-relative path that names no directory on disk.
func TestFindRoot(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"go.mod", "config.schema.json"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	nested := filepath.Join(root, "cmd", "schema-bundle")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, start := range []string{root, nested} {
		got, err := findRoot(start)
		if err != nil {
			t.Fatalf("findRoot(%s): %v", start, err)
		}
		if got != root {
			t.Errorf("findRoot(%s) = %s, want %s", start, got, root)
		}
	}
}

// TestFindRootRefuses checks that the walk refuses a tree without the root
// markers, and that one marker alone does not stop it.
func TestFindRootRefuses(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := findRoot(dir); err == nil {
		t.Error("findRoot accepted a directory that holds go.mod but no config.schema.json")
	}
}

// TestRunRefusesRecordedDigestChange checks that the command stops with the
// version-bump message when a recorded schema file changed, before any write,
// and that it writes the bundle when the recorded digests match the generated
// files.
func TestRunRefusesRecordedDigestChange(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"go.mod":             "module example.com/probe\n",
		"config.schema.json": "{}",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, err := schemabundle.Files([]byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "schemas", "v"+version.SchemaVersion)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd) }()
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Run("recorded digest changed", func(t *testing.T) {
		bad := strings.Repeat("0", 64) + "  config.schema.json\n"
		if err := os.WriteFile(filepath.Join(dir, "released.sha256"), []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		err := run()
		if err == nil {
			t.Fatal("run accepted a bundle that differs from its recorded digest")
		}
		if !strings.Contains(err.Error(), "differs from its recorded digest") ||
			!strings.Contains(err.Error(), "bump version.SchemaVersion") {
			t.Errorf("run error does not give the version-bump correction: %v", err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "released.sha256" {
			t.Errorf("run wrote files before it refused: %v", entries)
		}
	})
	t.Run("recorded digests match", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(dir, "released.sha256"), schemabundle.ReleasedDigests(files), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := run(); err != nil {
			t.Fatalf("run refused a bundle that matches its recorded digests: %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
			t.Errorf("run did not write the bundle: %v", err)
		}
	})
}
