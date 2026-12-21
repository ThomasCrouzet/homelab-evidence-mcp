// Package mcpserver gives access to MCP tools through stdio.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/beszel"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/docker"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/gatus"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/healthchecks"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/loki"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/ntfy"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/version"
)

const (
	serverName = "homelab-evidence-mcp"
	// maxCollectionWorkers bounds the collection goroutines of one tool call or
	// doctor run. It is not a source limit: each source enforces its own rate
	// and in-flight ceiling in httpx.
	maxCollectionWorkers = 8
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
	// SourceClients holds clients with per-source CA trust or address policy.
	SourceClients []*httpx.LockedClient
	// SourceCacheBudget is shared by every source client in this App.
	SourceCacheBudget *httpx.CacheBudget
	Redact            *redaction.Engine
	Cache             *evidence.Cache
	Audit             *audit.Logger
	Log               *slog.Logger

	gatus  map[string]*gatus.Client
	dock   map[string]*docker.Client
	loki   map[string]*loki.Client
	hc     map[string]*healthchecks.Client
	beszel map[string]*beszel.Client
	ntfy   map[string]*ntfy.Client

	budget *toolBudget
}

// NewApp makes adapters and gets tokens.
func NewApp(cfg *config.Config, log *slog.Logger, aud *audit.Logger) (*App, error) {
	if log == nil {
		log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}
	if aud == nil {
		aud = audit.New(os.Stderr)
	}
	tokens := make(map[string]string, len(cfg.Sources))
	rules := make([]redaction.Rule, 0, len(cfg.Redact)+len(cfg.Sources))
	for name, src := range cfg.Sources {
		token, err := config.ResolveToken(src)
		if err != nil {
			return nil, fmt.Errorf("source %s token: %w", name, err)
		}
		if src.Kind == "healthchecks" && token == "" {
			return nil, fmt.Errorf("source %s: healthchecks token required", name)
		}
		tokens[name] = token
		if token != "" {
			rules = append(rules, redaction.Rule{Exact: token})
			if scheme, value, ok := strings.Cut(token, " "); ok &&
				(strings.EqualFold(scheme, "bearer") || strings.EqualFold(scheme, "basic")) {
				rules = append(rules, redaction.Rule{Exact: strings.TrimSpace(value)})
			}
		}
	}
	for _, r := range cfg.Redact {
		rules = append(rules, redaction.Rule{Exact: r.Exact, Regex: r.Regex})
	}
	eng, err := redaction.New(rules)
	if err != nil {
		return nil, err
	}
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
	})
	app := &App{
		Cfg:               cfg,
		Registry:          registry.New(cfg),
		HTTP:              hc,
		SourceCacheBudget: sourceBudget,
		Redact:            eng,
		Cache:             evidence.NewCache(cfg.Limits.EvidenceCacheTTL, cfg.Limits.EvidenceCacheMax, cfg.Limits.EvidenceCacheMaxBytes),
		Audit:             aud,
		Log:               log,
		gatus:             map[string]*gatus.Client{},
		dock:              map[string]*docker.Client{},
		loki:              map[string]*loki.Client{},
		hc:                map[string]*healthchecks.Client{},
		beszel:            map[string]*beszel.Client{},
		ntfy:              map[string]*ntfy.Client{},
		budget:            newToolBudget(cfg.Limits.MaxToolCallsPerMinute, cfg.Limits.MaxConcurrentTools),
	}
	for name, src := range cfg.Sources {
		client := hc
		if src.CAFile != "" || len(src.AllowedCIDRs) > 0 {
			// The isolated client inherits the global extra trust. A source
			// ca_file replaces that trust for this source only.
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
				CacheTTL:     cfg.Limits.SourceCacheTTL,
				CacheBudget:  sourceBudget,
				RootCAs:      sourceRoots,
				AllowedCIDRs: src.AllowedCIDRs,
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
		headers := config.AuthHeaders(src, tokens[name])
		switch src.Kind {
		case "gatus":
			app.gatus[name] = &gatus.Client{HTTP: client, DestName: name, Headers: headers, Redact: eng}
		case "docker":
			app.dock[name] = &docker.Client{HTTP: client, DestName: name, Headers: headers, Redact: eng, APIVersion: src.APIVersion}
		case "loki":
			app.loki[name] = &loki.Client{HTTP: client, DestName: name, Headers: headers, Redact: eng, MaxLineBytes: cfg.Limits.MaxLogLineBytes}
		case "healthchecks":
			app.hc[name] = &healthchecks.Client{HTTP: client, DestName: name, Headers: headers, Redact: eng}
		case "beszel":
			app.beszel[name] = &beszel.Client{HTTP: client, DestName: name, Headers: headers, Redact: eng}
		case "ntfy":
			app.ntfy[name] = &ntfy.Client{HTTP: client, DestName: name, Headers: headers, Redact: eng, MaxLineBytes: cfg.Limits.MaxLogLineBytes}
		}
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
		Description:  "Get a multi-source status snapshot for one service_id (Gatus, Docker, Healthchecks, Beszel). The tool does not get data from Loki or ntfy.",
		Annotations:  readOnlyAnns(true),
		OutputSchema: serviceStatusSchema,
	}, a.toolServiceStatus)
	mcp.AddTool(s, &mcp.Tool{
		Name:         "incident_context",
		Description:  "Collect a multi-source evidence timeline for a service_id with the limit from the configuration. Use compact mode to reserve one item per source and enforce the response byte budget. The correlation does not identify a root cause.",
		Annotations:  readOnlyAnns(true),
		OutputSchema: incidentContextSchema,
	}, a.toolIncidentContext)
	mcp.AddTool(s, &mcp.Tool{
		Name:         "search_logs",
		Description:  "Examine Loki logs for a service_id with the selector from the configuration. Use the optional text filter. The caller cannot change the URL or stream selector labels.",
		Annotations:  readOnlyAnns(true),
		OutputSchema: searchLogsSchema,
	}, a.toolSearchLogs)
	mcp.AddTool(s, &mcp.Tool{
		Name:         "failed_crons",
		Description:  "Give Healthchecks checks with a current state of down, grace, or paused. The tool does not include ping URLs.",
		Annotations:  readOnlyAnns(true),
		OutputSchema: failedCronsSchema,
	}, a.toolFailedCrons)
	mcp.AddTool(s, &mcp.Tool{
		Name:         "get_evidence",
		Description:  "Give one cached evidence item by its opaque process-local id. The cache has a short TTL.",
		Annotations:  readOnlyAnns(false),
		OutputSchema: getEvidenceSchema,
	}, a.toolGetEvidence)
	return s
}

// RunStdio uses stdin and stdout for MCP. Logs stay on stderr.
func RunStdio(ctx context.Context, app *App) error {
	server := app.Server()
	return server.Run(ctx, &mcp.StdioTransport{})
}

// toolBudget sets concurrent and per-minute tool call limits.
type toolBudget struct {
	mu     sync.Mutex
	perMin int
	recent []time.Time
	sem    chan struct{}
	clock  func() time.Time
}

// errToolBudgetConcurrent marks refusal by the concurrent tool budget.
var errToolBudgetConcurrent = errors.New("too many concurrent tool calls (budget)")

// errToolBudgetRate marks refusal by the per-minute tool budget.
var errToolBudgetRate = errors.New("tool call rate limit exceeded")

func newToolBudget(perMin, concurrent int) *toolBudget {
	if perMin <= 0 {
		perMin = 120
	}
	if concurrent <= 0 {
		concurrent = 8
	}
	return &toolBudget{
		perMin: perMin,
		sem:    make(chan struct{}, concurrent),
		clock:  time.Now,
	}
}

func (b *toolBudget) acquire() error {
	if b == nil {
		return nil
	}
	select {
	case b.sem <- struct{}{}:
	default:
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
