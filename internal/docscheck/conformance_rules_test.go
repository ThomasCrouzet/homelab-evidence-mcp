package docscheck

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The rules of this file check three pages:
//   - docs/upstream-fixtures.md states the compatibility level, the upstream
//     version, and the evidence of every adapter.
//   - docs/verification-records.md defines the record fields and refuses a
//     record that leaks a credential, names a private address, or misses a
//     field.
//   - docs/adding-an-adapter.md holds the conformance guide and the same
//     example adapter that the test code compiles.

const (
	guideExampleStart = "<!-- conformance-example:start -->"
	guideExampleEnd   = "<!-- conformance-example:end -->"
	codeExampleStart  = "// conformance-example:start"
	codeExampleEnd    = "// conformance-example:end"
	exampleTestFile   = "internal/mcpserver/example_adapter_test.go"
	suiteTestFile     = "internal/mcpserver/conformance_test.go"
)

// recordFields lists the lines that every verification record needs.
var recordFields = []string{"Release", "Source", "Upstream version", "Date",
	"Method", "Endpoints", "Credential scope", "Evidence", "Result"}

var (
	// privateAddress finds a private or loopback address in a record.
	privateAddress = regexp.MustCompile(`\b(10\.\d{1,3}\.\d{1,3}\.\d{1,3}|192\.168\.\d{1,3}\.\d{1,3}|` +
		`172\.(1[6-9]|2[0-9]|3[01])\.\d{1,3}\.\d{1,3}|127\.\d{1,3}\.\d{1,3}\.\d{1,3}|` +
		`169\.254\.\d{1,3}\.\d{1,3}|100\.(6[4-9]|[7-9]\d|1[01]\d|12[0-7])\.\d{1,3}\.\d{1,3})\b|` +
		`(?i)\blocalhost\b|\b[a-z0-9-]+\.(internal|local|lan|home|home\.arpa|ts\.net)\b|` +
		`::1\b|\bf[cd][0-9a-f]{2}:[0-9a-f:]+|\bfe80:`)
	// credentialText finds a value that looks like a credential.
	credentialText = regexp.MustCompile(`(?i)(bearer\s+[a-z0-9._~+/=-]{8,}|` +
		`(token|password|passwd|secret|api[_-]?key)\s*[:=]\s*\S{4,}|` +
		`\bgh[opsur]_[a-z0-9]{20,}|://[^/\s:@]+:[^/\s@]+@|` +
		`\b[a-f0-9]{32,}\b|\b[a-z0-9_-]{40,}\b)`)
	// liveLevel finds the level of a live-verified row. The row names the
	// project release that its record tested.
	liveLevel = regexp.MustCompile(`^live-verified on (v\d+\.\d+\.\d+)$`)
	// checkName finds the name of each check of the conformance suite.
	checkName = regexp.MustCompile(`(?m)^\t\{"([a-z0-9-]+)", check\w+\},$`)
)

// fixtureRow is one adapter item of the compatibility matrix. A row keeps the
// source lines, so a version that holds dots is read without ambiguity.
type fixtureRow struct {
	name  string
	lines []string
}

// field gives the text after a prefix on the first line that starts with it.
func (r fixtureRow) field(prefix string) string {
	for _, line := range r.lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, prefix))
		}
	}
	return ""
}

// testedRelease gives the release that a live-verified row names. It is empty
// for every other row.
func (r fixtureRow) testedRelease() string {
	if match := liveLevel.FindStringSubmatch(r.field("Compatibility:")); match != nil {
		return match[1]
	}
	return ""
}

// fixtureRows splits the Matrix section into adapter items. The level list
// above the matrix is not read.
func fixtureRows(text string) []fixtureRow {
	start := strings.Index(text, "\n## Matrix")
	if start < 0 {
		return nil
	}
	text = text[start:]
	if end := strings.Index(text[1:], "\n## "); end >= 0 {
		text = text[:end+1]
	}
	var rows []fixtureRow
	for _, item := range strings.Split(text, "\n- ")[1:] {
		lines := strings.Split(item, "\n")
		name := ""
		if from := strings.Index(lines[0], "**"); from >= 0 {
			if to := strings.Index(lines[0][from+2:], "**"); to > 0 {
				name = lines[0][from+2 : from+2+to]
			}
		}
		rows = append(rows, fixtureRow{name: name, lines: lines})
	}
	return rows
}

