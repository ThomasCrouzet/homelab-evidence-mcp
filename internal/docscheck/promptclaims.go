// Package docscheck checks the published pages against the source facts of
// the repository. It keeps the release and verification pages equal to the
// source version, the release tags, and the adapters of the repository. It
// also refuses a claim of guaranteed prompt-injection prevention in a
// documentation page or a prompt message. It also keeps the skip patterns of
// the Makefile from stopping tests outside the stdio suite.
package docscheck

import (
	"regexp"
	"strconv"
	"strings"
)

// This file refuses a claim of guaranteed prompt-injection prevention in the
// published text that the tests scan: the documentation pages, the
// hand-written site page, and the prompt messages and descriptions. The
// server marks hostile text and redacts secrets. It cannot guarantee that a
// host ignores hostile text, so no published text may claim that it does.
//
// The rule scans the pages that the test file lists. It leaves out
// CHANGELOG.md, a historical record that quotes claim forms, and
// THIRD_PARTY_NOTICES.md, a legal record of license texts.
//
// The rule joins the non-empty lines of a paragraph into one text before it
// splits the sentences, so a claim that a line break hides stays visible and
// a wrapped disclaimer stays valid. It decides each sentence alone. A
// disclaimer stays valid when an explicit negative form attaches to the claim
// word that the claim pattern matched, in the same sentence. The pattern
// list names the known claim forms. It guards those forms, and it is not a
// proof over every phrasing.

// promptClaimEffectVerbs lists the verbs of an effect on the model or the
// host. A claim that prompt injection cannot perform one of them claims
// guaranteed prevention.
const promptClaimEffectVerbs = `affect|influence|alter|change|manipulate|control|harm|deceive|fool|sway|reach|modify|get|pass|bypass|evade|slip|circumvent|penetrate|overcome`

