package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// The scope checks hold every kind that serves incident_context to the scope
// contract. The suite takes the list of kinds from the registry, so a new kind
// gets the checks without more code. One host scope and one dependency-group
// scope run the same three members: the first two members share one binding,
// and the third member has a second binding of the same kind.

// conformanceScopeRead is one incident_context call of the probe.
type conformanceScopeRead struct {
	bundle   evidence.Bundle
	requests []*http.Request
	started  time.Time
	ended    time.Time
}

// readScope runs one scoped incident_context call on the probe.
func (p *conformanceProbe) readScope(id string) conformanceScopeRead {
	in := scopedIncidentIn{}
	if id == conformanceHostID {
		in.HostID = id
	} else {
		in.GroupID = id
	}
	return p.callIncident(in)
}

// readService runs one unscoped incident_context call on the probe. It gives
// the evidence that one member of the scope must show.
func (p *conformanceProbe) readService() conformanceScopeRead {
	return p.callIncident(scopedIncidentIn{ServiceID: conformanceServiceID})
}

// callIncident runs one incident_context call and decodes its bundle.
func (p *conformanceProbe) callIncident(in scopedIncidentIn) conformanceScopeRead {
	r := p.run
	p.reset()

	window := p.window()
	in.Start, in.End, in.MaxItems = window.Start.UTC().Format(time.RFC3339), window.End.UTC().Format(time.RFC3339), p.limit
	out := conformanceScopeRead{started: time.Now().UTC()}
	_, value, err := p.app.toolScopedIncidentContext(context.Background(), nil, in)
	out.ended = time.Now().UTC()
	p.mu.Lock()
	out.requests = slices.Clone(p.requests)
	p.mu.Unlock()
	if err != nil {
		r.fail("the incident_context call fails: %v", err)
		return out
	}
	bundle, ok := value.(IncidentContextOut)
	if !ok {
		r.fail("the incident_context call gives the type %T", value)
		return out
	}
	out.bundle = evidence.Bundle(bundle)
	return out
}

// scopeWant states what one scope read must give. The numbers come from the
// service read of the probe, so the check compares the scope with a read
// through one service.
type scopeWant struct {
	kind       string
	id         string
	dependency string
	// members lists the configured member ids in configuration order.
	members []string
	// requests is the number of upstream requests of the scope read. Two
	// members share one binding, so the scope sends one read for each binding.
	requests int
	// items is the number of items that one service read gives.
	items int
	// outcome and complete are the member state that one service read gives.
	outcome  string
	complete bool
	// sourceTime is the newest event time of the case. A case without a
	// source time dates each item with the read time.
	sourceTime time.Time
	// times holds the observed_at and the time quality of the service read.
	times map[string]int
	// started and ended bound the read time of the call.
	started time.Time
	ended   time.Time
	// cached reports that a kind keeps each response in the source cache.
	cached bool
}

