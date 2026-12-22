package metrics

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The parser keeps a bounded share of a body. A body that exceeds a bound is
// reported as truncated, and the samples that fit stay evidence.
const (
	// maxFamilies bounds the family metadata of one body.
	maxFamilies = 1024
	// maxLabelsPerSample bounds the label set of one sample line.
	maxLabelsPerSample = 64
	// maxSampleLineBytes bounds one line. A longer line is discarded.
	maxSampleLineBytes = 64 << 10
)

var (
	metricNamePattern = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)
	labelNamePattern  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
)

// familySuffixes lists the name suffixes that a family type gives its samples.
var familySuffixes = []string{"_total", "_created", "_bucket", "_sum", "_count", "_gsum", "_gcount", "_info"}

type labelPair struct {
	Name  string
	Value string
}

// rawSample is one sample line of an accepted family, before redaction.
type rawSample struct {
	Name      string
	Family    string
	Type      string
	Labels    []labelPair
	Value     float64
	ValueText string
	Time      time.Time
	HasTime   bool
	Line      int
}

// parseStats states what one body gave and what it lost.
type parseStats struct {
	Samples      []rawSample
	Families     map[string]string
	FamiliesSeen int
	Selected     int
	Discarded    int
	Omitted      int
	Truncated    bool
}

type parseOptions struct {
	Format        string
	Families      map[string]bool
	Labels        map[string]bool
	Limit         int
	BodyTruncated bool
}

// parseBody reads an exposition body with the grammar of its format. A line
// that breaks the grammar is discarded and counted; it never reaches evidence.
// A body that carries no valid line is an error, because a proxy or a login
// page answers that way.
func parseBody(body []byte, opts parseOptions) (parseStats, error) {
	stats := parseStats{Families: make(map[string]string)}
	seen := make(map[string]struct{})
	series := make(map[string]struct{})
	if len(body) == 0 {
		if opts.Format == FormatOpenMetrics100 && !opts.BodyTruncated {
			return stats, errors.New("the OpenMetrics body has no # EOF line")
		}
		return stats, nil
	}
	if !opts.BodyTruncated && body[len(body)-1] != '\n' {
		return stats, errors.New("the body does not end with a line feed, so the transfer is incomplete")
	}
	if opts.BodyTruncated {
		// The last line of a cut body is not complete, so it cannot be parsed.
		if cut := bytes.LastIndexByte(body, '\n'); cut >= 0 {
			body = body[:cut+1]
		} else {
			body = nil
		}
		stats.Truncated = true
	}
	valid := 0
	eofSeen := false
	afterEOF := false
	lineNumber := 0
	for offset := 0; offset < len(body); {
		end := bytes.IndexByte(body[offset:], '\n')
		if end < 0 {
			break
		}
		line := string(body[offset : offset+end])
		offset += end + 1
		lineNumber++
		trimmed := strings.TrimLeft(line, " \t")
		if strings.TrimSpace(trimmed) == "" {
			continue
		}
		if afterEOF {
			return stats, errors.New("the body carries content after the # EOF line")
		}
		if trimmed[0] == '#' {
			directive, tail := splitWord(strings.TrimLeft(trimmed[1:], " \t"))
			switch directive {
			case "EOF":
				if opts.Format != FormatOpenMetrics100 {
					continue
				}
				if strings.TrimSpace(tail) != "" {
					stats.Discarded++
					continue
				}
				eofSeen = true
				afterEOF = true
			case "TYPE":
				name, kind := splitWord(tail)
				if !metricNamePattern.MatchString(name) || !validType(opts.Format, kind) {
					stats.Discarded++
					continue
				}
				if _, duplicate := stats.Families[name]; duplicate {
					stats.Discarded++
					continue
				}
				if len(stats.Families) >= maxFamilies {
					stats.Truncated = true
					continue
				}
				stats.Families[name] = kind
				seen[name] = struct{}{}
				valid++
			case "HELP", "UNIT":
				name, _ := splitWord(tail)
				if !metricNamePattern.MatchString(name) {
					stats.Discarded++
					continue
				}
				seen[name] = struct{}{}
				valid++
			}
			continue
		}
		if len(trimmed) > maxSampleLineBytes {
			stats.Discarded++
			continue
		}
		sample, err := parseSampleLine(trimmed, opts.Format, lineNumber)
		if err != nil {
			stats.Discarded++
			continue
		}
		valid++
		family, suffix, selected := resolveFamily(sample.Name, opts.Families)
		if !selected {
			continue
		}
		sample.Family = family
		seen[family] = struct{}{}
		if suffix == "_created" {
			// The created marker is metadata, not an observation.
			continue
		}
		key := seriesKey(sample)
		if _, duplicate := series[key]; duplicate {
			stats.Discarded++
			continue
		}
		series[key] = struct{}{}
		sample.Labels = filterLabels(sample.Labels, opts.Labels)
		stats.Selected++
		if opts.Limit > 0 && len(stats.Samples) >= opts.Limit {
			stats.Omitted++
			stats.Truncated = true
			continue
		}
		stats.Samples = append(stats.Samples, sample)
	}
	if opts.Format == FormatOpenMetrics100 && !opts.BodyTruncated && !eofSeen {
		return stats, errors.New("the OpenMetrics body has no # EOF line")
	}
	if valid == 0 {
		return stats, errors.New("the body carries no valid metrics line, so it is not an exposition body")
	}
	stats.FamiliesSeen = len(seen)
	for index := range stats.Samples {
		kind, ok := stats.Families[stats.Samples[index].Family]
		if !ok {
			kind = "untyped"
		}
		stats.Samples[index].Type = kind
	}
	return stats, nil
}

