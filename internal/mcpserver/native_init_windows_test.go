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

// fileAllAccess is the access mask of FILE_ALL_ACCESS for a file object.
const fileAllAccess = 0x1F01FF

// runNativeInitChecks runs the configuration initializer of the release
// binary on a Windows host. It covers --list-templates, both write paths,
// an existing file, a path with a space, the printed validation command in
// PowerShell, and the access control list of the new file. The parent
// directory grants full control to Everyone, so an inherited entry for
// another identity would show.
func runNativeInitChecks(t *testing.T, binary string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "init path")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	grantEveryone(t, dir)
	configPath := filepath.Join(dir, "config file.yaml")

	t.Run("list-templates", func(t *testing.T) {
		stdout, stderr, code := runNativeCommand(t, binary, "--list-templates")
		if code != 0 {
			t.Fatalf("--list-templates code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		for _, name := range []string{"containers", "metrics", "proxmox"} {
			if !strings.Contains(stdout, name) {
				t.Fatalf("--list-templates does not name %s: %q", name, stdout)
			}
		}
	})

	var first []byte
	t.Run("init-exclusive-write", func(t *testing.T) {
		stdout, stderr, code := runNativeCommand(t, binary, "--init", "containers", "--output", configPath)
		if code != 0 {
			t.Fatalf("--init code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		info, err := os.Stat(configPath)
		if err != nil || !info.Mode().IsRegular() {
			t.Fatalf("--init output is not a regular file: %v %v", info, err)
		}
		checkOwnerOnlyACL(t, configPath)
		if first, err = os.ReadFile(configPath); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("existing-file", func(t *testing.T) {
		_, stderr, code := runNativeCommand(t, binary, "--init", "containers", "--output", configPath)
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
	})

	var forceOut string
	t.Run("init-force", func(t *testing.T) {
		stdout, stderr, code := runNativeCommand(t, binary, "--init", "metrics", "--output", configPath, "--force")
		if code != 0 {
			t.Fatalf("--force code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
		forceOut = stdout
		second, err := os.ReadFile(configPath)
		if err != nil || string(second) == string(first) {
			t.Fatalf("--force did not replace the file: %v", err)
		}
		checkOwnerOnlyACL(t, configPath)
	})

	t.Run("validation-command", func(t *testing.T) {
		// Follow the printed steps: set the named variables, then run the
		// command. The validation refuses an empty credential.
		command, variables := "", 0
		for _, line := range strings.Split(forceOut, "\n") {
			if _, rest, ok := strings.Cut(line, "Set these environment variables: "); ok {
				for _, name := range strings.Split(rest, ",") {
					t.Setenv(strings.TrimSpace(name), "native-smoke-value")
					variables++
				}
			}
			if _, rest, ok := strings.Cut(line, "Validate: "); ok {
				command = strings.TrimSpace(rest)
			}
		}
		if variables == 0 {
			t.Fatalf("no environment variable in the next steps: %q", forceOut)
		}
		if !strings.HasPrefix(command, "homelab-evidence-mcp ") {
			t.Fatalf("no validation command in the next steps: %q", forceOut)
		}
		arguments := strings.TrimPrefix(command, "homelab-evidence-mcp ")
		script := "& " + quotePowerShell(binary) + " " + arguments
		stdout, stderr, code := runPowerShell(t, script)
		if code != 0 || !strings.Contains(stdout, "config ok") {
			t.Fatalf("the printed command gives code=%d stdout=%q stderr=%q", code, stdout, stderr)
		}
	})
}

// grantEveryone gives Everyone full control on the directory, with
// inheritance for a new file. A new file in this directory inherits an entry
// for Everyone unless the initializer protects its own list.
func grantEveryone(t *testing.T, dir string) {
	t.Helper()
	everyone, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatalf("create the Everyone SID: %v", err)
	}
	entries := []windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(everyone),
		},
	}}
	acl, err := windows.ACLFromEntries(entries, nil)
	if err != nil {
		t.Fatalf("build the directory access control list: %v", err)
	}
	if err := windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatalf("set the directory access control list: %v", err)
	}
}

// checkOwnerOnlyACL proves that the file has a protected access control list,
// that it holds one allow entry, that the entry names the current user, and
// that the entry gives full control.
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
		if ace.Mask&windows.GENERIC_ALL != windows.GENERIC_ALL && ace.Mask&fileAllAccess != fileAllAccess {
			t.Fatalf("entry %d does not grant full control: mask %#08x", index, ace.Mask)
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