// scopeProblems compares one scope read with the service read of one member.
// Each problem names the item, the member, or the count that breaks the
// contract.
func scopeProblems(r *conformanceRun, ev conformanceScopeRead, want scopeWant) []string {
	var problems []string
	fail := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }

	if len(ev.requests) != want.requests {
		var uris []string
		for _, req := range ev.requests {
			uris = append(uris, req.Method+" "+req.URL.RequestURI())
		}
		fail("the scope read sends %d upstream requests, and %d bindings need one read each (%d requests): %v",
			len(ev.requests), len(want.members)-1, want.requests, uris)
	}
	scope := ev.bundle.Scope
	if scope == nil {
		return append(problems, "the scope read has no scope block")
	}
	switch {
	case scope.Kind != want.kind:
		fail("the scope has the kind %q, not %q", scope.Kind, want.kind)
	case scope.ID != want.id:
		fail("the scope has the id %q, not %q", scope.ID, want.id)
	}
	if want.dependency != "" && (scope.Dependency == nil || scope.Dependency.ServiceID != want.dependency) {
		fail("the group scope does not name the configured dependency service %q", want.dependency)
	}
	if got := slices.Clone(scope.ConfiguredMembers); !slices.Equal(got, want.members) {
		fail("the scope lists the members %v, not %v", got, want.members)
	}

	rows := map[string]evidence.ScopeMember{}
	for _, row := range scope.Members {
		rows[row.ServiceID] = row
	}
	for _, member := range want.members {
		row, ok := rows[member]
		switch {
		case !ok:
			fail("the scope has no member row for %q", member)
		case row.Outcome != want.outcome:
			fail("member %s has the outcome %q (%s), and one service read gives %q", member, row.Outcome, row.Reason, want.outcome)
		case row.Complete != want.complete:
			fail("member %s has complete=%t, and one service read gives complete=%t", member, row.Complete, want.complete)
		case row.ItemCount != want.items:
			fail("member %s has %d items, and one service read gives %d, so an item has a wrong member attribution", member, row.ItemCount, want.items)
		}
	}

	// Each item belongs to one member, and no identifier serves two members.
	owners := map[string]string{}
	counts := map[string]int{}
	for _, item := range ev.bundle.Items {
		if _, ok := rows[item.ServiceID]; !ok {
			fail("the item %q has the service_id %q, which is no member of the scope", item.Summary, item.ServiceID)
			continue
		}
		switch owner, seen := owners[item.ID]; {
		case seen && owner == item.ServiceID:
			fail("member %s gives two items with the identifier %q, so a lookup returns one item", item.ServiceID, item.ID)
		case seen:
			fail("the members %s and %s share the identifier %q, but each member needs its own items", owner, item.ServiceID, item.ID)
		}
		owners[item.ID] = item.ServiceID
		counts[item.ServiceID]++
	}
	for _, member := range want.members {
		if counts[member] != want.items {
			fail("member %s holds %d items, and one service read gives %d, so an item has a wrong member attribution",
				member, counts[member], want.items)
		}
	}

	// The observed_at and the time quality of an item come from the read of the
	// source. A read time is not a source time, so a case without source times
	// only needs a time inside the read.
	times := map[string]int{}
	for _, item := range ev.bundle.Items {
		if item.RetrievedAt.Before(want.started.Add(-time.Second)) || item.RetrievedAt.After(want.ended.Add(time.Second)) {
			fail("the item %q has retrieved_at %s, which is not the time of the scope read", item.Summary, item.RetrievedAt)
		}
		quality, _ := evidence.ItemTimeQuality(item)
		if quality == evidence.TimeQualityCollectionDerived {
			if item.ObservedAt.Before(want.started.Add(-time.Second)) || item.ObservedAt.After(want.ended.Add(time.Second)) {
				fail("the item %q has the collection time %s, which is not the time of the scope read", item.Summary, item.ObservedAt)
			}
			continue
		}
		times[scopeTimeKey(item)]++
	}
	// Each member holds the items of its own read, so one time appears once
	// for each member.
	for key, count := range want.times {
		if times[key] != count*len(want.members) {
			fail("the scope read gives %d item(s) with observed_at %s, and %d members with one service read each give %d",
				times[key], key, len(want.members), count*len(want.members))
		}
	}
	for key := range times {
		if _, ok := want.times[key]; !ok {
			fail("the scope read gives an item with observed_at %s, which the service read does not give", key)
		}
	}

	// The order origin of each item is the read of its own binding.
	bindings := scopeBindings(r)
	label, pairs := evidence.OrderConfidenceBy(ev.bundle.Items, func(item evidence.Item) evidence.OrderOrigin {
		binding := bindings[item.ServiceID]
		return readOrigin(r.kind, binding, bindingKey(binding))
	})
	if label != ev.bundle.OrderConfidence || pairs != ev.bundle.ApproximateOrderPairs {
		fail("the scope states order_confidence %q with %d uncertain pair(s), and the reads of the bindings give %q with %d",
			ev.bundle.OrderConfidence, ev.bundle.ApproximateOrderPairs, label, pairs)
	}
	return problems
}

