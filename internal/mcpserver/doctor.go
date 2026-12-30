package mcpserver

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/version"
)

const maxDoctorBindings = 100

// DoctorBinding gives one service binding that the doctor checked.
type DoctorBinding struct {
	ServiceID string `json:"service_id"`
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
	Error     string `json:"error,omitempty"`
	Complete  bool   `json:"complete"`
	ItemCount int    `json:"item_count"`
}

// DoctorRecommendation gives one non-blocking limit recommendation with its
// measured input. A recommendation never changes the configuration and never
// affects the exit code.
type DoctorRecommendation struct {
	Code     string `json:"code"`
	Text     string `json:"text"`
	Measured string `json:"measured"`
}

// DoctorSource gives the state of one configured source.
type DoctorSource struct {
	Name            string          `json:"name"`
	Kind            string          `json:"kind"`
	Status          string          `json:"status"`
	Reason          string          `json:"reason,omitempty"`
	Error           string          `json:"error,omitempty"`
	Complete        bool            `json:"complete"`
	Capabilities    []string        `json:"capabilities"`
	Bindings        []DoctorBinding `json:"bindings"`
	OmittedBindings int             `json:"omitted_bindings,omitempty"`
	// UpstreamVersion reports the opt-in version check of the source. It is
	// nil when the source sets no version_route. The check is additional
	// information: it does not change the source status or the completeness.
	UpstreamVersion *DoctorVersion `json:"upstream_version,omitempty"`
}

// DoctorReport is the machine-readable result of a network diagnostic.
type DoctorReport struct {
	Version         string                 `json:"version"`
	Transport       string                 `json:"transport"`
	ReadOnly        bool                   `json:"readonly"`
	ServicesCount   int                    `json:"services_count"`
	Complete        bool                   `json:"complete"`
	Sources         []DoctorSource         `json:"sources"`
	Warnings        []string               `json:"warnings,omitempty"`
	Recommendations []DoctorRecommendation `json:"recommendations,omitempty"`
}

// Doctor checks source reachability, decoding, and configured bindings.
// It uses the same locked HTTP client and collectors as the MCP tools.
func (a *App) Doctor(ctx context.Context) DoctorReport {
	timeout := a.Cfg.Limits.TotalTimeout
	if timeout < 30*time.Second {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	now := time.Now().UTC()
	windowStart := now.Add(-5 * time.Minute)
	names := make([]string, 0, len(a.Cfg.Sources))
	byName := make(map[string]*DoctorSource, len(a.Cfg.Sources))
	for name, source := range a.Cfg.Sources {
		names = append(names, name)
		byName[name] = &DoctorSource{
			Name:         name,
			Kind:         source.Kind,
			Status:       "unbound",
			Complete:     true,
			Capabilities: a.kindCapabilities(source.Kind),
			Bindings:     []DoctorBinding{},
		}
	}
	sort.Strings(names)

	var mu sync.Mutex
	services := make(chan config.Service)
	var wg sync.WaitGroup
	maxWorkers := a.maxCollectors()
	workers := len(a.Cfg.Services)
	if workers > maxWorkers {
		workers = maxWorkers
	}
	// Every service enters the queue when the run starts. The queue wait of
	// one service is the time from the run start to its pickup by a worker,
	// so the recorder measures the wait that max_concurrent_sources bounds.
	// The channel is unbuffered and the dispatch is serial, so a timestamp
	// taken at the send or at the receive would measure only the gap between
	// two pickups and hide the backlog.
	submittedAt := time.Now()
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for service := range services {
				a.Metrics.RecordQueueWait(time.Since(submittedAt))
				for _, kindName := range service.Sources.KindNames() {
					kind, ok := a.catalog.Lookup(evidence.SourceKind(kindName))
					if !ok {
						continue
					}
					binding := service.Sources.Binding(kindName)
					// No item limit: a limit of one would report a healthy
					// binding with two items as truncated.
					window := registry.Window{Start: windowStart, End: now}
					a.doctorBinding(ctx, &mu, byName, binding.SourceName(), service.ID, func(ctx context.Context) (evidence.SourceOutcome, []evidence.Item) {
						return kind.Collector.Doctor()(ctx, a, service.ID, binding, window)
					})
				}
			}
		}()
	}
	for _, service := range a.Cfg.Services {
		services <- service
	}
	close(services)
	wg.Wait()

	// The version check runs one opt-in read per source that sets
	// version_route, bound or unbound. The source retry policy can repeat
	// the GET of a read. The phase builds its own worker pool with the same
	// cap as the binding phase.
	versionNames := make([]string, 0, len(names))
	for _, name := range names {
		if a.Cfg.Sources[name].VersionRoute != "" {
			versionNames = append(versionNames, name)
		}
	}
	if len(versionNames) > 0 {
		var vwg sync.WaitGroup
		versions := make(chan string)
		vworkers := len(versionNames)
		if vworkers > maxWorkers {
			vworkers = maxWorkers
		}
		for worker := 0; worker < vworkers; worker++ {
			vwg.Add(1)
			go func() {
				defer vwg.Done()
				for name := range versions {
					result := a.checkSourceVersion(ctx, name, a.Cfg.Sources[name])
					mu.Lock()
					byName[name].UpstreamVersion = &result
					mu.Unlock()
				}
			}()
		}
		for _, name := range versionNames {
			versions <- name
		}
		close(versions)
		vwg.Wait()
	}

	report := DoctorReport{
		Version:       version.Version,
		Transport:     "stdio",
		ReadOnly:      true,
		ServicesCount: a.Registry.Len(),
		Complete:      true,
		Sources:       make([]DoctorSource, 0, len(names)),
	}
	for _, name := range names {
		source := byName[name]
		sort.Slice(source.Bindings, func(i, j int) bool {
			return source.Bindings[i].ServiceID < source.Bindings[j].ServiceID
		})
		if len(source.Bindings) > maxDoctorBindings {
			source.OmittedBindings = len(source.Bindings) - maxDoctorBindings
			source.Bindings = source.Bindings[:maxDoctorBindings]
			report.Warnings = append(report.Warnings,
				fmt.Sprintf("source %s has %d more bindings than the doctor output limit", name, source.OmittedBindings))
		}
		switch source.Status {
		case "ok":
			source.Complete = true
		case "unbound":
			source.Complete = true
			report.Warnings = append(report.Warnings,
				"source "+name+" has no service binding; no binding request was made")
		default:
			source.Complete = false
			report.Complete = false
		}
		report.Sources = append(report.Sources, *source)
	}
	report.Recommendations = a.doctorRecommendations()
	return report
}

