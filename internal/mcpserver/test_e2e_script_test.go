package mcpserver

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestTestEScriptRefusesUnknownKind proves that the executable E2E runner
// refuses an unknown HEM_E2E_KIND before it builds anything. The error names
// the kind and lists the valid kinds, like the per-adapter script does. The
// runner exits before it writes metadata, so the stdout stays empty.
func TestTestEScriptRefusesUnknownKind(t *testing.T) {
	cmd := exec.Command("bash", "../../scripts/test-e2e.sh")
	cmd.Env = append(os.Environ(),
		"HEM_E2E_KIND=no_such_kind",
		"HEM_E2E_BINARY=",
		"HEM_E2E_ARTIFACT_DIR="+t.TempDir(),
	)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("error %v, want exit code 2", err)
	}
	if !strings.Contains(stderr.String(), "unknown adapter kind: no_such_kind") {
		t.Errorf("stderr %q, want the unknown kind message", stderr.String())
	}
	if !strings.Contains(stderr.String(), "valid kinds:") {
		t.Errorf("stderr %q, want the list of valid kinds", stderr.String())
	}
	if strings.Contains(stdout.String(), "E2E metadata:") {
		t.Errorf("stdout %q, the runner must exit before it writes metadata", stdout.String())
	}
}
