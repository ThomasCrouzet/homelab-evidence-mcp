package docscheck

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// This file tests the rule of liveclaims.go against the documentation pages
// and against mutant sentences. It also keeps the source pages and the matrix
// rows equal to the verification level that the matrix states. The matrix of
// docs/upstream-fixtures.md is the source of truth for every claim.

// sourcePageNames maps the adapter directory name to the base name of its
// source page, for the adapters whose page name differs. TestSourcePages and
// the live-claims rule share this map.
var sourcePageNames = map[string]string{
	"adguardhome":   "adguard-home",
	"homeassistant": "home-assistant",
	"proxmoxbackup": "proxmox-backup",
	"uptimekuma":    "uptime-kuma",
}

// sourcePageFile gives the file name of the source page of an adapter.
func sourcePageFile(name string) string {
	page := name
	if mapped, ok := sourcePageNames[name]; ok {
		page = mapped
	}
	return page + ".md"
}

// liveRowCount counts the matrix rows that state live verification.
func liveRowCount(text string) int {
	count := 0
	for _, row := range fixtureRows(text) {
		if row.testedRelease() != "" {
			count++
		}
	}
	return count
}

// recordSectionCount counts the record sections of the verification records
// page. A fenced example block is not a record.
func recordSectionCount(text string) int {
	count := 0
	for _, section := range strings.Split(fence.ReplaceAllString(text, ""), "\n## ")[1:] {
		id, _, _ := strings.Cut(section, "\n")
		if strings.HasPrefix(strings.TrimSpace(id), "VR-") {
			count++
		}
	}
	return count
}

// TestLiveClaimsInDocs refuses a coverage claim that the matrix count
// contradicts, in every page that promptClaimPages lists. The changelog stays
// out of that set, because it is a historical record.
func TestLiveClaimsInDocs(t *testing.T) {
	s := repository(t)
	rows := fixtureRows(s.fixtures)
	liveCount := liveRowCount(s.fixtures)
	if liveCount == 0 {
		t.Fatal("the matrix has no live-verified row, so the count rule cannot run")
	}
	recordCount := recordSectionCount(s.records)
	if recordCount == 0 {
		t.Fatal("the records page has no record section, so the record count rule cannot run")
	}
	var problems []string
	for name, text := range promptClaimPages(t) {
		problems = append(problems, LiveClaimProblems(name, text, liveCount, len(rows), recordCount)...)
	}
	if len(problems) != 0 {
		t.Fatal(strings.Join(problems, "\n"))
	}
}

