// Package registry holds service identities and the descriptor of every
// source kind. All packages derive per-kind behaviour from one descriptor.
package registry

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// Tool names one MCP tool that reads a source kind.
type Tool string

const (
	ToolServiceStatus   Tool = "service_status"
	ToolIncidentContext Tool = "incident_context"
	ToolFailedCrons     Tool = "failed_crons"
	ToolSearchLogs      Tool = "search_logs"
)

// AdapterEnv holds what a kind needs to build its client.
type AdapterEnv struct {
	HTTP     *httpx.LockedClient
	DestName string
	Headers  map[string]string
	Redact   *redaction.Engine
	Source   config.Source
	Limits   config.Limits
}

// Factory builds the client of one configured source.
type Factory func(AdapterEnv) (any, error)

// Window describes one collection request.
type Window struct {
	Start time.Time
	End   time.Time
	Limit int
	// LogLimit bounds the log lines that a log read returns.
	LogLimit int
	Text     string
	Regex    string
	// FailedOnly asks for failed jobs only. The failed_crons tool sets it for
	// one service.
	FailedOnly bool
}

// Host gives a kind the runtime that it needs. The MCP server implements it.
type Host interface {
	// Adapters gives the clients of one kind by source name.
	Adapters(kind evidence.SourceKind) map[string]any
	// Limits gives the effective limits.
	Limits() config.Limits
	// RunSource applies the source deadline and the per-source accounting
	// around one collection. The HTTP client applies the request limits.
	RunSource(ctx context.Context, sourceName string, kind evidence.SourceKind,
		fn func(context.Context) ([]evidence.Item, error)) (evidence.SourceOutcome, []evidence.Item)
}

// ReadFunc reads one binding. It keeps the source outcome rules of the
// adapter, including every partial and missing-data state.
type ReadFunc func(ctx context.Context, host Host, serviceID string, binding config.Binding, window Window) (evidence.SourceOutcome, []evidence.Item)

// CronsFunc reads the failed cron checks of every registered binding. The last
// result reports a configured source that no service binds.
type CronsFunc func(ctx context.Context, host Host, services []config.Service, window Window) ([]evidence.SourceOutcome, []evidence.Item, bool)

// Collector holds the read functions of one kind. Catalog.Validate refuses a
// declared tool without its read function.
type Collector struct {
	// Snapshot reads the current state for service_status. It gets no window.
	Snapshot ReadFunc
	// Window reads a time window for incident_context, and for failed_crons
	// with a service_id.
	Window ReadFunc
	// Logs reads the log lines for search_logs.
	Logs ReadFunc
	// Crons reads every registered binding for failed_crons.
	Crons CronsFunc
	// Diagnostic checks one binding for the doctor. The doctor uses Snapshot,
	// then Window, when this function is nil.
	Diagnostic ReadFunc
}

// Doctor gives the read function that checks one binding.
func (c Collector) Doctor() ReadFunc {
	switch {
	case c.Diagnostic != nil:
		return c.Diagnostic
	case c.Snapshot != nil:
		return c.Snapshot
	default:
		return c.Window
	}
}

// missingReads names the read functions that the tool needs and that the
// collector does not have.
func (c Collector) missingReads(tool Tool) []string {
	var missing []string
	need := func(name string, present bool) {
		if !present {
			missing = append(missing, name)
		}
	}
	switch tool {
	case ToolServiceStatus:
		need("Snapshot", c.Snapshot != nil)
	case ToolIncidentContext:
		need("Window", c.Window != nil)
	case ToolFailedCrons:
		need("Window", c.Window != nil)
		need("Crons", c.Crons != nil)
	case ToolSearchLogs:
		need("Logs", c.Logs != nil)
	}
	return missing
}

