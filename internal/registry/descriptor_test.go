package registry

import (
	"context"
	"strings"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// catalogForTest gives the six built-in kinds with rank and summary data.
// The tests do not need a binding codec, an adapter, or a collector.
func catalogForTest() *Catalog {
	return NewCatalog(
		Kind{Name: evidence.SourceGatus, Binding: config.BindingCodec{Rank: 10}, Tools: []Tool{ToolServiceStatus},
			SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityCritical}},
		Kind{Name: evidence.SourceDocker, Binding: config.BindingCodec{Rank: 20}, Tools: []Tool{ToolServiceStatus},
			SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityWarning}},
		Kind{Name: evidence.SourceLoki, Binding: config.BindingCodec{Rank: 30}, Tools: []Tool{ToolSearchLogs},
			SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityCritical}},
		Kind{Name: evidence.SourceHealthchecks, Binding: config.BindingCodec{Rank: 40}, Tools: []Tool{ToolFailedCrons},
			SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityWarning}},
		Kind{Name: evidence.SourceBeszel, Binding: config.BindingCodec{Rank: 50}, Tools: []Tool{ToolServiceStatus},
			SummarySeverities: []evidence.Severity{evidence.SeverityError, evidence.SeverityWarning}},
		Kind{Name: evidence.SourceNtfy, Binding: config.BindingCodec{Rank: 60}, Tools: []Tool{ToolIncidentContext},
			SummarySeverities: []evidence.Severity{
				evidence.SeverityError, evidence.SeverityCritical, evidence.SeverityWarning}},
	)
}

// TestCoverageCarriesSyntheticKind proves that a new kind reaches the coverage
// output without an edit in this package. The key order follows the rank.
func TestCoverageCarriesSyntheticKind(t *testing.T) {
	cat := NewCatalog(
		Kind{Name: evidence.SourceGatus, Binding: config.BindingCodec{Rank: 10}},
		Kind{Name: "synth", Binding: config.BindingCodec{Rank: 70}},
	)
	coverage := NewCoverage(cat, []evidence.SourceKind{"synth"})
	raw, err := coverage.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	want := `{"gatus":false,"synth":true}`
	if got != want {
		t.Fatalf("coverage %s, want %s", got, want)
	}
	if !coverage.Has("synth") || coverage.Has(evidence.SourceGatus) {
		t.Fatalf("coverage flags %+v", coverage)
	}
}

// TestSeverityCountsUseDescriptorData proves that a new kind reaches the
// factual summary counts through its descriptor, with no switch edit.
func TestSeverityCountsUseDescriptorData(t *testing.T) {
	cat := NewCatalog(
		Kind{Name: evidence.SourceGatus, Binding: config.BindingCodec{Rank: 10},
			SummarySeverities: []evidence.Severity{evidence.SeverityError}},
		Kind{Name: "synth", Binding: config.BindingCodec{Rank: 70},
			SummarySeverities: []evidence.Severity{evidence.SeverityWarning}},
	)
	items := []evidence.Item{
		{Source: evidence.SourceGatus, Severity: evidence.SeverityError},
		{Source: evidence.SourceGatus, Severity: evidence.SeverityWarning},
		{Source: "synth", Severity: evidence.SeverityWarning},
		{Source: "synth", Severity: evidence.SeverityInfo},
	}
	counts := cat.SeverityCounts(items)
	if len(counts) != 2 {
		t.Fatalf("%+v", counts)
	}
	if counts[0].Name != evidence.SourceGatus || counts[0].Count != 1 {
		t.Fatalf("%+v", counts[0])
	}
	if counts[1].Name != "synth" || counts[1].Count != 1 {
		t.Fatalf("%+v", counts[1])
	}
}

// TestCatalogValidateRejectsIncompleteDescriptor proves that an incomplete
// descriptor fails with a clear message that names the kind and the field.
func TestCatalogValidateRejectsIncompleteDescriptor(t *testing.T) {
	cat := NewCatalog(Kind{Name: "synth", Binding: config.BindingCodec{Rank: 70}, Tools: []Tool{ToolServiceStatus},
		SummarySeverities: []evidence.Severity{evidence.SeverityError}})
	err := cat.Validate()
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{`"synth"`, "adapter factory", "collector", "binding codec", "capability"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not mention %q", err, want)
		}
	}
}