// sourceName gives the source id of an adapter row name.
func sourceName(name string) string {
	name = strings.ToLower(strings.Join(strings.Fields(name), "-"))
	return strings.ReplaceAll(name, "-engine", "")
}

// fixtureProblems checks the compatibility rows and gives the sources.
func fixtureProblems(text string, records map[string]string) ([]string, []string) {
	var problems, sources []string
	rows := fixtureRows(text)
	if len(rows) == 0 {
		return []string{"upstream-fixtures.md: the matrix has no adapter row"}, nil
	}
	for _, row := range rows {
		if row.name == "" {
			problems = append(problems, "upstream-fixtures.md: an adapter row has no name")
			continue
		}
		name := sourceName(row.name)
		sources = append(sources, name)
		level := row.field("Compatibility:")
		tested := row.testedRelease()
		switch {
		case level == "unverified" || tested != "":
		case level == "live-verified":
			problems = append(problems, fmt.Sprintf("upstream-fixtures.md: %s claims live verification without the release that its record tested", name))
		case level == "":
			problems = append(problems, fmt.Sprintf("upstream-fixtures.md: %s does not state Compatibility:", name))
		default:
			problems = append(problems, fmt.Sprintf("upstream-fixtures.md: %s has the unknown compatibility level %q", name, level))
		}
		if row.field("Upstream version:") == "" {
			problems = append(problems, fmt.Sprintf("upstream-fixtures.md: %s does not state Upstream version:", name))
		}
		if row.field("Evidence:") == "" {
			problems = append(problems, fmt.Sprintf("upstream-fixtures.md: %s does not state Evidence:", name))
		}
		if tested != "" && !hasRecord(records, name, tested, row.field("Upstream version:"), strings.Join(row.lines, " ")) {
			problems = append(problems, fmt.Sprintf("upstream-fixtures.md: %s claims live verification without a complete %s record", name, tested))
		}
		if level == "unverified" && liveClaim.MatchString(strings.Join(row.lines, " ")) {
			problems = append(problems, fmt.Sprintf("upstream-fixtures.md: %s states unverified and also claims live verification", name))
		}
	}
	slices.Sort(sources)
	return problems, sources
}

// hasRecord reports that the row names a complete record of a passed run. The
// record must have the source, the release, and the upstream version of the row.
func hasRecord(records map[string]string, source, release, version, row string) bool {
	for id, body := range records {
		if !strings.HasPrefix(id, "VR-") || !strings.Contains(row, id) ||
			field(body, "Source") != source || field(body, "Release") != release {
			continue
		}
		complete := !slices.ContainsFunc(recordFields, func(name string) bool { return field(body, name) == "" })
		tested := regexp.MustCompile(`(^|[^0-9.])` + regexp.QuoteMeta(strings.TrimPrefix(field(body, "Upstream version"), "v")) + `($|[^0-9.])`)
		if complete && tested.MatchString(version) && strings.HasPrefix(field(body, "Result"), "pass") {
			return true
		}
	}
	return false
}

// recordReleaseProblems refuses a record for a release that has no tag, and a
// record for a release that is newer than the metadata release. An older release
// is valid, because a record is a dated fact about the release that it names. A
// checkout without tags skips the tag rule.
func recordReleaseProblems(records map[string]string, tags []string, current string) []string {
	var problems []string
	for id, body := range records {
		release := field(body, "Release")
		if !strings.HasPrefix(id, "VR-") || release == "" {
			continue
		}
		if len(tags) > 0 && !slices.Contains(tags, release) {
			problems = append(problems, fmt.Sprintf("verification-records.md: %s names the release %q, which has no tag", id, release))
		}
		if slices.Compare(releaseNumbers(release), releaseNumbers(current)) > 0 {
			problems = append(problems, fmt.Sprintf("verification-records.md: %s names the release %q, which is newer than %s", id, release, current))
		}
	}
	return problems
}

