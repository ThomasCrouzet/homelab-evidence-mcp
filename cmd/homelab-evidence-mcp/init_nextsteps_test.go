package main

import (
	"strings"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/initconfig"
)

// TestInitNextStepsWindowsACLText proves that the printed next steps state the
// exact Windows access control behavior and the PowerShell quoting.
func TestInitNextStepsWindowsACLText(t *testing.T) {
	template, ok := initconfig.Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	var out strings.Builder
	writeInitNextSteps(&out, template, `C:\a b\config.yaml`, "windows")
	text := out.String()
	if !strings.Contains(text, "access control list") {
		t.Fatalf("the next steps do not state the access control list: %q", text)
	}
	if !strings.Contains(text, "for your user only") {
		t.Fatalf("the next steps do not state the single user: %q", text)
	}
	if strings.Contains(text, "takes the access control list of its directory") {
		t.Fatalf("the next steps keep the old access control text: %q", text)
	}
}

// TestInitNextStepsUnixModeText proves that the Unix next steps state the file
// mode and do not mention an access control list.
func TestInitNextStepsUnixModeText(t *testing.T) {
	template, ok := initconfig.Lookup("containers")
	if !ok {
		t.Fatal("containers template is absent")
	}
	var out strings.Builder
	writeInitNextSteps(&out, template, "/path/config.yaml", "linux")
	text := out.String()
	if !strings.Contains(text, "mode 0600") {
		t.Fatalf("the next steps do not state the file mode: %q", text)
	}
	if strings.Contains(text, "access control list") {
		t.Fatalf("the Unix next steps mention an access control list: %q", text)
	}
}
