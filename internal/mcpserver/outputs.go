package mcpserver

import (
	"reflect"
	"slices"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/metrics"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// AdapterRow gives one configured adapter in capabilities output.
type AdapterRow struct {
	Name string              `json:"name"`
	Kind evidence.SourceKind `json:"kind"`
	// FreshnessProfile is the effective freshness profile of the source.
	FreshnessProfile string `json:"freshness_profile,omitempty"`
	// FreshnessLiveMaxAge is the effective live age bound of the source.
	FreshnessLiveMaxAge string `json:"freshness_live_max_age,omitempty"`
	// FreshnessRecentMaxAge is the effective recent age bound of the source.
	FreshnessRecentMaxAge string `json:"freshness_recent_max_age,omitempty"`
	// FreshnessFutureTolerance is the effective future tolerance of the source.
	FreshnessFutureTolerance string `json:"freshness_future_tolerance,omitempty"`
	// CacheTTL is the effective source response cache TTL of the source.
	CacheTTL string `json:"cache_ttl,omitempty"`
}

// CapabilitiesOut is the output of evidence_capabilities. SchemaVersion is
// the explicit version of the public schema contract, independent of the
// project version.
type CapabilitiesOut struct {
	Name           string                `json:"name"`
	Version        string                `json:"version"`
	SchemaVersion  string                `json:"schema_version"`
	ReadOnly       bool                  `json:"readonly"`
	Transport      string                `json:"transport"`
	AdaptersActive []AdapterRow          `json:"adapters_active"`
	AdapterKinds   []evidence.SourceKind `json:"adapter_kinds"`
	ServicesCount  int                   `json:"services_count"`
	Tools          []string              `json:"tools"`
	Limits         map[string]any        `json:"limits"`
	SourceCache    httpx.CacheStats      `json:"source_cache"`
	EvidenceCache  evidence.CacheStats   `json:"evidence_cache"`
	// Journal gives the stats of the process-local transition journal. It is
	// absent when the configuration disables the journal.
	Journal *evidence.JournalStats `json:"journal,omitempty"`
	// RuntimeMetrics holds the process-local runtime counters. They use
	// logical source names only and never leave the process.
	RuntimeMetrics     metrics.Report `json:"runtime_metrics"`
	Features           []string       `json:"features"`
	CompatibilityNotes []string       `json:"compatibility_notes"`
	Warnings           []string       `json:"warnings"`
	// Hosts and DependencyGroups list the configured scopes. They are absent
	// when the configuration declares none.
	Hosts            []string        `json:"hosts,omitempty"`
	DependencyGroups []string        `json:"dependency_groups,omitempty"`
	ScopeLimits      *ScopeLimitsOut `json:"scope_limits,omitempty"`
}

// ScopeLimitsOut states the bounds of a host or dependency-group call.
type ScopeLimitsOut struct {
	MaxScopeMembers int `json:"max_scope_members"`
}

// ListServicesOut is the output of list_services.
type ListServicesOut struct {
	Services []registry.ServiceView `json:"services"`
	Total    int                    `json:"total"`
	Offset   int                    `json:"offset"`
	Limit    int                    `json:"limit"`
	// Hosts and DependencyGroups let a client find a scope. They hold the full
	// configured membership and they are absent when none is configured.
	Hosts            []registry.HostView  `json:"hosts,omitempty"`
	DependencyGroups []registry.GroupView `json:"dependency_groups,omitempty"`
}

// ServiceStatusOut is the output of service_status.
type ServiceStatusOut struct {
	ServiceID   string                   `json:"service_id"`
	DisplayName string                   `json:"display_name"`
	Items       []evidence.Item          `json:"items"`
	Sources     []evidence.SourceOutcome `json:"sources"`
	// OrderConfidence is exact or approximate for the cross-source order.
	OrderConfidence       string `json:"order_confidence"`
	ApproximateOrderPairs int    `json:"approximate_order_pairs,omitempty"`
	// UncertainOrderRefs lists bounded references to the uncertain cross-source
	// order comparisons. Each entry names the positions of two items in the
	// Items array whose relative order is uncertain. The list names every
	// uncertain comparison in timeline order. The display order is not a causal
	// order.
	UncertainOrderRefs []evidence.UncertainOrderRef `json:"uncertain_order_refs,omitempty"`
	// UncertainOrderRefsTruncated reports that more comparisons remain
	// uncertain than the list holds.
	UncertainOrderRefsTruncated bool   `json:"uncertain_order_refs_truncated,omitempty"`
	Complete                    bool   `json:"complete"`
	SourceComplete              bool   `json:"source_complete"`
	DeliveryComplete            bool   `json:"delivery_complete"`
	Truncated                   bool   `json:"truncated"`
	ByteBudget                  int    `json:"byte_budget"`
	ByteSize                    int    `json:"byte_size"`
	ByteBudgetTruncated         bool   `json:"byte_budget_truncated"`
	OmittedItems                int    `json:"omitted_items"`
	Reason                      string `json:"reason,omitempty"`
	RetrievedAt                 string `json:"retrieved_at"`
	Note                        string `json:"note"`
	// HasMore reports that omitted retained items remain. NextCursor continues
	// the pagination without an upstream request.
	HasMore    *bool  `json:"has_more,omitempty"`
	NextCursor string `json:"next_cursor,omitempty"`
	// Journal holds the process-local transition journal of this service. It
	// is absent when the configuration disables the journal, and while the
	// section holds no entry and no eviction count of the service.
	Journal *JournalOut `json:"journal,omitempty"`
}

// IncidentContextOut is the output of incident_context.
type IncidentContextOut evidence.Bundle

// SearchLogsOut is the output of search_logs.
type SearchLogsOut struct {
	ServiceID      string                 `json:"service_id"`
	EffectiveStart string                 `json:"effective_start"`
	EffectiveEnd   string                 `json:"effective_end"`
	Items          []evidence.Item        `json:"items"`
	Source         evidence.SourceOutcome `json:"source"`
	// Sources holds the outcome of each log source. It is present only when
	// the service has two or more log sources.
	Sources             []evidence.SourceOutcome `json:"sources,omitempty"`
	Complete            bool                     `json:"complete"`
	SourceComplete      bool                     `json:"source_complete"`
	DeliveryComplete    bool                     `json:"delivery_complete"`
	ByteBudget          int                      `json:"byte_budget"`
	ByteSize            int                      `json:"byte_size"`
	ByteBudgetTruncated bool                     `json:"byte_budget_truncated"`
	OmittedItems        int                      `json:"omitted_items"`
	Note                string                   `json:"note"`
	// HasMore reports that omitted retained items remain. NextCursor continues
	// the pagination without an upstream request.
	HasMore    *bool  `json:"has_more,omitempty"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// FailedCronsOut is the output of failed_crons.
type FailedCronsOut struct {
	EffectiveStart      string                   `json:"effective_start"`
	EffectiveEnd        string                   `json:"effective_end"`
	Items               []evidence.Item          `json:"items"`
	Sources             []evidence.SourceOutcome `json:"sources"`
	Complete            bool                     `json:"complete"`
	SourceComplete      bool                     `json:"source_complete"`
	DeliveryComplete    bool                     `json:"delivery_complete"`
	Truncated           bool                     `json:"truncated"`
	TimeBasis           string                   `json:"time_basis"`
	ByteBudget          int                      `json:"byte_budget"`
	ByteSize            int                      `json:"byte_size"`
	ByteBudgetTruncated bool                     `json:"byte_budget_truncated"`
	OmittedItems        int                      `json:"omitted_items"`
	Reason              string                   `json:"reason,omitempty"`
	Note                string                   `json:"note"`
	// HasMore reports that omitted retained items remain. NextCursor continues
	// the pagination without an upstream request.
	HasMore    *bool  `json:"has_more,omitempty"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// GetEvidenceOut is the output of get_evidence.
type GetEvidenceOut struct {
	Item       evidence.Item `json:"item"`
	ByteBudget int           `json:"byte_budget"`
	ByteSize   int           `json:"byte_size"`
}

var (
	capabilitiesSchema    = withoutProperties(mustOutputSchema[CapabilitiesOut](), "hosts", "dependency_groups", "scope_limits")
	listServicesSchema    = withoutProperties(mustOutputSchema[ListServicesOut](), "hosts", "dependency_groups")
	serviceStatusSchema   = mustOutputSchema[ServiceStatusOut]()
	incidentContextSchema = withoutProperties(mustOutputSchema[IncidentContextOut](), "scope")
	searchLogsSchema      = mustOutputSchema[SearchLogsOut]()
	failedCronsSchema     = mustOutputSchema[FailedCronsOut]()
	getEvidenceSchema     = mustOutputSchema[GetEvidenceOut]()

	// The scoped schemas serve a configuration with a host or a group.
	scopedCapabilitiesSchema    = mustOutputSchema[CapabilitiesOut]()
	scopedListServicesSchema    = mustOutputSchema[ListServicesOut]()
	scopedIncidentContextSchema = scopedIncidentSchema()
)

// withoutProperties removes the optional scope properties from a schema.
func withoutProperties(schema *jsonschema.Schema, names ...string) *jsonschema.Schema {
	for _, name := range names {
		delete(schema.Properties, name)
		schema.PropertyOrder = slices.DeleteFunc(schema.PropertyOrder, func(property string) bool { return property == name })
	}
	return schema
}

// scopedIncidentSchema adds the closed vocabularies of a scope response.
func scopedIncidentSchema() *jsonschema.Schema {
	schema := mustOutputSchema[IncidentContextOut]()
	member := schema.Properties["scope"].Properties["members"].Items
	for _, reason := range []*jsonschema.Schema{schema.Properties["reason"], member.Properties["reason"]} {
		reason.Enum = append(reason.Enum, stringEnum(evidence.ScopeReasonEmpty,
			evidence.ScopeReasonMemberLimit, evidence.ScopeReasonUnresolvedMember)...)
	}
	member.Properties["outcome"].Enum = stringEnum(evidence.ScopeOutcomeOK, evidence.ScopeOutcomeNoEvidence,
		evidence.ScopeOutcomePartial, evidence.ScopeOutcomeFailed, evidence.ScopeOutcomeNoBoundSources,
		evidence.ScopeOutcomeUnresolved, evidence.ScopeOutcomeOmitted)
	return schema
}

func mustOutputSchema[T any]() *jsonschema.Schema {
	options := &jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{
		reflect.TypeFor[evidence.Kind]():        {Type: "string", Enum: evidenceKindEnum()},
		reflect.TypeFor[evidence.SourceKind]():  {Type: "string", Enum: sourceKindEnum()},
		reflect.TypeFor[evidence.Severity]():    {Type: "string", Enum: severityEnum()},
		reflect.TypeFor[evidence.Freshness]():   {Type: "string", Enum: freshnessEnum()},
		reflect.TypeFor[evidence.TimeQuality](): {Type: "string", Enum: timeQualityEnum()},
		reflect.TypeFor[registry.Coverage]():    coverageSchema(),
	}}
	schema, err := jsonschema.For[T](options)
	if err != nil {
		panic("output schema: " + err.Error())
	}
	applyStatusEnum(schema)
	return schema
}

// reasonCodes lists every reason that an outcome of a successful response can
// report. The enum and the reason codes in the adapters stay in step through
// the reason code test.
var reasonCodes = []string{
	"empty_result", "no_binding", "unmatched_binding", "unsupported_history",
	"partial_invalid_records", "truncated", "timeout", "canceled",
	"upstream_error", "authentication_failed", "not_queried_by_tool",
	"unknown_history_coverage", "partial_fetch", "missing_identity",
	"omitted_checks", "ambiguous_binding", "outside_registry_scope",
	"retention_limited", "status_filter_no_match", "identity_unverified",
	"request_budget_exceeded", "source_concurrency_limited", "retry_exhausted",
	"no_bound_sources", "mixed_page_age", "pagination_overlap",
	"pagination_unverified", "invalid_binding", "invalid_window",
}

// applyStatusEnum marks the source outcome status as a closed vocabulary.
func applyStatusEnum(schema *jsonschema.Schema) {
	if schema == nil {
		return
	}
	for name, property := range schema.Properties {
		switch name {
		case "status":
			property.Enum = stringEnum("ok", "error", "skipped", "timeout", "absent", "canceled")
		case "reason":
			property.Enum = stringEnum(append([]string{""}, reasonCodes...)...)
		case "coverage_reason":
			property.Enum = stringEnum("",
				evidence.CoverageReasonSourceFailed,
				evidence.CoverageReasonUnsupportedHistory,
				evidence.CoverageReasonRetentionLimited,
				evidence.CoverageReasonUnknownHistory,
				evidence.CoverageReasonTruncated,
				evidence.CoverageReasonMissingTimestamps,
				evidence.CoverageReasonEmptyResult,
				evidence.CoverageReasonSourcePartial,
				evidence.CoverageReasonDistinctInstants)
		case "cache_state":
			property.Enum = stringEnum("", "hit", "miss", "mixed", "coalesced", "disabled")
		}
		applyStatusEnum(property)
	}
	applyStatusEnum(schema.Items)
	for _, definition := range schema.Defs {
		applyStatusEnum(definition)
	}
	for _, definition := range schema.Definitions {
		applyStatusEnum(definition)
	}
}

// sourceKindEnum gives the registered source kinds in catalog order.
func sourceKindEnum() []any {
	names := builtinCatalog().Names()
	values := make([]string, 0, len(names))
	for _, name := range names {
		values = append(values, string(name))
	}
	return stringEnum(values...)
}

// coverageSchema gives the per-kind coverage flags in catalog order. A new
// kind appears here without a schema edit. It is optional, because a service
// names it only with a configured source.
func coverageSchema() *jsonschema.Schema {
	kinds := builtinCatalog().Kinds()
	properties := make(map[string]*jsonschema.Schema, len(kinds))
	order := make([]string, 0, len(kinds))
	var required []string
	for _, kind := range kinds {
		name := string(kind.Name)
		properties[name] = &jsonschema.Schema{Type: "boolean"}
		order = append(order, name)
		if kind.AlwaysReported {
			required = append(required, name)
		}
	}
	return &jsonschema.Schema{
		Type:                 "object",
		Properties:           properties,
		Required:             required,
		PropertyOrder:        order,
		AdditionalProperties: &jsonschema.Schema{Not: &jsonschema.Schema{}},
	}
}

func evidenceKindEnum() []any {
	return stringEnum(string(evidence.KindEndpointCheck),
		string(evidence.KindContainer), string(evidence.KindLogLine),
		string(evidence.KindCronCheck), string(evidence.KindMetricSample),
		string(evidence.KindNotification), string(evidence.KindAlertState),
		string(evidence.KindEvent), string(evidence.KindResourceState))
}

func severityEnum() []any {
	return stringEnum(string(evidence.SeverityInfo), string(evidence.SeverityWarning),
		string(evidence.SeverityError), string(evidence.SeverityCritical),
		string(evidence.SeverityUnknown))
}

func freshnessEnum() []any {
	return stringEnum(string(evidence.FreshnessLive), string(evidence.FreshnessRecent),
		string(evidence.FreshnessStale), string(evidence.FreshnessUnknown),
		string(evidence.FreshnessCached), string(evidence.FreshnessMissing))
}

func timeQualityEnum() []any {
	return stringEnum(string(evidence.TimeQualityExact), string(evidence.TimeQualityLowConfidence),
		string(evidence.TimeQualityCollectionDerived), string(evidence.TimeQualityMissing))
}

func stringEnum(values ...string) []any {
	enum := make([]any, len(values))
	for index, value := range values {
		enum[index] = value
	}
	return enum
}
