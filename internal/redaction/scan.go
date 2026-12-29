package redaction

import "strings"

// scanRule is a built-in scanner rule. index keeps the published rule number.
type scanRule struct {
	index int
	scan  func(s string, mark func(start, end int)) bool
}

var secretKeySuffixes = []string{
	"password",
	"passwd",
	"pwd",
	"secret",
	"token",
	"passphrase",
	"authorization",
	"cookie",
	"signature",
	"bearer",
	"api_key", "api-key", "apikey",
	"private_key", "private-key", "privatekey",
	"secret_key", "secret-key", "secretkey",
	"access_key", "access-key", "accesskey",
	"secret_access_key", "secret-access-key", "secretaccesskey",
}

// lowerASCII folds one key byte to lower case. The secret checks below read
// keys that contain key bytes only, so an ASCII fold gives the same result as
// strings.ToLower on every key that reaches them, without an allocation.
func lowerASCII(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

// equalFoldASCII reports that s equals lower, where lower is lower-case
// ASCII, under an ASCII case fold.
func equalFoldASCII(s, lower string) bool {
	if len(s) != len(lower) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if lowerASCII(s[i]) != lower[i] {
			return false
		}
	}
	return true
}

// hasSuffixFoldASCII reports that s ends with suffix under an ASCII case
// fold. suffix is lower-case ASCII.
func hasSuffixFoldASCII(s, suffix string) bool {
	if len(s) < len(suffix) {
		return false
	}
	offset := len(s) - len(suffix)
	for i := 0; i < len(suffix); i++ {
		if lowerASCII(s[offset+i]) != suffix[i] {
			return false
		}
	}
	return true
}

// trimTrailingDigits gives the key without its trailing digits.
func trimTrailingDigits(key string) string {
	end := len(key)
	for end > 0 && '0' <= key[end-1] && key[end-1] <= '9' {
		end--
	}
	return key[:end]
}

func secretKeyWord(key string) bool {
	k := trimTrailingDigits(key)
	if k == "" {
		return false
	}
	if equalFoldASCII(k, "tokens") {
		return true
	}
	for _, suffix := range secretKeySuffixes {
		if hasSuffixFoldASCII(k, suffix) {
			return true
		}
	}
	return false
}

// pluralCounterKey reports a secret key that also names a usual counter.
func pluralCounterKey(key string) bool {
	return strings.EqualFold(key, "tokens")
}

// counterEnd gives the end of an unquoted counter such as 500 or 500/1000. It
// gives 0 when the value contains other characters.
func counterEnd(s string, start int) int {
	j := start
	for ; j < len(s); j++ {
		c := s[j]
		if isSpaceByte(c) || strings.IndexByte(",;&)]}\"'|", c) >= 0 {
			break
		}
		if (c < '0' || c > '9') && (j == start || strings.IndexByte("./%", c) < 0) {
			return 0
		}
	}
	if j == start {
		return 0
	}
	return j
}

func secretPairKey(key string) bool {
	k := trimTrailingDigits(key)
	if hasSuffixFoldASCII(k, "cookie") {
		return false
	}
	return secretKeyWord(key)
}

func trailingZeroBits(x int) int {
	n := 0
	for x&1 == 0 {
		n++
		x >>= 1
	}
	return n
}

func isSpaceByte(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\f', '\r':
		return true
	}
	return false
}

func isKeyByte(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z':
		return true
	case c >= 'A' && c <= 'Z':
		return true
	case c >= '0' && c <= '9':
		return true
	case c == '_' || c == '-' || c == '.':
		return true
	}
	return false
}

func validKeyName(key string) bool {
	if key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		if !isKeyByte(key[i]) {
			return false
		}
	}
	return true
}

func countBackslashesBefore(s string, pos int) int {
	n := 0
	for i := pos - 1; i >= 0 && s[i] == '\\'; i-- {
		n++
	}
	return n
}

// findClosingQuote finds the next quote delimiter at the given escape level.
// A quote at another level is an escaped character inside the string. A quote at
// a lower level ends the enclosing text. The source cut the string when the
// search finds such a quote and a line break before the delimiter.
func findClosingQuote(s string, start, level int) int {
	run := 0
	lineBreak, enclosingEnd := false, false
	for j := start; j < len(s); j++ {
		c := s[j]
		if c == '\\' {
			run++
			continue
		}
		switch c {
		case '"':
			quote := trailingZeroBits(run + 1)
			if quote == level {
				return j
			}
			enclosingEnd = enclosingEnd || quote < level
		case '\n', '\r':
			lineBreak = true
		}
		if lineBreak && enclosingEnd {
			return -1
		}
		run = 0
	}
	return -1
}

