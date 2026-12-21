package evidence

// Member outcomes of a host or dependency-group scope. An outcome describes the
// read of the member. It does not describe the health of the service.
const (
	// ScopeOutcomeOK means every bound source reported complete coverage, the
	// member has evidence, and the response holds all of it.
	ScopeOutcomeOK = "ok"
	// ScopeOutcomeNoEvidence means every bound source reported complete coverage
	// and no source gave an item.
	ScopeOutcomeNoEvidence = "no_evidence"
	// ScopeOutcomePartial means a source reported incomplete coverage, or a
	// response limit omitted an item of the member.
	ScopeOutcomePartial = "partial"
	// ScopeOutcomeFailed means every bound source of the member failed.
	ScopeOutcomeFailed = "failed"
	// ScopeOutcomeNoBoundSources means the member has no configured binding.
	ScopeOutcomeNoBoundSources = "no_bound_sources"
	// ScopeOutcomeUnresolved means the registry has no service with the id.
	ScopeOutcomeUnresolved = "unresolved"
	// ScopeOutcomeOmitted means the member limit left the member unread.
	ScopeOutcomeOmitted = "omitted"
)

// Reason codes that only a scope response uses.
const (
	ScopeReasonEmpty            = "empty_scope"
	ScopeReasonMemberLimit      = "member_limit"
	ScopeReasonUnresolvedMember = "unresolved_member"
)

// ScopeSourceRef is the compact reference of a member to one source outcome.
// The top-level sources list holds the full outcome with the same service id
// and kind.
type ScopeSourceRef struct {
	Kind   SourceKind `json:"kind"`
	Status string     `json:"status"`
	Reason string     `json:"reason,omitempty"`
	// ItemCount counts the retrieved items, before a response limit.
	ItemCount int `json:"item_count"`
}

// ScopeMember reports one configured member of a scope.
type ScopeMember struct {
	ServiceID   string `json:"service_id"`
	DisplayName string `json:"display_name"`
	Outcome     string `json:"outcome"`
	// ItemCount counts the returned items. OmittedItems counts the retrieved
	// items that a response limit omitted.
	ItemCount    int              `json:"item_count"`
	OmittedItems int              `json:"omitted_items"`
	Complete     bool             `json:"complete"`
	Reason       string           `json:"reason,omitempty"`
	Sources      []ScopeSourceRef `json:"sources"`
	// AbsentSources names the source kinds without a binding.
	AbsentSources []string `json:"absent_sources,omitempty"`
}

// ScopeDependency states the shared dependency of a group as configuration.
// Kind is service when the name is a configured service id, and label otherwise.
type ScopeDependency struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	ServiceID string `json:"service_id,omitempty"`
}

// ScopeSummary reports a host or dependency-group scope: the configured
// membership, the per-member outcome, and the bounds that applied.
// Kind is host or dependency_group.
type ScopeSummary struct {
	Kind              string        `json:"kind"`
	ID                string        `json:"id"`
	DisplayName       string        `json:"display_name"`
	ConfiguredMembers []string      `json:"configured_members"`
	MemberLimit       int           `json:"member_limit"`
	OmittedMembers    []string      `json:"omitted_members"`
	Members           []ScopeMember `json:"members"`
	// OmittedSourceOutcomes counts the full outcomes that the byte budget
	// omitted from the top-level list. The member rows keep the references.
	OmittedSourceOutcomes int              `json:"omitted_source_outcomes,omitempty"`
	Dependency            *ScopeDependency `json:"dependency,omitempty"`
	Note                  string           `json:"note"`
}
