package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/correlation"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

type synthRef struct{ source string }

func (r synthRef) Kind() string       { return "synth" }
func (r synthRef) SourceName() string { return r.source }

type synthClient struct {
	http *httpx.LockedClient
	dest string
}

// synthKind describes an adapter that serves every tool. It uses only the
// contract that a real adapter uses.
func synthKind() registry.Kind {
	read := func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
		ref := binding.(synthRef)
		return host.RunSource(ctx, ref.source, "synth", func(ctx context.Context) ([]evidence.Item, error) {
			client, err := adapterOf[synthClient](host, "synth", ref.source)
			if err != nil {
				return nil, err
			}
			_, body, err := client.http.Get(ctx, client.dest, "/state", nil) //nolint:bodyclose
			if err != nil {
				return nil, err
			}
			now := time.Now().UTC()
			return []evidence.Item{{ID: evidence.NewOpaqueID("ev"), ServiceID: serviceID, Source: "synth", SourceID: "s",
				Kind: evidence.KindMetricSample, ObservedAt: now, RetrievedAt: now, Severity: evidence.SeverityWarning,
				Attributes: map[string]any{"source_time_known": true, "current": false},
				Summary:    strings.TrimSpace(string(body)), Freshness: evidence.FreshnessLive}}, nil
		})
	}
	return registry.Kind{
		Name: "synth",
		AttributeSchemas: map[evidence.Kind]evidence.AttributeSchema{
			evidence.KindMetricSample: {
				Version: evidence.AttributeSchemaVersion,
				Rules: map[string]evidence.AttrRule{
					"source_time_known": {Shape: evidence.ShapeBool},
					"current":           {Shape: evidence.ShapeBool},
				},
			},
		},
		Tools:             []registry.Tool{registry.ToolServiceStatus, registry.ToolIncidentContext, registry.ToolFailedCrons, registry.ToolSearchLogs},
		SummarySeverities: []evidence.Severity{evidence.SeverityWarning},
		Capabilities:      []string{"synth_capability"},
		Feature:           "synth",
		CompatibilityNote: "Synth uses GET /state.",
		Binding: config.BindingCodec{Kind: "synth", Rank: 1000, NewFileBinding: func() any { return new(struct{}) },
			Validate: func(any, string, map[string]config.Source) (config.Binding, config.ValidationErrors) { return nil, nil }},
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &synthClient{http: env.HTTP, dest: env.DestName}, nil
		},
		Collector: registry.Collector{
			Snapshot: read, Window: read, Logs: read,
			Crons: func(ctx context.Context, host registry.Host, services []config.Service, window registry.Window) ([]evidence.SourceOutcome, []evidence.Item, bool) {
				var outcomes []evidence.SourceOutcome
				var items []evidence.Item
				for _, service := range services {
					if binding := service.Sources.Binding("synth"); binding != nil {
						outcome, found := read(ctx, host, service.ID, binding, window)
						outcome.ServiceID = service.ID
						outcomes, items = append(outcomes, outcome), append(items, found...)
					}
				}
				return outcomes, items, false
			},
		},
	}
}

