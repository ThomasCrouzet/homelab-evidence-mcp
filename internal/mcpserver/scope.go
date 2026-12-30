package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/correlation"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// Scope kinds accepted by incident_context.
const (
	scopeKindHost  = "host"
	scopeKindGroup = "dependency_group"
)

// errScopeSelection is the caller error of a call without exactly one scope.
var errScopeSelection = errors.New("set exactly one of service_id, host_id, or group_id")

// scopeSelection is one configured scope and the state of its members, in
// configuration order.
type scopeSelection struct {
	summary evidence.ScopeSummary
	members []*scopeMember
}

// scopeMember keeps one configured member during a scope call.
type scopeMember struct {
	service config.Service
	// outcome is set before the read for a member that the server cannot read.
	outcome  string
	reason   string
	complete bool
	sources  []evidence.SourceOutcome
	absent   []string
	items    []evidence.Item
}

// scopeRead is one source read. Every member with the same binding shares it.
type scopeRead struct {
	kind    registry.Kind
	binding config.Binding
	// serviceID is the first member with the binding.
	serviceID string
	outcome   evidence.SourceOutcome
	items     []evidence.Item
}

// scopeOriginKey finds the origin of an item. A service has one binding for
// each kind.
type scopeOriginKey struct {
	serviceID string
	kind      evidence.SourceKind
}

// toolScopedIncidentContext serves incident_context for a configuration with a
// host or a dependency group. A service call uses the unscoped handler.
func (a *App) toolScopedIncidentContext(ctx context.Context, request *mcp.CallToolRequest, in scopedIncidentIn) (*mcp.CallToolResult, any, error) {
	service, host, group := strings.TrimSpace(in.ServiceID), strings.TrimSpace(in.HostID), strings.TrimSpace(in.GroupID)
	common := incidentIn{
		ServiceID: service, Start: in.Start, End: in.End, Duration: in.Duration,
		MaxItems: in.MaxItems, Compact: in.Compact, Cursor: in.Cursor,
	}
	if service != "" && host == "" && group == "" {
		return a.toolIncidentContext(ctx, request, common)
	}
	return a.withBudget(ctx, "incident_context", func() (*mcp.CallToolResult, any, error) {
		if in.Cursor != "" {
			// A host or group call cannot serve a cursor page: the scope
			// selection is not stored. Refuse the argument before any read.
			if host != "" || group != "" {
				return a.toolErrorWithReason("incident_context", "", "invalid_arguments",
					fmt.Errorf("a host or group call does not accept a cursor; send the original query"))
			}
			// A cursor without a scope id continues the service scope that
			// the verified payload names. The page reads no upstream source.
			pageCtx, cancel := context.WithTimeout(ctx, a.Cfg.Limits.TotalTimeout)
			defer cancel()
			return a.serveIncidentContextCursorPage(pageCtx, "", in.Cursor)
		}
		switch {
		case service == "" && host != "" && group == "":
			return a.toolIncidentScope(ctx, scopeKindHost, host, common, time.Now())
		case service == "" && host == "" && group != "":
			return a.toolIncidentScope(ctx, scopeKindGroup, group, common, time.Now())
		}
		return a.toolErrorWithReason("incident_context", "", "invalid_arguments", errScopeSelection)
	})
}

