// Package mcpserver gives access to MCP tools through stdio.
package mcpserver

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/metrics"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/version"
)

const (
	serverName = "homelab-evidence-mcp"
)

// The tool descriptions name no source list. A behaviour that holds for every
// bound source stays true when a kind is added, and a closed list makes a
// model under-read the response.
const (
	serviceStatusDescription         = "Get a multi-source status snapshot for one service_id. The tool reads every bound source that serves it, and the sources array names each one. A source kind that does not serve the tool is reported as skipped. When has_more is true, pass next_cursor as the cursor argument to read the next page."
	searchLogsDescription            = "Examine the logs of a service_id. The tool reads every bound log source, and the source and sources fields name each one. Use the optional text and regex filters. A server-side filter runs upstream. A source that filters one bounded page after redaction reports complete as false when more records exist. The configuration supplies the selector, the index, the query, and the fields. The caller cannot change them. When has_more is true, pass next_cursor as the cursor argument to read the next page."
	failedCronsDescription           = "Give the failed checks of every bound source that serves it: a check in a current state of down, grace, or paused, and a failed task that started in the window. The tool does not include ping URLs. When has_more is true, pass next_cursor as the cursor argument to read the next page."
	incidentContextDescription       = "Collect a multi-source evidence timeline for a service_id with the limit from the configuration. Use compact mode to reserve one item per source and enforce the response byte budget. The correlation does not identify a root cause. When has_more is true, pass next_cursor as the cursor argument to read the next page."
	scopedIncidentContextDescription = "Collect a multi-source evidence timeline for exactly one scope: a service_id, a host_id, or a dependency group_id, with the limit from the configuration. A host or a group reads its configured member services. The membership and the shared dependency are configuration, not observations. Use compact mode to reserve one item per source and enforce the response byte budget. The correlation does not identify a root cause. When has_more is true, pass next_cursor as the cursor argument to read the next page. A host or group call refuses the cursor argument."
	// serviceStatusNote states the snapshot limit without a source list.
	serviceStatusNote = "This response is a snapshot. The tool reads each bound source that serves it, and the sources array names each one. A source kind that does not serve the tool is reported as skipped. The response can contain zero checks in a failure state. This condition does not prove health for sources without configuration."
)

var (
	hintTrue  = true
	hintFalse = false
)

func readOnlyAnns(openWorld bool) *mcp.ToolAnnotations {
	ann := &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true}
	if openWorld {
		ann.OpenWorldHint = &hintTrue
	} else {
		ann.OpenWorldHint = &hintFalse
	}
	return ann
}

// App holds runtime dependencies.
type App struct {
	Cfg      *config.Config
	Registry *registry.Registry
	HTTP     *httpx.LockedClient
	// SourceClients holds clients with per-source CA trust, address policy, or
	// a client certificate.
	SourceClients []*httpx.LockedClient
	// SourceCacheBudget is shared by every source client in this App.
	SourceCacheBudget *httpx.CacheBudget
	Redact            *redaction.Engine
	Cache             *evidence.Cache
	// Journal is the optional in-memory transition journal. It is nil when
	// the configuration disables it.
	Journal *evidence.Journal
	Audit   *audit.Logger
	Log     *slog.Logger
	// Metrics holds the process-local runtime counters.
	Metrics *metrics.Recorder

	catalog *registry.Catalog
	// reported holds the kinds that the per-service outputs name.
	reported *registry.Catalog
	// clients holds the adapter of each configured source by kind and name.
	clients map[evidence.SourceKind]map[string]any
	// httpBySource gives the locked HTTP client of each configured source by
	// name. A source with an isolated client keeps that client here.
	httpBySource map[string]*httpx.LockedClient
	// headersBySource gives the request headers of each configured source by
	// name, including the resolved credential headers. The doctor version
	// check reuses them, so the version request keeps the credential scope.
	headersBySource map[string]map[string]string

	budget *toolBudget
	// cursors holds the page store for truncated evidence pagination.
	cursors *cursorStore
	// configRev is a stable hash of the security-relevant configuration. A
	// cursor binds to it, so a cursor cannot outlive a configuration change.
	configRev string
}

