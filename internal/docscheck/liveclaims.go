package docscheck

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// This file refuses a prose claim about live-verification coverage that the
// compatibility matrix contradicts. The matrix of docs/upstream-fixtures.md
// is the source of truth: a row that states "Compatibility: live-verified"
// names a record, and the docscheck tests refuse a row without one. A page
// that states a count of live-verified adapters, that states that no adapter
// holds live verification, or that states that every adapter holds live
// verification, must agree with that matrix. A page that states a count of
// live records must agree with the record sections of
// docs/verification-records.md. The rule also refuses a sentence that denies
// a live source for a compatibility claim, and a sentence that states that no
// record is possible on availability grounds, because an availability gap at
// the check time does not make a record impossible.
//
// The rule scans the pages that the test file lists. It leaves out
// CHANGELOG.md, a historical record that states the count of its own change,
// and THIRD_PARTY_NOTICES.md, a legal record of license texts.
//
// The rule joins the non-empty lines of a paragraph into one text before it
// splits the sentences, so a claim that a line break hides stays visible. The
// pattern list names the known claim forms. It guards those forms, and it is
// not a proof over every phrasing.

// liveNumberWords maps the number words that a count claim can use. The count
// pattern below builds its word list from this map.
var liveNumberWords = map[string]int{
	"one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6,
	"seven": 7, "eight": 8, "nine": 9, "ten": 10, "eleven": 11,
	"twelve": 12, "thirteen": 13, "fourteen": 14, "fifteen": 15,
	"sixteen": 16, "seventeen": 17, "eighteen": 18, "nineteen": 19,
	"twenty": 20,
}

// liveNumberPattern gives the sorted word list of liveNumberWords as a
// pattern fragment.
func liveNumberPattern() string {
	words := make([]string, 0, len(liveNumberWords))
	for word := range liveNumberWords {
		words = append(words, word)
	}
	sort.Strings(words)
	return strings.Join(words, "|")
}

var (
	// liveCountClaimAfter finds a sentence that states a number of adapters
	// with live verification, where the word "adapters" stands between the
	// number and the live-verified word. The number is a word of
	// liveNumberWords or digits.
	liveCountClaimAfter = regexp.MustCompile(`(?i)\b(` + liveNumberPattern() + `|[0-9]+)\s+adapters?\b.{0,80}?\blive[-\s]+verif\w*`)
	// liveCountClaimBefore finds a sentence that states a number of adapters
	// with live verification, where the live-verified word stands between the
	// number and the word "adapters".
	liveCountClaimBefore = regexp.MustCompile(`(?i)\b(` + liveNumberPattern() + `|[0-9]+)\s+(?:\S+\s+){0,2}?live[-\s]+verif\w*(?:\s+\S+){0,2}?\s+adapters?\b`)
	// liveAllClaim finds a universal claim that every adapter holds live
	// verification. The live-verified word follows a verb that predicates it
	// of the adapters, so a relative clause that only mentions live
	// verification stays out.
	liveAllClaim = regexp.MustCompile(`(?i)\b(?:all|every|each)\s+(?:of\s+the\s+)?(?:[0-9]+\s+)?adapters?\s+(?:are|is|were|was|be|been|have|has|had|hold|holds|held|carry|carries|carried|show|shows|showed|include|includes|included|contain|contains|contained|claim|claims|claimed|get|gets|got)\s+(?:\w+\s+){0,2}?live[-\s]+verif\w*`)
	// liveNoneClaim finds a sentence that states that no adapter holds live
	// verification. The optional group covers "no target and no adapter".
	liveNoneClaim = regexp.MustCompile(`(?i)\bno\s+(?:\w+\s+and\s+no\s+)?adapters?\s+(?:hold|holds|has|have|claims?|is|are|was|were)\b.{0,40}\b(?:live|level|verification)`)
	// liveRecordCountClaim finds a sentence that states a number of live
	// records on the verification records page. The number is a word of
	// liveNumberWords or digits, and the word "live" stands before
	// "record", with an optional verified form between them. A count of
	// records without the live word names another subject, so it stays out.
	liveRecordCountClaim = regexp.MustCompile(`(?i)\b(` + liveNumberPattern() + `|[0-9]+)\s+live[-\s]+(?:verif\w*[-\s]+)?records?\b`)
	// liveNotSourceClaim finds a sentence that denies a live source for a
	// compatibility claim, for example "compatibility comes from versioned
	// fixtures, not from live servers". A live-verified row contradicts the
	// denial, so the rule refuses the form when the matrix has a
	// live-verified row. A negation that attaches to no live source, for
	// example "it is not a live verification of the adapter", stays out,
	// because no source preposition stands between the negation and the live
	// word.
	liveNotSourceClaim = regexp.MustCompile(`(?i)\b(?:not|never|no longer)\b[^.]{0,40}?\b(?:from|against|through|by)\b[^.]{0,25}?\blive[-\s]+(?:servers?|services?|checks?|reads?|appliances?|instances?|records?|verification)\b`)
	// noRecordPossibleWords finds a sentence that states that no record is
	// possible.
	noRecordPossibleWords = regexp.MustCompile(`(?i)\bno record is possible\b`)
	// availabilityWords finds an availability ground: the words that name a
	// disposable appliance that was available at the check time. An
	// availability gap does not make a record impossible, because a
	// disposable appliance can be built later, so a sentence that states
	// both is refused. A ground that is not an availability gap, for example
	// a personal account that the campaign cannot create, stays out.
	availabilityWords = regexp.MustCompile(`(?i)\b(?:available|availability|disposable)\b`)
)