// validType reports the types that a format allows.
func validType(format, kind string) bool {
	switch kind {
	case "counter", "gauge", "histogram", "summary", "untyped":
		return true
	case "gaugehistogram", "info", "stateset":
		return format == FormatOpenMetrics100
	}
	return false
}

// resolveFamily gives the family of a sample name. A family type names its
// samples with a suffix, so foo_bucket belongs to family foo.
func resolveFamily(name string, allow map[string]bool) (string, string, bool) {
	if allow[name] {
		return name, "", true
	}
	for _, suffix := range familySuffixes {
		if base, found := strings.CutSuffix(name, suffix); found && allow[base] {
			return base, suffix, true
		}
	}
	return "", "", false
}

// filterLabels keeps the allowlisted labels and drops the other labels.
func filterLabels(labels []labelPair, allow map[string]bool) []labelPair {
	if len(labels) == 0 {
		return nil
	}
	kept := make([]labelPair, 0, len(labels))
	for _, pair := range labels {
		if allow[pair.Name] {
			kept = append(kept, labelPair{Name: pair.Name, Value: pair.Value})
		}
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

// seriesKey gives a stable key of one series.
func seriesKey(sample rawSample) string {
	pairs := make([]string, 0, len(sample.Labels))
	for _, pair := range sample.Labels {
		pairs = append(pairs, pair.Name+"\x00"+pair.Value)
	}
	sort.Strings(pairs)
	return sample.Name + "\x01" + strings.Join(pairs, "\x02")
}

// splitWord splits the first word of text from the rest.
func splitWord(text string) (string, string) {
	index := 0
	for index < len(text) && text[index] != ' ' && text[index] != '\t' {
		index++
	}
	return text[:index], strings.TrimLeft(text[index:], " \t")
}

// skipSpace moves past spaces and tabs.
func skipSpace(line string, index int) int {
	for index < len(line) && (line[index] == ' ' || line[index] == '\t') {
		index++
	}
	return index
}

// readToken reads a token that ends at a space or a tab.
func readToken(line string, index int) (string, int) {
	start := index
	for index < len(line) && line[index] != ' ' && line[index] != '\t' {
		index++
	}
	return line[start:index], index
}

// readName reads a metric name. The name ends at a space, a tab, or a brace.
func readName(line string, index int) (string, int) {
	start := index
	for index < len(line) && line[index] != ' ' && line[index] != '\t' && line[index] != '{' {
		index++
	}
	return line[start:index], index
}

// parseSampleLine reads one sample line. It gives an error for a line that
// breaks the grammar.
func parseSampleLine(line, format string, lineNumber int) (rawSample, error) {
	sample := rawSample{Line: lineNumber}
	index := 0
	if line[0] == '{' {
		name, labels, next, err := parseSelector(line, index)
		if err != nil {
			return sample, err
		}
		if name == "" {
			return sample, errors.New("the selector has no metric name")
		}
		sample.Name, sample.Labels, index = name, labels, next
	} else {
		name, next := readName(line, index)
		if !metricNamePattern.MatchString(name) {
			return sample, fmt.Errorf("the metric name %q is not valid", name)
		}
		sample.Name = name
		index = skipSpace(line, next)
		if index < len(line) && line[index] == '{' {
			labels, after, err := parseLabelSet(line, index+1)
			if err != nil {
				return sample, err
			}
			sample.Labels, index = labels, after
		}
	}
	index = skipSpace(line, index)
	value, next := readToken(line, index)
	if value == "" {
		return sample, errors.New("the sample line has no value")
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return sample, fmt.Errorf("the value %q is not a number", value)
	}
	sample.Value = parsed
	sample.ValueText = value
	index = skipSpace(line, next)
	if index < len(line) && line[index] != '#' {
		stamp, after := readToken(line, index)
		observed, err := parseTimestamp(stamp, format)
		if err != nil {
			return sample, err
		}
		sample.Time = observed
		sample.HasTime = true
		index = skipSpace(line, after)
	}
	if index < len(line) {
		if line[index] != '#' || format != FormatOpenMetrics100 {
			return sample, errors.New("the sample line carries text after the value")
		}
		// An exemplar is not evidence, so the rest of the line is dropped.
	}
	return sample, nil
}

// parseTimestamp reads a source time. The text format uses milliseconds and
// OpenMetrics uses seconds.
func parseTimestamp(text, format string) (time.Time, error) {
	var observed time.Time
	if format == FormatOpenMetrics100 {
		seconds, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
			return time.Time{}, fmt.Errorf("the timestamp %q is not a number", text)
		}
		whole, fraction := math.Modf(seconds)
		if whole < -62135596800 || whole > 253402300799 {
			return time.Time{}, fmt.Errorf("the timestamp %q is out of range", text)
		}
		observed = time.Unix(int64(whole), int64(fraction*1e9)).UTC()
	} else {
		millis, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return time.Time{}, fmt.Errorf("the timestamp %q is not a whole number of milliseconds", text)
		}
		observed = time.UnixMilli(millis).UTC()
	}
	if year := observed.Year(); year < 1 || year > 9999 {
		return time.Time{}, fmt.Errorf("the timestamp %q is out of range", text)
	}
	return observed, nil
}

