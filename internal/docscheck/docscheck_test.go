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
	guide, exampleCode, suiteCode        string
	verification                         string // the release verification page

	version  string
	targets  []string // release targets of the release workflow
	adapters []string
	tags     []string // empty when the checkout has no tags
	atTag    bool     // HEAD is the commit that the tag of version names
}

var (
	matrixRow  = regexp.MustCompile("(?m)^\\| `(\\w+)` \\| [^|]+ \\| (\\S+) \\| (\\S+) \\| (\\S+) \\|$")
	installPin = regexp.MustCompile(`homelab-evidence-mcp@(v\S+)`)
	latestText = regexp.MustCompile("latest public release (?:is )?`([^`]+)`")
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

// recordSections gives the body of each section of the records page. A fenced
// example is not a record.
func recordSections(text string) map[string]string {
	records := map[string]string{}
	for _, section := range strings.Split(fence.ReplaceAllString(text, ""), "\n## ")[1:] {
		id, body, _ := strings.Cut(section, "\n")
		records[strings.TrimSpace(id)] = body
	}
	return records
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

	for page, text := range map[string]string{"release-status.md": s.status, "release-verification.md": s.verification} {
		names := latestText.FindAllStringSubmatch(text, -1)
		if len(names) == 0 {
			add("%s: the text does not name the latest public release", page)
		}
		for _, name := range names {
			if name[1] != release {
				add("%s: the text names %q as the latest public release, not %q", page, name[1], release)
			}
		}
	}

	records := recordSections(s.records)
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

	rowProblems, sources := fixtureProblems(s.fixtures, records)
	problems = append(problems, rowProblems...)
	if !slices.Equal(sources, s.adapters) {
		add("upstream-fixtures.md: the matrix has sources %v, the repository has adapters %v", sources, s.adapters)
	}
	problems = append(problems, recordProblems(s.records, records)...)
	problems = append(problems, recordReleaseProblems(records, s.tags, release)...)
	problems = append(problems, guideProblems(s.guide, s.exampleCode, s.suiteCode)...)
	return problems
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
		platforms:    read("docs/platforms.md"),
		status:       read("docs/release-status.md"),
		verification: read("docs/release-verification.md"),
		fixtures:     read("docs/upstream-fixtures.md"),
		records:      read("docs/verification-records.md"),
		guide:        read("docs/adding-an-adapter.md"),
		exampleCode:  read(exampleTestFile),
		suiteCode:    read(suiteTestFile),
		version:      strings.TrimSpace(read("internal/version/version.txt")),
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

// recordReleases gives the releases that the live records name.
func recordReleases(text string) []string {
	var releases []string
	for id, body := range recordSections(text) {
		if strings.HasPrefix(id, "VR-") {
			releases = append(releases, field(body, "Release"))
		}
	}
	slices.Sort(releases)
	return slices.Compact(releases)
}

// TestReleaseOrder walks one release. The bump and the tag must pass before
// the release run exists. The next commit must fail until the pages name it.
// The page update leaves the live rows and the records as they are, because
// each of them names the release that its check tested.
func TestReleaseOrder(t *testing.T) {
	bumped := repository(t)
	release := field(bumped.platforms, "Metadata release")
	shipped := append(recordReleases(bumped.records), release)
	setVersion := func(text string) string {
		return strings.Replace(text, "Project version: "+bumped.version, "Project version: 99.0.0", 1)
	}
	bumped.platforms, bumped.status = setVersion(bumped.platforms), setVersion(bumped.status)
	bumped.version, bumped.tags, bumped.atTag = "99.0.0", shipped, false
	expect(t, "version bump", bumped, "")

	tagged := bumped
	tagged.tags, tagged.atTag = append(slices.Clone(shipped), "v99.0.0"), true
	expect(t, "release run on the tag", tagged, "")

	stale := tagged
	stale.atTag = false
	expect(t, "commit after the release", stale, "is stale, v99.0.0 is tagged")

	updated := stale
	updated.platforms = strings.ReplaceAll(stale.platforms, release, "v99.0.0")
	updated.status = strings.ReplaceAll(stale.status, release, "v99.0.0")
	updated.verification = strings.ReplaceAll(stale.verification, release, "v99.0.0")
	expect(t, "updated pages, unchanged records", updated, "")

	early := updated
	early.tags = shipped
	expect(t, "pages updated before the tag", early, "no release run proves it")

	// An old record never supports a claim about the new release.
	moved := updated
	moved.fixtures = regexp.MustCompile(`(Compatibility: live-verified on) v\S+`).
		ReplaceAllString(updated.fixtures, "$1 v99.0.0")
	if moved.fixtures == updated.fixtures {
		t.Fatal("the matrix has no live-verified row that names its release")
	}
	expect(t, "rows moved to the new release", moved, "without a complete v99.0.0 record")
}

// TestUnsupportedClaims changes one page at a time and expects a defect.
func TestUnsupportedClaims(t *testing.T) {
	good := repository(t)
	release := field(good.platforms, "Metadata release")
	good.tags = append(recordReleases(good.records), release, "v0.0.1", "v99.0.0")
	const unverified = "Compatibility: unverified\n  Upstream version: tailscale.com/client/tailscale/v2 v2.13.0 (devices list)"
	if !strings.Contains(good.fixtures, unverified) {
		t.Fatal("the matrix has no unverified tailscale row, so the cases cannot run")
	}
	// live gives a tailscale row with the level, and a record for the release.
	live := func(level, tested string, edits ...string) func(*state) {
		record := "\n## VR-9001\n\nRelease: " + tested +
			"\nSource: tailscale\nUpstream version: v2.13.0\nDate: 2026-11-30" +
			"\nMethod: GET /api/v2/tailnet/{tailnet}/devices" +
			"\nEndpoints: /api/v2/tailnet/{tailnet}/devices" +
			"\nCredential scope: read-only token" +
			"\nEvidence: private\nResult: pass\n"
		record = strings.NewReplacer(edits...).Replace(record)
		return func(s *state) {
			s.fixtures = strings.Replace(s.fixtures, unverified,
				"Compatibility: "+level+"\n  Evidence: VR-9001"+strings.TrimPrefix(unverified, "Compatibility: unverified"), 1)
			if tested != "" {
				s.records += record
			}
		}
	}
	on := func(tested string) string { return "live-verified on " + tested }
	noRecord := "tailscale claims live verification without a complete " + release + " record"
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
		{"old release in the status text", func(s *state) {
			s.status = strings.Replace(s.status, "latest public release is `"+release, "latest public release is `v0.0.1", 1)
		}, "release-status.md: the text names"},
		{"old release in the verification text", func(s *state) {
			s.verification = strings.Replace(s.verification, "latest public release `"+release, "latest public release `v0.0.1", 1)
		}, "release-verification.md: the text names"},
		{"no release in the verification text", func(s *state) {
			s.verification = strings.Replace(s.verification, "latest public release", "release", 1)
		}, "release-verification.md: the text does not name"},
		{"new adapter", func(s *state) { s.adapters = append(slices.Clone(s.adapters), "zz") }, "repository has adapters"},
		{"live source, record", live(on(release), release), ""},
		{"live source, record of an older release", live(on("v0.0.1"), "v0.0.1"), ""},
		{"live source, no release", live("live-verified", release), "tailscale claims live verification without the release that its record tested"},
		{"live source, other text after the release", live(on(release)+" and later", release), "unknown compatibility level"},
		{"live source, record of another release", live(on(release), "v0.0.1"), noRecord},
		{"live source, row of another release", live(on("v0.0.1"), release), "without a complete v0.0.1 record"},
		{"live source, release without a tag", live(on("v0.0.2"), "v0.0.2"), `VR-9001 names the release "v0.0.2", which has no tag`},
		{"record without a row, release without a tag", func(s *state) {
			rows := s.fixtures
			live(on("v0.0.2"), "v0.0.2")(s)
			s.fixtures = rows
		}, `VR-9001 names the release "v0.0.2", which has no tag`},
		{"live source, release after the metadata release", live(on("v99.0.0"), "v99.0.0"), `VR-9001 names the release "v99.0.0", which is newer than ` + release},
		{"live source, no record", live(on(release), ""), noRecord},
		{"live source, fenced record", live(on(release), release, "\n## VR", "\n```text\n## VR", "pass\n", "pass\n```\n"), noRecord},
		{"live source, other record", live(on(release), release, "tailscale\n", "ntfy\n"), noRecord},
		{"live source, no evidence", live(on(release), release, "Evidence: private", ""), noRecord},
		{"live claim on an unverified row", func(s *state) {
			s.fixtures = strings.Replace(s.fixtures, "Gap: no live tailnet check.", "Gap: also live-verified.", 1)
		}, "states unverified and also claims"},
	}
	for _, tt := range tests {
		s := good
		tt.change(&s)
		expect(t, tt.name, s, tt.want)
	}

	// A checkout without tags skips the tag rule only.
	shallow := good
	shallow.tags = nil
	live(on("v0.0.2"), "v0.0.2")(&shallow)
	expect(t, "live source, checkout without tags", shallow, "")
}

// expect runs the check. An empty want means that no defect may appear.
func expect(t *testing.T, name string, s state, want string) {
	t.Helper()
	report := strings.Join(check(s), "\n")
	if want == "" && report != "" || !strings.Contains(report, want) {
		t.Errorf("%s: want %q, got:\n%s", name, want, report)
	}
}