// maxCollectors gives the collection goroutine bound of one tool call or
// doctor run. It is not a source limit: each source enforces its own rate and
// in-flight ceiling in httpx.
func (a *App) maxCollectors() int {
	if a.Cfg.Limits.MaxConcurrentSources <= 0 {
		return config.DefaultMaxConcurrentSources
	}
	return a.Cfg.Limits.MaxConcurrentSources
}

// Adapters gives the clients of one kind by source name.
func (a *App) Adapters(kind evidence.SourceKind) map[string]any {
	return a.clients[kind]
}

// Limits gives the effective limits.
func (a *App) Limits() config.Limits { return a.Cfg.Limits }

// effectiveCacheTTL resolves the source response cache TTL of one source. A
// parsed Source carries the effective value and CacheTTLSet. A manually built
// Source leaves CacheTTLSet false, and the effective TTL then inherits the
// global value, because the zero value of CacheTTL must not read as an
// explicit disable.
func effectiveCacheTTL(cfg *config.Config, src config.Source) time.Duration {
	if src.CacheTTLSet {
		return src.CacheTTL
	}
	return cfg.Limits.SourceCacheTTL
}

// effectiveThresholds resolves the freshness thresholds of one source. A
// parsed Source carries resolved thresholds. A manually built Source can name
// a profile without resolved thresholds, or leave both at their zero value.
// The resolution falls back to the global thresholds and then to the normal
// profile, so the effective value never stays zero.
func (a *App) effectiveThresholds(sourceName string) evidence.FreshnessThresholds {
	thresholds := a.Cfg.Limits.FreshnessThresholds
	if src, ok := a.Cfg.Sources[sourceName]; ok {
		if src.FreshnessThresholds.LiveMaxAge > 0 {
			thresholds = src.FreshnessThresholds
		} else if src.FreshnessProfile != "" {
			thresholds, _ = evidence.ProfileThresholds(src.FreshnessProfile)
		}
	}
	if thresholds.LiveMaxAge <= 0 {
		thresholds, _ = evidence.ProfileThresholds(evidence.ProfileNormal)
	}
	return thresholds
}