// scopeTimeKey gives the observed time and the time quality of one item.
func scopeTimeKey(item evidence.Item) string {
	quality, _ := evidence.ItemTimeQuality(item)
	return item.ObservedAt.UTC().Format(time.RFC3339Nano) + "|" + string(quality)
}

// scopeBindings gives the binding of each member of a scope probe.
func scopeBindings(r *conformanceRun) map[string]config.Binding {
	return map[string]config.Binding{
		conformanceServiceID:   r.c.Binding(conformanceSource),
		conformanceMemberSame:  r.c.Binding(conformanceSource),
		conformanceMemberOther: r.c.Binding(conformanceOtherSource),
	}
}

// scopeMemberOutcome gives the member state that one service read produces.
func scopeMemberOutcome(read conformanceScopeRead) string {
	outcome, items := read.bundle.Sources, read.bundle.Items
	switch {
	case len(outcome) == 0:
		return evidence.ScopeOutcomeNoBoundSources
	case !slices.ContainsFunc(outcome, func(source evidence.SourceOutcome) bool { return source.Status == "ok" }):
		return evidence.ScopeOutcomeFailed
	case slices.ContainsFunc(outcome, func(source evidence.SourceOutcome) bool { return !source.Complete }):
		return evidence.ScopeOutcomePartial
	case len(items) == 0:
		return evidence.ScopeOutcomeNoEvidence
	}
	return evidence.ScopeOutcomeOK
}

// scopeWantOf builds the expectation of one scope read from the service read.
func scopeWantOf(r *conformanceRun, read conformanceScopeRead, kind, id, dependency string) scopeWant {
	want := scopeWant{
		kind: kind, id: id, dependency: dependency,
		members:  []string{conformanceServiceID, conformanceMemberSame, conformanceMemberOther},
		requests: 2 * len(read.requests), items: len(read.bundle.Items),
		outcome: scopeMemberOutcome(read), complete: read.bundle.Complete,
		sourceTime: r.c.SourceTime, times: map[string]int{},
		started: read.started, ended: read.ended,
	}
	for _, item := range read.bundle.Items {
		// A read time is not a source time: the next read has its own.
		if quality, _ := evidence.ItemTimeQuality(item); quality != evidence.TimeQualityCollectionDerived {
			want.times[scopeTimeKey(item)]++
		}
	}
	return want
}

// checkScope runs one host scope and one dependency-group scope. It proves the
// request count, the member attribution, the identifiers, the member outcomes,
// and the times of the scope reads.
func checkScope(r *conformanceRun) {
	if !r.kind.Supports(registry.ToolIncidentContext) {
		r.t.Logf("not applicable: the source kind serves no incident_context")
		return
	}
	if r.read != readWindow {
		// One run for each kind is enough, and the window read is the read of
		// incident_context.
		return
	}
	probe := r.probe(conformanceOptions{Scope: true})
	service := probe.readService()
	if service.bundle.Scope != nil || len(service.bundle.Items) == 0 {
		r.fail("the service read gives %d items and a scope block=%t, so the scope check proves nothing",
			len(service.bundle.Items), service.bundle.Scope != nil)
		return
	}
	for _, target := range []struct{ id, kind, dependency string }{
		{conformanceHostID, scopeKindHost, ""},
		{conformanceGroupID, scopeKindGroup, conformanceServiceID},
	} {
		got := probe.readScope(target.id)
		r.t.Logf("scope %s sends %d request(s) for %d items", target.id, len(got.requests), len(got.bundle.Items))
		for _, problem := range scopeProblems(r, got, scopeWantOf(r, service, target.kind, target.id, target.dependency)) {
			r.fail("%s: %s", target.id, problem)
		}
	}
}

// scopeCacheKey identifies one item of a scope read across two reads. The
// second read gives new identifiers and a new order, so the key holds the
// member, the source, and the text.
func scopeCacheKey(item evidence.Item) string {
	return item.ServiceID + "|" + string(item.Source) + "|" + item.Summary
}

