// Package docscheck keeps the release and verification pages equal to the
// source version, the release tags, and the adapters of the repository.
package docscheck

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const root = "../../"

// state holds the pages and the repository facts that they must agree with.
type state struct {
	platforms, status, fixtures, records string

	version  string
	targets  []string // release targets of the release workflow
	adapters []string
	tags     []string // empty when the checkout has no tags
	atTag    bool     // HEAD is the commit that the tag of version names
}

var (
	matrixRow  = regexp.MustCompile("(?m)^\\| `(\\w+)` \\| [^|]+ \\| (\\S+) \\| (\\S+) \\| (\\S+) \\|$")
	installPin = regexp.MustCompile(`homelab-evidence-mcp@(v\S+)`)
	adapterRow = regexp.MustCompile(`(?s)^\*\*(\w+)[^*]*\*\*:.*?Verification:\s+(\w+(?:\s+\w+)?)`)
	liveClaim  = regexp.MustCompile(`(?i)live[-\s]+verified`)
	fence      = regexp.MustCompile("(?s)```.*?```")
	digits     = regexp.MustCompile(`^[0-9]+$`)
)

// field gives the value of the line "name: value".
func field(text, name string) string {
	for _, line := range strings.Split(text, "\n") {
		if value, ok := strings.CutPrefix(line, name+":"); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// check gives one line for each defect.
//
// The release run needs the tag, and the tag needs a passing test suite. The
// pages therefore keep the previous release until the new run exists.
func check(s state) []string {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	for page, text := range map[string]string{"platforms.md": s.platforms, "release-status.md": s.status} {
		if got := field(text, "Project version"); got != s.version {
			add("%s: Project version is %q, the source version is %q", page, got, s.version)
		}
	}
	release, source := field(s.platforms, "Metadata release"), "v"+s.version
	if len(s.tags) > 0 && !slices.Contains(s.tags, release) {
		add("platforms.md: Metadata release %q has no tag, so no release run proves it", release)
	}
	if slices.Contains(s.tags, source) && !s.atTag && release != source {
		add("platforms.md: Metadata release %q is stale, %s is tagged", release, source)
	}
	if !digits.MatchString(field(s.platforms, "Release run")) {
		add("platforms.md: Release run is not a run identifier")
	}
	if got := field(s.status, "Latest release"); got != release {
		add("release-status.md: Latest release is %q, platforms.md names %q", got, release)
	}
	for _, pin := range installPin.FindAllStringSubmatch(s.status, -1) {
		if pin[1] != release {
			add("release-status.md: the install example names %q, not %q", pin[1], release)
		}
	}

	records := map[string]string{}
	for _, section := range strings.Split(fence.ReplaceAllString(s.records, ""), "\n## ")[1:] {
		id, body, _ := strings.Cut(section, "\n")
		records[strings.TrimSpace(id)] = body
	}
	var targets []string
	for _, row := range matrixRow.FindAllStringSubmatch(s.platforms, -1) {
		targets = append(targets, row[1])
		for _, cell := range row[2:4] {
			if cell != release && cell != "none" {
				add("platforms.md: %s names %q, not %q or none", row[1], cell, release)
			}
		}
		if _, ok := records[row[4]]; row[4] != "none" && (!ok || !strings.HasPrefix(row[4], "VR-")) {
			add("platforms.md: %s claims live verification without a record", row[1])
		}
	}
	slices.Sort(targets)
	if !slices.Equal(targets, s.targets) {
		add("platforms.md: the matrix has targets %v, the release workflow has %v", targets, s.targets)
	}

	var sources []string
	for _, item := range strings.Split(s.fixtures, "\n- ")[1:] {
		row := adapterRow.FindStringSubmatch(item)
		if row == nil {
			continue
		}
		source := strings.ToLower(row[1])
		sources = append(sources, source)
		if !liveClaim.MatchString(item) {
			level := strings.Join(strings.Fields(row[2]), " ")
			if !slices.Contains([]string{"unverified", "documented replay", "synthetic coverage"}, level) {
				add("upstream-fixtures.md: %s has the unknown level %q", source, level)
			}
			continue
		}
		if !hasRecord(records, source, release) {
			add("upstream-fixtures.md: %s claims live verification without a complete %s record", source, release)
		}
	}
	slices.Sort(sources)
	if !slices.Equal(sources, s.adapters) {
		add("upstream-fixtures.md: the matrix has sources %v, the repository has adapters %v", sources, s.adapters)
	}
	return problems
}

// hasRecord reports that a complete record covers the source at the release.
func hasRecord(records map[string]string, source, release string) bool {
	for id, body := range records {
		if !strings.HasPrefix(id, "VR-") || field(body, "Source") != source || field(body, "Release") != release {
			continue
		}
		if field(body, "Date") != "" && field(body, "Method") != "" &&
			field(body, "Evidence") != "" && field(body, "Result") != "" {
			return true
		}
	}
	return false
}

func repository(t *testing.T) state {
	t.Helper()
	read := func(path string) string {
		data, err := os.ReadFile(root + path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	s := state{
		platforms: read("docs/platforms.md"),
		status:    read("docs/release-status.md"),
		fixtures:  read("docs/upstream-fixtures.md"),
		records:   read("docs/verification-records.md"),
		version:   strings.TrimSpace(read("internal/version/version.txt")),
	}
	for _, match := range regexp.MustCompile(`(?m)^\s+target: (\w+)$`).
		FindAllStringSubmatch(read(".github/workflows/release.yml"), -1) {
		s.targets = append(s.targets, match[1])
	}
	slices.Sort(s.targets)
	entries, err := os.ReadDir(root + "internal/adapters")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() && entry.Name() != "upstream" {
			s.adapters = append(s.adapters, entry.Name())
		}
	}
	git := func(args ...string) string {
		out, err := exec.Command("git", args...).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(out))
	}
	s.tags = strings.Fields(git("tag", "--list", "v*"))
	if len(s.tags) == 0 {
		t.Log("the checkout has no release tag, so the tag rules do not run")
	}
	head := git("rev-parse", "HEAD")
	s.atTag = head != "" && head == git("rev-parse", "--verify", "--quiet", "v"+s.version+"^{commit}")
	return s
}

func TestRepositoryPages(t *testing.T) {
	if problems := check(repository(t)); len(problems) != 0 {
		t.Fatal(strings.Join(problems, "\n"))
	}
}

// TestReleaseOrder walks one release. The bump and the tag must pass before
// the release run exists. The next commit must fail until the pages name it.
func TestReleaseOrder(t *testing.T) {
	bumped := repository(t)
	release := field(bumped.platforms, "Metadata release")
	setVersion := func(text string) string {
		return strings.Replace(text, "Project version: "+bumped.version, "Project version: 99.0.0", 1)
	}
	bumped.platforms, bumped.status = setVersion(bumped.platforms), setVersion(bumped.status)
	bumped.version, bumped.tags, bumped.atTag = "99.0.0", []string{release}, false
	expect(t, "version bump", bumped, "")

	tagged := bumped
	tagged.tags, tagged.atTag = []string{release, "v99.0.0"}, true
	expect(t, "release run on the tag", tagged, "")

	stale := tagged
	stale.atTag = false
	expect(t, "commit after the release", stale, "is stale, v99.0.0 is tagged")

	updated := stale
	updated.platforms = strings.ReplaceAll(stale.platforms, release, "v99.0.0")
	updated.status = strings.ReplaceAll(stale.status, release, "v99.0.0")
	expect(t, "updated pages", updated, "")

	early := updated
	early.tags = []string{release}
	expect(t, "pages updated before the tag", early, "no release run proves it")
}

// TestUnsupportedClaims changes one page at a time and expects a defect.
func TestUnsupportedClaims(t *testing.T) {
	good := repository(t)
	release := field(good.platforms, "Metadata release")
	liveGatus := strings.Replace(good.fixtures, "Verification:\n  documented replay", "Verification:\n  live verified", 1)
	record := "\n## VR-0001\n\nRelease: " + release +
		"\nSource: gatus\nDate: 2026-11-30\nMethod: GET\nEvidence: private\nResult: pass\n"
	withRecord := func(record string) func(*state) {
		return func(s *state) { s.fixtures, s.records = liveGatus, s.records+record }
	}
	const noRecord = "gatus claims live verification without a complete"
	tests := []struct {
		name   string
		change func(*state)
		want   string
	}{
		{"old project version", func(s *state) { s.version = "99.0.0" }, "Project version"},
		{"old cell", func(s *state) {
			s.platforms = strings.Replace(s.platforms, "| "+release+" |", "| v0.0.1 |", 1)
		}, `names "v0.0.1"`},
		{"live target", func(s *state) {
			s.platforms = strings.Replace(s.platforms, "| none |", "| "+release+" |", 1)
		}, "claims live verification without a record"},
		{"missing target", func(s *state) {
			s.platforms = strings.Replace(s.platforms, "| `linux_arm64` |", "| linux |", 1)
		}, "the matrix has targets"},
		{"other latest release", func(s *state) {
			s.status = strings.Replace(s.status, "Latest release: ", "Latest release: x", 1)
		}, "Latest release is"},
		{"old install example", func(s *state) {
			s.status = strings.Replace(s.status, "mcp@"+release, "mcp@v0.0.1", 1)
		}, "install example"},
		{"new adapter", func(s *state) { s.adapters = append(slices.Clone(s.adapters), "zz") }, "repository has adapters"},
		{"live source, no record", withRecord(""), noRecord},
		{"live source, record", withRecord(record), ""},
		{"live source, fenced record", withRecord("\n```text" + record + "```\n"), noRecord},
		{"live source, old record", withRecord(strings.Replace(record, release, "v0.0.1", 1)), noRecord},
		{"live source, other record", withRecord(strings.Replace(record, "gatus", "ntfy", 1)), noRecord},
		{"live source, no evidence", withRecord(strings.Replace(record, "Evidence: private", "", 1)), noRecord},
		{"live claim after a replay level", func(s *state) {
			s.fixtures = strings.Replace(s.fixtures, "Gap: no live token-scope check.", "Also live-verified.", 1)
		}, noRecord},
	}
	for _, tt := range tests {
		s := good
		tt.change(&s)
		expect(t, tt.name, s, tt.want)
	}
}

// expect runs the check. An empty want means that no defect may appear.
func expect(t *testing.T, name string, s state, want string) {
	t.Helper()
	report := strings.Join(check(s), "\n")
	if want == "" && report != "" || !strings.Contains(report, want) {
		t.Errorf("%s: want %q, got:\n%s", name, want, report)
	}
}
