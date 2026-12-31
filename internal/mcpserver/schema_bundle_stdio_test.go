package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/version"
)

// This test validates the current wire responses against the published
// schemas of the committed bundle, not only against the schemas that the
// server holds in memory. It also checks that the schemas the tools
// advertise on the wire are the published files.
func TestStdioPublishedSchemaBundle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	bundleDir := filepath.Join("..", "..", "schemas", "v"+version.SchemaVersion, "tools", "base")
	entries, err := os.ReadDir(bundleDir)
	if err != nil {
		t.Fatalf("the published schema bundle is missing: %v", err)
	}
	outputSchemas := make(map[string]*jsonschema.Resolved)
	bundleJSON := make(map[string][]byte)
	for _, entry := range entries {
		name := entry.Name()
		var tool string
		var kind string
		switch {
		case strings.HasSuffix(name, ".output.schema.json"):
			tool, kind = strings.TrimSuffix(name, ".output.schema.json"), "output"
		case strings.HasSuffix(name, ".input.schema.json"):
			tool, kind = strings.TrimSuffix(name, ".input.schema.json"), "input"
		default:
			continue
		}
		raw, err := os.ReadFile(filepath.Join(bundleDir, name))
		if err != nil {
			t.Fatal(err)
		}
		bundleJSON[tool+"."+kind] = raw
		if kind != "output" {
			continue
		}
		var schema jsonschema.Schema
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatalf("published schema %s: %v", name, err)
		}
		resolved, err := schema.Resolve(&jsonschema.ResolveOptions{ValidateDefaults: true})
		if err != nil {
			t.Fatalf("published schema %s resolve: %v", name, err)
		}
		outputSchemas[tool] = resolved
	}
	if len(outputSchemas) != 7 {
		t.Fatalf("the published bundle holds %d output schemas, want 7", len(outputSchemas))
	}

	t0 := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"key": "schema-app", "name": "schema-app",
			"results": []map[string]any{{
				"success": true, "status": 200, "timestamp": t0.Format(time.RFC3339),
			}},
		}})
	}))
	defer upstream.Close()
	lokiUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "streams",
				"result": []map[string]any{{
					"stream": map[string]string{"container": "schema-app"},
					"values": [][]string{{strconv.FormatInt(t0.UnixNano(), 10), "level=info schema fixture"}},
				}},
			},
		})
	}))
	defer lokiUpstream.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := `version: 1
limits:
  default_window: 15m
sources:
  gatus:
    kind: gatus
    base_url: ` + upstream.URL + `
  loki:
    kind: loki
    base_url: ` + lokiUpstream.URL + `
services:
  - id: schema-service
    sources:
      gatus: { source: gatus, endpoint_key: schema-app }
      loki: { source: loki, selector: '{container="schema-app"}', retention: 24h }
`
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "bundle-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v\nstderr:\n%s", err, stderr.String())
	}
	defer func() { _ = session.Close() }()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The advertised schemas are the published files. The comparison
	// normalizes the JSON, so a key order or a whitespace difference is not
	// a defect.
	for _, tool := range tools.Tools {
		for _, kind := range []string{"input", "output"} {
			published, ok := bundleJSON[tool.Name+"."+kind]
			if !ok {
				t.Errorf("the published bundle has no %s schema of %s", kind, tool.Name)
				continue
			}
			var advertised any
			raw, err := json.Marshal(map[string]any{"input": tool.InputSchema, "output": tool.OutputSchema}[kind])
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &advertised); err != nil {
				t.Fatal(err)
			}
			var publishedValue any
			if err := json.Unmarshal(published, &publishedValue); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(advertised, publishedValue) {
				t.Errorf("tool %s advertises a %s schema that differs from the published bundle; run make schema-bundle", tool.Name, kind)
			}
		}
	}

	call := func(name string, arguments map[string]any) *mcp.CallToolResult {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: arguments})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if result.IsError {
			t.Fatalf("%s returned an error: %s", name, mustJSON(t, result))
		}
		if result.StructuredContent == nil {
			t.Fatalf("%s returned no structured content", name)
		}
		validateWireResult(t, name, result, outputSchemas[name])
		return result
	}

	call("evidence_capabilities", nil)
	call("list_services", map[string]any{})
	status := call("service_status", map[string]any{"service_id": "schema-service"})
	call("incident_context", map[string]any{"service_id": "schema-service"})
	call("search_logs", map[string]any{"service_id": "schema-service"})
	call("failed_crons", map[string]any{})

	var statusBody struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	executableE2EDecode(t, structuredBytes(t, status), &statusBody)
	if len(statusBody.Items) == 0 {
		t.Fatal("service_status returned no item id")
	}
	call("get_evidence", map[string]any{"id": statusBody.Items[0].ID})
}

