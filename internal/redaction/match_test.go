package redaction

import (
	"reflect"
	"testing"
)

// TestMatchedRulesReportsIndicesWithoutValues proves that a caller can print a
// rule index for a match without receiving the matched text. Diagnostics that
// carry an index only cannot reveal a secret.
func TestMatchedRulesReportsIndicesWithoutValues(t *testing.T) {
	e, err := New([]Rule{
		{Regex: `(?i)example-session-[a-z0-9]{6}`},
		{Exact: "EXAMPLE-EXACT-VALUE"},
	})
	if err != nil {
		t.Fatal(err)
	}
	configured, builtin := e.RuleCounts()
	if configured != 2 || builtin != 9 {
		t.Fatalf("configured=%d builtin=%d", configured, builtin)
	}
	in := "status=ok password=hunter2 session EXAMPLE-SESSION-ABC123 tag EXAMPLE-EXACT-VALUE"
	got := e.MatchedRules(in)
	want := []int{0, 1, 4}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("indices=%v want=%v", got, want)
	}
	if len(e.MatchedRules("status=ok host example.internal")) != 0 {
		t.Fatalf("a benign line reported a rule: %v", e.MatchedRules("status=ok host example.internal"))
	}
}

// TestMatchedRulesCountsEachRuleOnce proves that a rule with several matches
// reports one index.
func TestMatchedRulesCountsEachRuleOnce(t *testing.T) {
	e, err := New([]Rule{{Exact: "EXAMPLE-TOKEN"}})
	if err != nil {
		t.Fatal(err)
	}
	got := e.MatchedRules("EXAMPLE-TOKEN and EXAMPLE-TOKEN")
	if !reflect.DeepEqual(got, []int{0}) {
		t.Fatalf("indices=%v", got)
	}
}