// toolIncidentScope collects the evidence of a host or dependency-group scope.
func (a *App) toolIncidentScope(ctx context.Context, kind, id string, in incidentIn, startAll time.Time) (*mcp.CallToolResult, any, error) {
	sel, reason, err := a.resolveScope(kind, id)
	if err != nil {
		return a.toolErrorWithReason("incident_context", id, reason, err)
	}
	winStart, winEnd, err := a.parseWindow(in.Start, in.End, in.Duration, a.Cfg.Limits.DefaultWindow, a.Cfg.Limits.MaxIncidentWindow)
	if err != nil {
		return a.toolErrorWithReason("incident_context", id, "invalid_arguments", err)
	}
	if in.MaxItems < 0 {
		return a.toolErrorWithReason("incident_context", id, "invalid_arguments", fmt.Errorf("max_items must not be negative"))
	}
	maxItems := in.MaxItems
	if maxItems <= 0 || maxItems > a.Cfg.Limits.MaxEvidenceItems {
		maxItems = a.Cfg.Limits.MaxEvidenceItems
	}

	ctx, cancel := context.WithTimeout(ctx, a.Cfg.Limits.TotalTimeout)
	defer cancel()
	origins := a.readScope(ctx, sel.members, registry.Window{
		Start: winStart, End: winEnd,
		Limit: maxItems, LogLimit: a.Cfg.Limits.MaxLogLines,
	})

	bundle := evidence.Bundle{
		RequestedStart: winStart.UTC(),
		RequestedEnd:   winEnd.UTC(),
		EffectiveStart: winStart.UTC(),
		EffectiveEnd:   winEnd.UTC(),
		Items:          fairSelectItems(sel.members, maxItems, in.Compact),
		Sources:        []evidence.SourceOutcome{},
		Compact:        in.Compact,
		ByteBudget:     a.Cfg.Limits.MaxIncidentBytes,
		RetrievedAt:    time.Now().UTC(),
		Scope:          &sel.summary,
	}
	collected := 0
	for _, member := range sel.members {
		bundle.Sources = append(bundle.Sources, member.sources...)
		collected += len(member.items)
	}
	bundle.SelectionTruncated = len(bundle.Items) < collected
	_, anyOK, configured := outcomeCoverage(bundle.Sources)

	if err := finalizeScopeResponse(&bundle, sel.members, origins, maxItems); err != nil {
		return a.toolErrorWithReason("incident_context", id, "response_budget_exceeded", err)
	}
	// The response reports every item that a response limit removed in
	// omitted_items. The counter records the same items, so an operator can
	// compare the metric with the response.
	a.Metrics.RecordTruncatedItems(bundle.OmittedItems)
	a.Cache.PutAll(bundle.Items)

	a.Audit.Log(audit.Event{
		Action: "tool", Tool: "incident_context",
		Status:     auditStatus(bundle.Complete, anyOK, configured),
		DurationMS: time.Since(startAll).Milliseconds(),
		Detail: fmt.Sprintf("scope=%s:%s members=%d omitted=%d items=%d truncated=%v compact=%v bytes=%d",
			kind, id, len(sel.members), len(sel.summary.OmittedMembers), len(bundle.Items),
			bundle.Truncated, bundle.Compact, bundle.ByteSize),
	})
	out := IncidentContextOut(bundle)
	return textResult(out), out, nil
}

// resolveScope gives the configured membership of one scope. An error comes
// with its stable reason code.
func (a *App) resolveScope(kind, id string) (scopeSelection, string, error) {
	summary := evidence.ScopeSummary{
		Kind: kind, MemberLimit: a.Cfg.Limits.MaxScopeMembers, OmittedMembers: []string{},
		Note: "The membership is configuration, not an observation.",
	}
	if kind == scopeKindHost {
		host, err := a.Registry.RequireHost(id)
		if err != nil {
			return scopeSelection{}, "unknown_host", err
		}
		summary.ID, summary.DisplayName, summary.ConfiguredMembers = host.ID, host.DisplayName, host.Members
	} else {
		group, err := a.Registry.RequireGroup(id)
		if err != nil {
			return scopeSelection{}, "unknown_group", err
		}
		summary.ID, summary.DisplayName, summary.ConfiguredMembers = group.ID, group.DisplayName, group.Members
		summary.Dependency = &evidence.ScopeDependency{
			Name: a.safeDisplayName(group.Dependency.Name),
			Kind: group.Dependency.Kind, ServiceID: group.Dependency.ServiceID,
		}
		summary.Note = "The membership and the shared dependency are configuration, not observations. This response does not identify a cause."
	}
	summary.DisplayName = a.safeDisplayName(summary.DisplayName)

	sel := scopeSelection{summary: summary}
	for index, memberID := range summary.ConfiguredMembers {
		member := &scopeMember{service: config.Service{ID: memberID, DisplayName: memberID}}
		if service, err := a.Registry.Require(memberID); err != nil {
			member.outcome, member.reason = evidence.ScopeOutcomeUnresolved, evidence.ScopeReasonUnresolvedMember
		} else {
			member.service = service
			if index >= summary.MemberLimit {
				member.outcome, member.reason = evidence.ScopeOutcomeOmitted, evidence.ScopeReasonMemberLimit
				sel.summary.OmittedMembers = append(sel.summary.OmittedMembers, memberID)
			}
		}
		member.service.DisplayName = a.safeDisplayName(member.service.DisplayName)
		sel.members = append(sel.members, member)
	}
	return sel, "", nil
}

