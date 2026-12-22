package initconfig_test

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/initconfig"
)

// TestTemplateDocumentationMatchesEmbeddedList keeps the template headings of
// docs/configuration-templates.md equal to the embedded template list.
func TestTemplateDocumentationMatchesEmbeddedList(t *testing.T) {
	raw, err := os.ReadFile("../../docs/configuration-templates.md")
	if err != nil {
		t.Fatal(err)
	}
	heading := regexp.MustCompile("(?m)^### `([a-z0-9-]+)`$")
	var documented []string
	for _, match := range heading.FindAllStringSubmatch(string(raw), -1) {
		documented = append(documented, match[1])
	}
	var embedded []string
	for _, template := range initconfig.Templates() {
		embedded = append(embedded, template.Name)
	}
	if !slices.Equal(documented, embedded) {
		t.Fatalf("documented templates=%v, embedded templates=%v", documented, embedded)
	}
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "docs/configuration-templates.md") {
		t.Fatal("README.md does not link to docs/configuration-templates.md")
	}
	quickstart, err := os.ReadFile("../../docs/quickstart.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(quickstart), "configuration-templates.md") {
		t.Fatal("docs/quickstart.md does not link to configuration-templates.md")
	}
}
