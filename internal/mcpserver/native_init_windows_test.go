//go:build windows

package mcpserver

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// runNativeInitChecks runs the configuration initializer of the release
// binary on a Windows host. It covers --list-templates, --init, an existing
// file, --force, a path with a space, the printed validation command in
// PowerShell, and the access control list of the new file.
func runNativeInitChecks(t *testing.T, binary string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "init path")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(dir, "config file.yaml")

	stdout, stderr, code := runNativeCommand(t, binary, "--list-templates")
	if code != 0 {
		t.Fatalf("--list-templates code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	for _, name := range []string{"containers", "metrics", "proxmox"} {
		if !strings.Contains(stdout, name) {
			t.Fatalf("--list-templates does not name %s: %q", name, stdout)
		}
	}

	initOut, stderr, code := runNativeCommand(t, binary, "--init", "containers", "--output", configPath)
	if code != 0 {
		t.Fatalf("--init code=%d stdout=%q stderr=%q", code, initOut, stderr)
	}
	info, err := os.Stat(configPath)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("--init output is not a regular file: %v %v", info, err)
	}
	checkOwnerOnlyACL(t, configPath)
	first, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}

	_, stderr, code = runNativeCommand(t, binary, "--init", "containers", "--output", configPath)
	if code != 2 || !strings.Contains(stderr, "already exists") {
		t.Fatalf("existing file code=%d stderr=%q", code, stderr)
	}
	if content, err := os.ReadFile(configPath); err != nil || string(content) != string(first) {
		t.Fatalf("an existing file changed: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("a refused write left entries %v, error=%v", entries, err)
	}

	forceOut, stderr, code := runNativeCommand(t, binary, "--init", "metrics", "--output", configPath, "--force")
	if code != 0 {
		t.Fatalf("--force code=%d stdout=%q stderr=%q", code, forceOut, stderr)
	}
	second, err := os.ReadFile(configPath)
	if err != nil || string(second) == string(first) {
		t.Fatalf("--force did not replace the file: %v", err)
	}
	checkOwnerOnlyACL(t, configPath)

	command := ""
	for _, line := range strings.Split(forceOut, "\n") {
		if _, rest, ok := strings.Cut(line, "Validate: "); ok {
			command = strings.TrimSpace(rest)
			break
		}
	}
	if !strings.HasPrefix(command, "homelab-evidence-mcp ") {
		t.Fatalf("no validation command in the next steps: %q", forceOut)
	}
	arguments := strings.TrimPrefix(command, "homelab-evidence-mcp ")
	script := "& " + quotePowerShell(binary) + " " + arguments
	powerShellOut, powerShellErr, powerShellCode := runPowerShell(t, script)
	if powerShellCode != 0 || !strings.Contains(powerShellOut, "config ok") {
		t.Fatalf("the printed command gives code=%d stdout=%q stderr=%q",
			powerShellCode, powerShellOut, powerShellErr)
	}
}

// checkOwnerOnlyACL proves that the file has a protected access control list
// and that each allow entry names the current user only.
func checkOwnerOnlyACL(t *testing.T, path string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("read the access control list: %v", err)
	}
	sdControl, _, controlErr := sd.Control()
	if controlErr != nil {
		t.Fatalf("read the control flags: %v", controlErr)
	}
	if sdControl&windows.SE_DACL_PROTECTED == 0 {
		t.Fatal("the access control list inherits entries from the directory")
	}
	dacl, _, err := sd.DACL()
	if err != nil || dacl == nil || dacl.AceCount == 0 {
		t.Fatalf("the access control list is empty: %v", err)
	}
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = token.Close() }()
	user, err := token.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	allowed := 0
	for index := uint32(0); index < uint32(dacl.AceCount); index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, index, &ace); err != nil {
			t.Fatalf("read entry %d: %v", index, err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.Equals(user.User.Sid) {
			t.Fatalf("entry %d grants an identity other than the current user", index)
		}
		allowed++
	}
	if allowed != 1 {
		t.Fatalf("the access control list has %d allow entries, want 1", allowed)
	}
}

// quotePowerShell quotes one program path for a PowerShell command.
func quotePowerShell(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

// runPowerShell runs one PowerShell command line.
func runPowerShell(t *testing.T, script string) (string, string, int) {
	t.Helper()
	command := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	var stdout, stderr strings.Builder
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	if err == nil {
		return stdout.String(), stderr.String(), 0
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("powershell: %v", err)
	}
	return stdout.String(), stderr.String(), exitErr.ExitCode()
}