// TestSyntheticAdapterReachesEveryOutput registers a kind through its
// descriptor only, then reads it from a local HTTP server with every tool.
func TestSyntheticAdapterReachesEveryOutput(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/checks/" {
			_, _ = io.WriteString(w, `{"checks":[{"name":"c","tags":"x","status":"down"}]}`)
			return
		}
		_, _ = io.WriteString(w, "synth state")
	}))
	defer server.Close()
	t.Setenv("HEM_SYNTH_TOKEN", "fixture-token")
	cfg, err := config.Parse([]byte(fmt.Sprintf(`version: 1
sources:
  hc: {kind: healthchecks, base_url: %q, token_env: HEM_SYNTH_TOKEN}
services: []
`, server.URL)))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Sources["lab"] = config.Source{Kind: "synth", BaseURL: server.URL}
	cfg.Services = []config.Service{
		{ID: "app", DisplayName: "App", Sources: config.Sources(synthRef{source: "lab"},
			config.HealthchecksRef{Source: "hc", CheckTags: []string{"x"}, HistoryMode: "snapshot"})},
		{ID: "bare", DisplayName: "Bare"},
	}
	catalog := registry.NewCatalog(synthKind(), healthchecksKind(), lokiKind())
	if err := catalog.Validate(); err != nil {
		t.Fatal(err)
	}
	app, err := newApp(catalog, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	call := func(name string, _ any, out any, err error) string {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		raw, err := json.Marshal(out)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return string(raw)
	}
	wantAll := func(name, got string, wants ...string) {
		t.Helper()
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Errorf("%s has no %s:\n%s", name, want, got)
			}
		}
	}
	res, out, err := app.toolCapabilities(ctx, nil, emptyIn{})
	wantAll("evidence_capabilities", call("evidence_capabilities", res, out, err), `["loki","healthchecks","synth"]`, "Synth uses GET /state.")
	res, out, err = app.toolListServices(ctx, nil, listServicesIn{})
	wantAll("list_services", call("list_services", res, out, err), `{"loki":false,"healthchecks":true,"synth":true}`, `{"loki":false,"healthchecks":false,"synth":false}`)
	res, out, err = app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "app"})
	wantAll("service_status", call("service_status", res, out, err), `"summary":"synth state"`, `"observed_at_quality":"exact"`, `"exact_timestamps":1`)
	res, out, err = app.toolIncidentContext(ctx, nil, incidentIn{ServiceID: "app", Compact: true})
	wantAll("incident_context", call("incident_context", res, out, err), `"summary":"synth state"`, "healthchecks=1 synth=1.")
	res, out, err = app.toolSearchLogs(ctx, nil, searchLogsIn{ServiceID: "app"})
	wantAll("search_logs", call("search_logs", res, out, err), `"summary":"synth state"`)
	// Both cron kinds answer. A bound source must not be silently absent.
	res, out, err = app.toolFailedCrons(ctx, nil, failedCronsIn{ServiceID: "app"})
	wantAll("failed_crons", call("failed_crons", res, out, err), `"summary":"synth state"`, `"source":"healthchecks"`)
	res, out, err = app.toolFailedCrons(ctx, nil, failedCronsIn{})
	wantAll("failed_crons", call("failed_crons", res, out, err), `"summary":"synth state"`, `"source":"healthchecks"`, `"time_basis":"mixed"`)
	res, _, _ = app.toolSearchLogs(ctx, nil, searchLogsIn{ServiceID: "bare"})
	raw, _ := json.Marshal(res)
	wantAll("search_logs error", string(raw), "service bare has no loki or synth binding")

	report := app.Doctor(ctx)
	index := slices.IndexFunc(report.Sources, func(source DoctorSource) bool { return source.Kind == "synth" })
	if index < 0 || report.Sources[index].Status != "ok" || !reflect.DeepEqual(report.Sources[index].Capabilities, []string{"synth_capability"}) {
		t.Fatalf("doctor %+v", report.Sources)
	}
}

// TestCatalogRefusesToolWithoutRead proves that a declared tool needs its read
// function. Without this check the tool reports nothing for the source.
func TestCatalogRefusesToolWithoutRead(t *testing.T) {
	for tool, remove := range map[registry.Tool]func(*registry.Collector){
		registry.ToolServiceStatus:   func(c *registry.Collector) { c.Snapshot = nil },
		registry.ToolIncidentContext: func(c *registry.Collector) { c.Window = nil },
		registry.ToolFailedCrons:     func(c *registry.Collector) { c.Crons = nil },
		registry.ToolSearchLogs:      func(c *registry.Collector) { c.Logs = nil },
	} {
		kind := synthKind()
		remove(&kind.Collector)
		err := registry.NewCatalog(kind).Validate()
		if err == nil || !strings.Contains(err.Error(), "declares "+string(tool)+" without the collector function") {
			t.Errorf("%s: error %v", tool, err)
		}
	}
}

// TestCodecsAndDescriptorsMatch fails when a kind has a binding codec and no
// descriptor. The configuration accepts such a kind, and then startup fails.
func TestCodecsAndDescriptorsMatch(t *testing.T) {
	var names []string
	for _, name := range builtinCatalog().Names() {
		names = append(names, string(name))
	}
	if kinds := config.BindingKinds(); !reflect.DeepEqual(kinds, names) {
		t.Fatalf("binding codecs %v, descriptors %v", kinds, names)
	}
}

