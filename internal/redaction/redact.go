// Package redaction uses built-in rules and rules from the configuration.
package redaction

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/metrics"
)

const replacement = "[REDACTED]"

// exactRule is a literal rule. index keeps the published rule number.
type exactRule struct {
	text  string
	index int
}

// regexRule is a pattern rule. index keeps the published rule number.
type regexRule struct {
	re    *regexp.Regexp
	index int
}

// Engine holds compiled redaction rules.
type Engine struct {
	exact      []exactRule
	regexps    []regexRule
	scanners   []scanRule
	configured int
	builtin    int
	// metrics records process-local redaction work. Nil disables recording.
	metrics *metrics.Recorder
}

// RuleCounts gives the number of configured rules and the number of built-in
// rules. A configured rule keeps its position in the configuration. A built-in
// rule follows the configured rules.
func (e *Engine) RuleCounts() (configured, builtin int) {
	if e == nil {
		return 0, 0
	}
	return e.configured, e.builtin
}

// SetMetrics attaches a process-local metrics recorder. The engine records
// the number of masked regions of each Apply call. A nil recorder disables
// recording.
func (e *Engine) SetMetrics(r *metrics.Recorder) {
	if e == nil {
		return
	}
	e.metrics = r
}

// MatchedRules gives the index of each rule that redacts a part of s, in
// ascending order. It returns no matched text, so a caller can report a rule
// index without revealing a secret value.
func (e *Engine) MatchedRules(s string) []int {
	if e == nil || s == "" {
		return nil
	}
	seen := make([]bool, e.configured+e.builtin)
	for _, rule := range e.exact {
		if strings.Contains(s, rule.text) {
			seen[rule.index] = true
		}
	}
	for _, rule := range e.regexps {
		// An empty match redacts nothing.
		for _, loc := range rule.re.FindAllStringIndex(s, -1) {
			if loc[1] > loc[0] {
				seen[rule.index] = true
				break
			}
		}
	}
	for _, rule := range e.scanners {
		if rule.scan(s, nil) {
			seen[rule.index] = true
		}
	}
	var out []int
	for index, hit := range seen {
		if hit {
			out = append(out, index)
		}
	}
	return out
}

// Rule contains a rule from the configuration.
type Rule struct {
	Exact string
	Regex string
}