// RunSource runs one source read. It applies the per-source deadline and the
// per-source accounting.
func (a *App) RunSource(ctx context.Context, sourceName string, kind evidence.SourceKind, fn func(context.Context) ([]evidence.Item, error)) (evidence.SourceOutcome, []evidence.Item) {
	t0 := time.Now()
	requestCtx, info := httpx.WithRequestInfo(ctx)
	if err := ctx.Err(); err != nil {
		outcome := a.sourceErrorOutcome(ctx, ctx, sourceName, kind, err, t0)
		outcome.CacheState, outcome.CacheAgeS = info.Snapshot()
		a.Metrics.RecordUpstreamLatency(sourceName, time.Since(t0))
		if outcome.Status == "timeout" {
			a.Metrics.RecordTimeout(sourceName)
		}
		return outcome, nil
	}
	// Each source enforces its own rate and in-flight limit in httpx. A
	// saturated source therefore cannot hold a global slot that another source
	// needs, and a cache hit or a coalesced wait takes no upstream slot.
	sctx, cancel := context.WithTimeout(requestCtx, a.Cfg.Limits.PerSourceTimeout)
	defer cancel()
	items, err := fn(sctx)
	for index := range items {
		items[index].Untrusted = true
		items[index].AttributesOmitted = a.applyAttributeSchema(kind, &items[index])
	}
	// Recompute the time-based freshness categories with the effective
	// thresholds of the source. The adapters compute freshness with the
	// normal profile. A source that selects another profile needs its own
	// thresholds here. The recomputation uses retrieved_at as the read time,
	// so a source cache hit keeps the verdict of the original collection.
	//
	// A missing category, and an unknown category that the adapter set
	// deliberately, stay as the adapter set them, because they state that
	// the source time cannot date the event. The one exception is the future
	// tolerance check: ComputeFreshnessWith returns unknown for a non-zero
	// observed time only when that time leads the read clock beyond the
	// future tolerance. An unknown item that the normal profile also calls
	// unknown therefore comes from that check, and a wider profile tolerance
	// can reclassify it. An unknown item that the normal profile would call
	// live, recent, or stale is deliberate, and stays unknown under every
	// profile.
	thresholds := a.effectiveThresholds(sourceName)
	normal, _ := evidence.ProfileThresholds(evidence.ProfileNormal)
	for index := range items {
		item := &items[index]
		if item.ObservedAt.IsZero() || item.RetrievedAt.IsZero() {
			continue
		}
		switch item.Freshness {
		case evidence.FreshnessLive, evidence.FreshnessRecent, evidence.FreshnessStale:
			item.Freshness = evidence.ComputeFreshnessWith(item.ObservedAt, item.RetrievedAt, thresholds)
		case evidence.FreshnessUnknown:
			if evidence.ComputeFreshnessWith(item.ObservedAt, item.RetrievedAt, normal) == evidence.FreshnessUnknown {
				item.Freshness = evidence.ComputeFreshnessWith(item.ObservedAt, item.RetrievedAt, thresholds)
			}
		}
	}
	evidence.MarkSourceFreshness(items)
	cacheState, cacheAge := info.Snapshot()
	if err == nil {
		cancelErr := ctx.Err()
		if cancelErr == nil {
			cancelErr = sctx.Err()
		}
		if cancelErr != nil {
			// Keep validated partial evidence but never report a canceled or
			// timed-out collection as a successful one.
			outcome := a.sourceErrorOutcome(ctx, sctx, sourceName, kind, cancelErr, t0)
			outcome.ItemCount = len(items)
			outcome.CacheState, outcome.CacheAgeS = cacheState, cacheAge
			a.Metrics.RecordUpstreamLatency(sourceName, time.Since(t0))
			if outcome.Status == "timeout" {
				a.Metrics.RecordTimeout(sourceName)
			}
			return outcome, items
		}
	}
	if err != nil {
		outcome := a.sourceErrorOutcome(ctx, sctx, sourceName, kind, err, t0)
		outcome.ItemCount = len(items)
		outcome.CacheState, outcome.CacheAgeS = cacheState, cacheAge
		a.Metrics.RecordUpstreamLatency(sourceName, time.Since(t0))
		if outcome.Status == "timeout" {
			a.Metrics.RecordTimeout(sourceName)
		}
		return outcome, items
	}
	a.Metrics.RecordUpstreamLatency(sourceName, time.Since(t0))
	// A successful fresh read observes the source state. A cache hit, a
	// coalesced wait, or a mixed read records no transition.
	a.observeJournal(sourceName, kind, cacheState, items)
	return evidence.SourceOutcome{
		SourceName:  sourceName,
		Kind:        kind,
		Status:      "ok",
		ItemCount:   len(items),
		Complete:    true,
		CacheState:  cacheState,
		CacheAgeS:   cacheAge,
		CollectedAt: info.OldestCollected(),
		DurationMS:  time.Since(t0).Milliseconds(),
	}, items
}

// applyAttributeSchema enforces the attribute contract of one collected item
// before the item can enter the cache or an output. A source kind without a
// descriptor, or an evidence kind without a schema, fails closed: every
// attribute is omitted and counted. The count never names a key or a value.
func (a *App) applyAttributeSchema(sourceKind evidence.SourceKind, item *evidence.Item) int {
	if item.Attributes == nil {
		return 0
	}
	descriptor, ok := a.catalog.Lookup(sourceKind)
	if !ok {
		return evidence.OmitAttributes(item)
	}
	schema, ok := descriptor.AttributeSchemas[item.Kind]
	if !ok {
		return evidence.OmitAttributes(item)
	}
	filtered, omitted := evidence.FilterAttributes(schema, item.Attributes)
	item.Attributes = filtered
	return omitted
}