// TestCatalogValidateRejectsBadName proves that a kind name must be a plain
// lower-case word.
func TestCatalogValidateRejectsBadName(t *testing.T) {
	cat := NewCatalog(Kind{Name: "Synth Bad", Binding: config.BindingCodec{Rank: 70}, Tools: []Tool{ToolServiceStatus},
		SummarySeverities: []evidence.Severity{evidence.SeverityError}})
	if err := cat.Validate(); err == nil || !strings.Contains(err.Error(), "must match") {
		t.Fatalf("error %v", err)
	}
}

// TestCatalogValidateRejectsDuplicateKind proves that a second descriptor of
// one kind cannot disappear without an error.
func TestCatalogValidateRejectsDuplicateKind(t *testing.T) {
	err := NewCatalog(Kind{Name: "synth"}, Kind{Name: "synth"}).Validate()
	if err == nil || !strings.Contains(err.Error(), `kind "synth" is registered twice`) {
		t.Fatalf("error %v", err)
	}
}

// completeKind gives a descriptor with every required field. Only the feature
// word stays open, so that its test sees no other problem.
func completeKind(name, feature string) Kind {
	return Kind{
		Name: evidence.SourceKind(name),
		AttributeSchemas: map[evidence.Kind]evidence.AttributeSchema{
			evidence.KindMetricSample: {Version: evidence.AttributeSchemaVersion, Rules: map[string]evidence.AttrRule{}},
		},
		Tools:             []Tool{ToolServiceStatus},
		SummarySeverities: []evidence.Severity{evidence.SeverityError},
		Capabilities:      []string{"state"},
		Feature:           feature,
		Binding: config.BindingCodec{
			Kind:           name,
			Rank:           70,
			NewFileBinding: func() any { return new(struct{}) },
			Validate: func(any, string, map[string]config.Source) (config.Binding, config.ValidationErrors) {
				return nil, nil
			},
		},
		NewAdapter: func(AdapterEnv) (any, error) { return nil, nil },
		Collector: Collector{Snapshot: func(context.Context, Host, string, config.Binding, Window) (evidence.SourceOutcome, []evidence.Item) {
			return evidence.SourceOutcome{}, nil
		}},
	}
}

// TestCatalogValidateRequiresFeatureWord proves that a kind without a feature
// word fails the descriptor check. Another tool would not report the kind, and
// a client that reads evidence_capabilities.features would conclude that the
// kind is absent.
func TestCatalogValidateRequiresFeatureWord(t *testing.T) {
	err := NewCatalog(completeKind("synth", "")).Validate()
	if err == nil || !strings.Contains(err.Error(), `kind "synth" has no feature word`) {
		t.Fatalf("error %v", err)
	}
	if err := NewCatalog(completeKind("synth", "synth")).Validate(); err != nil {
		t.Fatalf("a kind with a feature word fails: %v", err)
	}
}

// TestCatalogValidateRequiresAttributeSchema proves that a kind without an
// attribute schema fails the descriptor check. Without the contract, the
// allowlist cannot know which attributes the adapter may emit.
func TestCatalogValidateRequiresAttributeSchema(t *testing.T) {
	kind := completeKind("synth", "synth")
	kind.AttributeSchemas = nil
	err := NewCatalog(kind).Validate()
	if err == nil || !strings.Contains(err.Error(), `kind "synth" has no attribute schema`) {
		t.Fatalf("error %v", err)
	}
	kind = completeKind("synth", "synth")
	kind.AttributeSchemas[evidence.KindMetricSample] = evidence.AttributeSchema{Version: 99}
	err = NewCatalog(kind).Validate()
	if err == nil || !strings.Contains(err.Error(), "has version 99") {
		t.Fatalf("error %v", err)
	}
}
