package redaction

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// TestApply_OverlappingExactRulesMergeIntoOneRegion proves that two exact
// rules that match overlapping text produce one merged region, and that the
// mask marks exactly the union of the matches.
func TestApply_OverlappingExactRulesMergeIntoOneRegion(t *testing.T) {
	e, err := New([]Rule{
		{Exact: "MARKOVERLAPONE"},
		{Exact: "OVERLAPONETWO"},
	})
	if err != nil {
		t.Fatal(err)
	}
	in := "x MARKOVERLAPONETWO y"
	out, regions := e.Apply(in)
	if regions != 1 || out != "x "+replacement+" y" {
		t.Fatalf("out=%q regions=%d", out, regions)
	}
	mask := e.Mask(in)
	for i := 0; i < len(in); i++ {
		want := i >= 2 && i < 19
		if mask[i] != want {
			t.Fatalf("mask[%d]=%v, want %v", i, mask[i], want)
		}
	}
	matched := e.MatchedRules(in)
	if len(matched) != 2 || matched[0] != 0 || matched[1] != 1 {
		t.Fatalf("matched=%v, want [0 1]", matched)
	}
}

// TestApply_ExactRuleOverlapsBuiltinRegion proves that an exact rule inside a
// region that a built-in rule marks does not split the region.
func TestApply_ExactRuleOverlapsBuiltinRegion(t *testing.T) {
	e, err := New([]Rule{{Exact: "MARKOVERLAPONE"}})
	if err != nil {
		t.Fatal(err)
	}
	in := "token=MARKOVERLAPONE tail=kept"
	out, regions := e.Apply(in)
	if regions != 1 || out != replacement+" tail=kept" {
		t.Fatalf("out=%q regions=%d", out, regions)
	}
	if !strings.Contains(out, "tail=kept") {
		t.Fatalf("the text after the pair is lost: %q", out)
	}
}

// TestApply_AdjacentRegions proves that matches that touch merge into one
// region and that matches with a kept byte between them stay two regions.
func TestApply_AdjacentRegions(t *testing.T) {
	e, err := New([]Rule{
		{Exact: "ADJMARKONE"},
		{Exact: "ADJMARKTWO"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// The two matches touch, so the mask is contiguous and the regions merge.
	out, regions := e.Apply("ADJMARKONEADJMARKTWO")
	if regions != 1 || out != replacement {
		t.Fatalf("touching: out=%q regions=%d", out, regions)
	}
	// One kept byte between the matches keeps two regions.
	out, regions = e.Apply("ADJMARKONE ADJMARKTWO")
	if regions != 2 || out != replacement+" "+replacement {
		t.Fatalf("separated: out=%q regions=%d", out, regions)
	}
}

// TestApply_TruncatedUTF8 proves that invalid UTF-8 bytes and a redaction
// region that cuts a multi-byte character leave valid UTF-8 output.
func TestApply_TruncatedUTF8(t *testing.T) {
	e, err := New(nil)
	if err != nil {
		t.Fatal(err)
	}
	// A region that ends inside a multi-byte character.
	in := "token=MARK\xc3"
	out, regions := e.Apply(in)
	if regions != 1 || out != replacement {
		t.Fatalf("cut rune: out=%q regions=%d", out, regions)
	}
	if !utf8.ValidString(out) {
		t.Fatalf("cut rune: invalid UTF-8 output %q", out)
	}
	// Invalid bytes inside a secret stay inside the redacted region.
	in = "password=MAR\xffKER tail=kept"
	out, regions = e.Apply(in)
	if regions != 1 || out != replacement+" tail=kept" {
		t.Fatalf("invalid byte in secret: out=%q regions=%d", out, regions)
	}
	// Invalid bytes outside any region are replaced, and the text stays valid.
	in = "ok \xff\xfe tail"
	out, regions = e.Apply(in)
	if regions != 0 {
		t.Fatalf("invalid bytes outside: regions=%d", regions)
	}
	if !utf8.ValidString(out) {
		t.Fatalf("invalid bytes outside: invalid UTF-8 output %q", out)
	}
	if strings.Contains(out, "\xff") {
		t.Fatalf("invalid byte survives: %q", out)
	}
}

// TestApply_CutStructuredValueWithExactRule proves that a cut JSON value that
// an exact rule also matches stays one merged region.
func TestApply_CutStructuredValueWithExactRule(t *testing.T) {
	e, err := New([]Rule{{Exact: "CUTMARKER"}})
	if err != nil {
		t.Fatal(err)
	}
	// The value is cut before its closing quote.
	in := `{"password": "CUTMARKER`
	out, regions := e.Apply(in)
	if regions != 1 || out != "{"+replacement {
		t.Fatalf("cut value: out=%q regions=%d", out, regions)
	}
	// The array is cut before its closing bracket.
	in = `{"token": ["CUTMARKER", "sec`
	out, regions = e.Apply(in)
	if regions != 1 || out != "{"+replacement {
		t.Fatalf("cut array: out=%q regions=%d", out, regions)
	}
	if strings.Contains(out, "CUTMARKER") || strings.Contains(out, "sec") {
		t.Fatalf("cut array: marker survives in %q", out)
	}
}
