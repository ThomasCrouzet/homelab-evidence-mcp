package docscheck

import (
	"strings"
	"testing"
)

// TestReleaseVerificationStatesTheModuleComparison pins the consumer check of
// the module list. go version -m prints the original path of a replaced module
// on the dep line and the replacement on the => line, while the SBOM names the
// replacement. The page states the comparison after replacement, so the
// instruction stays true when a build carries a replacement.
func TestReleaseVerificationStatesTheModuleComparison(t *testing.T) {
	page := readPage(t, "docs/release-verification.md")
	flat := strings.Join(strings.Fields(page), " ")
	if !strings.Contains(flat, "modules as the SBOM packages after replacement") {
		t.Error("docs/release-verification.md does not state the module comparison after replacement")
	}
	if !strings.Contains(flat, "The SBOM names the replacement") {
		t.Error("docs/release-verification.md does not state that the SBOM names the replacement")
	}
}
