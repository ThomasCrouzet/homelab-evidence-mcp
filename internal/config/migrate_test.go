package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestMigrateRejectsInvalidInput proves that an invalid configuration is an
// error, not a migration. The failure mode is a tool that rewrites a file the
// server would refuse.
func TestMigrateRejectsInvalidInput(t *testing.T) {
	for _, raw := range []string{
		"",
		"version: 99\nsources: {}\n",
		"version: 1\nsources:\n  gatus:\n    kind: gatus\n",
		"version: 1\nsources: {}\nextra: 1\n",
		"not yaml at all: [",
	} {
		if _, _, err := Migrate([]byte(raw)); err == nil {
			t.Fatalf("Migrate accepted %q", raw)
		}
	}
}

// TestMigrateNormalizesAPIVersion proves the api_version change and its stable
// code for each accepted form: the unprefixed form, the padded prefixed form,
// and the padded unprefixed form. The parser stores the trimmed v-prefixed
// form of each, so the migration must emit that form and report the change.
func TestMigrateNormalizesAPIVersion(t *testing.T) {
	for _, value := range []string{"1.56", `" v1.56 "`, `" 1.56 "`} {
		raw := `version: 1
sources:
  docker:
    kind: docker
    base_url: https://docker.example.internal
    api_version: ` + value + `
services:
  - id: media
    sources:
      docker: { source: docker, container_name: app }
`
		doc, changes, err := Migrate([]byte(raw))
		if err != nil {
			t.Fatalf("value=%s: %v", value, err)
		}
		if !strings.Contains(string(doc), "api_version: v1.56") {
			t.Fatalf("value=%s: doc does not hold the normalized version:\n%s", value, doc)
		}
		if len(changes) != 1 {
			t.Fatalf("value=%s: changes=%v", value, changes)
		}
		change := changes[0]
		if change.Action != "change" || change.Code != "api_version_normalized" ||
			change.Path != "sources.docker.api_version" {
			t.Fatalf("value=%s: change=%+v", value, change)
		}
		// The migrated document parses to the same api_version as the input,
		// and that value is the trimmed v-prefixed form.
		before, err := Parse([]byte(raw))
		if err != nil {
			t.Fatalf("value=%s: input does not parse: %v", value, err)
		}
		after, err := Parse(doc)
		if err != nil {
			t.Fatalf("value=%s: migrated document does not parse: %v", value, err)
		}
		if before.Sources["docker"].APIVersion != "v1.56" ||
			after.Sources["docker"].APIVersion != before.Sources["docker"].APIVersion {
			t.Fatalf("value=%s: api_version before=%q after=%q",
				value, before.Sources["docker"].APIVersion, after.Sources["docker"].APIVersion)
		}
	}
}

