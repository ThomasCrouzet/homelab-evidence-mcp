package mcpserver

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/proxmoxbackup"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// A clamped task window must reach the coverage state: the outcome keeps its
// truncated reason, and the coverage reports unknown with the same cause. The
// cut can drop a task anywhere in the window, so the returned tasks prove
// their own instants, not an interval.
func TestClampedTaskWindowCoverage(t *testing.T) {
	windowStart := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	windowEnd := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	taskStart := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	taskEnd := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	read := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	outcome := evidence.SourceOutcome{
		SourceName: "pbs", Kind: proxmoxbackup.Kind, Status: "ok", Complete: true, ItemCount: 2,
	}
	applyProxmoxBackupTaskResult(&outcome, proxmoxbackup.Result{
		WindowClamped:    true,
		RetentionLimited: true,
	})
	if !outcome.Truncated || outcome.Reason != "truncated" || outcome.Complete {
		t.Fatalf("outcome %+v, want truncated with reason truncated", outcome)
	}
	items := []evidence.Item{
		{Source: proxmoxbackup.Kind, ObservedAt: taskStart, RetrievedAt: read, Attributes: map[string]any{"source_time_known": true}},
		{Source: proxmoxbackup.Kind, ObservedAt: taskEnd, RetrievedAt: read, Attributes: map[string]any{"source_time_known": true}},
	}
	outcomes := []evidence.SourceOutcome{outcome}
	evidence.AnnotateOutcomeCoverage(outcomes, items, windowStart, windowEnd)
	got := outcomes[0]
	if !got.CoverageUnknown {
		t.Fatalf("outcome %+v, want unknown coverage", got)
	}
	if got.CoverageReason != evidence.CoverageReasonTruncated {
		t.Fatalf("coverage_reason=%q, want %q", got.CoverageReason, evidence.CoverageReasonTruncated)
	}
	if got.CoveredStart != nil || got.CoveredEnd != nil {
		t.Fatalf("outcome %+v, want no covered interval", got)
	}
}

// The text block and the structured content of one result must carry the same
// coverage facts, because a client can read either representation.
func TestCoverageFactsMatchTextAndStructured(t *testing.T) {
	windowStart := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	windowEnd := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	t1 := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	read := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

	sources := []evidence.SourceOutcome{
		{Kind: evidence.SourceNtfy, SourceName: "ntfy", Status: "ok", Complete: false,
			RetentionLimited: true, Reason: "retention_limited", ItemCount: 1},
		{Kind: evidence.SourceLoki, SourceName: "loki", Status: "ok", Complete: true, Reason: "empty_result"},
	}
	items := []evidence.Item{
		{Source: evidence.SourceNtfy, ObservedAt: t1, RetrievedAt: read},
	}
	evidence.AnnotateOutcomeCoverage(sources, items, windowStart, windowEnd)

	out := ServiceStatusOut{
		ServiceID:        "svc",
		Items:            []evidence.Item{},
		Sources:          sources,
		OrderConfidence:  evidence.OrderConfidenceExact,
		Complete:         false,
		SourceComplete:   false,
		DeliveryComplete: true,
		RetrievedAt:      read.Format(time.RFC3339Nano),
		Note:             "test",
	}
	result := textResult(out)
	if result == nil || result.IsError || len(result.Content) != 1 {
		t.Fatalf("unexpected text result: %+v", result)
	}
	text, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content type %T, want *mcp.TextContent", result.Content[0])
	}
	var decoded struct {
		Sources []map[string]any `json:"sources"`
	}
	if err := json.Unmarshal([]byte(text.Text), &decoded); err != nil {
		t.Fatalf("text block does not decode: %v", err)
	}
	if len(decoded.Sources) != len(out.Sources) {
		t.Fatalf("text sources=%d, structured sources=%d", len(decoded.Sources), len(out.Sources))
	}
	for index, source := range out.Sources {
		row := decoded.Sources[index]
		assertCoverageField(t, row, "covered_start", source.CoveredStart)
		assertCoverageField(t, row, "covered_end", source.CoveredEnd)
		unknown, _ := row["coverage_unknown"].(bool)
		if unknown != source.CoverageUnknown {
			t.Fatalf("source %d text coverage_unknown=%v, structured %v", index, unknown, source.CoverageUnknown)
		}
		reason, _ := row["coverage_reason"].(string)
		if reason != source.CoverageReason {
			t.Fatalf("source %d text coverage_reason=%q, structured %q", index, reason, source.CoverageReason)
		}
	}
	// The retention-limited source proves no interval, and the empty complete
	// source proves no interval either. Both states reach the text block.
	if !out.Sources[0].CoverageUnknown || out.Sources[0].CoverageReason != evidence.CoverageReasonRetentionLimited {
		t.Fatalf("source 0 structured coverage %+v, want unknown retention_limited", out.Sources[0])
	}
	if out.Sources[0].CoveredStart != nil || out.Sources[0].CoveredEnd != nil {
		t.Fatalf("source 0 structured coverage %+v, want no covered interval", out.Sources[0])
	}
	if !out.Sources[1].CoverageUnknown || out.Sources[1].CoverageReason != evidence.CoverageReasonEmptyResult {
		t.Fatalf("source 1 structured coverage %+v, want unknown empty_result", out.Sources[1])
	}
}

