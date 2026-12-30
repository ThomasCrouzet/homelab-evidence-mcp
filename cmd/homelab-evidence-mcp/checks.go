package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/initconfig"
)

// runLint reports the lint findings of a validated configuration. It exits 0
// without findings, 1 with findings or on an output fault, and 2 on a usage or
// configuration error that the caller already handled.
func runLint(cfg *config.Config, jsonOutput bool, stdout, stderr io.Writer) int {
	findings := config.Lint(cfg)
	if findings == nil {
		findings = []config.Finding{}
	}
	if jsonOutput {
		report := struct {
			Findings     []config.Finding `json:"findings"`
			WarningCount int              `json:"warning_count"`
		}{Findings: findings, WarningCount: len(findings)}
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(report); err != nil {
			_, _ = fmt.Fprintf(stderr, "error: lint output failed\n")
			return 1
		}
	} else {
		for _, finding := range findings {
			_, _ = fmt.Fprintf(stdout, "warning [%s] %s: %s\n", finding.Code, finding.Path, finding.Note)
		}
		if len(findings) == 0 {
			_, _ = fmt.Fprintln(stdout, "lint: no warnings")
		} else {
			_, _ = fmt.Fprintf(stdout, "lint: %d warning(s)\n", len(findings))
		}
	}
	if len(findings) > 0 {
		return 1
	}
	return 0
}

// runMigrate explains the current schema form of the configuration file at
// configPath. Without an output path it prints the migrated document and
// changes no file. With an output path it writes the document with the rules
// of --init. It exits 0 on success, 1 on a write fault, and 2 on a usage or
// configuration error, on a --force without an --output, on a control
// character in the output path, and on an existing output without force.
func runMigrate(configPath, output string, force bool, stdout, stderr io.Writer) int {
	if force && output == "" {
		initError(stderr, errors.New("--force requires --output"))
		return 2
	}
	if strings.IndexFunc(output, unicode.IsControl) >= 0 {
		initError(stderr, errors.New("--output must not contain a control character"))
		return 2
	}
	doc, changes, err := config.MigrateFile(configPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %s\n", sanitizeStartupError(err))
		return 2
	}
	if output == "" {
		_, _ = fmt.Fprintln(stdout, "migration dry-run: the input file is unchanged")
	}
	changed := 0
	for _, change := range changes {
		if change.Action == "change" {
			changed++
		}
	}
	if changed == 0 {
		_, _ = fmt.Fprintln(stdout, "no changes: the migration keeps every value as written")
	}
	for _, change := range changes {
		_, _ = fmt.Fprintf(stdout, "%s [%s] %s: %s\n", change.Action, change.Code, change.Path, change.Note)
	}
	if output == "" {
		_, _ = fmt.Fprintln(stdout, "migrated document:")
		_, _ = stdout.Write(doc)
		return 0
	}
	if err := initconfig.WriteFile(string(doc), output, force); err != nil {
		_, _ = fmt.Fprintf(stderr, "error: %s\n", sanitizeStartupError(err))
		if errors.Is(err, initconfig.ErrExists) {
			return 2
		}
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "Wrote %s\n", output)
	return 0
}
