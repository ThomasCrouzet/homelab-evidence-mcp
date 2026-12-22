package metrics

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// fuzzAllowlist gives the families and the labels of the fuzz reads.
var fuzzAllowlist = struct {
	families map[string]bool
	labels   map[string]bool
}{
	families: map[string]bool{"a": true, "api_up": true},
	labels:   map[string]bool{"code": true},
}

// fuzzSeeds holds the hostile cases of the corpus: escapes, control bytes,
// duplicate families, a large line, and a cut body.
func fuzzSeeds() []string {
	return []string{
		"# TYPE a gauge\na{code=\"200\"} 1\n",
		"a{code=\"line\\nquote\\\"slash\\\\\"} 1 1700000000000\n",
		"a{code=\"\x00\x1b[31m\"} 1\n",
		"# TYPE a gauge\n# TYPE a counter\na 1\na 1\n",
		"# TYPE a counter\na_total 1\n# HELP a " + strings.Repeat("h", 1<<14) + "\n",
		"a{" + strings.Repeat("l=\"v\",", 4000) + "} 1\n",
		"{" + strings.Repeat("\"a\",", 1000) + "}\n",
		"# TYPE a_bucket counter\na_bucket{le=\"+Inf\"} 3 # {trace_id=\"x\"} 0.5\n",
		"a 1",
		"# EOF\n",
		"",
	}
}

// FuzzParseText04 checks that no request body reaches a panic, and that a
// sample keeps the allowlist and the bounds.
func FuzzParseText04(f *testing.F) {
	for _, seed := range fuzzSeeds() {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		checkParsed(t, body, FormatText004)
	})
}

// FuzzParseOpenMetrics checks the same invariants with the end marker.
func FuzzParseOpenMetrics(f *testing.F) {
	for _, seed := range fuzzSeeds() {
		f.Add(seed + "# EOF\n")
	}
	f.Add("a 1 1.5 # {b=\"c\"} 2\n# EOF\n")
	f.Fuzz(func(t *testing.T, body string) {
		checkParsed(t, body, FormatOpenMetrics100)
	})
}

func checkParsed(t *testing.T, body, format string) {
	t.Helper()
	stats, err := parseBody([]byte(body), parseOptions{
		Format:   format,
		Families: fuzzAllowlist.families,
		Labels:   fuzzAllowedLabels(),
		Limit:    8,
	})
	if err != nil {
		return
	}
	if len(stats.Samples) > 8 {
		t.Fatalf("%d samples for the limit 8", len(stats.Samples))
	}
	if stats.Discarded < 0 || stats.Omitted < 0 || stats.Selected < 0 {
		t.Fatalf("counters %+v", stats)
	}
	if stats.Selected != len(stats.Samples)+stats.Omitted {
		t.Fatalf("selected %d, samples %d, omitted %d", stats.Selected, len(stats.Samples), stats.Omitted)
	}
	for _, sample := range stats.Samples {
		if sample.Family != "a" && sample.Family != "api_up" {
			t.Fatalf("family %q is outside the allowlist", sample.Family)
		}
		if sample.Name == "" {
			t.Fatal("a sample has no name")
		}
		if year := sample.Time.Year(); year < 1 || year > 9999 {
			t.Fatalf("the sample time %s is not encodable", sample.Time)
		}
		for _, pair := range sample.Labels {
			if pair.Name != "code" {
				t.Fatalf("label %q is outside the allowlist", pair.Name)
			}
			if !utf8.ValidString(pair.Value) {
				t.Fatalf("label value %q is not valid UTF-8", pair.Value)
			}
		}
	}
}

func fuzzAllowedLabels() map[string]bool {
	return map[string]bool{"code": true}
}