// NewApp makes adapters and gets tokens.
func NewApp(cfg *config.Config, log *slog.Logger, aud *audit.Logger) (*App, error) {
	return newApp(builtinCatalog(), cfg, log, aud)
}

func newApp(catalog *registry.Catalog, cfg *config.Config, log *slog.Logger, aud *audit.Logger) (*App, error) {
	return newAppWithClock(catalog, cfg, log, aud, nil)
}

// newAppWithClock builds the app with the clock that the source clients use
// for collection times and cache ages. A nil clock keeps the wall clock. A
// test sets the clock to advance it by hand instead of sleeping, so a cache
// hit keeps the verdict of the original collection without a real wait.
func newAppWithClock(catalog *registry.Catalog, cfg *config.Config, log *slog.Logger, aud *audit.Logger, now func() time.Time) (*App, error) {
	if log == nil {
		log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}
	if aud == nil {
		aud = audit.New(os.Stderr)
	}
	// Resolve every credential before a client exists, so a bad environment or
	// file reference stops startup and no upstream request can occur.
	headersBySource := make(map[string]map[string]string, len(cfg.Sources))
	rules := make([]redaction.Rule, 0, len(cfg.Redact)+2*len(cfg.Sources))
	for name, src := range cfg.Sources {
		headers, secrets, err := config.SourceAuth(src)
		if err != nil {
			return nil, fmt.Errorf("source %s auth: %w", name, err)
		}
		if src.Kind == "healthchecks" && len(secrets) == 0 {
			return nil, fmt.Errorf("source %s: healthchecks token required", name)
		}
		headersBySource[name] = headers
		for _, secret := range secrets {
			rules = append(rules, redaction.Rule{Exact: secret})
		}
	}
	for _, r := range cfg.Redact {
		rules = append(rules, redaction.Rule{Exact: r.Exact, Regex: r.Regex})
	}
	eng, err := redaction.New(rules)
	if err != nil {
		return nil, err
	}
	recorder := metrics.New()
	eng.SetMetrics(recorder)
	roots, err := config.LoadExtraCertPool(cfg.TLS.CAFile)
	if err != nil {
		return nil, err
	}
	sourceBudget := httpx.NewCacheBudget(cfg.Limits.SourceCacheMaxBytes)
	hc := httpx.NewLockedClient(httpx.Options{
		Timeout:     cfg.Limits.TotalTimeout,
		MaxBody:     cfg.Limits.MaxBodyBytes,
		UserAgent:   version.UserAgent(),
		CacheTTL:    cfg.Limits.SourceCacheTTL,
		CacheBudget: sourceBudget,
		RootCAs:     roots,
		Now:         now,
		Metrics:     recorder,
	})
	reported := catalog.Reported(cfg.Sources)
	app := &App{
		Cfg:               cfg,
		Registry:          registry.New(reported, cfg),
		HTTP:              hc,
		SourceCacheBudget: sourceBudget,
		Redact:            eng,
		Cache:             evidence.NewCache(cfg.Limits.EvidenceCacheTTL, cfg.Limits.EvidenceCacheMax, cfg.Limits.EvidenceCacheMaxBytes),
		Journal:           evidence.NewJournal(cfg.Limits.JournalMaxEntries, cfg.Limits.JournalMaxBytes, now),
		Audit:             aud,
		Log:               log,
		Metrics:           recorder,
		catalog:           catalog,
		reported:          reported,
		clients:           make(map[evidence.SourceKind]map[string]any, len(cfg.Sources)),
		httpBySource:      make(map[string]*httpx.LockedClient, len(cfg.Sources)),
		headersBySource:   headersBySource,
		budget:            newToolBudget(cfg.Limits.MaxToolCallsPerMinute, cfg.Limits.MaxConcurrentTools, recorder),
		cursors:           newCursorStore(now),
		configRev:         configRevision(cfg),
	}
	for name, src := range cfg.Sources {
		kind, ok := app.catalog.Lookup(evidence.SourceKind(src.Kind))
		if !ok {
			return nil, fmt.Errorf("source %s: unknown source kind %s", name, src.Kind)
		}
		// A client certificate applies to one dedicated client of this source
		// only, so it cannot broaden the trust of another source.
		var clientCerts []tls.Certificate
		if src.ClientCertFile != "" {
			pair, certErr := config.LoadClientCertificate(src.ClientCertFile, src.ClientKeyFile)
			if certErr != nil {
				return nil, fmt.Errorf("source %s: %w", name, certErr)
			}
			clientCerts = []tls.Certificate{pair}
		}
		// A manually built Source leaves CacheTTLSet false. The effective TTL
		// then inherits the global value, because the zero value of CacheTTL
		// must not read as an explicit disable.
		cacheTTL := effectiveCacheTTL(cfg, src)
		client := hc
		if src.CAFile != "" || len(src.AllowedCIDRs) > 0 || len(clientCerts) > 0 || cacheTTL != cfg.Limits.SourceCacheTTL {
			// The isolated client inherits the global extra trust. A source
			// ca_file replaces that trust for this source only. A client
			// certificate stays on this client only. A per-source cache_ttl
			// that differs from the global value also needs a dedicated client,
			// because the cache TTL is a client option.
			sourceRoots := roots
			if src.CAFile != "" {
				var rootsErr error
				sourceRoots, rootsErr = config.LoadExtraCertPool(src.CAFile)
				if rootsErr != nil {
					return nil, fmt.Errorf("source %s ca_file: %w", name, rootsErr)
				}
			}
			client = httpx.NewLockedClient(httpx.Options{
				Timeout:      cfg.Limits.TotalTimeout,
				MaxBody:      cfg.Limits.MaxBodyBytes,
				UserAgent:    version.UserAgent(),
				CacheTTL:     cacheTTL,
				CacheBudget:  sourceBudget,
				RootCAs:      sourceRoots,
				Certificates: clientCerts,
				AllowedCIDRs: src.AllowedCIDRs,
				Now:          now,
				Metrics:      recorder,
			})
			app.SourceClients = append(app.SourceClients, client)
		}
		if err := client.RegisterDestination(name, src.BaseURL); err != nil {
			return nil, fmt.Errorf("source %s: %w", name, err)
		}
		// Every adapter uses the same limiter path. The source keeps its own
		// rate window and in-flight counter, so a saturated source cannot
		// hold a slot that another source needs.
		if err := client.SetSourceLimits(name, src.HTTPLimits()); err != nil {
			return nil, fmt.Errorf("source %s limits: %w", name, err)
		}
		adapter, err := kind.NewAdapter(registry.AdapterEnv{
			HTTP:     client,
			DestName: name,
			Headers:  headersBySource[name],
			Redact:   eng,
			Source:   src,
			Limits:   cfg.Limits,
		})
		if err != nil {
			return nil, fmt.Errorf("source %s: %w", name, err)
		}
		if app.clients[kind.Name] == nil {
			app.clients[kind.Name] = make(map[string]any, 1)
		}
		app.clients[kind.Name][name] = adapter
		app.httpBySource[name] = client
	}
	if cfg.Limits.WarnEmptyBindings {
		for _, svc := range cfg.Services {
			if !config.HasAnyBinding(svc) {
				log.Warn("service has no source bindings", "service_id", svc.ID)
			}
		}
		if len(cfg.Services) == 0 {
			log.Warn("registry has zero services")
		}
	}
	return app, nil
}