// readScope reads every bound source of the members and sets the member
// outcomes. It reads one binding once, although several members can have it.
// The result order depends only on the configuration.
func (a *App) readScope(ctx context.Context, members []*scopeMember, window registry.Window) map[scopeOriginKey]evidence.OrderOrigin {
	origins := map[scopeOriginKey]evidence.OrderOrigin{}
	byKey := map[string]*scopeRead{}
	var reads []*scopeRead
	for _, member := range members {
		if member.outcome != "" {
			continue
		}
		for _, kind := range a.reported.Kinds() {
			binding := member.service.Sources.Binding(string(kind.Name))
			if binding == nil || !kind.Supports(registry.ToolIncidentContext) {
				continue
			}
			key := bindingKey(binding)
			if byKey[key] == nil {
				byKey[key] = &scopeRead{kind: kind, binding: binding, serviceID: member.service.ID}
				reads = append(reads, byKey[key])
			}
			origins[scopeOriginKey{member.service.ID, kind.Name}] = readOrigin(kind, binding, key)
		}
	}
	a.runScopeReads(ctx, reads, window)

	for _, member := range members {
		if member.outcome != "" {
			continue
		}
		for _, kind := range a.reported.Kinds() {
			if !kind.Supports(registry.ToolIncidentContext) {
				member.sources = append(member.sources, evidence.SourceOutcome{Kind: kind.Name, ServiceID: member.service.ID,
					Status: "skipped", Error: fmt.Sprintf("%s not queried by incident_context", kind.Name)})
				continue
			}
			binding := member.service.Sources.Binding(string(kind.Name))
			if binding == nil {
				member.absent = append(member.absent, string(kind.Name))
				continue
			}
			member.add(byKey[bindingKey(binding)])
		}
		member.finish(window.Start, window.End)
	}
	return origins
}

// runScopeReads runs the reads concurrently. One call uses at most the
// configured max_concurrent_sources slots. A read first waits for a free
// request slot of its source, so it does not use its own deadline to wait
// behind another member and a slow source cannot hold every slot.
func (a *App) runScopeReads(ctx context.Context, reads []*scopeRead, window registry.Window) {
	maxWorkers := a.maxCollectors()
	slots := make(chan struct{}, maxWorkers)
	sourceSlots := map[string]chan struct{}{}
	var wg sync.WaitGroup
	for _, read := range reads {
		name := read.binding.SourceName()
		if sourceSlots[name] == nil {
			limit := a.Cfg.Sources[name].MaxConcurrentRequests
			if limit <= 0 || limit > maxWorkers {
				limit = maxWorkers
			}
			sourceSlots[name] = make(chan struct{}, limit)
		}
		sourceSlot := sourceSlots[name]
		wg.Go(func() {
			waitStart := time.Now()
			for _, slot := range []chan struct{}{sourceSlot, slots} {
				select {
				case slot <- struct{}{}:
					defer func() { <-slot }()
				case <-ctx.Done():
					// The collector reports the ended context as the outcome.
				}
			}
			// A wait that the ended context cut short is not a wait that the
			// concurrency bound caused, so the counter skips it.
			if ctx.Err() == nil {
				a.Metrics.RecordQueueWait(time.Since(waitStart))
			}
			read.outcome, read.items = read.kind.Collector.Window(ctx, a, read.serviceID, read.binding, window)
		})
	}
	wg.Wait()
}

// add attributes one read to the member. A copy for another member than the
// first one gets new opaque ids, so get_evidence returns the item of each
// member.
func (m *scopeMember) add(read *scopeRead) {
	outcome, items := read.outcome, slices.Clone(read.items)
	outcome.ServiceID = m.service.ID
	if read.serviceID != m.service.ID {
		outcome.CacheState = "coalesced"
		for index := range items {
			items[index].ID = evidence.NewOpaqueID("ev")
			items[index].ServiceID = m.service.ID
		}
	}
	m.sources = append(m.sources, outcome)
	m.items = append(m.items, items...)
}

// finish sorts the evidence of a member and sets its outcome after its reads.
func (m *scopeMember) finish(start, end time.Time) {
	evidence.SortItems(m.items)
	evidence.SortOutcomes(m.sources)
	normalizeOutcomes(m.sources)
	evidence.AnnotateItemTimes(m.items)
	evidence.AnnotateOutcomeTimes(m.sources, m.items)
	evidence.AnnotateOutcomeCoverage(m.sources, m.items, start, end)

	complete, anyOK, configured := outcomeCoverage(m.sources)
	switch {
	case configured == 0:
		m.outcome, m.reason = evidence.ScopeOutcomeNoBoundSources, "no_bound_sources"
	case !anyOK:
		m.outcome, m.reason = evidence.ScopeOutcomeFailed, memberReason(m.sources)
	case !complete:
		m.outcome, m.reason = evidence.ScopeOutcomePartial, memberReason(m.sources)
	case len(m.items) == 0:
		m.outcome, m.reason, m.complete = evidence.ScopeOutcomeNoEvidence, "empty_result", true
	default:
		m.outcome, m.complete = evidence.ScopeOutcomeOK, true
	}
}