// doctorRecommendations derives non-blocking limit recommendations from the
// process-local metrics of this doctor run. Each recommendation names its
// measured input. The recommendations never change the configuration and never
// affect the exit code.
func (a *App) doctorRecommendations() []DoctorRecommendation {
	snap := a.Metrics.Snapshot()
	var out []DoctorRecommendation
	maxSources := a.maxCollectors()

	// Queue wait: services waited for a collection slot. The doctor runs one
	// service per worker, so a raise of max_concurrent_sources shortens the
	// wait only while the configured value is below the service count. The
	// source count is the wrong population: one source can carry many
	// services, and a service with many kinds still occupies one worker. The
	// target clamps at the largest accepted value, so the recommendation
	// names a reachable limit.
	if snap.QueueWaits > 0 && snap.QueueWaitMS > 0 {
		avgWaitMS := snap.QueueWaitMS / snap.QueueWaits
		services := len(a.Cfg.Services)
		target := services
		if target > config.MaxMaxConcurrentSources {
			target = config.MaxMaxConcurrentSources
		}
		if avgWaitMS >= 50 && maxSources < target {
			out = append(out, DoctorRecommendation{
				Code: "raise_max_concurrent_sources",
				Text: fmt.Sprintf("Services waited for a collection slot. Raise limits.max_concurrent_sources from %d toward %d to shorten the queue.", maxSources, target),
				Measured: fmt.Sprintf("queue_waits=%d queue_wait_ms_total=%d avg_wait_ms=%d max_concurrent_sources=%d services=%d",
					snap.QueueWaits, snap.QueueWaitMS, avgWaitMS, maxSources, services),
			})
		}
	}

	// Timeouts: a source read reached a deadline. The counter counts every
	// cause, so the text names the limit that each cause needs.
	if snap.Timeouts > 0 {
		out = append(out, DoctorRecommendation{
			Code: "raise_per_source_timeout",
			Text: fmt.Sprintf("Some source reads reached a deadline. If the upstream is slow but reachable, raise limits.per_source_timeout from %s. If limits.total_timeout cut the read, raise it. If a source in-flight ceiling held the read, raise limits.max_concurrent_source_requests.", a.Cfg.Limits.PerSourceTimeout),
			Measured: fmt.Sprintf("timeouts=%d per_source_timeout=%s total_timeout=%s max_concurrent_source_requests=%d",
				snap.Timeouts, a.Cfg.Limits.PerSourceTimeout, a.Cfg.Limits.TotalTimeout, a.Cfg.Limits.MaxConcurrentSourceRequests),
		})
	}

	// Budget rejections: a source rate or concurrency limit refused a request,
	// or the tool call budget refused a call. The per-source rows name the
	// source refusals. The remainder of the global counter is the tool budget.
	if snap.BudgetRejections > 0 {
		var sourceRejections uint64
		for _, src := range snap.Sources {
			sourceRejections += src.BudgetRejections
			if src.BudgetRejections == 0 {
				continue
			}
			out = append(out, DoctorRecommendation{
				Code: "raise_source_limits",
				Text: fmt.Sprintf("Source %s exhausted its request budget. Raise max_requests_per_minute or max_concurrent_requests for this source, or the global limits.max_source_requests_per_minute and limits.max_concurrent_source_requests.", src.Name),
				Measured: fmt.Sprintf("source=%s budget_rejections=%d max_source_requests_per_minute=%d max_concurrent_source_requests=%d",
					src.Name, src.BudgetRejections, a.Cfg.Limits.MaxSourceRequestsPerMinute, a.Cfg.Limits.MaxConcurrentSourceRequests),
			})
		}
		if toolRejections := snap.BudgetRejections - sourceRejections; toolRejections > 0 {
			out = append(out, DoctorRecommendation{
				Code: "raise_tool_budget",
				Text: "The tool call budget refused calls. Raise limits.max_tool_calls_per_minute or limits.max_concurrent_tools if the client needs more calls.",
				Measured: fmt.Sprintf("tool_budget_rejections=%d max_tool_calls_per_minute=%d max_concurrent_tools=%d",
					toolRejections, a.Cfg.Limits.MaxToolCallsPerMinute, a.Cfg.Limits.MaxConcurrentTools),
			})
		}
	}

	// Retries: a retry policy repeated a request. Frequent retries can indicate
	// a slow or unstable upstream.
	if snap.Retries > 0 {
		out = append(out, DoctorRecommendation{
			Code:     "review_retry_policy",
			Text:     "Some source reads repeated a request under the retry policy. Review the retry block of the affected sources and the upstream stability.",
			Measured: fmt.Sprintf("retries=%d", snap.Retries),
		})
	}

	return out
}