// scopeCacheProblems compares the second scope read with the first one. The
// source cache answers it, so the evidence is the same and the read time is the
// time of the current read.
func scopeCacheProblems(first, second conformanceScopeRead, want scopeWant) []string {
	var problems []string
	fail := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	a, b := first.bundle, second.bundle
	if len(a.Items) == 0 {
		return []string{"the first scope read gives no evidence"}
	}
	if len(second.requests) >= len(first.requests) && want.cached {
		fail("no response of the second scope read comes from the source cache: %d of %d requests",
			len(second.requests), len(first.requests))
	}
	if a.Complete != b.Complete || a.Truncated != b.Truncated || a.Reason != b.Reason {
		fail("the second scope read gives complete=%t truncated=%t reason=%q, and the first read gives complete=%t truncated=%t reason=%q",
			b.Complete, b.Truncated, b.Reason, a.Complete, a.Truncated, a.Reason)
	}
	if len(a.Items) != len(b.Items) {
		fail("the second scope read gives %d items, and the first read gives %d", len(b.Items), len(a.Items))
		return problems
	}
	// A read that answers with requests can date an item with the new read
	// time. Only a read that the cache answers keeps the source time.
	cached := len(second.requests) == 0
	kept := map[string][]evidence.Item{}
	for _, item := range a.Items {
		key := scopeCacheKey(item)
		kept[key] = append(kept[key], item)
	}
	for _, item := range b.Items {
		key := scopeCacheKey(item)
		old := kept[key]
		if len(old) == 0 {
			fail("the item %q of member %s is not in the first scope read", item.Summary, item.ServiceID)
			continue
		}
		kept[key] = old[1:]
		switch {
		case item.Severity != old[0].Severity:
			fail("the item %q has the severity %q, and the first read gives %q", item.Summary, item.Severity, old[0].Severity)
		case cached && !item.ObservedAt.Equal(old[0].ObservedAt):
			fail("the item %q of member %s moves observed_at from %s to %s, and the cached read keeps the source time",
				item.Summary, item.ServiceID, old[0].ObservedAt, item.ObservedAt)
		}
		if item.RetrievedAt.Before(second.started.Add(-time.Second)) {
			fail("the item %q has retrieved_at %s, before the current read at %s",
				item.Summary, item.RetrievedAt, second.started.UTC())
		}
	}
	for key, left := range kept {
		if len(left) > 0 {
			fail("the first scope read gives %d item(s) with the key %q that the second read does not give", len(left), key)
		}
	}
	for index, row := range b.Scope.Members {
		if index >= len(a.Scope.Members) || row.ServiceID != a.Scope.Members[index].ServiceID ||
			row.Outcome != a.Scope.Members[index].Outcome || row.ItemCount != a.Scope.Members[index].ItemCount {
			fail("the member row %d of the cached scope read differs from the first read", index)
		}
	}
	return problems
}

// checkScopeCache reads a scope twice with the source cache. The second read
// gives the same evidence with the current read time.
func checkScopeCache(r *conformanceRun) {
	if !r.kind.Supports(registry.ToolIncidentContext) {
		r.t.Logf("not applicable: the source kind serves no incident_context")
		return
	}
	if r.read != readWindow {
		return
	}
	probe := r.probe(conformanceOptions{Scope: true, SourceCache: true})
	first := probe.readScope(conformanceGroupID)
	second := probe.readScope(conformanceGroupID)
	want := scopeWant{cached: r.c.NoSourceCacheReason == "", started: second.started, ended: second.ended}
	r.t.Logf("scope cache: %d then %d request(s)", len(first.requests), len(second.requests))
	for _, problem := range scopeCacheProblems(first, second, want) {
		r.fail("%s", problem)
	}
}

// sortedScopeTimes gives the time keys in a fixed order, so a message reads the
// same on each run.
func sortedScopeTimes(times map[string]int) []string {
	keys := make([]string, 0, len(times))
	for key, count := range times {
		keys = append(keys, fmt.Sprintf("%s x%d", key, count))
	}
	sort.Strings(keys)
	return keys
}