// scanJSONFields reads a closing quote again as an opening quote when the field
// is not a secret. An unbalanced quote then hides no later field.
func scanJSONFields(s string, mark func(start, end int)) bool {
	matched := false
	// Each search for the end of a cut array reads the rest of the text. This
	// limit keeps the scan time linear.
	searchLimit := 8*len(s) + 1<<16
	for i := 0; i < len(s); {
		if s[i] != '"' {
			i++
			continue
		}
		bsl := countBackslashesBefore(s, i)
		level := trailingZeroBits(bsl + 1)
		closeQ := findClosingQuote(s, i+1, level)
		if closeQ < 0 {
			i++
			continue
		}
		cb := countBackslashesBefore(s, closeQ)
		contentEnd := closeQ - cb
		if contentEnd < i+1 {
			i++
			continue
		}
		key := s[i+1 : contentEnd]
		if !validKeyName(key) {
			i++
			continue
		}
		if !secretKeyWord(key) {
			i = closeQ
			continue
		}
		j := closeQ + 1
		for j < len(s) && isSpaceByte(s[j]) {
			j++
		}
		if j >= len(s) || s[j] != ':' {
			i = closeQ
			continue
		}
		j++
		for j < len(s) && isSpaceByte(s[j]) {
			j++
		}
		if j >= len(s) {
			i = closeQ
			continue
		}
		end, ok := parseJSONValue(s, j, level, key, &searchLimit)
		if !ok {
			i = closeQ
			continue
		}
		start := i - bsl
		if start < 0 {
			start = 0
		}
		if mark != nil {
			mark(start, end)
		}
		matched = true
		i = end
	}
	return matched
}

// lineEnd gives the position of the next line break or the end of the text.
func lineEnd(s string, pos int) int {
	if n := strings.IndexAny(s[pos:], "\r\n"); n >= 0 {
		return pos + n
	}
	return len(s)
}

// cutArrayEnd gives the end of the text that belongs to an array without an
// end. The array continues on the next line only when the text before the line
// break is open or when that line starts with an array or object delimiter.
func cutArrayEnd(s string, start, level int) int {
	run := 0
	last := byte('[')
	stop := lineEnd(s, start)
	for j := start; j < len(s); j++ {
		c := s[j]
		switch {
		case c == '\\':
			run++
			continue
		case c == '"' && trailingZeroBits(run+1) == level:
			closeQ := findClosingQuote(s[:stop], j+1, level)
			if closeQ < 0 {
				return stop
			}
			j = closeQ
		case c == '\n' || c == '\r':
			next := j
			for next < len(s) && isSpaceByte(s[next]) {
				next++
			}
			if next == len(s) {
				return j
			}
			open := strings.IndexByte("[{,:", last) >= 0 && strings.IndexByte("\"\\[{", s[next]) >= 0
			if !open && strings.IndexByte("]},", s[next]) < 0 {
				return j
			}
			stop = lineEnd(s, next)
			j = next - 1
			run = 0
			continue
		}
		run = 0
		if !isSpaceByte(c) {
			last = c
		}
	}
	return len(s)
}

// parseJSONValue gives the end of a secret value. searchLimit is the number of
// bytes that the searches for the end of a cut array can still read.
func parseJSONValue(s string, pos, level int, key string, searchLimit *int) (int, bool) {
	bsl := 0
	for pos+bsl < len(s) && s[pos+bsl] == '\\' {
		bsl++
	}
	if pos+bsl < len(s) && s[pos+bsl] == '"' && trailingZeroBits(bsl+1) == level {
		closeQ := findClosingQuote(s, pos+bsl+1, level)
		if closeQ < 0 {
			// The source cut the value. The later lines are other evidence.
			return lineEnd(s, pos), true
		}
		return closeQ + 1, true
	}
	if s[pos] == '[' {
		if *searchLimit <= 0 {
			// Too many cut arrays. Redact the rest, because a later array can
			// contain a secret.
			return len(s), true
		}
		if end := findArrayEnd(s, pos, level); end > 0 {
			return end, true
		}
		*searchLimit -= len(s) - pos
		return cutArrayEnd(s, pos, level), true
	}
	if valueWordAt(s, pos, "true") || valueWordAt(s, pos, "false") || valueWordAt(s, pos, "null") {
		return 0, false
	}
	if s[pos] == '-' || (s[pos] >= '0' && s[pos] <= '9') {
		end, ok := parseNumberEnd(s, pos)
		if !ok || !valueDelimiterAt(s, end) || pluralCounterKey(key) {
			return 0, false
		}
		return end, true
	}
	return 0, false
}

