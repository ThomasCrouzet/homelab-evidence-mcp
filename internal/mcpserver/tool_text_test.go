package mcpserver

import (
	"os"
	"strings"
	"testing"
)

// kindWords gives the spellings that name one source kind in prose. The kind
// name itself stays valid, and so does its title form, as in "Uptime Kuma".
func kindWords(kind string) []string {
	words := []string{kind}
	title := make([]string, 0, 2)
	for _, part := range strings.Split(kind, "_") {
		if part == "" {
			continue
		}
		title = append(title, strings.ToUpper(part[:1])+part[1:])
	}
	spaced := strings.Join(title, " ")
	if spaced != kind {
		words = append(words, spaced)
	}
	return words
}

// namesSourceKind reports the kind that the text names, or an empty string.
func namesSourceKind(text string, kinds []string) string {
	for _, kind := range kinds {
		for _, word := range kindWords(kind) {
			if strings.Contains(text, word) {
				return kind
			}
		}
	}
	return ""
}

// TestToolTextNamesNoSourceKind proves that the text a model reads for a
// multi-source tool stays true when a kind is added. A closed list of kinds
// makes a model under-read the response.
func TestToolTextNamesNoSourceKind(t *testing.T) {
	kinds := make([]string, 0, len(builtinKinds()))
	for _, kind := range builtinCatalog().Names() {
		kinds = append(kinds, string(kind))
	}
	texts := map[string]string{
		"service_status description":          serviceStatusDescription,
		"service_status note":                 serviceStatusNote,
		"incident_context description":        incidentContextDescription,
		"scoped incident_context description": scopedIncidentContextDescription,
		"search_logs description":             searchLogsDescription,
		"failed_crons description":            failedCronsDescription,
	}
	playbook, err := os.ReadFile("../../docs/playbook.md")
	if err != nil {
		t.Fatal(err)
	}
	texts["docs/playbook.md snapshot section"] = snapshotSection(t, string(playbook))
	for name, text := range texts {
		if kind := namesSourceKind(text, kinds); kind != "" {
			t.Fatalf("%s names source kind %s; a closed list goes stale when a kind is added", name, kind)
		}
	}
}

// snapshotSection gives the snapshot section of the playbook.
func snapshotSection(t *testing.T, page string) string {
	t.Helper()
	start := strings.Index(page, "## 2.")
	end := strings.Index(page, "## 3.")
	if start < 0 || end <= start {
		t.Fatal("docs/playbook.md has no snapshot section")
	}
	return page[start:end]
}