// TestLiveClaimsRuleMutants proves that the rule flags a wrong count, a none
// claim, and a universal claim, including a claim that a line break wraps, a
// claim that puts the live-verified word before the word "adapters", and a
// count of live records that the records page contradicts. It also flags a
// sentence that denies a live source and a sentence that states that no
// record is possible on availability grounds. It accepts a count that equals
// the matrix count, a record count that equals the page count, a universal
// claim when every row is live-verified, a count of records without the live
// word, a statement about one adapter, a negation that attaches to no live
// source, and an impossibility claim on a ground that is not an availability
// gap.
func TestLiveClaimsRuleMutants(t *testing.T) {
	bad := []struct {
		sentence string
		count    int
		total    int
		records  int
	}{
		{"Ten adapters are live verified for release v0.4.0.", 17, 22, 17},
		{"Seventeen adapters have a live-verified row for release v0.4.0.", 16, 22, 17},
		{"17 adapters have a live-verified record for release v0.4.0.", 3, 22, 17},
		{"No target and no adapter holds that level today.", 17, 22, 17},
		{"No adapter is live-verified today.", 3, 22, 17},
		{"No adapter has live verification.", 1, 22, 17},
		// A claim that a line break hides stays visible: the rule joins the
		// wrapped lines of a paragraph before it splits the sentences.
		{"Ten adapters are live\nverified for release v0.4.0.", 17, 22, 17},
		{"No target and no adapter holds that\nlevel today.", 17, 22, 17},
		// The live-verified word can stand between the number and the word
		// "adapters".
		{"The project has 22 live-verified adapters for release v0.4.0.", 17, 22, 17},
		{"Seventeen live-verified adapters exist for release v0.4.0.", 16, 22, 17},
		// A universal claim is false when the matrix has an unverified row.
		{"All adapters are live-verified for release v0.4.0.", 17, 22, 17},
		{"Every adapter is live-verified for release v0.4.0.", 17, 22, 17},
		{"All 22 adapters are live-verified for release v0.4.0.", 17, 22, 17},
		// A count of live records must equal the record sections of the
		// records page.
		{"Ten live records on the verification records page read real services.", 17, 22, 17},
		{"Seventeen live records exist for release v0.4.0.", 17, 22, 16},
		{"The project has 17 live-verified records for release v0.4.0.", 17, 22, 3},
		{"Ten live records on the page read real\nservices with generated credentials.", 17, 22, 17},
		// A sentence that denies a live source contradicts a live-verified
		// row.
		{"Compatibility comes from versioned fixtures, not from live servers: the upstream matrix states the version and the proof for each source.", 17, 22, 17},
		{"Compatibility comes from fixtures, never from live checks.", 17, 22, 17},
		{"The proof comes not from live reads but from replays.", 17, 22, 17},
		// A sentence that states that no record is possible on availability
		// grounds states a fact as an impossibility.
		{"No record is possible because no disposable Proxmox VE server was available for the check.", 17, 22, 17},
		{"No record is possible because no disposable OPNsense firewall was available.", 17, 22, 17},
	}
	for _, tt := range bad {
		if problems := LiveClaimProblems("mutant.md", tt.sentence, tt.count, tt.total, tt.records); len(problems) == 0 {
			t.Errorf("the rule accepts the claim %q with count %d, total %d, and records %d", tt.sentence, tt.count, tt.total, tt.records)
		}
	}
	good := []struct {
		sentence string
		count    int
		total    int
		records  int
	}{
		{"Seventeen adapters have a live-verified row for release v0.4.0.", 17, 22, 17},
		{"17 adapters have a live-verified record for release v0.4.0.", 17, 22, 17},
		{"No target holds that level today.", 17, 22, 17},
		{"An adapter row holds it when it names a record on the verification records page.", 17, 22, 17},
		{"Each adapter row that claims live verification names a record.", 17, 22, 17},
		{"No live record exists for this adapter.", 17, 22, 17},
		{"No record exists for the tailscale adapter.", 17, 22, 17},
		{"Every adapter has at least one documented replay.", 17, 22, 17},
		// A none claim is true when the matrix has no live-verified row.
		{"No target and no adapter holds that level today.", 0, 22, 17},
		{"No adapter is live-verified today.", 0, 22, 17},
		// A universal claim is true when every row is live-verified.
		{"All adapters are live-verified for release v0.4.0.", 22, 22, 17},
		// A reverse-order count claim is true when the count matches.
		{"The project has 17 live-verified adapters for release v0.4.0.", 17, 22, 17},
		// A record count is true when it equals the page count.
		{"Seventeen live records exist for release v0.4.0.", 17, 22, 17},
		{"17 live records exist for release v0.4.0.", 17, 22, 17},
		// A count of records without the live word names another subject.
		{"When two records disagree, the read reports the difference.", 17, 22, 17},
		{"The exporter reads at most 32 pages and 6400 records.", 17, 22, 17},
		// The word "live" before another noun is not a record count.
		{"Ten live checks ran against disposable services.", 17, 22, 17},
		// A universal word before "live record" is not a number.
		{"Each live record names the credential scope of its read.", 17, 22, 17},
		// A negation that attaches to no live source stays valid.
		{"It is not a live verification of the adapter.", 17, 22, 17},
		{"It proves the code path, not a live upstream service.", 17, 22, 17},
		// The corrected count claim and the corrected missing-record wording.
		{"Compatibility comes from versioned fixtures for every adapter.", 17, 22, 17},
		{"Seventeen adapters also hold a live-verified row for release v0.4.0.", 17, 22, 17},
		{"No record exists yet, because no disposable Proxmox VE server was available for the check.", 17, 22, 17},
		{"The record stays open in #241.", 17, 22, 17},
		// An impossibility claim on a ground that is not an availability gap
		// stays valid.
		{"No record is possible because the check needs a tailnet account, which is a personal account that the campaign cannot create.", 17, 22, 17},
	}
	for _, tt := range good {
		if problems := LiveClaimProblems("mutant.md", tt.sentence, tt.count, tt.total, tt.records); len(problems) != 0 {
			t.Errorf("the rule flags the sentence %q with count %d, total %d, and records %d: %v", tt.sentence, tt.count, tt.total, tt.records, problems)
		}
	}
}