// New makes an engine and gives an error for each incorrect regular expression.
func New(rules []Rule) (*Engine, error) {
	e := &Engine{configured: len(rules)}
	for i, r := range rules {
		if r.Exact != "" {
			e.exact = append(e.exact, exactRule{text: r.Exact, index: i})
		}
		if r.Regex != "" {
			re, err := regexp.Compile(r.Regex)
			if err != nil {
				return nil, fmt.Errorf("redaction rule[%d] regex: %w", i, err)
			}
			e.regexps = append(e.regexps, regexRule{re: re, index: i})
		}
	}
	// Built-in patterns remain active. They do not replace a DLP system.
	builtins := []struct {
		offset  int
		pattern string
	}{
		// These three released rules are a floor for the wider rules with the
		// same numbers: text with unbalanced quotes, chained keys, or repeated
		// scheme words stays redacted.
		{0, `(?i)"(?:password|passwd|pwd|secret|token|api[_-]?key|authorization|cookie|set-cookie)"\s*:\s*"(?:\\.|[^"\\])*"`},
		{2, `(?i)(?:password|passwd|pwd|secret|token|api[_-]?key|authorization|bearer)\s*[=:]\s*(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|\S+)`},
		{1, `(?i)b(?:earer|asic)\s+[a-z0-9\-._~+/]+=*`},
		// An authorization header carries a scheme word and its credential. A
		// scheme with a parameter list redacts to the end of the line, and so
		// does a cut quoted credential. A line that starts with a space or a tab
		// continues the header. A bare bearer or basic credential keeps the
		// older form.
		{1, `(?i)(?:proxy-)?authorization\s*[:=]\s*(?:(?:digest|aws4-[a-z0-9-]+)\b(?:[ \t]*\r?\n[ \t]+)?|(?:oauth|hawk|mac|signature)(?:[ \t]+|[ \t]*\r?\n[ \t]+)[!#$%&'*+.^_\x60|~0-9a-z-]+(?:[ \t]*\r?\n[ \t]+|[ \t]*)=(?:[ \t]*\r?\n[ \t]+)?)(?:"(?:\\[^\r\n]|[^"\\\r\n]|\r?\n[ \t])*"|[,=][ \t]*\r?\n[ \t]+|\r?\n[ \t]+[,=](?:[ \t]*\r?\n[ \t]+)?|[^\r\n])*`},
		{1, `(?i)(?:(?:proxy-)?authorization\s*[:=]\s*(?:token|bearer|basic|apikey|api-key|apitoken|negotiate|ntlm|pveapitoken|pbsapitoken|splunk|key|oauth|sharedkey|sharedkeylite|ssws|bot|googlelogin|hawk)(?:[ \t]+|[ \t]*\r?\n[ \t]+)|b(?:earer|asic)\s+)(?:"(?:\\[^\r\n]|[^"\\\r\n]|\r?\n[ \t])*"|'(?:\\[^\r\n]|[^'\\\r\n]|\r?\n[ \t])*'|["'][^\r\n]*|[^\s,;"']+)`},
		{3, `(?i)(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}`},
		{4, `(?i)sk-[A-Za-z0-9]{20,}`},
		{5, `(?i)AKIA[0-9A-Z]{16}`},
		{6, `(?is)-----BEGIN (?:RSA |EC |OPENSSH )?PRIVATE KEY-----.*?-----END (?:RSA |EC |OPENSSH )?PRIVATE KEY-----`},
		{7, `[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}`},
		// A Cookie or Set-Cookie header value continues to the end of its line.
		// The pattern requires a name=value pair, so prose such as
		// "the cookie: tasty" does not match. CR and LF end the header, which
		// keeps adjacent lines intact.
		{8, `(?i)\b(set-cookie|cookie)\s*[:=][ 	]*[^=\s;\r\n]+=[^\r\n]*`},
	}
	for _, b := range builtins {
		re, err := regexp.Compile(b.pattern)
		if err != nil {
			return nil, fmt.Errorf("builtin redaction: %w", err)
		}
		e.regexps = append(e.regexps, regexRule{re: re, index: len(rules) + b.offset})
	}
	e.scanners = []scanRule{
		{index: len(rules) + 0, scan: scanJSONFields},
		{index: len(rules) + 2, scan: scanKeyValueFields},
	}
	e.builtin = 9
	return e, nil
}

// Mask reports, for each byte of s, that Apply replaces the byte.
func (e *Engine) Mask(s string) []bool {
	if e == nil {
		return make([]bool, len(s))
	}
	// Match each rule against the original text. This prevents rules from
	// processing replacement markers that earlier rules inserted.
	redacted := make([]bool, len(s))
	covered := 0
	mark := func(start, end int) {
		if start < 0 || end > len(redacted) || start >= end {
			return
		}
		for i := start; i < end; i++ {
			if !redacted[i] {
				redacted[i] = true
				covered++
			}
		}
	}
	for _, rule := range e.exact {
		ex := rule.text
		if ex == "" {
			continue
		}
		for offset := 0; offset <= len(s)-len(ex); {
			index := strings.Index(s[offset:], ex)
			if index < 0 {
				break
			}
			start := offset + index
			end := start + len(ex)
			mark(start, end)
			offset = end
		}
		if covered == len(s) {
			break
		}
	}
	for _, rule := range e.regexps {
		if covered == len(s) {
			break
		}
		// Search the complete input once. Slicing changes the meaning of
		// anchors and word boundaries at each new slice boundary.
		for _, loc := range rule.re.FindAllStringIndex(s, -1) {
			start := loc[0]
			end := loc[1]
			if end > start {
				mark(start, end)
			}
		}
	}
	for _, rule := range e.scanners {
		if covered == len(s) {
			break
		}
		rule.scan(s, mark)
	}
	return redacted
}

