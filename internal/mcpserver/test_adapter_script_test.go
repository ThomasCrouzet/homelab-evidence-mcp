package mcpserver

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// testAdapterScriptRow extracts one row of the kind table in
// scripts/test-adapter.sh. The script holds one line per kind in the form
//
//	kind directory
//
// inside the kind_table heredoc. The test refuses a drift between the script
// and the catalog.
var testAdapterScriptRow = regexp.MustCompile(`(?m)^([a-z0-9_]+) ([a-z0-9_]+)$`)

// scriptKindTable reads the kind table of scripts/test-adapter.sh.
func scriptKindTable(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile("../../scripts/test-adapter.sh")
	if err != nil {
		t.Fatalf("read the script: %v", err)
	}
	start := strings.Index(string(raw), "kind_table() {")
	if start < 0 {
		t.Fatal("the script has no kind_table function")
	}
	rest := string(raw)[start:]
	// The heredoc opens with <<'EOF' and closes with EOF on its own line.
	open := strings.Index(rest, "\n")
	if open < 0 {
		t.Fatal("the kind_table function has no body")
	}
	rest = rest[open+1:]
	end := strings.Index(rest, "\nEOF\n")
	if end < 0 {
		t.Fatal("the kind_table heredoc has no closing EOF")
	}
	block := rest[:end]
	rows := map[string]string{}
	for _, match := range testAdapterScriptRow.FindAllStringSubmatch(block, -1) {
		rows[match[1]] = match[2]
	}
	if len(rows) == 0 {
		t.Fatal("the kind table has no row")
	}
	return rows
}

// TestTestAdapterScriptListsEveryKind proves that the per-adapter test script
// knows every registered kind and maps it to its adapter package directory.
// The script is the fast local path, so a kind that it misses would skip the
// adapter tests without a visible error.
func TestTestAdapterScriptListsEveryKind(t *testing.T) {
	rows := scriptKindTable(t)

	scriptKinds := make([]string, 0, len(rows))
	for kind := range rows {
		scriptKinds = append(scriptKinds, kind)
	}
	slices.Sort(scriptKinds)

	var catalogKinds []string
	for _, kind := range builtinCatalog().Kinds() {
		catalogKinds = append(catalogKinds, string(kind.Name))
	}
	slices.Sort(catalogKinds)

	if !slices.Equal(scriptKinds, catalogKinds) {
		t.Errorf("script kinds %v, catalog kinds %v", scriptKinds, catalogKinds)
	}

	// Each mapped directory holds the adapter package of the kind.
	for kind, dir := range rows {
		info, err := os.Stat("../../internal/adapters/" + dir)
		if err != nil || !info.IsDir() {
			t.Errorf("kind %s maps to %s, which is not a directory", kind, dir)
		}
	}
}

// TestTestAdapterScriptSelfTestPasses runs the self-test of the script. The
// self-test covers the argument validation and the failure propagation.
func TestTestAdapterScriptSelfTestPasses(t *testing.T) {
	cmd := exec.Command("bash", "../../scripts/test-adapter.sh", "--self-test")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("self-test: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "ok") {
		t.Fatalf("self-test output: %s", out)
	}
}

// TestTestAdapterScriptMapsKindToItsAdapter proves that each table row maps
// the kind to the adapter package that its descriptor imports. The descriptor
// file is the one that calls config.BindingCodecFor with the kind name. A
// swapped row, such as gatus mapping to loki, fails here.
func TestTestAdapterScriptMapsKindToItsAdapter(t *testing.T) {
	rows := scriptKindTable(t)
	files, err := filepath.Glob("kind_*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob the kind descriptors: %v", err)
	}
	for kind, dir := range rows {
		call := `BindingCodecFor("` + kind + `")`
		importPath := "internal/adapters/" + dir + `"`
		matched := false
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatalf("read %s: %v", file, err)
			}
			if !strings.Contains(string(raw), call) {
				continue
			}
			matched = true
			if !strings.Contains(string(raw), importPath) {
				t.Errorf("kind %s maps to %s, but %s imports no such adapter", kind, dir, file)
			}
		}
		if !matched {
			t.Errorf("no descriptor file calls %s", call)
		}
	}
}

// TestTestAdapterScriptRefusesExtraArguments proves that the script rejects a
// second positional argument with the usage message. An ignored argument
// would run one kind while the operator named another.
func TestTestAdapterScriptRefusesExtraArguments(t *testing.T) {
	cmd := exec.Command("bash", "../../scripts/test-adapter.sh", "gatus", "loki")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("error %v, want exit code 2", err)
	}
	if !strings.Contains(stderr.String(), "usage:") {
		t.Errorf("stderr %q, want the usage message", stderr.String())
	}
}

// TestTestAdapterScriptSourcesWithoutSideEffects proves that sourcing the
// script only defines its functions. scripts/test-e2e.sh sources it to reuse
// the kind table, so a sourced script must not start a run.
func TestTestAdapterScriptSourcesWithoutSideEffects(t *testing.T) {
	cmd := exec.Command("bash", "-c", `source "../../scripts/test-adapter.sh"; printf 'sourced ok\n'`)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("source the script: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "sourced ok") {
		t.Fatalf("output: %s", out)
	}
}