func assertCoverageField(t *testing.T, row map[string]any, name string, want *time.Time) {
	t.Helper()
	raw, present := row[name]
	if want == nil {
		if present {
			t.Fatalf("text %s=%v, want the field absent", name, raw)
		}
		return
	}
	text, ok := raw.(string)
	if !ok {
		t.Fatalf("text %s=%v, want an RFC3339 string", name, raw)
	}
	got, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		t.Fatalf("text %s=%q does not parse: %v", name, text, err)
	}
	if !got.Equal(*want) {
		t.Fatalf("text %s=%v, structured %v", name, got, *want)
	}
}

// coverageReasonEnumOfSchema gives every value of a property named
// coverage_reason in one output schema.
func coverageReasonEnumOfSchema(schema *jsonschema.Schema, seen map[*jsonschema.Schema]bool, values map[string]bool) {
	if schema == nil || seen[schema] {
		return
	}
	seen[schema] = true
	for name, property := range schema.Properties {
		if name == "coverage_reason" {
			for _, value := range property.Enum {
				if text, ok := value.(string); ok && text != "" {
					values[text] = true
				}
			}
		}
		coverageReasonEnumOfSchema(property, seen, values)
	}
	coverageReasonEnumOfSchema(schema.Items, seen, values)
	for _, definition := range schema.Defs {
		coverageReasonEnumOfSchema(definition, seen, values)
	}
	for _, definition := range schema.Definitions {
		coverageReasonEnumOfSchema(definition, seen, values)
	}
}

// TestCoverageReasonVocabMatchesSchema proves that the coverage_reason enum of
// the response schemas holds every code that the server can write. A missing
// value makes the client reject the whole response.
func TestCoverageReasonVocabMatchesSchema(t *testing.T) {
	want := map[string]bool{
		evidence.CoverageReasonSourceFailed:       true,
		evidence.CoverageReasonUnsupportedHistory: true,
		evidence.CoverageReasonRetentionLimited:   true,
		evidence.CoverageReasonUnknownHistory:     true,
		evidence.CoverageReasonTruncated:          true,
		evidence.CoverageReasonMissingTimestamps:  true,
		evidence.CoverageReasonEmptyResult:        true,
		evidence.CoverageReasonSourcePartial:      true,
		evidence.CoverageReasonDistinctInstants:   true,
	}
	got := make(map[string]bool)
	for _, schema := range []*jsonschema.Schema{
		mustOutputSchema[ServiceStatusOut](),
		mustOutputSchema[IncidentContextOut](),
		mustOutputSchema[SearchLogsOut](),
		mustOutputSchema[FailedCronsOut](),
		scopedIncidentSchema(),
	} {
		coverageReasonEnumOfSchema(schema, make(map[*jsonschema.Schema]bool), got)
	}
	for code := range want {
		if !got[code] {
			t.Fatalf("the coverage_reason enum does not hold %q", code)
		}
	}
	for code := range got {
		if !want[code] {
			t.Fatalf("the coverage_reason enum holds %q, which the server never writes", code)
		}
	}
}

// TestCoverageFactsMatchTextAndStructuredOnRealTool calls a real tool and
// compares the coverage fields of its text block with its structured content.
// The earlier test builds the output by hand, so it compares a value with
// itself. This test proves that the tool wiring carries the same facts in
// both blocks.
func TestCoverageFactsMatchTextAndStructuredOnRealTool(t *testing.T) {
	app := healthchecksCoverageApp(t)
	result, out, err := app.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "crons"})
	if err != nil {
		t.Fatal(err)
	}
	status := out.(ServiceStatusOut)
	if len(status.Sources) == 0 {
		t.Fatal("the tool returned no source outcome")
	}

	if result == nil || result.IsError || len(result.Content) != 1 {
		t.Fatalf("unexpected text result: %+v", result)
	}
	textContent, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("content type %T, want *mcp.TextContent", result.Content[0])
	}
	var decoded struct {
		Sources []map[string]any `json:"sources"`
	}
	if err := json.Unmarshal([]byte(textContent.Text), &decoded); err != nil {
		t.Fatalf("text block does not decode: %v", err)
	}
	if len(decoded.Sources) != len(status.Sources) {
		t.Fatalf("text sources=%d, structured sources=%d", len(decoded.Sources), len(status.Sources))
	}
	for index, source := range status.Sources {
		row := decoded.Sources[index]
		assertCoverageField(t, row, "covered_start", source.CoveredStart)
		assertCoverageField(t, row, "covered_end", source.CoveredEnd)
		unknown, _ := row["coverage_unknown"].(bool)
		if unknown != source.CoverageUnknown {
			t.Fatalf("source %d text coverage_unknown=%v, structured %v", index, unknown, source.CoverageUnknown)
		}
		reason, _ := row["coverage_reason"].(string)
		if reason != source.CoverageReason {
			t.Fatalf("source %d text coverage_reason=%q, structured %q", index, reason, source.CoverageReason)
		}
	}
}