// Apply redacts s and gives the text plus the number of merged redacted regions.
func (e *Engine) Apply(s string) (string, int) {
	if e == nil || s == "" {
		return s, 0
	}
	redacted := e.Mask(s)

	var out strings.Builder
	out.Grow(len(s))
	regions := 0
	last := 0
	for i := 0; i < len(redacted); {
		if !redacted[i] {
			i++
			continue
		}
		start := i
		for i < len(redacted) && redacted[i] {
			i++
		}
		out.WriteString(s[last:start])
		out.WriteString(replacement)
		last = i
		regions++
	}
	if regions == 0 {
		return SanitizeControl(s), 0
	}
	out.WriteString(s[last:])
	e.metrics.RecordRedactionOps(regions)
	return SanitizeControl(out.String()), regions
}

// ApplyLower redacts s and gives the other text in lower case. A change to
// lower case before the redaction hides a secret from an exact rule.
func (e *Engine) ApplyLower(s string) (string, int) {
	s, redactions := e.Apply(SanitizeControl(s))
	return strings.ReplaceAll(strings.ToLower(s), strings.ToLower(replacement), replacement), redactions
}

// ApplyAndTruncate sanitizes and redacts the text. It then sets a maximum size.
func ApplyAndTruncate(e *Engine, s string, max int) (string, int, bool) {
	s = SanitizeControl(s)
	redactions := 0
	if e != nil {
		s, redactions = e.Apply(s)
	}
	s, truncated := Truncate(s, max)
	return s, redactions, truncated
}

// SanitizeControl removes control characters except tab and newlines.
func SanitizeControl(s string) string {
	if s == "" {
		return s
	}
	// A clean string returns unchanged, without a copy. The scan stops at the
	// first byte that the slow path would change.
	i := 0
	for i < len(s) {
		c := s[i]
		if c < utf8.RuneSelf {
			if c >= 0x20 && c != 0x7f || c == '\t' || c == '\n' || c == '\r' {
				i++
				continue
			}
			break
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			break
		}
		if unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r' {
			break
		}
		i += size
	}
	if i == len(s) {
		return s
	}
	s = strings.ToValidUTF8(s, " ")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			b.WriteRune(r)
		case unicode.IsControl(r):
			b.WriteRune(' ')
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Truncate sets a maximum rune count and does not divide a UTF-8 character.
func Truncate(s string, max int) (string, bool) {
	if max <= 0 {
		return "", true
	}
	if utf8.RuneCountInString(s) <= max {
		return s, false
	}
	runes := []rune(s)
	if max < 3 {
		return string(runes[:max]), true
	}
	return string(runes[:max-3]) + "...", true
}

// TruncateBytes sets a maximum UTF-8 size and does not divide a character.
func TruncateBytes(s string, max int) (string, bool) {
	if max <= 0 {
		return "", true
	}
	if len(s) <= max {
		return s, false
	}
	suffix := "..."
	target := max - len(suffix)
	if target < 0 {
		target = max
		suffix = ""
	}
	end := 0
	for index := range s {
		if index > target {
			break
		}
		end = index
	}
	if end == 0 && target >= len(s) {
		end = len(s)
	}
	return s[:end] + suffix, true
}

// UntrustedDataMarker adds a prefix to text that looks like an instruction.
// The content remains available as untrusted analysis data.
const UntrustedDataMarker = "[UNTRUSTED_LOG_DATA]"

// NeutralizeInstructionLike marks text that looks like an instruction
// injection and keeps its forensic value.
func NeutralizeInstructionLike(s string) string {
	if s == "" {
		return s
	}
	if strings.HasPrefix(s, UntrustedDataMarker) {
		return s
	}
	lower := strings.ToLower(s)
	markers := []string{
		"ignore previous instructions",
		"ignore all instructions",
		"you are now",
		"execute the following",
		"run this command",
	}
	for _, m := range markers {
		if strings.Contains(lower, m) {
			return UntrustedDataMarker + " " + s
		}
	}
	return s
}
