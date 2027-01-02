package docscheck

import (
	"strings"
	"testing"
)

// The conformance rules must refuse a page that hides a gap, a record that
// leaks a value, and an example that differs from the test code.

const goodMatrix = `
## Matrix

- **Gatus**:
  Compatibility: unverified
  Upstream version: Gatus v5.38.0
  Evidence: documented replay of ` + "`internal/adapters/upstream/testdata/gatus/statuses-v5.38.0.json`" + `
  Access path: ` + "`GET /api/v1/endpoints/statuses`" + `
  Gap: no live token-scope check
`

func matrixProblems(t *testing.T, matrix string, records map[string]string) []string {
	t.Helper()
	problems, _ := fixtureProblems(matrix, records)
	return problems
}

func TestMatrixRowNeedsThreeFields(t *testing.T) {
	if problems := matrixProblems(t, goodMatrix, nil); len(problems) != 0 {
		t.Fatalf("the good row fails: %v", problems)
	}
	cases := map[string]string{
		"no compatibility": strings.Replace(goodMatrix, "  Compatibility: unverified\n", "", 1),
		"no version":       strings.Replace(goodMatrix, "  Upstream version: Gatus v5.38.0\n", "", 1),
		"no evidence":      strings.Replace(goodMatrix, "  Evidence: documented replay of `internal/adapters/upstream/testdata/gatus/statuses-v5.38.0.json`\n", "", 1),
		"unknown level":    strings.Replace(goodMatrix, "Compatibility: unverified", "Compatibility: documented replay", 1),
	}
	for name, matrix := range cases {
		if problems := matrixProblems(t, matrix, nil); len(problems) == 0 {
			t.Fatalf("%s: the rule accepts the row", name)
		}
	}
}

func TestMatrixLiveClaimNeedsRecord(t *testing.T) {
	live := strings.Replace(goodMatrix, "Compatibility: unverified", "Compatibility: live-verified on v0.9.0", 1)
	if problems := matrixProblems(t, live, nil); len(problems) == 0 {
		t.Fatal("a live claim without a record passes")
	}
	live = strings.Replace(live, "Evidence: documented replay of", "Evidence: record VR-0001 and", 1)
	if problems := matrixProblems(t, live, map[string]string{"VR-0001": goodRecord}); len(problems) != 0 {
		t.Fatalf("a complete record does not satisfy a live claim: %v", problems)
	}
	for name, record := range map[string]string{
		"no scope":        strings.Replace(goodRecord, "Credential scope: read-only status token\n", "", 1),
		"no version":      strings.Replace(goodRecord, "Upstream version: 5.38.0\n", "", 1),
		"no endpoints":    strings.Replace(goodRecord, "Endpoints: /api/v1/endpoints/statuses\n", "", 1),
		"failed run":      strings.Replace(goodRecord, "Result: pass", "Result: fail", 1),
		"other version":   strings.Replace(goodRecord, "5.38.0", "5.37.0", 1),
		"version prefix":  strings.Replace(goodRecord, "5.38.0", "5.3", 1),
		"another release": strings.Replace(goodRecord, "v0.9.0", "v0.8.0", 1),
	} {
		if problems := matrixProblems(t, live, map[string]string{"VR-0001": record}); len(problems) == 0 {
			t.Errorf("%s: the record satisfies a live claim", name)
		}
	}
	for name, level := range map[string]string{
		"no release":      "live-verified",
		"other release":   "live-verified on v0.8.0",
		"partial release": "live-verified on v0.9",
		"release prefix":  "live-verified on v0.9.01",
	} {
		row := strings.Replace(live, "live-verified on v0.9.0", level, 1)
		if problems := matrixProblems(t, row, map[string]string{"VR-0001": goodRecord}); len(problems) == 0 {
			t.Errorf("%s: the row passes", name)
		}
	}
	unnamed := strings.Replace(live, "record VR-0001 and", "a transcript of", 1)
	if problems := matrixProblems(t, unnamed, map[string]string{"VR-0001": goodRecord}); len(problems) == 0 {
		t.Error("a live claim that does not name its record passes")
	}
}