// liveLevelWords finds an affirmative statement of live verification on a
// source page: a named live record, a live-verified statement, or the noun
// form "live verification". The pattern names the known affirmative forms, so
// a phrasing outside them stays out.
var liveLevelWords = regexp.MustCompile(`(?i)live[-\s]+record\s+VR-[0-9]+|live[-\s]+verified\b|live[-\s]+verification\b`)

// liveNegationWords finds a negation word that turns a matched statement into
// a negative one.
var liveNegationWords = regexp.MustCompile(`(?i)\b(?:not|never|no)\b|n't\b`)

// liveLevelSentences gives the sentences that state an affirmative live
// verification claim. The text joins the wrapped lines of each paragraph
// before it splits the sentences, so a claim that a line break hides stays
// visible. A match that a negation word precedes in the same sentence is a
// negative statement and stays out. The live-verified branch of
// TestSourcePageLevels fails closed: a page without a known affirmative form
// is refused. The unverified branch refuses every known affirmative form,
// including a bare one; a phrasing outside the known forms is not detected,
// because the pattern list is not a proof over every phrasing.
func liveLevelSentences(text string) []string {
	var claims []string
	for _, sentence := range paragraphSentences(text) {
		for _, loc := range liveLevelWords.FindAllStringIndex(sentence, -1) {
			if !liveNegationWords.MatchString(sentence[:loc[0]]) {
				claims = append(claims, sentence)
				break
			}
		}
	}
	return claims
}

// liveLevelClaimed reports whether the text states an affirmative live
// verification claim.
func liveLevelClaimed(text string) bool {
	return len(liveLevelSentences(text)) != 0
}

// sourcePageLevelProblems keeps one source page equal to the level of its
// matrix row. A live-verified row needs a page that states its live record and
// the release that the record tested. An unverified row needs a page that
// claims no live verification.
func sourcePageLevelProblems(page, text, level string) []string {
	claims := liveLevelSentences(text)
	if level == "unverified" {
		if len(claims) != 0 {
			return []string{"docs/sources/" + page + ": the row is unverified, but the page claims live verification"}
		}
		return nil
	}
	match := liveLevel.FindStringSubmatch(level)
	if match == nil {
		return nil // fixtureProblems reports an unknown level.
	}
	if len(claims) == 0 {
		return []string{"docs/sources/" + page + ": the row is live-verified, but the page states no live record"}
	}
	var problems []string
	named := false
	for _, claim := range claims {
		for _, release := range namedRelease.FindAllStringSubmatch(claim, -1) {
			if release[1] == match[1] {
				named = true
			} else {
				problems = append(problems, "docs/sources/"+page+": a live claim names "+release[1]+", the row names "+match[1])
			}
		}
	}
	if !named {
		problems = append(problems, "docs/sources/"+page+": no live claim names the tested release "+match[1])
	}
	return problems
}

// testedReleases gives the releases that the live-verified rows name.
func testedReleases(text string) []string {
	var releases []string
	for _, row := range fixtureRows(text) {
		if release := row.testedRelease(); release != "" && !slices.Contains(releases, release) {
			releases = append(releases, release)
		}
	}
	return releases
}