// Server makes the MCP server and adds tools.
func (a *App) Server() *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: serverName, Version: version.Version}, nil)
	// A configuration without hosts and groups keeps the tool list without scopes.
	capabilitiesSchema, listServicesSchema := capabilitiesSchema, listServicesSchema
	if a.Registry.HasScopes() {
		capabilitiesSchema, listServicesSchema = scopedCapabilitiesSchema, scopedListServicesSchema
	}
	mcp.AddTool(s, &mcp.Tool{
		Name:         "evidence_capabilities",
		Description:  "Give the server version, active adapters, services with adapters, limits, and compatibility notes. The response does not include base URLs or secrets.",
		Annotations:  readOnlyAnns(false),
		OutputSchema: capabilitiesSchema,
	}, a.toolCapabilities)
	mcp.AddTool(s, &mcp.Tool{
		Name:         "list_services",
		Description:  "Give services from the registry with per-source coverage. Use the optional prefix filter and pagination.",
		Annotations:  readOnlyAnns(false),
		OutputSchema: listServicesSchema,
	}, a.toolListServices)
	mcp.AddTool(s, &mcp.Tool{
		Name:         "service_status",
		Description:  serviceStatusDescription,
		Annotations:  readOnlyAnns(true),
		OutputSchema: serviceStatusSchema,
	}, a.toolServiceStatus)
	if a.Registry.HasScopes() {
		mcp.AddTool(s, &mcp.Tool{
			Name:         "incident_context",
			Description:  scopedIncidentContextDescription,
			Annotations:  readOnlyAnns(true),
			OutputSchema: scopedIncidentContextSchema,
		}, a.toolScopedIncidentContext)
	} else {
		mcp.AddTool(s, &mcp.Tool{
			Name:         "incident_context",
			Description:  incidentContextDescription,
			Annotations:  readOnlyAnns(true),
			OutputSchema: incidentContextSchema,
		}, a.toolIncidentContext)
	}
	mcp.AddTool(s, &mcp.Tool{
		Name:         "search_logs",
		Description:  searchLogsDescription,
		Annotations:  readOnlyAnns(true),
		OutputSchema: searchLogsSchema,
	}, a.toolSearchLogs)
	mcp.AddTool(s, &mcp.Tool{
		Name:         "failed_crons",
		Description:  failedCronsDescription,
		Annotations:  readOnlyAnns(true),
		OutputSchema: failedCronsSchema,
	}, a.toolFailedCrons)
	mcp.AddTool(s, &mcp.Tool{
		Name:         "get_evidence",
		Description:  "Give one cached evidence item by its opaque process-local id. The cache has a short TTL.",
		Annotations:  readOnlyAnns(false),
		OutputSchema: getEvidenceSchema,
	}, a.toolGetEvidence)
	addPrompts(s)
	return s
}

