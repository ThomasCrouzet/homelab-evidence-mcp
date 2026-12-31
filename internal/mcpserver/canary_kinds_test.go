package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// This file gives every registered source kind one synthetic secret-canary
// path, as the issue requires. Each kind reads through its own conformance
// case: the binding, the endpoints, and the text field that the evidence
// shows. The canary travels through the authentication scheme of the source
// and, when the kind emits source text, through a response text field that
// holds the same secret. The fixture requires the credential, so a read that
// never sent it fails the positive control. Every output path is searched
// for every redaction form of the secret.
//
// The schemes rotate across the kinds, so each authentication scheme carries
// a canary at least once. A kind that emits no source text keeps the canary
// in the credential alone; its adapter drops free text by design, and the
// fixture echoes the secret in a response header to guard the header paths.
//
// The values use low-entropy words, so the secret scan does not flag them.

// canaryKindScheme names one authentication scheme of the per-kind test with
// the identity and the environment variable that hold its canary.
type canaryKindScheme struct {
	scheme   config.AuthScheme
	identity string
	env      string
	secret   string
}

// canaryKindSchemes lists the schemes in rotation order.
var canaryKindSchemes = []canaryKindScheme{
	{config.AuthSchemeBearer, "", "CANARY_KIND_LIMA", "canary-kind-lima-not-real"},
	{config.AuthSchemeBasic, "canary-user", "CANARY_KIND_MIKE", "canary-kind-mike-not-real"},
	{config.AuthSchemeHeader, "X-Canary-Key", "CANARY_KIND_NOVEMBER", "canary-kind-november-not-real"},
	{config.AuthSchemePVEAPIToken, "canary@pve!readonly", "CANARY_KIND_OSCAR", "canary-kind-oscar-not-real"},
	{config.AuthSchemePBSAPIToken, "canary@pbs!readonly", "CANARY_KIND_PAPA", "canary-kind-papa-not-real"},
}

// canaryMarker is harmless text that must reach the evidence next to the
// canary, so the test proves that the text field is live.
const canaryMarker = "canarymark"

// firstCanaryTool gives the first tool that reads the kind, in priority
// order. Every registered kind serves at least one tool.
func firstCanaryTool(kind registry.Kind) registry.Tool {
	switch {
	case kind.Supports(registry.ToolServiceStatus):
		return registry.ToolServiceStatus
	case kind.Supports(registry.ToolIncidentContext):
		return registry.ToolIncidentContext
	case kind.Supports(registry.ToolSearchLogs):
		return registry.ToolSearchLogs
	case kind.Supports(registry.ToolFailedCrons):
		return registry.ToolFailedCrons
	}
	return ""
}

// canaryReadsOfTool maps a tool to the conformance reads that the case
// changes of the tool apply. It derives them from conformanceReads, so the
// canary case and the conformance suite cannot disagree about the reads of a
// tool. A tool that drives several reads gets a fixture prepared for each of
// them.
func canaryReadsOfTool(tool registry.Tool) []conformanceRead {
	return conformanceReads(registry.Kind{Tools: []registry.Tool{tool}})
}

// TestCanaryReadsOfToolMatchConformance proves that the canary case prepares
// the fixture for every read that the tool drives, and that a tool that drives
// several reads keeps all of them.
func TestCanaryReadsOfToolMatchConformance(t *testing.T) {
	for _, tool := range []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext, registry.ToolSearchLogs, registry.ToolFailedCrons} {
		want := conformanceReads(registry.Kind{Tools: []registry.Tool{tool}})
		if got := canaryReadsOfTool(tool); !slices.Equal(got, want) {
			t.Errorf("tool %s: canary reads %v, conformance reads %v", tool, got, want)
		}
	}
	if got := canaryReadsOfTool(registry.ToolFailedCrons); !slices.Equal(got, []conformanceRead{readWindow, readCrons}) {
		t.Errorf("failed_crons drives the window read and the crons read, got %v", got)
	}
}

// canaryRoute gives the longest declared URI prefix of a request, or "".
func canaryRoute(c conformanceCase, uri string) string {
	best := ""
	if c.Path != "" && strings.HasPrefix(uri, c.Path) {
		best = c.Path
	}
	for prefix := range c.Routes {
		if strings.HasPrefix(uri, prefix) && len(prefix) > len(best) {
			best = prefix
		}
	}
	return best
}