// memberReason gives the reason of the first failed source, or else of the
// first source with incomplete coverage.
func memberReason(sources []evidence.SourceOutcome) string {
	reason := ""
	for _, source := range sources {
		switch source.Status {
		case "absent", "skipped":
		case "ok":
			if !source.Complete && reason == "" {
				reason = source.Reason
			}
		default:
			return source.Reason
		}
	}
	return reason
}

// bindingKey gives a stable identity of one source binding. The binding types
// hold only plain values.
func bindingKey(binding config.Binding) string {
	return fmt.Sprintf("%#v", binding)
}

// readOrigin gives the read and the clock that dated the items of a binding.
// The descriptor of the kind tells whether the instance dates its records. A
// Loki client dates its lines, so two Loki bindings can have two clocks.
func readOrigin(kind registry.Kind, binding config.Binding, key string) evidence.OrderOrigin {
	origin := evidence.OrderOrigin{Read: key, Clock: key}
	if kind.InstanceClock {
		origin.Clock = binding.SourceName()
	}
	return origin
}

// fairSelectItems applies the item limit in rounds. Each round takes one item
// of each member, so a member gets the share that the others do not use. A
// member gives its newest items first. Compact mode puts the newest item of
// each source before them.
func fairSelectItems(members []*scopeMember, maxItems int, compact bool) []evidence.Item {
	queues := make([][]evidence.Item, 0, len(members))
	for _, member := range members {
		newest := slices.Clone(member.items)
		slices.Reverse(newest)
		if compact {
			seen := map[evidence.SourceKind]bool{}
			var first, rest []evidence.Item
			for _, item := range newest {
				if seen[item.Source] {
					rest = append(rest, item)
					continue
				}
				seen[item.Source] = true
				first = append(first, item)
			}
			newest = append(first, rest...)
		}
		queues = append(queues, newest)
	}
	kept := []evidence.Item{}
	for round, progressed := 0, true; progressed; round++ {
		progressed = false
		for _, queue := range queues {
			if round < len(queue) && len(kept) < maxItems {
				kept = append(kept, queue[round])
				progressed = true
			}
		}
	}
	evidence.SortItems(kept)
	return kept
}

// finalizeScopeResponse writes every derived field and enforces the byte
// budget. It first drops items of the member with the most items. If the
// response has no item left, it drops full source outcomes, because the member
// rows keep a reference to each of them. One pass drops items for half of the
// excess, so a large scope needs few passes and no pass drops too much.
func finalizeScopeResponse(bundle *evidence.Bundle, members []*scopeMember, origins map[scopeOriginKey]evidence.OrderOrigin, maxItems int) error {
	for {
		writeScopeState(bundle, members)
		bundle.OrderConfidence, bundle.ApproximateOrderPairs = evidence.OrderConfidenceBy(bundle.Items, func(item evidence.Item) evidence.OrderOrigin {
			return origins[scopeOriginKey{item.ServiceID, item.Source}]
		})
		correlation.RebuildScopeDerived(bundle, maxItems)
		if finalizeIncidentByteSize(bundle) <= bundle.ByteBudget {
			return nil
		}
		dropped := dropForExcess(bundle.ByteSize-bundle.ByteBudget, func() (evidence.Item, bool) {
			return dropWidestMemberItem(bundle)
		})
		if dropped == 0 && !dropSourceOutcome(bundle) {
			return fmt.Errorf("response budget %d bytes cannot hold the member metadata (%d bytes)", bundle.ByteBudget, bundle.ByteSize)
		}
		bundle.ByteBudgetTruncated = true
	}
}