var (
	// liveStatement finds a statement about a live check, a live record, or
	// live verification.
	liveStatement = regexp.MustCompile(`(?i)\blive[-\s]+(?:verif\w*|records?|checks?)`)
	// namedRelease finds a project release. An upstream version stays out,
	// because its product name stands before it.
	namedRelease = regexp.MustCompile(`(?i)\b(?:release|on|since|for|with|published)\s+(v\d+\.\d+\.\d+)\b`)
	// movingRelease finds a release name that changes its meaning with the
	// next release.
	movingRelease = regexp.MustCompile(`(?i)\b(?:current|latest|newest|this|each|every|any)\s+(?:public\s+)?release\b|\ball\s+releases\b`)
)

// liveReleaseProblems gives one problem for each sentence that states a live
// claim about a release outside tested, or about the current release. A record
// stays a fact about the release that it tested, so a new release gets no live
// claim from it. A sentence with a negation before the live word is no claim.
// Each table row is one statement.
func liveReleaseProblems(name, text string, tested []string) []string {
	var problems []string
	for _, sentence := range pageSentences(strings.ReplaceAll(text, "\n|", "\n\n|")) {
		loc := liveStatement.FindStringIndex(sentence)
		if loc == nil || liveNegationWords.MatchString(sentence[:loc[0]]) {
			continue
		}
		if movingRelease.MatchString(sentence) {
			problems = append(problems, name+": a live claim names a moving release: "+sentence)
		}
		for _, match := range namedRelease.FindAllStringSubmatch(sentence, -1) {
			if !slices.Contains(tested, match[1]) {
				problems = append(problems, name+": a live claim names "+match[1]+", and no live-verified row names that release: "+sentence)
			}
		}
	}
	return problems
}

// TestSourcePageLevels keeps the source page of each adapter equal to the
// level of its matrix row.
func TestSourcePageLevels(t *testing.T) {
	s := repository(t)
	for _, row := range fixtureRows(s.fixtures) {
		name := sourceName(row.name)
		if name == "" {
			continue
		}
		page := sourcePageFile(name)
		raw, err := os.ReadFile(root + "docs/sources/" + page)
		if err != nil {
			t.Fatal(err)
		}
		for _, problem := range sourcePageLevelProblems(page, string(raw), row.field("Compatibility:")) {
			t.Error(problem)
		}
	}
}

// TestSourcePageLevelMutants proves that the page-level check refuses a false
// live claim on the page of an unverified row, and accepts each real page.
func TestSourcePageLevelMutants(t *testing.T) {
	s := repository(t)
	claims := []string{
		"Live-verified since v0.4.0.",
		"The adapter is now live-verified against a real console.",
		"Live verification of this adapter exists in VR-0013.",
		"```text\nLive-verified on v0.4.0.\n```",
	}
	found := 0
	for _, row := range fixtureRows(s.fixtures) {
		if row.field("Compatibility:") != "unverified" {
			continue
		}
		name := sourceName(row.name)
		if name == "" {
			continue
		}
		page := sourcePageFile(name)
		raw, err := os.ReadFile(root + "docs/sources/" + page)
		if err != nil {
			t.Fatal(err)
		}
		found++
		if problems := sourcePageLevelProblems(page, string(raw), "unverified"); len(problems) != 0 {
			t.Errorf("the real page fails: %v", problems)
		}
		for _, claim := range claims {
			mutated := string(raw) + "\n" + claim + "\n"
			if problems := sourcePageLevelProblems(page, mutated, "unverified"); len(problems) == 0 {
				t.Errorf("the check accepts the false claim %q on docs/sources/%s", claim, page)
			}
		}
	}
	if found == 0 {
		t.Fatal("the matrix has no unverified row, so the mutant cannot run")
	}
}

