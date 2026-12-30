// Package correlation makes timelines with stable evidence order. It does not identify causal relations.
package correlation

import (
	"fmt"
	"strings"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// BuildTimeline puts evidence in order and gives source-derived coverage.
func BuildTimeline(catalog *registry.Catalog, serviceID string, start, end time.Time, items []evidence.Item, sources []evidence.SourceOutcome, maxItems int) evidence.Bundle {
	now := time.Now().UTC()
	cp := append([]evidence.Item(nil), items...)
	var timelineTruncated bool
	cp, timelineTruncated = evidence.KeepNewest(cp, maxItems)

	bundle := evidence.Bundle{
		ServiceID:          serviceID,
		RequestedStart:     start.UTC(),
		RequestedEnd:       end.UTC(),
		EffectiveStart:     start.UTC(),
		EffectiveEnd:       end.UTC(),
		Items:              cp,
		Sources:            sources,
		SelectionTruncated: timelineTruncated,
		OmittedItems:       len(items) - len(cp),
		Truncated:          timelineTruncated || sourcesTruncated(sources),
		RetrievedAt:        now,
	}
	RebuildDerived(catalog, &bundle, maxItems)
	return bundle
}

// RebuildDerived recomputes item counts and item warnings from the retained
// items. Source coverage warnings stay present when related items are omitted.
func RebuildDerived(catalog *registry.Catalog, bundle *evidence.Bundle, maxItems int) {
	var warnings []string
	for _, s := range bundle.Sources {
		warnings = append(warnings, sourceWarnings("", s)...)
	}
	warnings = append(warnings, deliveryWarnings(bundle, maxItems)...)
	bundle.Warnings = boundWarnings(unique(warnings))
	bundle.FactualSummary = factualSummary(catalog, bundle.ServiceID, bundle.RequestedStart, bundle.RequestedEnd, bundle.Items, bundle.Sources)
}

// sourceWarnings states the limits and the failure of one source outcome. The
// prefix names the member of a multi-service response.
func sourceWarnings(prefix string, s evidence.SourceOutcome) []string {
	var warnings []string
	warn := func(format string, args ...any) {
		warnings = append(warnings, fmt.Sprintf("%ssource %s (%s): ", prefix, s.SourceName, s.Kind)+fmt.Sprintf(format, args...))
	}
	if s.Truncated {
		warn("truncated upstream=%v local=%v", s.UpstreamTruncated, s.LocalTruncated)
	}
	if s.Discarded > 0 {
		warn("%d unusable source record(s)", s.Discarded)
	}
	if s.UnknownTimeRecords > 0 {
		warn("%d record(s) without a usable source time", s.UnknownTimeRecords)
	}
	switch s.Status {
	case "error", "timeout", "canceled":
		warn("%s (%s)", s.Status, s.Reason)
	}
	if s.Status == "ok" && !s.Complete && s.Reason != "" && s.Reason != "truncated" &&
		s.Reason != "partial_invalid_records" {
		warn("incomplete (%s)", s.Reason)
	}
	return warnings
}

// deliveryWarnings states the loss of a response limit and the stale evidence
// that remains in the final result.
func deliveryWarnings(bundle *evidence.Bundle, maxItems int) []string {
	var warnings []string
	if bundle.SelectionTruncated {
		if maxItems > 0 {
			warnings = append(warnings, fmt.Sprintf("timeline truncated to %d items", maxItems))
		} else {
			warnings = append(warnings, "timeline truncated")
		}
	}
	if bundle.SelectionTruncated && bundle.OmittedItems > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"selection omitted %d retrieved item(s)", bundle.OmittedItems))
	}
	if bundle.ByteBudgetTruncated {
		// The warning must not quote byte_size. That field is measured from the
		// payload that contains this warning, so a quoted value would be stale
		// and would contradict the final fixed-point accounting.
		if bundle.OmittedItems > 0 {
			warnings = append(warnings, fmt.Sprintf(
				"byte budget omitted retrieved evidence; budget=%d", bundle.ByteBudget))
		} else {
			// The trim dropped full source outcomes and no item. A scope
			// response counts them in scope.omitted_source_outcomes.
			warnings = append(warnings, fmt.Sprintf(
				"byte budget omitted source outcomes; budget=%d", bundle.ByteBudget))
		}
	}

	// Flag critical or error evidence that remains in the final result.
	for _, it := range bundle.Items {
		if it.Freshness == evidence.FreshnessStale && (it.Severity == evidence.SeverityError || it.Severity == evidence.SeverityCritical) {
			warnings = append(warnings, fmt.Sprintf("stale %s evidence from %s (observed %s)", it.Severity, it.Source, it.ObservedAt.Format(time.RFC3339)))
		}
	}
	return warnings
}

// boundWarnings keeps source failures visible while it bounds the detail.
func boundWarnings(warnings []string) []string {
	const maxWarnings = 40
	const maxBytes = 8 << 10
	if len(warnings) == 0 {
		return nil
	}
	out := make([]string, 0, maxWarnings)
	total := 0
	for index, warning := range warnings {
		if index >= maxWarnings || total+len(warning) > maxBytes {
			out = append(out, fmt.Sprintf("%d warning(s) omitted by output bound", len(warnings)-index))
			return out
		}
		out = append(out, warning)
		total += len(warning)
	}
	return out
}

func factualSummary(catalog *registry.Catalog, serviceID string, start, end time.Time, items []evidence.Item, sources []evidence.SourceOutcome) string {
	ok, failed, incomplete := 0, 0, 0
	for _, source := range sources {
		switch source.Status {
		case "ok":
			ok++
			// A source with unknown coverage cannot prove an interval, so it
			// counts as incomplete even when the read itself completed.
			if !source.Complete || source.CoverageUnknown {
				incomplete++
			}
		case "error", "timeout", "canceled":
			failed++
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Service %s: %d returned evidence item(s) between %s and %s UTC.",
		serviceID, len(items), start.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, " Sources with status ok=%d. Sources with status error, timeout, or canceled=%d.",
		ok, failed)
	fmt.Fprintf(&b, " Sources with incomplete coverage=%d.", incomplete)
	b.WriteString(" Item counts describe returned evidence, not total upstream records.")

	counts := catalog.SeverityCounts(items)
	total := 0
	for _, count := range counts {
		total += count.Count
	}
	if total == 0 {
		b.WriteString(" The returned items have no error-severity items.")
		b.WriteString(" If there is no evidence, this does not prove that no event occurred.")
		b.WriteString(" The timeline uses observed_at order. Correlation does not identify a root cause.")
		return b.String()
	}
	b.WriteString(" These are the counts by source with warning/error severity:")
	for _, count := range counts {
		fmt.Fprintf(&b, " %s=%d", count.Name, count.Count)
	}
	b.WriteString(".")
	b.WriteString(" The timeline uses observed_at order. Correlation does not identify a root cause.")
	return b.String()
}

func sourcesTruncated(sources []evidence.SourceOutcome) bool {
	for _, source := range sources {
		if source.Truncated {
			return true
		}
	}
	return false
}

func unique(in []string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, s := range in {
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}