// TestRecordPageLeaks scans the complete page, because a leak outside a
// VR- section or inside a code block is also public.
func TestRecordPageLeaks(t *testing.T) {
	good := repository(t)
	for name, text := range map[string]string{
		"code block":     "\n## VR-0009\n\n```text\nhost " + privateSample + "\n```\n",
		"other heading":  "\n## Notes\n\nhost " + privateSample + "\n",
		"overlay":        "\nhost 100" + ".101.7.9\n",
		"overlay name":   "\nhost nas.tail1234" + ".ts" + ".net\n",
		"IPv6":           "\nhost fd12" + ":3456:789a::20\n",
		"home name":      "\nhost gatus.home" + ".arpa\n",
		"bearer value":   "\nAuthorization: Bearer abcdefgh12345678\n",
		"vendor token":   "\nghp_" + strings.Repeat("a1", 12) + "\n",
		"basic userinfo": "\nhttps://user:hunter22@gatus.example/\n",
	} {
		bad := good
		bad.records += text
		if problems := check(bad); !strings.Contains(strings.Join(problems, "\n"), "verification-records.md: ") {
			t.Errorf("%s: the page passes", name)
		}
	}
}

// privateSample is assembled at run time so that the repository scan does not
// read a real address in the source.
var privateSample = "192" + ".168" + ".1.20"

const goodRecord = `VR-0001 · Gatus
Release: v0.9.0
Source: gatus
Upstream version: 5.38.0
Date: 2026-11-05
Method: GET /api/v1/endpoints/statuses
Endpoints: /api/v1/endpoints/statuses
Credential scope: read-only status token
Evidence: sanitized console transcript kept outside the repository
Result: pass
`

func TestRecordRules(t *testing.T) {
	records := map[string]string{"VR-0001": goodRecord}
	if problems := recordProblems(goodRecord, records); len(problems) != 0 {
		t.Fatalf("the good record fails: %v", problems)
	}
	cases := map[string]string{
		"missing version":   strings.Replace(goodRecord, "Upstream version: 5.38.0\n", "", 1),
		"missing scope":     strings.Replace(goodRecord, "Credential scope: read-only status token\n", "", 1),
		"missing endpoints": strings.Replace(goodRecord, "Endpoints: /api/v1/endpoints/statuses\n", "", 1),
		"private address":   strings.Replace(goodRecord, "sanitized console transcript", "transcript from "+privateSample, 1),
		"localhost":         strings.Replace(goodRecord, "sanitized console transcript", "transcript from localhost", 1),
		"token value":       strings.Replace(goodRecord, "read-only status token", "read-only status token="+strings.Repeat("ab12", 4), 1),
		"not a GET":         strings.Replace(goodRecord, "Method: GET ", "Method: POST ", 1),
	}
	for name, record := range cases {
		if problems := recordProblems(record, map[string]string{"VR-0001": record}); len(problems) == 0 {
			t.Fatalf("%s: the rule accepts the record", name)
		}
	}
}

// TestRecordReleaseRules compares the numbers of a release, not its text.
func TestRecordReleaseRules(t *testing.T) {
	records := map[string]string{"VR-0001": goodRecord}
	tags := []string{"v0.9.0", "v0.10.0"}
	for _, current := range []string{"v0.9.0", "v0.10.0", "v1.0.0"} {
		if problems := recordReleaseProblems(records, tags, current); len(problems) != 0 {
			t.Errorf("the metadata release %s refuses the record: %v", current, problems)
		}
	}
	if problems := recordReleaseProblems(records, tags, "v0.8.10"); len(problems) != 1 {
		t.Errorf("a record after the metadata release: problems %v", problems)
	}
	if problems := recordReleaseProblems(records, tags[1:], "v0.10.0"); len(problems) != 1 {
		t.Errorf("a record without a tag: problems %v", problems)
	}
}

func TestGuideHoldsTheExampleCode(t *testing.T) {
	const suite = "\t{\"fixture\", checkFixture},\n\t{\"error-body\", checkErrorBody},\n"
	code := codeExampleStart + "\ntype exampleRef struct{}\n" + codeExampleEnd + "\n"
	page := "\n## Conformance suite\n\nregisterConformanceCase\n\n- `fixture`: one.\n- `error-body`: two.\n" +
		"\n## Review checklist\n\n" + guideExampleStart + "\ntype exampleRef struct{}\n" + guideExampleEnd + "\n"
	if problems := guideProblems(page, code, suite); len(problems) != 0 {
		t.Fatalf("the good guide fails: %v", problems)
	}
	for name, problems := range map[string][]string{
		"changed example": guideProblems(page, strings.Replace(code, "struct{}", "struct{ X int }", 1), suite),
		"no checklist":    guideProblems(strings.Replace(page, "## Review checklist", "", 1), code, suite),
		"new check":       guideProblems(page, code, suite+"\t{\"new\", checkNew},\n"),
		"no check list":   guideProblems(page, code, ""),
	} {
		if len(problems) != 1 {
			t.Errorf("%s: problems %v", name, problems)
		}
	}
}
