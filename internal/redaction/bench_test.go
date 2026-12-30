package redaction

import (
	"fmt"
	"strings"
	"testing"
)

// The benchmark inputs use synthetic marker values. No benchmark input holds
// a credential or raw evidence, and a benchmark report holds timings and
// allocation counts only. Each marker value holds letters only and repeats
// few characters, so the secret scan does not mistake a marker for a
// credential.

// benchText repeats the lines until the text reaches about 64 KiB. The result
// is deterministic.
func benchText(lines []string) string {
	var sb strings.Builder
	for sb.Len() < 65536 {
		for _, line := range lines {
			sb.WriteString(line)
		}
	}
	return sb.String()
}

// BenchmarkApplyLongUTF8 measures a long multi-byte UTF-8 log text with one
// synthetic secret pair on each line.
func BenchmarkApplyLongUTF8(b *testing.B) {
	e, err := New(nil)
	if err != nil {
		b.Fatal(err)
	}
	in := benchText([]string{
		"ts=2026-12-23T08:00:00Z level=info msg=\"requête terminée\" " +
			"detail=\"メッセージとステータス\" path=/api/v1/éléments status=500 " +
			"token=benchmarkmarker\n",
	})
	b.SetBytes(int64(len(in)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = e.Apply(in)
	}
}

// BenchmarkApplyManyExactSecrets measures an engine with 64 exact rules
// against a log text that holds some of the exact values.
func BenchmarkApplyManyExactSecrets(b *testing.B) {
	rules := make([]Rule, 64)
	for i := range rules {
		rules[i] = Rule{Exact: fmt.Sprintf("bench_exact_marker_%02d", i)}
	}
	e, err := New(rules)
	if err != nil {
		b.Fatal(err)
	}
	lines := make([]string, 0, 8)
	for i := 0; i < 8; i++ {
		line := fmt.Sprintf("ts=2026-12-23T08:00:00Z level=info seq=%d "+
			"msg=\"request done\" path=/api/v1/items status=500", i)
		if i%2 == 0 {
			line += fmt.Sprintf(" detail=bench_exact_marker_%02d", (i/2)%64)
		}
		lines = append(lines, line+"\n")
	}
	in := benchText(lines)
	b.SetBytes(int64(len(in)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = e.Apply(in)
	}
}

// BenchmarkApplyManyRegexps measures an engine with 24 configured regular
// expression rules against a log text that matches some of them.
func BenchmarkApplyManyRegexps(b *testing.B) {
	rules := make([]Rule, 24)
	for i := range rules {
		rules[i] = Rule{Regex: fmt.Sprintf("benchpattern%02d=[a-z0-9]+", i)}
	}
	e, err := New(rules)
	if err != nil {
		b.Fatal(err)
	}
	lines := make([]string, 0, 8)
	for i := 0; i < 8; i++ {
		line := fmt.Sprintf("ts=2026-12-23T08:00:00Z level=info seq=%d "+
			"msg=\"request done\" path=/api/v1/items status=500", i)
		if i%2 == 0 {
			line += fmt.Sprintf(" benchpattern%02d=abcdef%02d", i, i)
		}
		lines = append(lines, line+"\n")
	}
	in := benchText(lines)
	b.SetBytes(int64(len(in)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = e.Apply(in)
	}
}

// BenchmarkApplyOverlappingMatches measures an input where exact rules
// overlap each other and overlap the regions that the built-in rules mark.
func BenchmarkApplyOverlappingMatches(b *testing.B) {
	e, err := New([]Rule{
		{Exact: "BENCHOVERLAPALPHA"},
		{Exact: "OVERLAPALPHAOMEGA"},
		{Regex: `(?i)bench_overlap_[a-z]+`},
	})
	if err != nil {
		b.Fatal(err)
	}
	in := benchText([]string{
		"ts=2026-12-23T08:00:00Z level=info " +
			"token=BENCHOVERLAPALPHAOMEGA bench_overlap_marker " +
			"password=BENCHOVERLAPALPHA status=500\n",
	})
	b.SetBytes(int64(len(in)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = e.Apply(in)
	}
}

// BenchmarkApplyShortField measures one summary-sized field with a secret,
// the size that the adapters redact per value.
func BenchmarkApplyShortField(b *testing.B) {
	e, err := New(nil)
	if err != nil {
		b.Fatal(err)
	}
	in := "request done method=GET path=/api/v1/items status=500 duration_ms=12 " +
		"token=benchshortmarker user=alice"
	b.SetBytes(int64(len(in)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = e.Apply(in)
	}
}

// BenchmarkApplyShortClean measures one summary-sized field without a secret.
// Most fields that the adapters redact are clean.
func BenchmarkApplyShortClean(b *testing.B) {
	e, err := New(nil)
	if err != nil {
		b.Fatal(err)
	}
	in := "request done method=GET path=/api/v1/items status=500 duration_ms=12 user=alice"
	b.SetBytes(int64(len(in)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = e.Apply(in)
	}
}

// BenchmarkApplyLokiLine measures one log line at the default line limit,
// with a few secrets.
func BenchmarkApplyLokiLine(b *testing.B) {
	e, err := New(nil)
	if err != nil {
		b.Fatal(err)
	}
	unit := "ts=2026-12-23T08:00:00Z level=info msg=\"request done\" method=GET " +
		"path=/api/v1/items status=500 duration_ms=12 user=alice"
	in := benchText([]string{unit + " token=benchlinemarker\n"})
	in = in[:2048]
	b.SetBytes(int64(len(in)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = e.Apply(in)
	}
}