func valueWordAt(s string, pos int, word string) bool {
	if !strings.HasPrefix(s[pos:], word) {
		return false
	}
	return valueDelimiterAt(s, pos+len(word))
}

func valueDelimiterAt(s string, pos int) bool {
	if pos >= len(s) {
		return true
	}
	c := s[pos]
	return isSpaceByte(c) || c == ',' || c == '}' || c == ']'
}

func parseNumberEnd(s string, pos int) (int, bool) {
	j := pos
	if j < len(s) && s[j] == '-' {
		j++
	}
	digits := 0
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
		digits++
	}
	if digits == 0 {
		return 0, false
	}
	if j < len(s) && s[j] == '.' {
		j++
		frac := 0
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
			frac++
		}
		if frac == 0 {
			return 0, false
		}
	}
	if j < len(s) && (s[j] == 'e' || s[j] == 'E') {
		j++
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		exp := 0
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
			exp++
		}
		if exp == 0 {
			return 0, false
		}
	}
	return j, true
}

// findArrayEnd gives the end of an array, or 0 when the array has no end.
func findArrayEnd(s string, start, level int) int {
	depth := 0
	run := 0
	for j := start; j < len(s); {
		c := s[j]
		if c == '\\' {
			run++
			j++
			continue
		}
		if c == '"' {
			if trailingZeroBits(run+1) == level {
				closeQ := findClosingQuote(s, j+1, level)
				if closeQ < 0 {
					return 0
				}
				j = closeQ + 1
				run = 0
				continue
			}
			run = 0
			j++
			continue
		}
		run = 0
		if c == '[' {
			depth++
		}
		if c == ']' {
			depth--
			if depth == 0 {
				return j + 1
			}
		}
		j++
	}
	return 0
}

func scanKeyValueFields(s string, mark func(start, end int)) bool {
	matched := false
	for p := 0; p < len(s); p++ {
		sep := s[p]
		if sep != '=' && sep != ':' {
			continue
		}
		keyEnd := p
		for keyEnd > 0 && isSpaceByte(s[keyEnd-1]) {
			keyEnd--
		}
		keyStart := keyEnd
		for keyStart > 0 && isKeyByte(s[keyStart-1]) {
			keyStart--
		}
		if keyStart == keyEnd {
			continue
		}
		key := s[keyStart:keyEnd]
		isSignature := hasSuffixFoldASCII(key, "signature")
		isCloudSignature := equalFoldASCII(key, "x-amz-signature") ||
			equalFoldASCII(key, "x-goog-signature")
		isSigQuery := false
		if equalFoldASCII(key, "sig") {
			if keyStart > 0 && (s[keyStart-1] == '?' || s[keyStart-1] == '&') {
				isSigQuery = true
			} else {
				continue
			}
		}
		if !isSigQuery {
			if isSignature {
				if sep == ':' && !isCloudSignature {
					continue
				}
			} else if !secretPairKey(key) {
				continue
			}
		}
		v := p + 1
		for v < len(s) && isSpaceByte(s[v]) {
			v++
		}
		if v >= len(s) {
			continue
		}
		if pluralCounterKey(key) {
			if counter := counterEnd(s, v); counter > 0 {
				p = counter - 1
				continue
			}
		}
		stop := isSignature || isSigQuery
		var end int
		if s[v] == '"' || s[v] == '\'' {
			if q := quotedValueEnd(s, v); q > 0 {
				end = q
			} else {
				end = unquotedValueEnd(s, v, stop)
			}
		} else {
			end = unquotedValueEnd(s, v, stop)
		}
		if end <= v {
			continue
		}
		if mark != nil {
			mark(keyStart, end)
		}
		matched = true
		p = end - 1
	}
	return matched
}

func quotedValueEnd(s string, start int) int {
	quote := s[start]
	for j := start + 1; j < len(s); j++ {
		if s[j] == '\\' {
			j++
			continue
		}
		if s[j] == quote {
			return j + 1
		}
	}
	return 0
}

func unquotedValueEnd(s string, start int, stop bool) int {
	for j := start; j < len(s); j++ {
		c := s[j]
		if isSpaceByte(c) {
			return j
		}
		if stop && (c == ',' || c == ';' || c == '&') {
			return j
		}
	}
	return len(s)
}
