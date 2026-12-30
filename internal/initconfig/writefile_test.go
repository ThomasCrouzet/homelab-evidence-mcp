package initconfig_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/initconfig"
)

// TestWriteFileWritesContentWithMode0600 proves that WriteFile writes the given
// content as an owner-only file.
func TestWriteFileWritesContentWithMode0600(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	const content = "version: 1\nsources: {}\n"
	if err := initconfig.WriteFile(content, path, false); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode=%v", info.Mode())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != content {
		t.Fatalf("content=%q", raw)
	}
}

// TestWriteFileRefusesAnExistingFileWithoutForce proves the force rule.
func TestWriteFileRefusesAnExistingFileWithoutForce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := initconfig.WriteFile("new\n", path, false); !errors.Is(err, initconfig.ErrExists) {
		t.Fatalf("error=%v, want ErrExists", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "old\n" {
		t.Fatalf("existing file changed: %q %v", raw, err)
	}
	if err := initconfig.WriteFile("new\n", path, true); err != nil {
		t.Fatalf("force write: %v", err)
	}
	raw, err = os.ReadFile(path)
	if err != nil || string(raw) != "new\n" {
		t.Fatalf("forced file: %q %v", raw, err)
	}
}

// TestWriteFileFailureKeepsOldFileAndNoTemporaryFile proves that an
// interrupted write keeps the old file and leaves no temporary file. The
// failure mode is a partial migrated configuration at the output path, which
// no End-to-End test can produce on demand.
func TestWriteFileFailureKeepsOldFileAndNoTemporaryFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := filepath.Join(t.TempDir(), "locked")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("old content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	err := initconfig.WriteFile("new content\n", path, true)
	if err == nil {
		t.Fatal("write into a read-only directory succeeded")
	}
	content, readErr := os.ReadFile(path)
	if readErr != nil || string(content) != "old content\n" {
		t.Fatalf("old file changed: %q %v", content, readErr)
	}
	entries, readErr := os.ReadDir(dir)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if len(entries) != 1 || entries[0].Name() != "config.yaml" || strings.HasPrefix(entries[0].Name(), ".homelab") {
		t.Fatalf("temporary file left behind: %v", entries)
	}
}