// TestSourcePageReleaseMutants proves that the page of a live-verified row must
// name the release that the record tested, and no other release, in a sentence
// that states the live record. An upstream version is not a release.
func TestSourcePageReleaseMutants(t *testing.T) {
	const level = "live-verified on v0.4.0"
	for _, text := range []string{
		"The live record VR-0001 checked release v0.4.0 against a real server.",
		"The live record VR-0001 checked\nrelease v0.4.0 against Grafana v13.4.0.",
		"The live record VR-0001 checked release v0.4.0. The release v0.5.0 added a key.",
		"The live record VR-0001 checked release v0.4.0. The live record VR-0001 used a token.",
	} {
		if problems := sourcePageLevelProblems("mutant.md", text, level); len(problems) != 0 {
			t.Errorf("the check refuses the page %q: %v", text, problems)
		}
	}
	for _, text := range []string{
		"The live record VR-0001 checked it against a real server.",
		"The live record VR-0001 checked it against Gatus v0.4.0.",
		"The live record VR-0001 checked release v0.5.0 against a real server.",
		"The live record VR-0001 checked release v0.4.0. It is live-verified for release v0.5.0.",
		"The live record VR-0001 checked it. The release v0.4.0 is old.",
	} {
		if problems := sourcePageLevelProblems("mutant.md", text, level); len(problems) == 0 {
			t.Errorf("the check accepts the page %q", text)
		}
	}
}

// TestLiveReleaseInDocs refuses a live claim about a release that no
// live-verified row names, in every page that promptClaimPages lists.
func TestLiveReleaseInDocs(t *testing.T) {
	s := repository(t)
	tested := testedReleases(s.fixtures)
	if len(tested) == 0 {
		t.Fatal("no live-verified row names its release, so the rule cannot run")
	}
	for name, text := range promptClaimPages(t) {
		for _, problem := range liveReleaseProblems(name, text, tested) {
			t.Error(problem)
		}
	}
}

// TestLiveReleaseMutants proves that a record of one release gives no claim
// about another release or about the current release.
func TestLiveReleaseMutants(t *testing.T) {
	tested := []string{"v0.4.0"}
	for _, text := range []string{
		"21 adapters have a live-verified row for release v0.5.0.",
		"Every row is live-verified on v0.5.0.",
		"21 adapters are live-verified with v0.5.0.",
		"The live checks ran the published v0.5.0 binary.",
		"21 adapters are live-verified in this release.",
		"The live checks cover every release.",
		"The adapter is live verified\nfor release v0.5.0.",
		"The live checks of release v0.5.0 ran on 2026-12-31.",
		"The live record VR-0001 covers the current release.",
		"21 adapters are live-verified for the latest public release.",
		"| Adapter | Level |\n| --- | --- |\n| Gatus | live-verified on v0.5.0 |",
	} {
		if problems := liveReleaseProblems("mutant.md", text, tested); len(problems) == 0 {
			t.Errorf("the rule accepts the claim %q", text)
		}
	}
	for _, text := range []string{
		"21 adapters have a live-verified row for release v0.4.0.",
		"The adapter is live-verified against Grafana v13.4.0.",
		"No adapter is live-verified for release v0.5.0.",
		"| Latest release | v0.5.0 |\n| Gatus | live-verified on v0.4.0 |",
		"The current release is v0.5.0. 21 adapters have a live-verified row for release v0.4.0.",
	} {
		if problems := liveReleaseProblems("mutant.md", text, tested); len(problems) != 0 {
			t.Errorf("the rule refuses the sentence %q: %v", text, problems)
		}
	}
}