// Kind describes one source kind. Every registration point of the program
// derives from this record.
type Kind struct {
	// Name is the configuration kind and the evidence source name.
	Name evidence.SourceKind
	// AlwaysReported keeps the kind in every per-service output, also without a
	// configured source. Only the kinds of the first release set it, so that
	// their output stays compatible. Do not set it for a new kind.
	AlwaysReported bool
	// InstanceClock tells that one configured instance dates its records itself.
	// Two reads of that instance then share one clock. Leave it false when the
	// client of the instance dates the records.
	InstanceClock bool
	// Tools lists the MCP tools that read this kind.
	Tools []Tool
	// SummarySeverities lists the severities that the factual summary counts
	// for this kind.
	SummarySeverities []evidence.Severity
	// Capabilities lists the doctor capability words of the kind.
	Capabilities []string
	// Feature is the evidence_capabilities feature word of the kind. The word
	// equals the kind name, so that the list holds one word for each kind and a
	// client that reads only `features` sees every kind. The `adapter_kinds`
	// field stays the only list of kinds.
	Feature string
	// CompatibilityNote describes the read route of the kind.
	CompatibilityNote string
	// AttributeSchemas gives the versioned attribute contract of each evidence
	// kind that the adapter emits. Validate refuses a kind without it. At
	// collection, an evidence kind without a schema fails closed: every
	// attribute is omitted and counted in Item.AttributesOmitted.
	AttributeSchemas map[evidence.Kind]evidence.AttributeSchema
	// Binding decodes and validates the service binding of the kind. Its rank
	// orders the kind in every output.
	Binding config.BindingCodec
	// NewAdapter builds the client of one configured source.
	NewAdapter Factory
	// Collector holds the read functions of the kind.
	Collector Collector
}

// Supports reports whether the kind serves a tool.
func (k Kind) Supports(tool Tool) bool {
	for _, candidate := range k.Tools {
		if candidate == tool {
			return true
		}
	}
	return false
}

// CountsSeverity reports whether the factual summary counts the severity for
// this kind.
func (k Kind) CountsSeverity(severity evidence.Severity) bool {
	for _, candidate := range k.SummarySeverities {
		if candidate == severity {
			return true
		}
	}
	return false
}

// Catalog is an immutable ordered set of source kinds.
type Catalog struct {
	kinds  []Kind
	byName map[evidence.SourceKind]Kind
}

// NewCatalog indexes the descriptors and puts them in rank order. Call
// Validate to check a descriptor set before use.
func NewCatalog(kinds ...Kind) *Catalog {
	cat := &Catalog{
		kinds:  make([]Kind, 0, len(kinds)),
		byName: make(map[evidence.SourceKind]Kind, len(kinds)),
	}
	for _, kind := range kinds {
		// Keep a duplicate, so that Validate can refuse it.
		cat.byName[kind.Name] = kind
		cat.kinds = append(cat.kinds, kind)
	}
	sort.SliceStable(cat.kinds, func(i, j int) bool {
		if cat.kinds[i].Binding.Rank != cat.kinds[j].Binding.Rank {
			return cat.kinds[i].Binding.Rank < cat.kinds[j].Binding.Rank
		}
		return cat.kinds[i].Name < cat.kinds[j].Name
	})
	return cat
}

// Validate reports every problem of the registered descriptors. A new kind
// fails here when it misses a name, a tool, a capability, a binding codec, an
// adapter factory, or a collector.
func (c *Catalog) Validate() error {
	if c == nil {
		return fmt.Errorf("source kind descriptor: catalog is nil")
	}
	var problems []string
	seen := make(map[evidence.SourceKind]Kind, len(c.kinds))
	for _, kind := range c.kinds {
		problems = append(problems, descriptorProblems(kind, seen)...)
		seen[kind.Name] = kind
	}
	if len(problems) > 0 {
		return fmt.Errorf("source kind descriptor: %s", strings.Join(problems, "; "))
	}
	return nil
}

