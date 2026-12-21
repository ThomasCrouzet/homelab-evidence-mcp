package redactcheck_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redactcheck"
)

const suitePath = "testdata/redaction-suite.json"
const rulesPath = "testdata/redaction-rules.json"

func TestSanitizedSuitePasses(t *testing.T) {
	var out, errb bytes.Buffer
	code := redactcheck.Run(redactcheck.Options{
		CasesPath: suitePath,
		RulesPath: rulesPath,
	}, &out, &errb)
	if code != redactcheck.ExitOK {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, out.String(), errb.String())
	}
	if errb.Len() != 0 {
		t.Fatalf("stderr=%s", errb.String())
	}
	for _, id := range []string{
		"header-authorization", "header-cookie", "json-api-key", "json-password",
		"url-query-token", "log-line-password", "custom-session-id", "custom-exact-value",
	} {
		if !strings.Contains(out.String(), "case "+id+": ok\n") {
			t.Fatalf("case %q did not run: %s", id, out.String())
		}
	}
	if !strings.Contains(out.String(), "rules: 2 configured, 9 built-in") {
		t.Fatalf("stdout=%s", out.String())
	}
}

// TestDiagnosticsNeverRevealMatchedValues proves that a failing case reports
// the case id and rule indices only. The test supplies its own rule so that a
// known value stays unredacted.
func TestDiagnosticsNeverRevealMatchedValues(t *testing.T) {
	const secret = "EXAMPLE-SECRET-VALUE-42"
	dir := t.TempDir()
	cases := filepath.Join(dir, "cases.json")
	writeFile(t, cases, `{"version":1,"cases":[
	  {"id":"leaked-token","input":"plain `+secret+` tail","removed":["`+secret+`"],"preserved":["plain", "tail"]}
	]}`)

	var out, errb bytes.Buffer
	code := redactcheck.Run(redactcheck.Options{CasesPath: cases, Stdin: strings.NewReader("")}, &out, &errb)
	if code != redactcheck.ExitFailed {
		t.Fatalf("code=%d stdout=%s", code, out.String())
	}
	report := out.String() + errb.String()
	if strings.Contains(report, secret) {
		t.Fatalf("the report reveals the value: %s", report)
	}
	if !strings.Contains(report, "case leaked-token: FAIL") {
		t.Fatalf("the report hides the case id: %s", report)
	}
	if !strings.Contains(report, "removed 1: the value survives redaction (rules none)") {
		t.Fatalf("the report hides the rule index: %s", report)
	}
}

// TestPreservedAssertionDetectsOverRedaction proves that a rule that removes
// benign text fails the case and names the rule.
func TestPreservedAssertionDetectsOverRedaction(t *testing.T) {
	dir := t.TempDir()
	cases := filepath.Join(dir, "cases.json")
	writeFile(t, cases, `{"version":1,"cases":[{"id":"too-broad","input":"GET /status 200","preserved":["GET /status"]}]}`)
	rules := filepath.Join(dir, "rules.json")
	writeFile(t, rules, `[{"exact":"GET"}]`)
	var out, errb bytes.Buffer
	code := redactcheck.Run(redactcheck.Options{CasesPath: cases, RulesPath: rules}, &out, &errb)
	if code != redactcheck.ExitFailed {
		t.Fatalf("code=%d stdout=%s", code, out.String())
	}
	if !strings.Contains(out.String(), "preserved 1: redaction removed the value (rules 0)") {
		t.Fatalf("stdout=%s", out.String())
	}
}

func TestReadsCasesFromStdin(t *testing.T) {
	suite := `{"version":1,"cases":[{"id":"stdin-case","input":"login attempt failed password=EXAMPLE-STDIN-VALUE","removed":["EXAMPLE-STDIN-VALUE"],"preserved":["login attempt failed"]}]}`
	var out, errb bytes.Buffer
	code := redactcheck.Run(redactcheck.Options{
		CasesPath: "-",
		Stdin:     strings.NewReader(suite),
	}, &out, &errb)
	if code != redactcheck.ExitOK {
		t.Fatalf("code=%d stdout=%s stderr=%s", code, out.String(), errb.String())
	}
	if !strings.Contains(out.String(), "case stdin-case: ok") {
		t.Fatalf("stdout=%s", out.String())
	}
}

func TestDefaultCasesPathReadsStdin(t *testing.T) {
	var out, errb bytes.Buffer
	code := redactcheck.Run(redactcheck.Options{
		Stdin: strings.NewReader(`{"version":1,"cases":[{"id":"a","input":"x","preserved":["x"]}]}`),
	}, &out, &errb)
	if code != redactcheck.ExitOK {
		t.Fatalf("code=%d stderr=%s", code, errb.String())
	}
}

