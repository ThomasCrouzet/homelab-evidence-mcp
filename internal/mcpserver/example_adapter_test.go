package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// conformance-example:start
// exampleRef binds one target of the example kind.
type exampleRef struct {
	Source string
	Target string
}

// Kind gives the source kind of the binding.
func (r exampleRef) Kind() string { return "example" }

// SourceName gives the configured source of the binding.
func (r exampleRef) SourceName() string { return r.Source }

// exampleClient reads the state of one target.
type exampleClient struct {
	http    *httpx.LockedClient
	dest    string
	headers map[string]string
	redact  *redaction.Engine
}

// newExampleClient builds the client of one configured source.
func newExampleClient(env registry.AdapterEnv) (any, error) {
	return &exampleClient{http: env.HTTP, dest: env.DestName, headers: env.Headers, redact: env.Redact}, nil
}

// exampleState is the decoded response of one target.
type exampleState struct {
	Target string `json:"target"`
	Value  string `json:"value"`
	Time   string `json:"time"`
}

// exampleSnapshot reads the state and gives one evidence item.
func exampleSnapshot(ctx context.Context, host registry.Host, serviceID string,
	binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
	ref, ok := binding.(exampleRef)
	if !ok {
		return evidence.SourceOutcome{Status: "error", Reason: "invalid_binding"}, nil
	}
	return host.RunSource(ctx, ref.Source, "example", func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[exampleClient](host, "example", ref.Source)
		if err != nil {
			return nil, err
		}
		return client.read(ctx, serviceID, ref.Target)
	})
}

// read sends one GET request and decodes the response.
func (c *exampleClient) read(ctx context.Context, serviceID, target string) ([]evidence.Item, error) {
	path := "/v1/state?target=" + url.QueryEscape(target)
	resp, body, err := c.http.Get(ctx, c.dest, path, c.headers) //nolint:bodyclose
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, fmt.Errorf("example authentication failed")
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("example HTTP %d", resp.StatusCode)
	}
	var state exampleState
	if err := json.Unmarshal(body, &state); err != nil {
		return nil, fmt.Errorf("example decode: %w", err)
	}
	if state.Value == "" {
		return nil, fmt.Errorf("example decode: the response has no value")
	}
	retrieved := time.Now().UTC()
	observed, err := time.Parse(time.RFC3339, state.Time)
	if err != nil {
		// A cache hit keeps the time of the upstream read.
		observed = httpx.CollectionTime(resp, retrieved)
	}
	summary, redactions, truncated := redaction.ApplyAndTruncate(c.redact, strings.TrimSpace(state.Value), 256)
	return []evidence.Item{{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      "example",
		SourceID:    target,
		Kind:        evidence.KindMetricSample,
		ObservedAt:  observed.UTC(),
		RetrievedAt: retrieved,
		Severity:    evidence.SeverityInfo,
		Summary:     summary,
		Freshness:   evidence.FreshnessLive,
		// Report each change of the source text.
		Truncated:         truncated,
		RedactionsApplied: redactions,
		Attributes: map[string]any{
			"source_time_known": err == nil,
			"source_zone_known": true,
		},
	}}, nil
}

// exampleKind describes the example kind.
func exampleKind() registry.Kind {
	return registry.Kind{
		Name: "example",
		AttributeSchemas: map[evidence.Kind]evidence.AttributeSchema{
			evidence.KindMetricSample: {
				Version: evidence.AttributeSchemaVersion,
				Rules: map[string]evidence.AttrRule{
					"source_time_known": {Shape: evidence.ShapeBool},
					"source_zone_known": {Shape: evidence.ShapeBool},
				},
			},
		},
		Tools:             []registry.Tool{registry.ToolServiceStatus},
		SummarySeverities: []evidence.Severity{evidence.SeverityInfo, evidence.SeverityWarning},
		Capabilities:      []string{"state"},
		Feature:           "example",
		CompatibilityNote: "GET /v1/state returns the state of one target",
		Binding: config.BindingCodec{
			Kind: "example",
			Rank: 1000,
			NewFileBinding: func() any {
				return &fileExampleRef{}
			},
			Validate: func(file any, path string, sources map[string]config.Source) (config.Binding, config.ValidationErrors) {
				typed, ok := file.(*fileExampleRef)
				if !ok {
					return nil, config.ValidationErrors{config.ValidationError{Path: path, Message: "binding is not an example binding"}}
				}
				var problems config.ValidationErrors
				if _, ok := sources[typed.Source]; !ok {
					problems = append(problems, config.ValidationError{Path: path + ".source", Message: "source is not configured"})
				}
				if typed.Target == "" {
					problems = append(problems, config.ValidationError{Path: path + ".target", Message: "target is required"})
				}
				if len(problems) > 0 {
					return nil, problems
				}
				return exampleRef{Source: typed.Source, Target: typed.Target}, nil
			},
		},
		NewAdapter: newExampleClient,
		Collector:  registry.Collector{Snapshot: exampleSnapshot},
	}
}

// fileExampleRef holds the YAML keys of one example binding.
type fileExampleRef struct {
	Source string `yaml:"source"`
	Target string `yaml:"target"`
}

// conformance-example:end

// exampleConformanceCase gives the conformance facts of the example kind.
func exampleConformanceCase() conformanceCase {
	state := func(value string) string {
		return `{"target":"t","value":"` + value + `","time":"2026-10-20T10:05:00Z"}`
	}
	return conformanceCase{
		Kind:             "example",
		Binding:          func(source string) config.Binding { return exampleRef{Source: source, Target: "t"} },
		Path:             "/v1/state",
		Fixture:          state("state ok"),
		Text:             state,
		WrongTypes:       `{"target":"t","value":["nope"],"time":42}`,
		PartialReason:    "the response is one record, so an invalid record fails the read",
		ManyReason:       "the read selects one record",
		ErrorBodyReason:  "the example source reports an error with the HTTP status",
		SourceTime:       time.Date(2026, 10, 20, 10, 5, 0, 0, time.UTC),
		PaginationReason: "the response is one record",
		E2EReason:        "the server executable does not hold the example kind",
	}
}

// TestExampleAdapterPassesConformance proves that the adapter of the guide
// passes every check. The guide holds the same code between its markers.
func TestExampleAdapterPassesConformance(t *testing.T) {
	catalog := registry.NewCatalog(exampleKind())
	if err := catalog.Validate(); err != nil {
		t.Fatal(err)
	}
	kind, ok := catalog.Lookup("example")
	if !ok {
		t.Fatal("the example kind is missing")
	}
	runConformance(t, kind, exampleConformanceCase())
}