func (a *App) doctorBinding(ctx context.Context, mu *sync.Mutex, byName map[string]*DoctorSource, sourceName, serviceID string, collect func(context.Context) (evidence.SourceOutcome, []evidence.Item)) {
	outcome, _ := collect(ctx)
	mu.Lock()
	defer mu.Unlock()
	source := byName[sourceName]
	if source == nil {
		return
	}
	binding := DoctorBinding{
		ServiceID: serviceID,
		Status:    outcome.Status,
		Reason:    outcome.Reason,
		Error:     outcome.Error,
		Complete:  outcome.Complete,
		ItemCount: outcome.ItemCount,
	}
	source.Bindings = append(source.Bindings, binding)
	aggregateDoctorSource(source)
}

// aggregateDoctorSource derives the source row from every collected binding.
// The worst diagnostic status wins. Equal statuses use the reason code and
// then the service ID, so worker completion order cannot change the row.
func aggregateDoctorSource(source *DoctorSource) {
	source.Status = "unbound"
	source.Reason = ""
	source.Error = ""
	if len(source.Bindings) == 0 {
		return
	}
	ordered := append([]DoctorBinding(nil), source.Bindings...)
	sort.SliceStable(ordered, func(i, j int) bool {
		left := doctorStatusRanks[doctorStatusForBinding(ordered[i].Status, ordered[i].Complete)]
		right := doctorStatusRanks[doctorStatusForBinding(ordered[j].Status, ordered[j].Complete)]
		if left != right {
			return left > right
		}
		if ordered[i].Reason != ordered[j].Reason {
			return ordered[i].Reason < ordered[j].Reason
		}
		return ordered[i].ServiceID < ordered[j].ServiceID
	})
	worst := ordered[0]
	source.Status = doctorStatusForBinding(worst.Status, worst.Complete)
	source.Reason = worst.Reason
	source.Error = worst.Error
}

func doctorStatusForBinding(status string, complete bool) string {
	switch status {
	case "ok":
		if complete {
			return "ok"
		}
		return "partial"
	case "timeout":
		return "timeout"
	case "canceled":
		return "canceled"
	default:
		return "error"
	}
}

var doctorStatusRanks = map[string]int{
	"unbound":  0,
	"ok":       1,
	"partial":  2,
	"canceled": 3,
	"timeout":  4,
	"error":    5,
}

// kindCapabilities returns the advertised capabilities of one source kind.
// An unregistered kind reports none, so the doctor cannot invent a capability.
func (a *App) kindCapabilities(kindName string) []string {
	kind, ok := a.catalog.Lookup(evidence.SourceKind(kindName))
	if !ok {
		return []string{}
	}
	return append([]string{}, kind.Capabilities...)
}

// DoctorSummary gives one short human-readable line for a report.
func DoctorSummary(report DoctorReport) string {
	counts := map[string]int{}
	for _, source := range report.Sources {
		counts[source.Status]++
	}
	parts := make([]string, 0, 6)
	for _, status := range []string{"ok", "partial", "unbound", "canceled", "timeout", "error"} {
		if counts[status] > 0 {
			parts = append(parts, status+"="+strconv.Itoa(counts[status]))
		}
	}
	return "doctor: " + strconv.Itoa(len(report.Sources)) + " source(s), " + strings.Join(parts, " ")
}