func TestInvalidRuleReportsIndexOnly(t *testing.T) {
	rules := filepath.Join(t.TempDir(), "rules.json")
	writeFile(t, rules, `[{"regex":"ok"},{"regex":"(unclosed-EXAMPLE-PATTERN"}]`)
	var out, errb bytes.Buffer
	code := redactcheck.Run(redactcheck.Options{CasesPath: suitePath, RulesPath: rules}, &out, &errb)
	if code != redactcheck.ExitError {
		t.Fatalf("code=%d stdout=%s", code, out.String())
	}
	if strings.Contains(errb.String(), "unclosed-EXAMPLE-PATTERN") {
		t.Fatalf("the error reveals the pattern: %s", errb.String())
	}
	if !strings.Contains(errb.String(), "rule 1 is not a valid regular expression") {
		t.Fatalf("stderr=%s", errb.String())
	}
	if strings.TrimSpace(out.String()) != "" {
		t.Fatalf("a rule error wrote a report: %s", out.String())
	}
}

func TestMalformedSuiteIsAUsageError(t *testing.T) {
	cases := filepath.Join(t.TempDir(), "cases.json")
	writeFile(t, cases, `{"version":1,"cases":[{"id":"a","input":"EXAMPLE-BROKEN}`)
	var out, errb bytes.Buffer
	code := redactcheck.Run(redactcheck.Options{CasesPath: cases}, &out, &errb)
	if code != redactcheck.ExitError {
		t.Fatalf("code=%d", code)
	}
	if !strings.Contains(errb.String(), "invalid JSON") {
		t.Fatalf("stderr=%s", errb.String())
	}
	if strings.Contains(errb.String(), "EXAMPLE-BROKEN") {
		t.Fatalf("the error echoes the input: %s", errb.String())
	}
}

func TestRejectsUnknownCaseField(t *testing.T) {
	cases := filepath.Join(t.TempDir(), "cases.json")
	writeFile(t, cases, `{"version":1,"cases":[{"id":"a","input":"x","remove":["y"]}]}`)
	var out, errb bytes.Buffer
	code := redactcheck.Run(redactcheck.Options{CasesPath: cases}, &out, &errb)
	if code != redactcheck.ExitError {
		t.Fatalf("code=%d stdout=%s", code, out.String())
	}
}

func TestRejectsTooManyCases(t *testing.T) {
	suite := redactcheck.Suite{Version: 1}
	for i := 0; i <= redactcheck.MaxCases; i++ {
		suite.Cases = append(suite.Cases, redactcheck.Case{
			ID:        fmt.Sprintf("case-%d", i),
			Input:     "x",
			Preserved: []string{"x"},
		})
	}
	raw, err := json.Marshal(suite)
	if err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	code := redactcheck.Run(redactcheck.Options{
		Stdin: strings.NewReader(string(raw)),
	}, &out, &errb)
	if code != redactcheck.ExitError || !strings.Contains(errb.String(), "at most 512 cases") {
		t.Fatalf("code=%d stderr=%s", code, errb.String())
	}
}

// TestPackageMakesNoNetworkRequest lists every dependency, direct or not. The
// command must stay offline, so a dependency on a network package fails.
func TestPackageMakesNoNetworkRequest(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	deps := strings.Fields(string(out))
	if !slices.Contains(deps, "github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction") {
		t.Fatalf("the dependency list is not complete: %v", deps)
	}
	for _, dep := range deps {
		if dep == "net" || strings.HasPrefix(dep, "net/") {
			t.Fatalf("the package depends on %q", dep)
		}
	}
}

