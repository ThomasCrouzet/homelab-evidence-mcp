//go:build unix

package initconfig

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// TestPublishExclusiveRefusesAnExistingTarget proves that the publish step
// refuses a target that appears before the link. The old file stays byte for
// byte and the temporary file stays for the caller to remove.
func TestPublishExclusiveRefusesAnExistingTarget(t *testing.T) {
	dir := t.TempDir()
	temp := filepath.Join(dir, ".homelab-evidence-mcp-test.tmp")
	target := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(temp, []byte("new content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("old content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := publishExclusive(temp, target, os.Link)
	if !errors.Is(err, ErrExists) {
		t.Fatalf("publish over an existing file: error=%v, want ErrExists", err)
	}
	content, readErr := os.ReadFile(target)
	if readErr != nil || string(content) != "old content\n" {
		t.Fatalf("target changed: %q error=%v", content, readErr)
	}
	if _, statErr := os.Stat(temp); statErr != nil {
		t.Fatalf("publish removed the temporary file: %v", statErr)
	}
}

// TestPublishExclusiveRefusesSymlinkTarget proves that a symlink at the target
// is not followed and that its destination stays unchanged.
func TestPublishExclusiveRefusesSymlinkTarget(t *testing.T) {
	dir := t.TempDir()
	temp := filepath.Join(dir, "temp")
	target := filepath.Join(dir, "config.yaml")
	victim := filepath.Join(dir, "victim.yaml")
	if err := os.WriteFile(temp, []byte("new content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(victim, []byte("victim content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, target); err != nil {
		t.Fatal(err)
	}
	if err := publishExclusive(temp, target, os.Link); !errors.Is(err, ErrSymlink) {
		t.Fatalf("publish to a symlink: error=%v, want ErrSymlink", err)
	}
	content, readErr := os.ReadFile(victim)
	if readErr != nil || string(content) != "victim content\n" {
		t.Fatalf("symlink destination changed: %q error=%v", content, readErr)
	}
}

// TestWriteExclusiveFallsBackWithoutHardLinks proves that a file system
// without hard links still gets an exclusive file with mode 0600.
func TestWriteExclusiveFallsBackWithoutHardLinks(t *testing.T) {
	template, ok := Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	unsupported := func(old, new string) error {
		return &os.LinkError{Op: "link", Old: old, New: new, Err: syscall.EPERM}
	}
	if err := writeExclusiveWith(template, path, unsupported, os.Remove); err != nil {
		t.Fatalf("fallback write: %v", err)
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm() != 0o600 || !info.Mode().IsRegular() {
		t.Fatalf("mode=%v error=%v", info, err)
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != template.Content {
		t.Fatalf("content differs: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("directory entries=%v error=%v", entries, err)
	}
	if err := Write(template, path, false); !errors.Is(err, ErrExists) {
		t.Fatalf("second write: error=%v, want ErrExists", err)
	}
}

// TestWriteExclusiveFallbackKeepsALateTarget proves that the exclusive create
// refuses a file that appears during the write. The link function makes the
// target, then reports a file system without hard links.
func TestWriteExclusiveFallbackKeepsALateTarget(t *testing.T) {
	template, ok := Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	const late = "written by another process"
	unsupported := func(old, new string) error {
		if err := os.WriteFile(new, []byte(late), 0o600); err != nil {
			t.Fatal(err)
		}
		return &os.LinkError{Op: "link", Old: old, New: new, Err: syscall.EPERM}
	}
	if err := writeExclusiveWith(template, path, unsupported, os.Remove); !errors.Is(err, ErrExists) {
		t.Fatalf("error=%v, want ErrExists", err)
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != late {
		t.Fatalf("the fallback changed the late target: %q, error=%v", content, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("the refused write left entries %v, error=%v", entries, err)
	}
}

// TestWriteExclusiveKeepsTheFileWhenTheTemporaryFileStays proves that a
// successful publish is a success even when the temporary file cannot be
// removed. The output file is complete, so an error would send the operator to
// `--force` for a file that needs no repair.
func TestWriteExclusiveKeepsTheFileWhenTheTemporaryFileStays(t *testing.T) {
	template, ok := Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	removeFails := func(string) error { return syscall.EACCES }
	if err := writeExclusiveWith(template, path, os.Link, removeFails); err != nil {
		t.Fatalf("the publish reported an error although the file is complete: %v", err)
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != template.Content {
		t.Fatalf("output content is wrong: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected the output and one leftover temporary file, got %v", entries)
	}
}

// TestWriteExclusiveLeavesNoPartialFileOnFailure runs the write in a child
// process with a file size limit. The write fails after some bytes, and the
// output path stays absent with no temporary file.
func TestWriteExclusiveLeavesNoPartialFileOnFailure(t *testing.T) {
	if os.Getenv("HEM_WRITE_LIMIT_CHILD") == "1" {
		t.Skip("child process")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	command := exec.Command(os.Args[0], "-test.run=^TestWriteLimitHelperProcess$", "-test.count=1")
	command.Env = append(os.Environ(),
		"HEM_WRITE_LIMIT_CHILD=1",
		"HEM_WRITE_LIMIT_PATH="+path,
	)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("helper: %v\n%s", err, output)
	}
	if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("failed write left the output path: %v", statErr)
	}
	entries, readErr := os.ReadDir(dir)
	if readErr != nil || len(entries) != 0 {
		t.Fatalf("failed write left entries %v, error=%v", entries, readErr)
	}
}

// limitFileSize bounds the size of each file that this process writes to 512
// bytes. The end of the test restores the limit, because a test binary with
// coverage writes its report after the test.
func limitFileSize(t *testing.T) {
	t.Helper()
	var initial syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &initial); err != nil {
		t.Fatal(err)
	}
	limited := initial
	limited.Cur = 512
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limited); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &initial); err != nil {
			t.Error(err)
		}
	})
}

// TestWriteLimitHelperProcess is the child of the failure test. It bounds the
// file size below the template size, so the write fails with EFBIG.
func TestWriteLimitHelperProcess(t *testing.T) {
	if os.Getenv("HEM_WRITE_LIMIT_CHILD") != "1" {
		t.Skip("helper process")
	}
	path := os.Getenv("HEM_WRITE_LIMIT_PATH")
	if path == "" {
		t.Fatal("HEM_WRITE_LIMIT_PATH is empty")
	}
	limitFileSize(t)
	template, ok := Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	if len(template.Content) <= 512 {
		t.Fatalf("template size %d does not exceed the file size limit", len(template.Content))
	}
	err := Write(template, path, false)
	if err == nil {
		t.Fatal("a write above the file size limit succeeded")
	}
	if !strings.Contains(err.Error(), "write output file") {
		t.Fatalf("error %q does not name the write", err)
	}
}

// TestWriteExclusiveFallbackRemovesAPartialFile proves that a failed write of
// the exclusive create leaves no file. The link function sets the file size
// limit in the child, so the temporary file is complete and the fallback fails.
func TestWriteExclusiveFallbackRemovesAPartialFile(t *testing.T) {
	const variable = "HEM_FALLBACK_LIMIT_PATH"
	template, ok := Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	if path := os.Getenv(variable); path != "" {
		limited := func(old, new string) error {
			limitFileSize(t)
			return &os.LinkError{Op: "link", Old: old, New: new, Err: syscall.EPERM}
		}
		err := writeExclusiveWith(template, path, limited, os.Remove)
		if err == nil || !strings.Contains(err.Error(), "write output file") {
			t.Fatalf("error=%v, want a failed write", err)
		}
		return
	}
	dir := t.TempDir()
	command := exec.Command(os.Args[0], "-test.run=^TestWriteExclusiveFallbackRemovesAPartialFile$", "-test.count=1")
	command.Env = append(os.Environ(), variable+"="+filepath.Join(dir, "config.yaml"))
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("child: %v\n%s", err, output)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("the failed fallback left entries %v, error=%v", entries, err)
	}
}

// TestWriteExclusiveReportsAnotherLinkError proves that only a file system
// without hard links gets the fallback.
func TestWriteExclusiveReportsAnotherLinkError(t *testing.T) {
	template, ok := Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	dir := t.TempDir()
	denied := func(old, new string) error {
		return &os.LinkError{Op: "link", Old: old, New: new, Err: syscall.EACCES}
	}
	err := writeExclusiveWith(template, filepath.Join(dir, "config.yaml"), denied, os.Remove)
	if err == nil || !strings.Contains(err.Error(), "publish output file") {
		t.Fatalf("error=%v, want a failed publish", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("the failed publish left entries %v, error=%v", entries, err)
	}
}

// TestWriteReplaceRemovesTheTemporaryFileOnFailure proves that a failed replace
// keeps the target and leaves no temporary file. A rename over a directory
// fails.
func TestWriteReplaceRemovesTheTemporaryFileOnFailure(t *testing.T) {
	template, ok := Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	err := writeReplace(template, path)
	if err == nil || !strings.Contains(err.Error(), "replace output file") {
		t.Fatalf("error=%v, want a failed replace", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || !entries[0].IsDir() {
		t.Fatalf("the failed replace left entries %v, error=%v", entries, err)
	}
}