// TestBuiltinCoverageOrder pins the first six keys of the output and of its
// schema. A new kind follows them.
func TestBuiltinCoverageOrder(t *testing.T) {
	raw, err := json.Marshal(registry.NewCoverage(builtinCatalog(), []evidence.SourceKind{evidence.SourceDocker}))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"gatus":false,"docker":true,"loki":false,"healthchecks":false,"beszel":false,"ntfy":false`; !strings.HasPrefix(string(raw), want) {
		t.Fatalf("coverage %s", raw)
	}
	schema, err := json.Marshal(coverageSchema())
	if err != nil {
		t.Fatal(err)
	}
	position := -1
	for _, name := range builtinCatalog().Names() {
		next := strings.Index(string(schema), fmt.Sprintf(`"%s":{`, name))
		if next <= position {
			t.Fatalf("schema property %s is out of order: %s", name, schema)
		}
		position = next
	}
}

// TestBuiltinSummarySeverities pins the severities that the factual summary
// counts for each kind of the first release.
func TestBuiltinSummarySeverities(t *testing.T) {
	var items []evidence.Item
	for _, kind := range []evidence.SourceKind{evidence.SourceNtfy, evidence.SourceBeszel, evidence.SourceHealthchecks,
		evidence.SourceLoki, evidence.SourceDocker, evidence.SourceGatus} {
		for count, severity := range []evidence.Severity{evidence.SeverityInfo, evidence.SeverityError, evidence.SeverityWarning, evidence.SeverityCritical} {
			// Error adds 1, warning adds 2, and critical adds 4.
			for range []int{0, 1, 2, 4}[count] {
				items = append(items, evidence.Item{ID: evidence.NewOpaqueID("ev"), Source: kind, Severity: severity})
			}
		}
	}
	bundle := correlation.BuildTimeline(builtinCatalog(), "s", time.Now().Add(-time.Hour), time.Now(), items, nil, 0)
	if want := " gatus=5 docker=3 loki=5 healthchecks=3 beszel=3 ntfy=7."; !strings.Contains(bundle.FactualSummary, want) {
		t.Fatalf("summary %q, want %q", bundle.FactualSummary, want)
	}
}

type codedError struct{}

func (codedError) Error() string  { return "two objects match" }
func (codedError) Reason() string { return "ambiguous_binding" }

// TestAdapterErrorSelectsReason proves that a new adapter gives a reason code
// without an edit of reasonForError.
func TestAdapterErrorSelectsReason(t *testing.T) {
	if got := reasonForError(fmt.Errorf("read: %w", codedError{})); got != "ambiguous_binding" {
		t.Fatalf("reason %q", got)
	}
}

// TestBuiltinCapabilityWords pins the capability and feature words that
// clients of the first release read.
func TestBuiltinCapabilityWords(t *testing.T) {
	app := &App{catalog: builtinCatalog()}
	for kind, want := range map[string]string{
		"gatus":        "service_status incident_context historical_results",
		"docker":       "service_status incident_context current_snapshot",
		"loki":         "search_logs incident_context historical_results",
		"healthchecks": "service_status failed_crons current_state",
		"beszel":       "service_status incident_context current_snapshot",
		"ntfy":         "incident_context stored_notifications",
	} {
		if got := strings.Join(app.kindCapabilities(kind), " "); got != want {
			t.Errorf("%s capabilities %q, want %q", kind, got, want)
		}
	}
	if features := app.kindFeatures(); !slices.Contains(features, "beszel") || !slices.Contains(features, "ntfy") {
		t.Errorf("a feature word of the first release is missing: %v", features)
	}
}

// TestFeatureWordsMatchKindNames proves that evidence_capabilities.features
// holds one word for each registered kind, equal to its kind name. A client
// that reads only this list then sees every kind, and adapter_kinds stays the
// only list of kinds.
func TestFeatureWordsMatchKindNames(t *testing.T) {
	app := &App{catalog: builtinCatalog()}
	var want []string
	for _, kind := range builtinCatalog().Kinds() {
		want = append(want, string(kind.Name))
	}
	if got := app.kindFeatures(); !slices.Equal(got, want) {
		t.Fatalf("features %v, want %v", got, want)
	}
	// The documented example kind follows the same rule, because a reader of
	// docs/adding-an-adapter.md copies its word.
	example := exampleKind()
	if example.Feature != string(example.Name) {
		t.Fatalf("the example kind feature %q, want its kind name %q", example.Feature, example.Name)
	}
}

// TestDockerSourceAPIVersionReachesClient proves that the configured Engine API
// version selects the request route.
func TestDockerSourceAPIVersionReachesClient(t *testing.T) {
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_, _ = io.WriteString(w, `[]`)
	}))
	defer server.Close()
	cfg, err := config.Parse([]byte(fmt.Sprintf(`version: 1
sources:
  docker: {kind: docker, base_url: %q, api_version: v1.56}
services:
  - id: app
    display_name: App
    sources:
      docker: {source: docker, container_name: app}
`, server.URL)))
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := app.toolServiceStatus(context.Background(), nil, serviceIDIn{ServiceID: "app"}); err != nil {
		t.Fatal(err)
	}
	if path != "/v1.56/containers/json" {
		t.Fatalf("path %q", path)
	}
}
