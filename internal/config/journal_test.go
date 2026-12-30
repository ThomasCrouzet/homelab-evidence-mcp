package config

import (
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// This test detects a journal limit that is on by default, that accepts an
// unbounded value, or that the strict parser rejects.

func journalConfigBase(limits string) []byte {
	return []byte(`
version: 1
limits:
` + limits + `
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
services: []
`)
}

func TestParseJournalDisabledByDefault(t *testing.T) {
	cfg, err := Parse(journalConfigBase(""))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Limits.JournalMaxEntries != 0 {
		t.Fatalf("journal_max_entries=%d, want 0 (disabled)", cfg.Limits.JournalMaxEntries)
	}
	if cfg.Limits.JournalMaxBytes != 0 {
		t.Fatalf("journal_max_bytes=%d, want 0 while disabled", cfg.Limits.JournalMaxBytes)
	}
}

func TestParseJournalEnabled(t *testing.T) {
	cfg, err := Parse(journalConfigBase("  journal_max_entries: 64\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Limits.JournalMaxEntries != 64 {
		t.Fatalf("journal_max_entries=%d, want 64", cfg.Limits.JournalMaxEntries)
	}
	if cfg.Limits.JournalMaxBytes != evidence.DefaultJournalMaxBytes {
		t.Fatalf("journal_max_bytes=%d, want the default %d", cfg.Limits.JournalMaxBytes, evidence.DefaultJournalMaxBytes)
	}

	cfg, err = Parse(journalConfigBase("  journal_max_entries: 64\n  journal_max_bytes: 65536\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Limits.JournalMaxBytes != 65536 {
		t.Fatalf("journal_max_bytes=%d, want 65536", cfg.Limits.JournalMaxBytes)
	}
}

func TestParseJournalRejectsOutOfRange(t *testing.T) {
	for _, limits := range []string{
		"  journal_max_entries: -1\n",
		"  journal_max_entries: 1001\n",
		"  journal_max_entries: 64\n  journal_max_bytes: 4095\n",
		"  journal_max_entries: 64\n  journal_max_bytes: 67108865\n",
	} {
		if _, err := Parse(journalConfigBase(limits)); err == nil {
			t.Fatalf("limits %q were accepted", limits)
		}
	}
}

func TestParseJournalBytesWithoutEntriesStaysDisabled(t *testing.T) {
	// The byte budget is validated on its own, like the evidence cache
	// budget. Without entries the journal stays disabled.
	cfg, err := Parse(journalConfigBase("  journal_max_bytes: 65536\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Limits.JournalMaxEntries != 0 {
		t.Fatalf("journal_max_entries=%d, want 0 (disabled)", cfg.Limits.JournalMaxEntries)
	}
	if cfg.Limits.JournalMaxBytes != 0 {
		t.Fatalf("journal_max_bytes=%d, want 0 while disabled", cfg.Limits.JournalMaxBytes)
	}
}
