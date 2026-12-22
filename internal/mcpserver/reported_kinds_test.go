package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// firstReleaseKinds are the kinds that every per-service output names, with or
// without a configured source. Do not add a kind here.
var firstReleaseKinds = []string{"gatus", "docker", "loki", "healthchecks", "beszel", "ntfy"}

// TestUnconfiguredKindStaysOutOfServiceOutput detects a new kind that adds an
// absent row to the responses of an operator who does not use it. Such rows
// grow with each adapter and use the byte budget.
func TestUnconfiguredKindStaysOutOfServiceOutput(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "synth state")
	}))
	defer server.Close()
	kinds := append(builtinKinds(), synthKind())
	open := func(t *testing.T, configured bool) *App {
		t.Helper()
		cfg, err := config.Parse([]byte("version: 1\nsources:\n  gatus-main: {kind: gatus, base_url: " + server.URL + "}\nservices: []\n"))
		if err != nil {
			t.Fatal(err)
		}
		cfg.Services = []config.Service{{ID: "app", DisplayName: "App"}}
		if configured {
			cfg.Sources["lab"] = config.Source{Kind: "synth", BaseURL: server.URL}
		}
		app, err := newApp(registry.NewCatalog(kinds...), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
		if err != nil {
			t.Fatal(err)
		}
		return app
	}
	for _, test := range []struct {
		name       string
		configured bool
		want       []string
	}{
		{"unconfigured", false, firstReleaseKinds},
		// A configured source without a binding stays visible as absent.
		{"configured", true, append(append([]string{}, firstReleaseKinds...), "synth")},
	} {
		t.Run(test.name, func(t *testing.T) {
			app, ctx := open(t, test.configured), context.Background()
			want := map[string]bool{}
			for _, name := range test.want {
				want[name] = true
			}

			_, out, err := app.toolListServices(ctx, nil, listServicesIn{})
			if err != nil {
				t.Fatal(err)
			}
			var list struct {
				Services []struct {
					Coverage map[string]bool `json:"coverage"`
				} `json:"services"`
			}
			remarshal(t, out, &list)
			got := map[string]bool{}
			for name := range list.Services[0].Coverage {
				got[name] = true
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("list_services names %v, want %v", got, want)
			}

			for tool, call := range map[string]func() (any, error){
				"service_status": func() (any, error) {
					_, out, err := app.toolServiceStatus(ctx, nil, serviceIDIn{ServiceID: "app"})
					return out, err
				},
				"incident_context": func() (any, error) {
					_, out, err := app.toolIncidentContext(ctx, nil, incidentIn{ServiceID: "app"})
					return out, err
				},
			} {
				out, err := call()
				if err != nil {
					t.Fatalf("%s: %v", tool, err)
				}
				var body struct {
					Sources []evidence.SourceOutcome `json:"sources"`
				}
				remarshal(t, out, &body)
				got := map[string]bool{}
				for _, source := range body.Sources {
					got[string(source.Kind)] = true
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("%s names %v, want %v", tool, got, want)
				}
			}

			// The capability output still names each kind of the binary.
			_, out, err = app.toolCapabilities(ctx, nil, emptyIn{})
			if err != nil {
				t.Fatal(err)
			}
			var capabilities struct {
				AdapterKinds []string `json:"adapter_kinds"`
			}
			remarshal(t, out, &capabilities)
			if len(capabilities.AdapterKinds) != len(kinds) {
				t.Errorf("adapter_kinds %v, want %d kinds", capabilities.AdapterKinds, len(kinds))
			}
		})
	}
}

// TestCoverageSchemaRequiresOnlyReportedKinds detects a schema that refuses the
// coverage of a service without a source of a new kind.
func TestCoverageSchemaRequiresOnlyReportedKinds(t *testing.T) {
	schema := coverageSchema()
	if !reflect.DeepEqual(schema.Required, firstReleaseKinds) {
		t.Errorf("required %v, want %v", schema.Required, firstReleaseKinds)
	}
	if len(schema.Properties) != len(builtinKinds()) {
		t.Errorf("%d properties, want %d", len(schema.Properties), len(builtinKinds()))
	}
}

func remarshal(t *testing.T, in, out any) {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatal(err)
	}
}