// writeScopeState writes the member rows and the state of the response from the
// retained items. SourceComplete states the coverage of the reads. Complete
// also requires that no response limit omitted evidence.
func writeScopeState(bundle *evidence.Bundle, members []*scopeMember) {
	scope := bundle.Scope
	returned := map[string]int{}
	retainedKinds := map[evidence.SourceKind]bool{}
	for _, item := range bundle.Items {
		returned[item.ServiceID]++
		retainedKinds[item.Source] = true
	}
	scope.Members = make([]evidence.ScopeMember, 0, len(members))
	bundle.OmittedItems, bundle.OmittedSources = 0, []string{}
	bundle.SourceComplete = len(members) > 0
	unresolved, bound := false, false
	for _, member := range members {
		row := evidence.ScopeMember{
			ServiceID: member.service.ID, DisplayName: member.service.DisplayName,
			Outcome: member.outcome, Reason: member.reason, Complete: member.complete,
			ItemCount: returned[member.service.ID], OmittedItems: len(member.items) - returned[member.service.ID],
			Sources: make([]evidence.ScopeSourceRef, 0, len(member.sources)), AbsentSources: member.absent,
		}
		if row.OmittedItems > 0 {
			row.Complete = false
			if row.Outcome == evidence.ScopeOutcomeOK {
				row.Outcome, row.Reason = evidence.ScopeOutcomePartial, "truncated"
			}
		}
		for _, source := range member.sources {
			row.Sources = append(row.Sources, evidence.ScopeSourceRef{
				Kind: source.Kind, Status: source.Status, Reason: source.Reason, ItemCount: source.ItemCount,
			})
			if source.ItemCount > 0 && !retainedKinds[source.Kind] && !slices.Contains(bundle.OmittedSources, string(source.Kind)) {
				bundle.OmittedSources = append(bundle.OmittedSources, string(source.Kind))
			}
		}
		scope.Members = append(scope.Members, row)
		bundle.OmittedItems += row.OmittedItems
		bundle.SourceComplete = bundle.SourceComplete && member.complete
		unresolved = unresolved || member.outcome == evidence.ScopeOutcomeUnresolved
		bound = bound || member.outcome != evidence.ScopeOutcomeNoBoundSources
	}
	slices.Sort(bundle.OmittedSources)

	cut := bundle.SelectionTruncated || bundle.ByteBudgetTruncated
	bundle.Complete = bundle.SourceComplete && !cut
	bundle.DeliveryComplete = bundle.OmittedItems == 0
	bundle.Truncated = cut || len(scope.OmittedMembers) > 0 || slices.ContainsFunc(members, func(member *scopeMember) bool {
		return anySourceTruncated(member.sources)
	})
	switch {
	case len(members) == 0:
		bundle.Reason = evidence.ScopeReasonEmpty
	case unresolved:
		bundle.Reason = evidence.ScopeReasonUnresolvedMember
	case len(scope.OmittedMembers) > 0:
		bundle.Reason = evidence.ScopeReasonMemberLimit
	case !bound:
		bundle.Reason = "no_bound_sources"
	}
}

// dropWidestMemberItem drops one item of the member with the most items, so the
// fairness of the item selection persists. dropCandidate keeps the last item of
// a source while another item can go.
func dropWidestMemberItem(bundle *evidence.Bundle) (evidence.Item, bool) {
	positions := map[string][]int{}
	widest := ""
	for index, item := range bundle.Items {
		positions[item.ServiceID] = append(positions[item.ServiceID], index)
		if len(positions[item.ServiceID]) > len(positions[widest]) {
			widest = item.ServiceID
		}
	}
	if widest == "" {
		return evidence.Item{}, false
	}
	items := make([]evidence.Item, 0, len(positions[widest]))
	for _, index := range positions[widest] {
		items = append(items, bundle.Items[index])
	}
	drop, item := dropCandidate(items)
	index := positions[widest][drop]
	bundle.Items = slices.Delete(bundle.Items, index, index+1)
	return item, true
}

// dropSourceOutcome drops one full source outcome. A complete outcome goes
// first and a failed one goes last, because a failure has the most detail.
// A service call has no scope summary, so it counts no drop; its
// byte_budget_truncated flag states the trim.
func dropSourceOutcome(bundle *evidence.Bundle) bool {
	if len(bundle.Sources) == 0 {
		return false
	}
	rank := func(source evidence.SourceOutcome) int {
		switch {
		case source.Complete:
			return 0
		case source.Status == "ok":
			return 1
		}
		return 2
	}
	drop := 0
	for index, source := range bundle.Sources {
		if rank(source) < rank(bundle.Sources[drop]) {
			drop = index
		}
	}
	bundle.Sources = slices.Delete(bundle.Sources, drop, drop+1)
	if bundle.Scope != nil {
		bundle.Scope.OmittedSourceOutcomes++
	}
	return true
}

// hostViews gives the configured hosts with redacted display names.
func (a *App) hostViews() []registry.HostView {
	hosts := a.Registry.Hosts()
	for index := range hosts {
		hosts[index].DisplayName = a.safeDisplayName(hosts[index].DisplayName)
	}
	return hosts
}

// groupViews gives the configured dependency groups with redacted labels.
func (a *App) groupViews() []registry.GroupView {
	groups := a.Registry.Groups()
	for index := range groups {
		groups[index].DisplayName = a.safeDisplayName(groups[index].DisplayName)
		groups[index].Dependency.Name = a.safeDisplayName(groups[index].Dependency.Name)
	}
	return groups
}