// releaseNumbers gives the numbers of a release, so that v0.10.0 is newer than
// v0.9.0.
func releaseNumbers(release string) []int {
	var numbers []int
	for _, part := range strings.Split(strings.TrimPrefix(release, "v"), ".") {
		number, err := strconv.Atoi(part)
		if err != nil {
			return nil
		}
		numbers = append(numbers, number)
	}
	return numbers
}

// recordProblems refuses a page that leaks a credential or a private address,
// and a record that misses a field.
func recordProblems(page string, records map[string]string) []string {
	var problems []string
	for _, line := range strings.Split(page, "\n") {
		if privateAddress.MatchString(line) {
			problems = append(problems, "verification-records.md: a line names a private address")
		}
		if credentialText.MatchString(line) {
			problems = append(problems, "verification-records.md: a line carries a credential value")
		}
	}
	for id, body := range records {
		if !strings.HasPrefix(id, "VR-") {
			continue
		}
		for _, name := range recordFields {
			if field(body, name) == "" {
				problems = append(problems, fmt.Sprintf("verification-records.md: %s has no %s line", id, name))
			}
		}
		if method := field(body, "Method"); method != "" && !strings.HasPrefix(method, "GET ") {
			problems = append(problems, fmt.Sprintf("verification-records.md: %s does not name a GET method", id))
		}
		if endpoints := field(body, "Endpoints"); endpoints != "" && !strings.Contains(endpoints, "/") {
			problems = append(problems, fmt.Sprintf("verification-records.md: %s names no endpoint path", id))
		}
	}
	return problems
}

// markedBlock gives the text between two markers, without the markers.
func markedBlock(text, start, end string) (string, bool) {
	i := strings.Index(text, start)
	if i < 0 {
		return "", false
	}
	rest := text[i+len(start):]
	j := strings.Index(rest, end)
	if j < 0 {
		return "", false
	}
	block := strings.TrimSpace(rest[:j])
	block = strings.TrimPrefix(block, "```go")
	block = strings.TrimSuffix(block, "```")
	return strings.TrimSpace(block), true
}

// guideProblems checks the guide and compares its example with the test code.
func guideProblems(page, exampleCode, suiteCode string) []string {
	var problems []string
	for _, heading := range []string{"## Conformance suite", "## Review checklist"} {
		if !strings.Contains(page, "\n"+heading+"\n") {
			problems = append(problems, "docs/adding-an-adapter.md: missing heading "+heading)
		}
	}
	checks := checkName.FindAllStringSubmatch(suiteCode, -1)
	if len(checks) == 0 {
		problems = append(problems, "docs/adding-an-adapter.md: the suite code has no check list")
	}
	for _, check := range checks {
		if !strings.Contains(page, "\n- `"+check[1]+"`:") {
			problems = append(problems, "docs/adding-an-adapter.md: the guide does not describe the check "+check[1])
		}
	}
	if !strings.Contains(page, "registerConformanceCase") {
		problems = append(problems, "docs/adding-an-adapter.md: the guide does not name registerConformanceCase")
	}
	guideBlock, guideOK := markedBlock(page, guideExampleStart, guideExampleEnd)
	codeBlock, codeOK := markedBlock(exampleCode, codeExampleStart, codeExampleEnd)
	if !guideOK {
		problems = append(problems, "docs/adding-an-adapter.md: no marked example block")
	}
	if !codeOK {
		problems = append(problems, "docs/adding-an-adapter.md: the test code has no marked example block")
	}
	if guideOK && codeOK && guideBlock != codeBlock {
		problems = append(problems, "docs/adding-an-adapter.md: the example block differs from the test code")
	}
	return problems
}