// TestFalseAssurance holds suites that must not pass, and suites whose report
// would reveal a value or forge a result line.
func TestFalseAssurance(t *testing.T) {
	tests := []struct {
		name, suite, rules string
		code               int
		want, reject       string
	}{
		{
			name:  "a part of the value survives",
			suite: `{"id":"a","input":"password=alpha EXAMPLE-TAIL","removed":["alpha EXAMPLE-TAIL"]}`,
			code:  redactcheck.ExitFailed, want: "removed 1: the value survives redaction", reject: "EXAMPLE-TAIL",
		},
		{
			name:  "only control character cleanup changed the value",
			suite: `{"id":"a","input":"x EXAMPLE\u0001TAIL y","removed":["EXAMPLE\u0001TAIL"]}`,
			code:  redactcheck.ExitFailed, want: "removed 1: the value survives redaction", reject: "TAIL",
		},
		{
			name:  "one of two occurrences survives",
			suite: `{"id":"a","input":"password=EXAMPLE-TWICE then EXAMPLE-TWICE","removed":["EXAMPLE-TWICE"]}`,
			code:  redactcheck.ExitFailed, want: "removed 1: the value survives redaction", reject: "EXAMPLE-TWICE",
		},
		{
			name:  "the rule sees the cleaned text, as in the server",
			suite: `{"id":"a","input":"password\u0001=EXAMPLE-VALUE","removed":["EXAMPLE-VALUE"]}`,
			code:  redactcheck.ExitOK, want: "case a: ok",
		},
		{
			name:  "the case has no assertion",
			suite: `{"id":"a","input":"password=x"}`,
			code:  redactcheck.ExitError, want: "case 0 has no assertion",
		},
		{
			name:  "the id holds a removed value",
			suite: `{"id":"x-EXAMPLE-ID","input":"EXAMPLE-ID","removed":["EXAMPLE-ID"]}`,
			code:  redactcheck.ExitError, want: "case 0", reject: "EXAMPLE-ID",
		},
		{
			name:  "the id holds text that a rule matches",
			suite: `{"id":"sk-EXAMPLEPROVIDERKEY0123456789","input":"x","preserved":["x"]}`,
			code:  redactcheck.ExitOK, want: "case [REDACTED]: ok", reject: "EXAMPLEPROVIDERKEY",
		},
		{
			name:  "the id forges a result line",
			suite: `{"id":"a: ok\ncase b","input":"x","preserved":["x"]}`,
			code:  redactcheck.ExitError, want: "case 0", reject: "case b",
		},
		{
			name:  "an empty match redacts nothing",
			suite: `{"id":"a","input":"abc","expect_rules":[0]}`, rules: `[{"regex":"z*"}]`,
			code: redactcheck.ExitFailed, want: "rule 0 did not match",
		},
		{
			name:  "the file is larger than the limit",
			suite: `{"id":"a","input":"x","preserved":["x"]}` + strings.Repeat(" ", redactcheck.MaxFileBytes),
			code:  redactcheck.ExitError, want: "larger than",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := redactcheck.Options{Stdin: strings.NewReader(`{"version":1,"cases":[` + tt.suite + `]}`)}
			if tt.rules != "" {
				opts.RulesPath = filepath.Join(t.TempDir(), "rules.json")
				writeFile(t, opts.RulesPath, tt.rules)
			}
			var out, errb bytes.Buffer
			code := redactcheck.Run(opts, &out, &errb)
			report := out.String() + errb.String()
			if code != tt.code || !strings.Contains(report, tt.want) {
				t.Fatalf("code=%d want=%d %q report=%.400s", code, tt.code, tt.want, report)
			}
			if tt.reject != "" && strings.Contains(report, tt.reject) {
				t.Fatalf("the report holds %q: %.400s", tt.reject, report)
			}
		})
	}
}

func TestCaseReportsExpectedRuleThatDidNotMatch(t *testing.T) {
	cases := filepath.Join(t.TempDir(), "cases.json")
	writeFile(t, cases, `{"version":1,"cases":[{"id":"missed","input":"nothing here","expect_rules":[0]}]}`)
	rules := filepath.Join(t.TempDir(), "rules.json")
	writeFile(t, rules, `[{"exact":"EXAMPLE-NEVER-PRESENT"}]`)
	var out, errb bytes.Buffer
	code := redactcheck.Run(redactcheck.Options{CasesPath: cases, RulesPath: rules}, &out, &errb)
	if code != redactcheck.ExitFailed {
		t.Fatalf("code=%d", code)
	}
	if !strings.Contains(out.String(), "expected 1: rule 0 did not match (rules none)") {
		t.Fatalf("stdout=%s", out.String())
	}
}

func TestRemovedValueThatIsAbsentFromInputFails(t *testing.T) {
	cases := filepath.Join(t.TempDir(), "cases.json")
	writeFile(t, cases, `{"version":1,"cases":[{"id":"stale","input":"nothing here","removed":["EXAMPLE-ABSENT"]}]}`)
	var out, errb bytes.Buffer
	code := redactcheck.Run(redactcheck.Options{CasesPath: cases}, &out, &errb)
	if code != redactcheck.ExitFailed {
		t.Fatalf("code=%d", code)
	}
	if !strings.Contains(out.String(), "removed 1: the value is absent from the input") {
		t.Fatalf("stdout=%s", out.String())
	}
	if strings.Contains(out.String(), "EXAMPLE-ABSENT") {
		t.Fatalf("the report echoes the value: %s", out.String())
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