// TestLiveLevelPatternMutants proves that the page claim reads a wrapped
// statement, refuses a negative statement, and refuses a statement about one
// adapter without a record.
func TestLiveLevelPatternMutants(t *testing.T) {
	match := []string{
		"The live record VR-0001 checked it against a real server.",
		"The live\nrecord VR-0005 checked it against a real server.",
		"The live record\nVR-0006 checked it against a real server.",
		"It is live-verified against Grafana v13.4.0.",
		"The adapter is live verified against a real server.",
		"The adapters are live-verified against real servers.",
		"Live-verified since v0.4.0.",
		"The adapter is now live-verified against a real console.",
		"Live verification of this adapter exists in VR-0013.",
		"The live-verification record names the upstream version.",
	}
	for _, text := range match {
		if !liveLevelClaimed(text) {
			t.Errorf("the claim misses the statement %q", text)
		}
	}
	miss := []string{
		"No live record exists for this adapter.",
		"It is unverified against a live tailnet.",
		"No read has run against a real Proxmox VE server.",
		"This contract is not a claim of a supported live API.",
		"The adapter is not live-verified against a real console.",
		"The adapter isn't live-verified against a real console.",
		"The adapter is never live-verified against a real console.",
		"No adapter is live-verified today.",
		"No live verification exists for this adapter.",
		"No live verification of this adapter exists in VR-0013.",
	}
	for _, text := range miss {
		if liveLevelClaimed(text) {
			t.Errorf("the claim matches the statement %q", text)
		}
	}
}

// documentedReplayWords finds the level words of an offline proof.
var documentedReplayWords = regexp.MustCompile(`(?i)documented[-\s]+replays?`)

// evidenceText gives the Evidence lines of a matrix row, up to the next
// field.
func evidenceText(row fixtureRow) string {
	var lines []string
	collect := false
	for _, line := range row.lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Evidence:") {
			collect = true
		} else if collect && (strings.HasPrefix(trimmed, "Access path:") || strings.HasPrefix(trimmed, "Gap:")) {
			break
		}
		if collect {
			lines = append(lines, trimmed)
		}
	}
	return strings.Join(lines, " ")
}

// matrixEvidenceProblems refuses a row whose Evidence lines state no
// documented replay. Every adapter has at least one documented replay, so
// every row states that level.
func matrixEvidenceProblems(rows []fixtureRow) []string {
	var problems []string
	for _, row := range rows {
		if row.name == "" {
			continue
		}
		if !documentedReplayWords.MatchString(evidenceText(row)) {
			problems = append(problems, "upstream-fixtures.md: "+sourceName(row.name)+" states no documented replay in its Evidence lines")
		}
	}
	return problems
}

// TestMatrixEvidenceStatesLevel refuses a matrix row that does not state the
// level of its offline proof.
func TestMatrixEvidenceStatesLevel(t *testing.T) {
	s := repository(t)
	if problems := matrixEvidenceProblems(fixtureRows(s.fixtures)); len(problems) != 0 {
		t.Fatal(strings.Join(problems, "\n"))
	}
}

// TestMatrixEvidenceMutants proves that the evidence rule flags a row without
// the level words and accepts a row that states them.
func TestMatrixEvidenceMutants(t *testing.T) {
	row := func(evidence string) fixtureRow {
		return fixtureRow{name: "Gatus", lines: []string{
			"**Gatus**:",
			"  Compatibility: unverified",
			"  Upstream version: Gatus v5.38.0",
			"  " + evidence,
			"  Access path: `GET /api/v1/endpoints/statuses`",
			"  Gap: no live check",
		}}
	}
	good := row("Evidence: documented replay of `internal/adapters/upstream/testdata/gatus/statuses-v5.38.0.json`")
	if problems := matrixEvidenceProblems([]fixtureRow{good}); len(problems) != 0 {
		t.Fatalf("the good row fails: %v", problems)
	}
	bad := []fixtureRow{
		row("Evidence: the fixtures under `internal/adapters/upstream/testdata/gatus/` stay as offline proof"),
		row("Evidence: live record VR-0001"),
	}
	for _, r := range bad {
		if problems := matrixEvidenceProblems([]fixtureRow{r}); len(problems) == 0 {
			t.Errorf("the rule accepts the row %q", evidenceText(r))
		}
	}
}

// noLiveRecordWords finds the statement that no live record exists.
var noLiveRecordWords = regexp.MustCompile(`(?i)no live record exists`)

// missingRecordWords finds a sentence that states that no record exists.
var missingRecordWords = regexp.MustCompile(`(?i)\bno record\b`)

// pageSentences gives the sentences of a page. A fenced example block is not
// a statement of the page.
func pageSentences(text string) []string {
	return paragraphSentences(fence.ReplaceAllString(text, ""))
}