// RunStdio uses stdin and stdout for MCP. Logs stay on stderr.
func RunStdio(ctx context.Context, app *App) error {
	server := app.Server()
	return server.Run(ctx, &mcp.StdioTransport{})
}

// toolBudget sets concurrent and per-minute tool call limits.
type toolBudget struct {
	mu      sync.Mutex
	perMin  int
	recent  []time.Time
	sem     chan struct{}
	clock   func() time.Time
	metrics *metrics.Recorder
}

// errToolBudgetConcurrent marks refusal by the concurrent tool budget.
var errToolBudgetConcurrent = errors.New("too many concurrent tool calls (budget)")

// errToolBudgetRate marks refusal by the per-minute tool budget.
var errToolBudgetRate = errors.New("tool call rate limit exceeded")

func newToolBudget(perMin, concurrent int, recorder *metrics.Recorder) *toolBudget {
	if perMin <= 0 {
		perMin = 120
	}
	if concurrent <= 0 {
		concurrent = 8
	}
	return &toolBudget{
		perMin:  perMin,
		sem:     make(chan struct{}, concurrent),
		clock:   time.Now,
		metrics: recorder,
	}
}

func (b *toolBudget) acquire() error {
	if b == nil {
		return nil
	}
	select {
	case b.sem <- struct{}{}:
	default:
		b.metrics.RecordBudgetRejection("")
		return errToolBudgetConcurrent
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.clock()
	cutoff := now.Add(-time.Minute)
	kept := b.recent[:0]
	for _, at := range b.recent {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	b.recent = kept
	if len(b.recent) >= b.perMin {
		<-b.sem
		b.metrics.RecordBudgetRejection("")
		return fmt.Errorf("%w (%d/min)", errToolBudgetRate, b.perMin)
	}
	b.recent = append(b.recent, now)
	return nil
}

func (b *toolBudget) release() {
	if b == nil {
		return
	}
	select {
	case <-b.sem:
	default:
	}
}
