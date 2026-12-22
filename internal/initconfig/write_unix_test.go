//go:build unix

package initconfig_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/initconfig"
)

func TestWriteRefusesFIFO(t *testing.T) {
	template, ok := initconfig.Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, force := range []bool{false, true} {
		if err := initconfig.Write(template, path, force); !errors.Is(err, initconfig.ErrNotRegular) {
			t.Fatalf("force=%v error=%v", force, err)
		}
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode().IsRegular() {
		t.Fatalf("fifo changed: %v %v", info, err)
	}
}

// The umask can also remove the owner bits. The server could not read the file.
func TestWriteUsesMode0600WithRestrictiveUmask(t *testing.T) {
	template, ok := initconfig.Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	for _, force := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		old := syscall.Umask(0o777)
		err := initconfig.Write(template, path, force)
		syscall.Umask(old)
		if err != nil {
			t.Fatalf("force=%v error=%v", force, err)
		}
		info, err := os.Lstat(path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("force=%v mode=%v err=%v", force, info.Mode(), err)
		}
	}
}

func TestWriteUsesMode0600WithPermissiveUmask(t *testing.T) {
	template, ok := initconfig.Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	for _, force := range []bool{false, true} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if force {
			if err := os.WriteFile(path, []byte("old\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := initconfig.Write(template, path, force); err != nil {
			t.Fatalf("force=%v error=%v", force, err)
		}
		info, err := os.Lstat(path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("force=%v mode=%v err=%v", force, info, err)
		}
	}
}

func TestWriteFailureKeepsOldFileAndNoTemporaryFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	template, ok := initconfig.Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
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
	err := initconfig.Write(template, path, true)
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
