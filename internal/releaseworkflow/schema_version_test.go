package releaseworkflow

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/version"
)

// TestSchemaVersionKeepsTheFormThatTheNotesStepReads pins the one-line form
// of const SchemaVersion. The Prepare release notes step of the release
// workflow reads the version with a sed that matches this exact form. A move
// into a const block would empty the value and stop the notes step, so the
// test ties the workflow pattern to the declared value.
func TestSchemaVersionKeepsTheFormThatTheNotesStepReads(t *testing.T) {
	workflow := loadRelease(t)
	verify := job(t, workflow, "verify")
	prepare := stepIndex(verify, "Prepare release notes")
	if prepare < 0 {
		t.Fatal("the verify job has no Prepare release notes step")
	}
	prep := verify.Steps[prepare].Run
	if !strings.Contains(prep, `sed -n 's/^const SchemaVersion = "`) {
		t.Error("the Prepare release notes step does not read SchemaVersion with the pinned one-line form")
	}

	raw, err := os.ReadFile("../../internal/version/version.go")
	if err != nil {
		t.Fatalf("read internal/version/version.go: %v", err)
	}
	form := regexp.MustCompile(`(?m)^const SchemaVersion = "([^"]*)"$`)
	matches := form.FindAllStringSubmatch(string(raw), -1)
	if len(matches) != 1 {
		t.Fatalf("internal/version/version.go holds %d one-line SchemaVersion declarations, want exactly 1", len(matches))
	}
	if matches[0][1] != version.SchemaVersion {
		t.Errorf("the one-line form declares %q, the package declares %q", matches[0][1], version.SchemaVersion)
	}
}