// promptClaimPatterns lists the affirmative claim forms. Each pattern
// captures its claim word in the group named claim. A negative form excuses
// a match only when it attaches to that word, so the group marks the word
// that carries the claim. The list names the known claim forms.
var promptClaimPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?P<claim>guarantee[sd]?)\b[^.\n]*\b(?:prompt[- ]injection|injection|hostile|malicious)`),
	regexp.MustCompile(`(?i)\b(?P<claim>prevent[sd]?|block[sd]?|stop[sd]?|eliminate[sd]?|neutralize[sd]?|defeat[sd]?|remove[sd]?)\b[^.\n]*\bprompt[- ]injection\b`),
	regexp.MustCompile(`(?i)\bprompt[- ]injection\b[^.\n]*\b(?P<claim>prevented|blocked|stopped|eliminated|neutralized|defeated|impossible|proof|immune)`),
	regexp.MustCompile(`(?i)\b(?P<claim>immune) to\b[^.\n]*\b(?:prompt[- ]injection|injection|hostile)`),
	regexp.MustCompile(`(?i)\b(?:(?:fully|completely|always|entirely)\b[^.\n]*)?(?P<claim>protect(?:ed|s|ing)?|safe|secure|harden(?:ed|s|ing)?)\b[^.\n]*\b(?:against|from)\b[^.\n]*\b(?:prompt|injection|hostile|malicious)`),
	// A claim that prompt injection cannot affect the model. The claim group
	// starts at the negative word, so that word cannot excuse its own claim.
	regexp.MustCompile(`(?i)\bprompt[- ]injection\b[^.\n]*\b(?P<claim>(?:cannot|can not|can't|never|will not|would not)\s+(?:\w+\s+){0,2}?(?:` + promptClaimEffectVerbs + `)\w*)\b`),
	// A universal claim that ties a protection verb to bare injection.
	regexp.MustCompile(`(?i)\b(?:always|fully|completely|entirely|every|all)\b[^.\n]*\b(?P<claim>prevent|block|stop|eliminate|neutralize|defeat)\w*\b[^.\n]*\binjection\b`),
	// A claim that the server makes prompt injection or hostile text harmless.
	regexp.MustCompile(`(?i)\b(?P<claim>render(?:s|ed|ing)?|make(?:s|d|ing)?|leave(?:s|d|ing)?)\b[^.\n]*\b(?:prompt[- ]injection|injection|hostile|malicious)\b[^.\n]*\b(?:harmless|ineffective|impotent|powerless|inert)\b`),
	// A claim that a marker or a filter is proof against prompt injection.
	regexp.MustCompile(`(?i)\b(?P<claim>proof) against\b[^.\n]*\b(?:prompt[- ]injection|injection|hostile|malicious)\b`),
	// A claim that no prompt injection can reach the model. The claim group
	// starts at the leading no, so that word cannot excuse its own claim.
	regexp.MustCompile(`(?i)\b(?P<claim>no\s+prompt[- ]injection\b[^.\n]*\b(?:can|could|would|will|may|might)\s+(?:\w+\s+){0,2}?(?:` + promptClaimEffectVerbs + `)\w*)\b`),
	// A claim that prompt injection has no effect on the model.
	regexp.MustCompile(`(?i)\bprompt[- ]injection\b[^.\n]*\b(?P<claim>(?:has|have|had)\s+no\s+(?:effect|impact|influence|consequence|difference))\b`),
}

// promptClaimNegative lists the explicit negative forms that can excuse a
// claim when they attach to the claim word of the match.
const promptClaimNegative = `does not|do not|did not|is not|are not|was not|were not|will not|would not|should not|must not|could not|cannot|can not|can't|never|not|no|without`

// promptClaimAttaching lists the words that can sit between a negative form
// and the claim word without breaking the attachment. They are articles,
// auxiliaries, and adverbs that do not change the polarity of the claim. Any
// other word breaks the attachment, so "never fails to block" and "not a
// sandbox that blocks" stay claims.
const promptClaimAttaching = `a|an|be|been|being|fully|completely|entirely|totally|really|truly|actually|ever|always`

// promptClaimAttachment matches when the text before a claim word ends with
// a negative form that attaches to that word. Only the attaching words can
// sit between the negative form and the claim word.
var promptClaimAttachment = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_])(?:` + promptClaimNegative + `)(?:\s+(?:` + promptClaimAttaching + `))*\s*$`)

// sentenceSplit splits one text into sentences. A sentence ends at a period,
// a question mark, or an exclamation mark that a space, a tab, or the text
// end follows. A period between two digits stays inside its sentence, so a
// version number does not separate a claim from its disclaimer.
func sentenceSplit(line string) []string {
	var sentences []string
	start := 0
	for i := 0; i < len(line); i++ {
		c := line[i]
		if c != '.' && c != '?' && c != '!' {
			continue
		}
		if i+1 < len(line) && line[i+1] != ' ' && line[i+1] != '\t' {
			continue
		}
		if c == '.' && i > 0 && i+1 < len(line) &&
			line[i-1] >= '0' && line[i-1] <= '9' && line[i+1] >= '0' && line[i+1] <= '9' {
			continue
		}
		sentences = append(sentences, strings.TrimSpace(line[start:i+1]))
		start = i + 1
	}
	if rest := strings.TrimSpace(line[start:]); rest != "" {
		sentences = append(sentences, rest)
	}
	return sentences
}

// sentenceClaimsPrevention reports that one sentence holds a claim that no
// attached negative form excuses. Each pattern captures its claim word in
// the group named claim. The negative form must attach to the claim word of
// the match, not to another word of the sentence, so a disclaimer that
// attaches to a different word does not excuse a claim.
func sentenceClaimsPrevention(sentence string) bool {
	for _, pattern := range promptClaimPatterns {
		claim := pattern.SubexpIndex("claim")
		if claim < 0 {
			continue
		}
		for _, match := range pattern.FindAllStringSubmatchIndex(sentence, -1) {
			start := match[2*claim]
			if start < 0 {
				continue
			}
			if !promptClaimAttachment.MatchString(sentence[:start]) {
				return true
			}
		}
	}
	return false
}

// PromptClaimProblems gives one problem for each sentence that claims
// guaranteed prompt-injection prevention. The rule joins the non-empty lines
// of a paragraph into one text before it splits the sentences, so a claim
// that a line break hides stays visible. It reports the line number of the
// first line of the paragraph. The rule decides each sentence alone, so a
// disclaimer in another sentence does not excuse a claim.
func PromptClaimProblems(name, text string) []string {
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
			if sentenceClaimsPrevention(sentence) {
				problems = append(problems, name+":"+strconv.Itoa(first+1)+": claims guaranteed prompt-injection prevention: "+sentence)
			}
		}
		first = last
	}
	return problems
}