// TestCanaryEveryKindSecretPath gives every registered kind one canary path
// and searches every output path of the reading tool for the secret.
func TestCanaryEveryKindSecretPath(t *testing.T) {
	kinds := builtinCatalog().Kinds()
	if len(kinds) == 0 {
		t.Fatal("the catalog holds no kind")
	}
	used := map[config.AuthScheme]int{}
	for index, kind := range kinds {
		scheme := canaryKindSchemes[index%len(canaryKindSchemes)]
		used[scheme.scheme]++
		t.Run(string(kind.Name), func(t *testing.T) {
			testCanaryKindSecretPath(t, kind, scheme)
		})
	}
	for _, scheme := range canaryKindSchemes {
		if used[scheme.scheme] == 0 {
			t.Errorf("the scheme %s carried no canary", scheme.scheme)
		}
	}
}

// testCanaryKindSecretPath runs the canary path of one kind under one scheme.
func testCanaryKindSecretPath(t *testing.T, kind registry.Kind, scheme canaryKindScheme) {
	t.Helper()
	tool := firstCanaryTool(kind)
	if tool == "" {
		t.Fatalf("the kind %s serves no tool", kind.Name)
	}
	c, err := conformanceCaseFor(kind.Name)
	if err != nil {
		t.Fatal(err)
	}
	// Apply the case changes of every read that the tool drives.
	for _, read := range canaryReadsOfTool(tool) {
		if change := c.Reads[read]; change != nil {
			change(&c)
		}
	}
	if c.Path == "" {
		t.Fatalf("the case of %s sets no path for the tool %s", kind.Name, tool)
	}

	// Resolve the credential and its redaction forms before the fixture
	// exists, so the fixture can require the exact header.
	t.Setenv(scheme.env, scheme.secret)
	source := config.Source{
		Kind: string(kind.Name),
		Auth: &config.AuthConfig{
			Scheme:   scheme.scheme,
			Identity: scheme.identity,
			Secret:   config.SecretRef{Env: scheme.env},
		},
	}
	headers, secrets, err := config.SourceAuth(source)
	if err != nil {
		t.Fatal(err)
	}
	if len(headers) != 1 {
		t.Fatalf("the auth block gives %d headers, want exactly one: %v", len(headers), headers)
	}
	var authName, authValue string
	for name, value := range headers {
		authName, authValue = name, value
	}

	// The canary body replaces every answer of the primary endpoint when the
	// kind emits source text. The marker next to the secret proves that the
	// text field is live, and the redaction count proves that the secret sat
	// in a secret position.
	primary := ""
	if c.Text != nil {
		primary = c.Text(c.encode(canaryMarker + " " + scheme.secret))
	}

	var mu sync.Mutex
	seen := false
	requests := 0
	served := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		n := requests
		if r.Header.Get(authName) == authValue {
			seen = true
		}
		mu.Unlock()
		if n > conformanceMaxRequests {
			http.Error(w, "too many requests in one read", http.StatusInternalServerError)
			return
		}
		if r.Header.Get(authName) != authValue {
			// A read without the credential fails, and the error body
			// carries the canary, so an error path cannot hide a leak.
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"rejected `+scheme.secret+`"}`)
			return
		}
		// No output path copies a response header, so the echo guards the
		// header paths against a future copy.
		w.Header().Set("X-Canary-Echo", scheme.secret)
		route := canaryRoute(c, r.URL.RequestURI())
		if route == "" {
			http.NotFound(w, r)
			return
		}
		if c.PlainText {
			w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		if route == c.Path {
			if primary != "" {
				_, _ = io.WriteString(w, primary)
				return
			}
			mu.Lock()
			index := served
			served++
			mu.Unlock()
			bodies := c.bodies()
			_, _ = io.WriteString(w, bodies[min(index, len(bodies)-1)])
			return
		}
		_, _ = io.WriteString(w, c.Routes[route])
	}))
	t.Cleanup(server.Close)
	source.BaseURL = server.URL

	// Build the application like the conformance probe does: one parsed base
	// configuration, then the source and the services of the case. The second
	// service holds no binding, so startup logs a warning and the log search
	// of this test searches a non-empty channel.
	cfg, err := config.Parse([]byte("version: 1\nsources:\n  base:\n    kind: docker\n    base_url: \"http://127.0.0.1:1\"\nservices: []\n"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Limits.SourceCacheTTL = 0
	cfg.Limits.PerSourceTimeout = 10 * time.Second
	cfg.Limits.TotalTimeout = 10 * time.Second
	cfg.Limits.MaxBodyBytes = 2 << 20
	cfg.Limits.DefaultWindow = time.Hour
	cfg.Limits.MaxIncidentWindow = 24 * time.Hour
	cfg.Limits.MaxCronWindow = 168 * time.Hour
	cfg.Limits.MaxEvidenceItems = 100
	cfg.Limits.MaxLogLines = 100
	cfg.Limits.MaxIncidentBytes = 1 << 20
	cfg.Sources = map[string]config.Source{"source": source}
	cfg.Services = []config.Service{
		{ID: "app", DisplayName: "Canary App", Sources: config.Sources(c.Binding("source"))},
		{ID: "zz-empty", DisplayName: "Canary Empty"},
	}
	var auditBuf, logBuf bytes.Buffer
	app, err := newApp(registry.NewCatalog(kind), cfg, slog.New(slog.NewTextHandler(&logBuf, nil)), audit.New(&auditBuf))
	if err != nil {
		t.Fatal(err)
	}
	if logBuf.Len() == 0 {
		t.Fatal("the log buffer is empty after startup, so the log search proves nothing")
	}

	// Call the tool that reads the kind. A window tool reads the window that
	// anchors the source time of the case, like the conformance probe does.
	ctx := context.Background()
	anchor := c.SourceTime
	if anchor.IsZero() {
		anchor = time.Now().UTC()
	}
	start := anchor.Add(-2 * time.Hour).Format(time.RFC3339)
	end := anchor.Add(time.Hour).Format(time.RFC3339)
	var res *mcp.CallToolResult
	var out any
	switch tool {
	case registry.ToolServiceStatus:
		res, out, err = app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "app"})
	case registry.ToolIncidentContext:
		res, out, err = app.toolIncidentContext(ctx, nil, incidentIn{ServiceID: "app", Start: start, End: end})
	case registry.ToolSearchLogs:
		res, out, err = app.toolSearchLogs(ctx, nil, searchLogsIn{ServiceID: "app", Start: start, End: end})
	case registry.ToolFailedCrons:
		res, out, err = app.toolFailedCrons(ctx, nil, failedCronsIn{ServiceID: "app", Start: start, End: end})
	}
	if err != nil {
		t.Fatal(err)
	}
	where := string(kind.Name) + "/" + string(scheme.scheme) + "/" + string(tool)
	if res.IsError {
		t.Fatalf("%s: tool error: %+v", where, res.Content)
	}
	var items []evidence.Item
	switch typed := out.(type) {
	case ServiceStatusOut:
		items = typed.Items
	case IncidentContextOut:
		items = typed.Items
	case SearchLogsOut:
		items = typed.Items
	case FailedCronsOut:
		items = typed.Items
	default:
		t.Fatalf("%s: unexpected output type %T", where, out)
	}

	// Positive control: the fixture saw the credential, so the canary
	// traveled through the authentication scheme.
	mu.Lock()
	sawCredential := seen
	mu.Unlock()
	if !sawCredential {
		t.Fatalf("%s: the fixture saw no credential, so the check proves nothing", where)
	}
	// Positive control: the read returned items.
	if len(items) == 0 {
		t.Fatalf("%s: the read returned no item, so the check proves nothing", where)
	}
	// Positive control: when the kind emits source text, the canary sat in a
	// text field and the redaction removed it, and the marker survived.
	if c.Text != nil {
		redacted := false
		marked := false
		for _, item := range items {
			if item.RedactionsApplied > 0 {
				redacted = true
			}
			raw, marshalErr := json.Marshal([]any{item.Summary, item.Attributes})
			if marshalErr == nil && strings.Contains(strings.ToLower(string(raw)), canaryMarker) {
				marked = true
			}
		}
		if !redacted {
			t.Fatalf("%s: no item reports a redaction for the canary, so the check proves nothing", where)
		}
		if !marked {
			t.Fatalf("%s: no item shows the marker text, so the text field is not live", where)
		}
	}

	// Leak check: no output path holds any redaction form of the secret.
	canarySearchValues(t, where, res, out, &auditBuf, &logBuf, secrets)
}