// readVariantSchemas reads the published schema files of one variant
// directory of the bundle, keyed by tool name and kind.
func readVariantSchemas(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("the published schema bundle is missing: %v", err)
	}
	out := map[string][]byte{}
	for _, entry := range entries {
		name := entry.Name()
		var tool, kind string
		switch {
		case strings.HasSuffix(name, ".output.schema.json"):
			tool, kind = strings.TrimSuffix(name, ".output.schema.json"), "output"
		case strings.HasSuffix(name, ".input.schema.json"):
			tool, kind = strings.TrimSuffix(name, ".input.schema.json"), "input"
		default:
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		out[tool+"."+kind] = raw
	}
	return out
}

// TestStdioPublishedSchemaBundleScoped validates a session with a configured
// host against the published scoped schemas. The base test covers the tools
// of a configuration without scopes; this test covers the files of
// tools/scoped, which only a scoped session advertises.
func TestStdioPublishedSchemaBundleScoped(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	bundleDir := filepath.Join("..", "..", "schemas", "v"+version.SchemaVersion, "tools")
	baseJSON := readVariantSchemas(t, filepath.Join(bundleDir, "base"))
	scopedJSON := readVariantSchemas(t, filepath.Join(bundleDir, "scoped"))
	if len(scopedJSON) == 0 {
		t.Fatal("the published bundle holds no scoped schema")
	}
	resolve := func(raw []byte, name string) *jsonschema.Resolved {
		t.Helper()
		var schema jsonschema.Schema
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatalf("published schema %s: %v", name, err)
		}
		resolved, err := schema.Resolve(&jsonschema.ResolveOptions{ValidateDefaults: true})
		if err != nil {
			t.Fatalf("published schema %s resolve: %v", name, err)
		}
		return resolved
	}
	scopedOutputs := map[string]*jsonschema.Resolved{}
	for key, raw := range scopedJSON {
		if strings.HasSuffix(key, ".output") {
			scopedOutputs[strings.TrimSuffix(key, ".output")] = resolve(raw, key)
		}
	}

	t0 := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"key": "schema-app", "name": "schema-app",
			"results": []map[string]any{{
				"success": true, "status": 200, "timestamp": t0.Format(time.RFC3339),
			}},
		}})
	}))
	defer upstream.Close()

	configPath := writeScopeConfig(t, `version: 1
limits:
  default_window: 15m
sources:
  gatus:
    kind: gatus
    base_url: `+upstream.URL+`
services:
  - id: schema-service
    sources:
      gatus: { source: gatus, endpoint_key: schema-app }
hosts:
  - id: schema-host
    members: [schema-service]
`)

	binary := stdioTestBinary(t, ctx)
	session := startScopeSession(t, ctx, binary, configPath)

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The advertised schemas are the published files: the scoped file when
	// the bundle holds one for the tool, the base file otherwise.
	for _, tool := range tools.Tools {
		for _, kind := range []string{"input", "output"} {
			key := tool.Name + "." + kind
			published, ok := scopedJSON[key]
			if !ok {
				published, ok = baseJSON[key]
			}
			if !ok {
				t.Errorf("the published bundle has no %s schema of %s", kind, tool.Name)
				continue
			}
			var advertised any
			raw, err := json.Marshal(map[string]any{"input": tool.InputSchema, "output": tool.OutputSchema}[kind])
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &advertised); err != nil {
				t.Fatal(err)
			}
			var publishedValue any
			if err := json.Unmarshal(published, &publishedValue); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(advertised, publishedValue) {
				t.Errorf("tool %s advertises a %s schema that differs from the published bundle; run make schema-bundle", tool.Name, kind)
			}
		}
	}
	// The scoped session really advertises the scoped variant, so the
	// comparison above reads the scoped files and not only the base files.
	for _, key := range []string{"list_services.output", "incident_context.input"} {
		var scopedValue, baseValue any
		if err := json.Unmarshal(scopedJSON[key], &scopedValue); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(baseJSON[key], &baseValue); err != nil {
			t.Fatal(err)
		}
		if reflect.DeepEqual(scopedValue, baseValue) {
			t.Errorf("the published %s schema equals its base variant, so the scoped session proves nothing", key)
		}
	}

	call := func(name string, arguments map[string]any) *mcp.CallToolResult {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: arguments})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if result.IsError {
			t.Fatalf("%s returned an error: %s", name, mustJSON(t, result))
		}
		if result.StructuredContent == nil {
			t.Fatalf("%s returned no structured content", name)
		}
		schema, ok := scopedOutputs[name]
		if !ok {
			t.Fatalf("the published bundle has no scoped output schema of %s", name)
		}
		validateWireResult(t, name, result, schema)
		return result
	}

	call("evidence_capabilities", nil)
	call("list_services", map[string]any{})
	// The host scope arguments validate against the published scoped input
	// schema, which the base input schema refuses.
	hostArgs := map[string]any{"host_id": "schema-host"}
	if err := resolve(scopedJSON["incident_context.input"], "incident_context.input").Validate(hostArgs); err != nil {
		t.Fatalf("host scope arguments do not match the published scoped input schema: %v", err)
	}
	call("incident_context", hostArgs)
}