// descriptorProblems gives the problems of one descriptor.
func descriptorProblems(kind Kind, seen map[evidence.SourceKind]Kind) []string {
	name := string(kind.Name)
	var problems []string
	if strings.TrimSpace(name) == "" {
		problems = append(problems, "kind name is empty")
		return problems
	}
	if !kindNameRegexp.MatchString(name) {
		problems = append(problems, fmt.Sprintf("kind %q must match %s", name, kindNameRegexp.String()))
	}
	if _, dup := seen[kind.Name]; dup {
		problems = append(problems, fmt.Sprintf("kind %q is registered twice", name))
	}
	if kind.Binding.Kind == name && kind.Binding.Rank <= 0 {
		problems = append(problems, fmt.Sprintf("kind %q needs a positive rank", name))
	}
	if len(kind.Tools) == 0 {
		problems = append(problems, fmt.Sprintf("kind %q declares no tool", name))
	}
	for _, tool := range kind.Tools {
		switch tool {
		case ToolServiceStatus, ToolIncidentContext, ToolFailedCrons, ToolSearchLogs:
		default:
			problems = append(problems, fmt.Sprintf("kind %q declares unknown tool %q", name, tool))
		}
		for _, read := range kind.Collector.missingReads(tool) {
			problems = append(problems, fmt.Sprintf("kind %q declares %s without the collector function %s", name, tool, read))
		}
	}
	if len(kind.Capabilities) == 0 {
		problems = append(problems, fmt.Sprintf("kind %q declares no capability", name))
	}
	if strings.TrimSpace(kind.Feature) == "" {
		problems = append(problems, fmt.Sprintf("kind %q has no feature word: set Feature to the kind name", name))
	}
	if len(kind.SummarySeverities) == 0 {
		problems = append(problems, fmt.Sprintf("kind %q declares no summary severity", name))
	}
	for _, severity := range kind.SummarySeverities {
		switch severity {
		case evidence.SeverityInfo, evidence.SeverityWarning, evidence.SeverityError,
			evidence.SeverityCritical, evidence.SeverityUnknown:
		default:
			problems = append(problems, fmt.Sprintf("kind %q declares unknown severity %q", name, severity))
		}
	}
	if kind.NewAdapter == nil {
		problems = append(problems, fmt.Sprintf("kind %q has no adapter factory", name))
	}
	if kind.AttributeSchemas == nil {
		problems = append(problems, fmt.Sprintf("kind %q has no attribute schema", name))
	}
	for evidenceKind, schema := range kind.AttributeSchemas {
		if schema.Version != evidence.AttributeSchemaVersion {
			problems = append(problems, fmt.Sprintf("kind %q attribute schema for %s has version %d, want %d",
				name, evidenceKind, schema.Version, evidence.AttributeSchemaVersion))
		}
	}
	if kind.Collector.Doctor() == nil {
		problems = append(problems, fmt.Sprintf("kind %q has no collector function for the doctor", name))
	}
	if kind.Binding.Kind != name {
		problems = append(problems, fmt.Sprintf("kind %q has no binding codec", name))
	} else if kind.Binding.NewFileBinding == nil || kind.Binding.Validate == nil {
		problems = append(problems, fmt.Sprintf("kind %q has an incomplete binding codec", name))
	}
	return problems
}

// Kinds gives the descriptors in rank order.
func (c *Catalog) Kinds() []Kind {
	if c == nil {
		return nil
	}
	return append([]Kind(nil), c.kinds...)
}

// Reported gives the kinds that the per-service outputs name: each kind that is
// always reported, and each kind with a configured source. A kind that the
// operator does not use therefore adds no absent row.
func (c *Catalog) Reported(sources map[string]config.Source) *Catalog {
	configured := make(map[string]bool, len(sources))
	for _, source := range sources {
		configured[source.Kind] = true
	}
	var kinds []Kind
	for _, kind := range c.Kinds() {
		if kind.AlwaysReported || configured[string(kind.Name)] {
			kinds = append(kinds, kind)
		}
	}
	return NewCatalog(kinds...)
}

// Lookup gives the descriptor of one kind.
func (c *Catalog) Lookup(name evidence.SourceKind) (Kind, bool) {
	if c == nil {
		return Kind{}, false
	}
	kind, ok := c.byName[name]
	return kind, ok
}

// Names gives the kind names in rank order.
func (c *Catalog) Names() []evidence.SourceKind {
	names := make([]evidence.SourceKind, 0, len(c.kinds))
	for _, kind := range c.kinds {
		names = append(names, kind.Name)
	}
	return names
}

// WithTool gives the kinds that serve a tool, in rank order.
func (c *Catalog) WithTool(tool Tool) []Kind {
	var out []Kind
	for _, kind := range c.kinds {
		if kind.Supports(tool) {
			out = append(out, kind)
		}
	}
	return out
}

// KindCount is one factual summary count.
type KindCount struct {
	// Name is the evidence source name.
	Name evidence.SourceKind
	// Count is the number of matching items.
	Count int
}

// SeverityCounts counts the items that the summary reports, per kind, in rank
// order. A kind without a matching item is absent from the result.
func (c *Catalog) SeverityCounts(items []evidence.Item) []KindCount {
	counts := make(map[evidence.SourceKind]int, len(c.kinds))
	for _, item := range items {
		if kind, ok := c.Lookup(item.Source); ok && kind.CountsSeverity(item.Severity) {
			counts[item.Source]++
		}
	}
	out := make([]KindCount, 0, len(counts))
	for _, kind := range c.kinds {
		if count := counts[kind.Name]; count > 0 {
			out = append(out, KindCount{Name: kind.Name, Count: count})
		}
	}
	return out
}