// liveClaimCount reads the number of a count claim match.
func liveClaimCount(word string) (int, bool) {
	if n, ok := liveNumberWords[strings.ToLower(word)]; ok {
		return n, true
	}
	n, err := strconv.Atoi(word)
	return n, err == nil
}

// LiveClaimProblems gives one problem for each sentence that states a
// live-verification coverage that the matrix count contradicts. liveCount is
// the number of matrix rows that state "Compatibility: live-verified",
// totalCount is the number of all matrix rows, and recordCount is the number
// of record sections on the verification records page. A count claim of
// adapters must equal liveCount, and a count claim of live records must
// equal recordCount. A claim that no adapter holds live verification is a
// problem when liveCount is above zero. A universal claim that every adapter
// holds live verification is a problem when liveCount is below totalCount. A
// sentence that denies a live source is a problem when liveCount is above
// zero. A sentence that states that no record is possible on availability
// grounds is always a problem. The rule reports the line number of the first
// line of the paragraph.
func LiveClaimProblems(name, text string, liveCount, totalCount, recordCount int) []string {
	var problems []string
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
		paragraph := strings.Join(lines[first:last], " ")
		for _, sentence := range sentenceSplit(paragraph) {
			reported := false
			for _, pattern := range []*regexp.Regexp{liveCountClaimAfter, liveCountClaimBefore} {
				for _, match := range pattern.FindAllStringSubmatch(sentence, -1) {
					got, ok := liveClaimCount(match[1])
					if !ok {
						continue
					}
					if got != liveCount {
						problems = append(problems, name+":"+strconv.Itoa(first+1)+": states "+match[1]+" live-verified adapters, the matrix has "+strconv.Itoa(liveCount)+": "+sentence)
						reported = true
					}
				}
			}
			if !reported {
				for _, match := range liveRecordCountClaim.FindAllStringSubmatch(sentence, -1) {
					got, ok := liveClaimCount(match[1])
					if !ok {
						continue
					}
					if got != recordCount {
						problems = append(problems, name+":"+strconv.Itoa(first+1)+": states "+match[1]+" live records, the records page has "+strconv.Itoa(recordCount)+": "+sentence)
						reported = true
					}
				}
			}
			if reported {
				continue
			}
			if liveCount < totalCount && liveAllClaim.MatchString(sentence) {
				problems = append(problems, name+":"+strconv.Itoa(first+1)+": states that every adapter holds live verification, the matrix has "+strconv.Itoa(liveCount)+" live-verified rows out of "+strconv.Itoa(totalCount)+": "+sentence)
				continue
			}
			if liveCount > 0 && liveNoneClaim.MatchString(sentence) {
				problems = append(problems, name+":"+strconv.Itoa(first+1)+": states that no adapter holds live verification, the matrix has "+strconv.Itoa(liveCount)+" live-verified rows: "+sentence)
			}
			if liveCount > 0 && liveNotSourceClaim.MatchString(sentence) {
				problems = append(problems, name+":"+strconv.Itoa(first+1)+": denies a live source, the matrix has "+strconv.Itoa(liveCount)+" live-verified rows: "+sentence)
			}
			if noRecordPossibleWords.MatchString(sentence) && availabilityWords.MatchString(sentence) {
				problems = append(problems, name+":"+strconv.Itoa(first+1)+": states that no record is possible on availability grounds, and an availability gap does not make a record impossible: "+sentence)
			}
		}
		first = last
	}
	return problems
}