// TestMigrateNormalizesKindAndBaseURL proves the kind and base_url changes.
func TestMigrateNormalizesKindAndBaseURL(t *testing.T) {
	raw := `version: 1
sources:
  gatus:
    kind: Gatus
    base_url: " https://gatus.example.internal/ "
services:
  - id: media
    sources:
      gatus: { source: gatus, endpoint_key: media_app }
`
	doc, changes, err := Migrate([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	text := string(doc)
	if !strings.Contains(text, "kind: gatus") {
		t.Fatalf("doc does not hold the normalized kind:\n%s", text)
	}
	if !strings.Contains(text, "base_url: https://gatus.example.internal\n") {
		t.Fatalf("doc does not hold the normalized base_url:\n%s", text)
	}
	codes := map[string]string{}
	for _, c := range changes {
		codes[c.Code] = c.Path
	}
	if codes["kind_normalized"] != "sources.gatus.kind" {
		t.Fatalf("codes=%v", codes)
	}
	if codes["base_url_normalized"] != "sources.gatus.base_url" {
		t.Fatalf("codes=%v", codes)
	}
}

// TestMigratePreservesSecretReferences proves that the migration keeps every
// _env and _file reference as a reference and never resolves it. The failure
// mode is a secret value that reaches the migrated document or the terminal,
// which no End-to-End test can see. The canary environment variable and the
// canary file content must not appear anywhere in the output.
func TestMigratePreservesSecretReferences(t *testing.T) {
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte("EXAMPLE-MIGRATE-CANARY-FILE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EXAMPLE_MIGRATE_CANARY_ENV", "EXAMPLE-MIGRATE-CANARY-ENV-VALUE")
	raw := `version: 1
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    token_env: EXAMPLE_MIGRATE_CANARY_ENV
  loki:
    kind: loki
    base_url: https://loki.example.internal
    auth:
      scheme: basic
      username: operator
      password_file: ` + tokenFile + `
services:
  - id: media
    sources:
      gatus: { source: gatus, endpoint_key: media_app }
  - id: logs
    sources:
      loki: { source: loki, selector: '{container="app"}' }
`
	doc, changes, err := Migrate([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	text := string(doc)
	for _, want := range []string{
		"token_env: EXAMPLE_MIGRATE_CANARY_ENV",
		"password_file: " + tokenFile,
		"username: operator",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("doc lost the reference %q:\n%s", want, text)
		}
	}
	for _, canary := range []string{
		"EXAMPLE-MIGRATE-CANARY-ENV-VALUE", "EXAMPLE-MIGRATE-CANARY-FILE",
	} {
		if strings.Contains(text, canary) {
			t.Fatalf("doc resolved a secret: %q", canary)
		}
	}
	for _, c := range changes {
		joined := c.Action + " " + c.Code + " " + c.Path + " " + c.Note
		for _, canary := range []string{
			"EXAMPLE-MIGRATE-CANARY-ENV-VALUE", "EXAMPLE-MIGRATE-CANARY-FILE", tokenFile,
		} {
			if strings.Contains(joined, canary) {
				t.Fatalf("change %q exposes %q", joined, canary)
			}
		}
	}
	// The legacy token fields produce a note, not a change.
	var note *MigrationChange
	for i := range changes {
		if changes[i].Code == "legacy_token_fields" {
			note = &changes[i]
		}
	}
	if note == nil {
		t.Fatalf("changes=%v", changes)
	}
	if note.Action != "note" || note.Path != "sources.gatus" {
		t.Fatalf("note=%+v", note)
	}
}

// TestMigrateSchemaParity proves that the migrated document parses to the same
// configuration as the input, on the complete reference example. The failure
// mode is a silent semantic drift that a re-parse alone would not catch.
func TestMigrateSchemaParity(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	before, err := Parse(raw)
	if err != nil {
		t.Fatalf("config.example.yaml: %v", err)
	}
	doc, _, err := Migrate(raw)
	if err != nil {
		t.Fatal(err)
	}
	after, err := Parse(doc)
	if err != nil {
		t.Fatalf("migrated document does not parse: %v", err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("migrated configuration differs:\nbefore=%+v\nafter=%+v", before, after)
	}
}

// TestMigrateIsIdempotent proves that a second migration of the migrated
// document changes nothing and gives the same bytes.
func TestMigrateIsIdempotent(t *testing.T) {
	raw := `version: 1
sources:
  docker:
    kind: Docker
    base_url: https://docker.example.internal/
    api_version: 1.56
services:
  - id: media
    sources:
      docker: { source: docker, container_name: app }
`
	first, changes, err := Migrate([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) == 0 {
		t.Fatal("first migration made no change")
	}
	second, changes2, err := Migrate(first)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes2) != 0 {
		t.Fatalf("second migration changed %v", changes2)
	}
	if string(first) != string(second) {
		t.Fatalf("second migration gave different bytes:\n%s\n---\n%s", first, second)
	}
}

// TestMigrateKeepsCommentsAndOrder proves that the re-emitted document keeps
// the comments and the key order of the input, so a dry-run diff stays
// readable.
func TestMigrateKeepsCommentsAndOrder(t *testing.T) {
	raw := `# leading comment
version: 1
sources:
  gatus:
    # source comment
    kind: gatus
    base_url: https://gatus.example.internal
services: []
`
	doc, _, err := Migrate([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	text := string(doc)
	for _, want := range []string{"# leading comment", "# source comment"} {
		if !strings.Contains(text, want) {
			t.Fatalf("doc lost %q:\n%s", want, text)
		}
	}
	if strings.Index(text, "version:") > strings.Index(text, "sources:") {
		t.Fatalf("key order changed:\n%s", text)
	}
}

// TestMigrateFileRefusesUnsafeFiles proves that MigrateFile keeps the file
// rules of LoadFile: owner-only mode and no symbolic link.
func TestMigrateFileRefusesUnsafeFiles(t *testing.T) {
	dir := t.TempDir()
	raw := []byte("version: 1\nsources:\n  gatus:\n    kind: gatus\n    base_url: https://gatus.example.internal\n")
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := MigrateFile(path); err == nil {
		t.Fatal("MigrateFile accepted a group-readable file")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := MigrateFile(path); err != nil {
		t.Fatalf("MigrateFile refused a mode 0600 file: %v", err)
	}
	link := filepath.Join(dir, "link.yaml")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := MigrateFile(link); err == nil {
		t.Fatal("MigrateFile accepted a symbolic link")
	}
}
