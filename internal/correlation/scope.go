package correlation

import (
	"fmt"
	"strings"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// RebuildScopeDerived writes the warnings and the factual summary of a host or
// dependency-group response. The scope and the member losses come first,
// because boundWarnings can cut the source detail.
func RebuildScopeDerived(bundle *evidence.Bundle, maxItems int) {
	scope := bundle.Scope
	var warnings []string
	warn := func(format string, args ...any) { warnings = append(warnings, fmt.Sprintf(format, args...)) }
	if len(scope.ConfiguredMembers) == 0 {
		warn("scope %s: the configuration has no member service", ScopeLabel(scope))
	}
	if len(scope.OmittedMembers) > 0 {
		warn("scope %s: the member limit of %d omitted %d member service(s): %s",
			ScopeLabel(scope), scope.MemberLimit, len(scope.OmittedMembers), strings.Join(scope.OmittedMembers, ", "))
	}
	for _, member := range scope.Members {
		switch {
		case member.Outcome == evidence.ScopeOutcomeUnresolved:
			warn("member %s: the registry has no service with this id", member.ServiceID)
		case member.Outcome == evidence.ScopeOutcomeNoBoundSources:
			warn("member %s: no bound source", member.ServiceID)
		case member.ItemCount == 0 && member.OmittedItems > 0:
			warn("member %s: the response limits omitted all %d retrieved item(s)", member.ServiceID, member.OmittedItems)
		}
	}
	if scope.OmittedSourceOutcomes > 0 {
		warn("byte budget omitted %d full source outcome(s); the member rows keep the references", scope.OmittedSourceOutcomes)
	}
	for _, source := range bundle.Sources {
		warnings = append(warnings, sourceWarnings(fmt.Sprintf("member %s: ", source.ServiceID), source)...)
	}
	warnings = append(warnings, deliveryWarnings(bundle, maxItems)...)
	bundle.Warnings = boundWarnings(unique(warnings))
	bundle.FactualSummary = scopeSummary(scope, bundle)
}

// ScopeLabel gives the human label of a scope, for example "host lenovo".
func ScopeLabel(scope *evidence.ScopeSummary) string {
	if scope.Kind == "dependency_group" {
		return "dependency group " + scope.ID
	}
	return "host " + scope.ID
}

// scopeSummary states the configured membership, the member outcomes, and the
// limits that applied. It never states a cause.
func scopeSummary(scope *evidence.ScopeSummary, bundle *evidence.Bundle) string {
	var builder strings.Builder
	if len(scope.ConfiguredMembers) == 0 {
		fmt.Fprintf(&builder,
			"Scope %s: the configuration has no member service. There is nothing to read. This response is not complete.",
			ScopeLabel(scope))
		return builder.String()
	}
	outcomes := map[string]int{}
	withoutEvidence := 0
	for _, member := range scope.Members {
		outcomes[member.Outcome]++
		if member.ItemCount == 0 {
			withoutEvidence++
		}
	}
	fmt.Fprintf(&builder, "Scope %s: the configuration lists %d member service(s).",
		ScopeLabel(scope), len(scope.ConfiguredMembers))
	fmt.Fprintf(&builder, " The response holds %d evidence item(s) between %s and %s UTC.",
		len(bundle.Items), bundle.RequestedStart.UTC().Format(time.RFC3339), bundle.RequestedEnd.UTC().Format(time.RFC3339))
	builder.WriteString(" Member outcomes:")
	separator := " "
	for _, outcome := range []string{
		evidence.ScopeOutcomeOK, evidence.ScopeOutcomeNoEvidence, evidence.ScopeOutcomePartial, evidence.ScopeOutcomeFailed,
		evidence.ScopeOutcomeNoBoundSources, evidence.ScopeOutcomeUnresolved, evidence.ScopeOutcomeOmitted,
	} {
		if outcomes[outcome] > 0 {
			fmt.Fprintf(&builder, "%s%s=%d", separator, outcome, outcomes[outcome])
			separator = ", "
		}
	}
	builder.WriteString(". An outcome describes the read, not the health of a service.")
	if withoutEvidence > 0 {
		fmt.Fprintf(&builder, " %d member service(s) returned no evidence. This does not prove that no event occurred.", withoutEvidence)
	}
	return builder.String()
}