// parseSelector reads a metric name and a label set inside a brace. The quoted
// name form keeps the name inside the brace.
func parseSelector(line string, index int) (string, []labelPair, int, error) {
	index = skipSpace(line, index+1)
	var name string
	if index < len(line) && line[index] == '"' {
		value, after, err := parseQuoted(line, index)
		if err != nil {
			return "", nil, index, err
		}
		// The quoted form states a name outside the legacy character set, so
		// any non-empty name is valid here.
		if value == "" {
			return "", nil, index, errors.New("the metric name is empty")
		}
		name = value
		index = skipSpace(line, after)
		if index < len(line) && line[index] == ',' {
			index = skipSpace(line, index+1)
		}
	}
	labels, next, err := parseLabelSet(line, index)
	return name, labels, next, err
}

// parseLabelSet reads label pairs to the closing brace.
func parseLabelSet(line string, index int) ([]labelPair, int, error) {
	var labels []labelPair
	for {
		index = skipSpace(line, index)
		if index >= len(line) {
			return nil, index, errors.New("the label set is not closed")
		}
		if line[index] == '}' {
			return labels, index + 1, nil
		}
		var name string
		if line[index] == '"' {
			value, after, err := parseQuoted(line, index)
			if err != nil {
				return nil, index, err
			}
			name = value
			if name == "" {
				return nil, index, errors.New("a label name is empty")
			}
			index = skipSpace(line, after)
		} else {
			start := index
			for index < len(line) && line[index] != '=' && line[index] != ' ' && line[index] != '\t' && line[index] != ',' && line[index] != '}' {
				index++
			}
			name = line[start:index]
			if !labelNamePattern.MatchString(name) {
				return nil, index, fmt.Errorf("the label name %q is not valid", name)
			}
			index = skipSpace(line, index)
		}
		if index >= len(line) || line[index] != '=' {
			return nil, index, errors.New("a label has no equals sign")
		}
		index = skipSpace(line, index+1)
		if index >= len(line) || line[index] != '"' {
			return nil, index, errors.New("a label value is not quoted")
		}
		value, after, err := parseQuoted(line, index)
		if err != nil {
			return nil, index, err
		}
		labels = append(labels, labelPair{Name: name, Value: value})
		if len(labels) > maxLabelsPerSample {
			return nil, index, fmt.Errorf("the sample carries more than %d labels", maxLabelsPerSample)
		}
		index = skipSpace(line, after)
		if index < len(line) && line[index] == ',' {
			index = skipSpace(line, index+1)
			continue
		}
	}
}

// parseQuoted reads a quoted string with the three escapes of the format.
func parseQuoted(line string, index int) (string, int, error) {
	var text strings.Builder
	index++
	for index < len(line) {
		switch line[index] {
		case '"':
			return text.String(), index + 1, nil
		case '\\':
			if index+1 >= len(line) {
				return "", index, errors.New("a quoted value ends with a backslash")
			}
			switch line[index+1] {
			case '\\':
				text.WriteByte('\\')
			case '"':
				text.WriteByte('"')
			case 'n':
				text.WriteByte('\n')
			default:
				return "", index, fmt.Errorf("the escape sequence \\%c is not valid", line[index+1])
			}
			index += 2
		default:
			text.WriteByte(line[index])
			index++
		}
	}
	return "", index, errors.New("a quoted value is not closed")
}