// paragraphSentences joins the non-empty lines of each paragraph into one text
// and splits the sentences, so a statement that a line break hides stays
// visible.
func paragraphSentences(text string) []string {
	var sentences []string
	lines := strings.Split(text, "\n")
	for first := 0; first < len(lines); {
		if strings.TrimSpace(lines[first]) == "" {
			first++
			continue
		}
		last := first
		for last < len(lines) && strings.TrimSpace(lines[last]) != "" {
			last++
		}
		sentences = append(sentences, sentenceSplit(strings.Join(lines[first:last], " "))...)
		first = last
	}
	return sentences
}

// recordsAccountFor reports that the records page holds one sentence that
// names the adapter and states its missing record. A name that appears only
// inside the body of another record does not account for the adapter, and a
// name in one sentence with a missing record in another sentence does not
// either.
func recordsAccountFor(name, records string) bool {
	adapter := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(name) + `\b`)
	for _, sentence := range pageSentences(records) {
		if adapter.MatchString(sentence) && missingRecordWords.MatchString(sentence) {
			return true
		}
	}
	return false
}

// unverifiedAccountedFor reports that an unverified adapter is accounted
// for: one sentence of the records page names it and states its missing
// record, or its source page states that no live record exists and names
// what a record needs.
func unverifiedAccountedFor(name, records, page string) bool {
	return recordsAccountFor(name, records) || noLiveRecordWords.MatchString(page)
}

// TestUnverifiedAdaptersAccountedFor refuses an unverified adapter that no
// page accounts for. One sentence of the records page names it and states
// its missing record, or its source page states that no live record exists
// and names what a record needs.
func TestUnverifiedAdaptersAccountedFor(t *testing.T) {
	s := repository(t)
	for _, row := range fixtureRows(s.fixtures) {
		if row.field("Compatibility:") != "unverified" {
			continue
		}
		name := sourceName(row.name)
		if name == "" {
			continue
		}
		page := sourcePageFile(name)
		raw, err := os.ReadFile(root + "docs/sources/" + page)
		if err != nil {
			t.Fatal(err)
		}
		if !unverifiedAccountedFor(name, s.records, string(raw)) {
			t.Errorf("upstream-fixtures.md: %s is unverified, but no sentence of the records page states its missing record and docs/sources/%s states no missing record", name, page)
		}
	}
}

// TestUnverifiedAccountMutants proves that the records branch of
// TestUnverifiedAdaptersAccountedFor refuses an adapter that only the body
// of another record names, and accepts one sentence that names the adapter
// and states its missing record, including a statement that a line break
// wraps. A name in one sentence and a missing record in another sentence do
// not account for the adapter.
func TestUnverifiedAccountMutants(t *testing.T) {
	bodyOnly := "## VR-0001\n\nRelease: v0.4.0\nSource: gatus\nResult: pass, the proxmox route answered.\n"
	if unverifiedAccountedFor("proxmox", bodyOnly, "") {
		t.Error("the records branch accepts an adapter that only a record body names")
	}
	separate := "The proxmox adapter is an appliance. No record exists for the tailscale adapter.\n"
	if unverifiedAccountedFor("proxmox", separate, "") {
		t.Error("the records branch accepts a name and a missing record in different sentences")
	}
	if !unverifiedAccountedFor("tailscale", separate, "") {
		t.Error("the records branch refuses a sentence that states the missing record")
	}
	wrapped := "The appliance adapters proxmox, proxmoxbackup, opnsense, and unifi also have\nno record.\n"
	for _, name := range []string{"proxmox", "proxmoxbackup", "opnsense", "unifi"} {
		if !unverifiedAccountedFor(name, wrapped, "") {
			t.Errorf("the records branch refuses the wrapped missing-record sentence for %s", name)
		}
	}
	// The source page branch stays valid on its own.
	if !unverifiedAccountedFor("proxmox", "", "No live record exists for this adapter.") {
		t.Error("the source page branch refuses a page that states the missing record")
	}
}
