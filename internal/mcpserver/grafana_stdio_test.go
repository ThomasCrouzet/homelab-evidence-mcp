package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// TestStdioGrafanaEvidence drives the executable against Grafana v13.4.0
// fixtures. Fixtures are documented replay. The server rejects each method
// except GET and each path outside /api/annotations.
func TestStdioGrafanaEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	token := strings.Repeat("gr", 4) + "Token" + strings.Repeat("9", 4)
	fixture, err := os.ReadFile(filepath.Join("..", "adapters", "upstream", "testdata", "grafana", "annotations-v13.4.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var requests []string
	var authHeaders []string
	failMode := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		authHeaders = append(authHeaders, r.Header.Get("Authorization"))
		failing := failMode
		mu.Unlock()
		if r.Method != http.MethodGet || r.URL.Path != "/api/annotations" {
			http.NotFound(w, r)
			return
		}
		if failing {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message":"upstream failure ` + token + `"}`))
			return
		}
		query := r.URL.RawQuery
		switch {
		case strings.Contains(query, "dashboardUID=ops-missing"):
			_, _ = w.Write([]byte(`[]`))
			return
		case strings.Contains(query, "tags=env%3Aredact"):
			_, _ = w.Write([]byte(`[{"id":9101,"time":1797762000000,"timeEnd":1797762000000,"tags":["env:redact"],"text":"annotation ` + token + `"}]`))
			return
		}
		_, _ = w.Write(fixture)
	}))
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := `version: 1
limits:
  default_window: 1h
  max_incident_window: 24h
sources:
  gr:
    kind: "grafana"
    base_url: ` + server.URL + `
    auth:
      scheme: "bearer"
      token_env: "HEM_GRAFANA_TOKEN"
services:
  - id: api
    sources:
      grafana:
        source: gr
        tags: [env:prod]
        include_text: true
  - id: api-two
    sources:
      grafana:
        source: gr
        tags: [env:prod]
        include_text: true
  - id: api-err
    sources:
      grafana:
        source: gr
        tags: [env:prod]
        include_text: true
  - id: ui
    sources:
      grafana:
        source: gr
        dashboard_uid: ops-overview
  - id: empty
    sources:
      grafana:
        source: gr
        dashboard_uid: ops-missing
  - id: many
    sources:
      grafana:
        source: gr
        tags: [env:many]
        limit: 2
  - id: redact
    sources:
      grafana:
        source: gr
        tags: [env:redact]
        include_text: true
`
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	var stderr lockedBuffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Env = append(os.Environ(), "HEM_GRAFANA_TOKEN="+token)
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "grafana-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v\nstderr:\n%s", err, stderr.String())
	}
	defer func() { _ = session.Close() }()

	decode := func(raw any) []evidence.Item {
		var body struct {
			Items []evidence.Item `json:"items"`
		}
		executableE2EDecode(t, mustJSON(t, raw), &body)
		return body.Items
	}

	// service_status is not served for grafana: its kind outcome is skipped.
	status, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "service_status", Arguments: map[string]any{"service_id": "api"},
	})
	if err != nil || status.IsError {
		t.Fatalf("service_status call failed: %v\n%s", err, stderr.String())
	}
	var statusBody executableE2EResponse
	executableE2EDecode(t, mustJSON(t, status.StructuredContent), &statusBody)
	sawSkipped := false
	for _, source := range statusBody.Sources {
		if source.Kind == "grafana" {
			sawSkipped = true
			if source.Status != "skipped" {
				t.Fatalf("service_status grafana outcome %+v", source)
			}
		}
	}
	if !sawSkipped {
		t.Fatalf("service_status has no grafana outcome: %s", mustJSON(t, status.StructuredContent))
	}

	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "incident_context", Arguments: map[string]any{
			"service_id": "api",
			"start":      "2026-12-20T08:20:00Z",
			"end":        "2026-12-20T11:20:00Z",
		},
	})
	if err != nil || result.IsError {
		t.Fatalf("incident_context failed: %v\n%s", err, stderr.String())
	}
	items := decode(result.StructuredContent)
	var incidentBody executableE2EResponse
	executableE2EDecode(t, mustJSON(t, result.StructuredContent), &incidentBody)
	grafanaOutcomeComplete := false
	for _, source := range incidentBody.Sources {
		if source.Kind == "grafana" {
			grafanaOutcomeComplete = source.Status == "ok" && source.Complete && source.ItemCount == 4
		}
	}
	if !grafanaOutcomeComplete {
		t.Fatalf("incident_context coverage: %s", mustJSON(t, result.StructuredContent))
	}
	var grafanaItems []evidence.Item
	for _, item := range items {
		if item.Source == "grafana" {
			grafanaItems = append(grafanaItems, item)
		}
	}
	if len(grafanaItems) != 4 {
		t.Fatalf("grafana items %d, want 4: %s", len(grafanaItems), mustJSON(t, result.StructuredContent))
	}
	stale := false
	alertWords := map[string]bool{}
	for _, item := range grafanaItems {
		if item.Kind != evidence.KindEvent {
			t.Fatalf("item kind %q", item.Kind)
		}
		if item.Attributes["history_only"] == true {
			if !strings.Contains(item.Summary, "not current state") {
				t.Fatalf("summary %q", item.Summary)
			}
			state, _ := item.Attributes["new_state"].(string)
			base := state
			if index := strings.IndexByte(state, ' '); index > 0 {
				base = state[:index]
			}
			expected := evidence.SeverityUnknown
			switch base {
			case "Normal":
				expected = evidence.SeverityInfo
			case "Alerting", "Pending", "Recovering":
				expected = evidence.SeverityWarning
			case "Error":
				expected = evidence.SeverityError
			}
			if item.Severity != expected {
				t.Fatalf("alert state %q severity %q, want %q", state, item.Severity, expected)
			}
			if _, ok := item.Attributes["new_state"]; ok {
				alertWords[item.Attributes["new_state"].(string)+"|"+item.Attributes["prev_state"].(string)] = true
			}
		}
		if item.Attributes["source_time_known"] != true {
			t.Fatalf("time attributes %v", item.Attributes)
		}
		if item.Freshness == evidence.FreshnessStale {
			stale = true
		}
	}
	if !alertWords["Alerting|Normal"] || !alertWords["NoData (NoData)|Alerting"] {
		t.Fatalf("alert words %v", alertWords)
	}
	if !stale {
		t.Fatal("a 2026-12-20 event read on 2026-12-22 must be stale")
	}
	firstJSON := string(mustJSON(t, result.StructuredContent))
	for _, forbidden := range []string{
		"ops-bot", "example.invalid", "gravatar", "release-2026-12-20",
		`"panelId"`, `"userId"`, `"userUID"`, `"dashboardUID"`, `"data"`,
		"deploy\"", "maintenance", "alertname:API latency", token, `"current_state"`,
	} {
		if strings.Contains(firstJSON, forbidden) {
			t.Fatalf("incident_context shows %q", forbidden)
		}
	}
	for _, want := range []string{"deploy api v2.14.0 to prod", "history_only", "NoData (NoData)"} {
		if !strings.Contains(firstJSON, want) {
			t.Fatalf("incident_context misses %q", want)
		}
	}
	mu.Lock()
	if len(requests) == 0 {
		mu.Unlock()
		t.Fatal("the server saw no request")
	}
	firstURI := requests[0]
	firstAuth := authHeaders[0]
	mu.Unlock()
	for _, want := range []string{"from=1797754800000", "to=1797765600000", "tags=env%3Aprod", "limit=100"} {
		if !strings.Contains(firstURI, want) {
			t.Fatalf("request %q misses %q", firstURI, want)
		}
	}
	if strings.Contains(firstURI, "dashboardUID") || strings.Contains(firstURI, "matchAny") {
		t.Fatalf("tags scope request %q", firstURI)
	}
	if firstAuth != "Bearer "+token {
		t.Fatal("request did not send the bearer token")
	}

	// An extra MCP argument does not change the configured scope.
	beforeScope := len(requests)
	extra, extraErr := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "incident_context", Arguments: map[string]any{
			"service_id": "api-two",
			"start":      "2026-12-20T08:20:00Z",
			"end":        "2026-12-20T11:20:00Z",
			"tags":       []string{"deploy"},
		},
	})
	if extraErr != nil || extra.IsError {
		// The schema rejects the unknown argument. A normal call still reads.
		if _, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "incident_context", Arguments: map[string]any{
				"service_id": "api-two",
				"start":      "2026-12-20T08:20:00Z",
				"end":        "2026-12-20T11:20:00Z",
			},
		}); err != nil {
			t.Fatalf("second incident_context failed: %v\n%s", err, stderr.String())
		}
	}
	mu.Lock()
	scopeRead := append([]string(nil), requests[beforeScope:]...)
	mu.Unlock()
	if len(scopeRead) != 1 {
		t.Fatalf("a second source read sends %d requests, want 1 with no stored response: %v", len(scopeRead), scopeRead)
	}
	for _, request := range scopeRead {
		if !strings.Contains(request, "tags=env%3Aprod") || strings.Contains(request, "deploy") {
			t.Fatalf("an MCP argument changed the scope: %q", request)
		}
	}

	// An empty array can hide a denied dashboard scope, so it is not complete.
	emptyResult, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "incident_context", Arguments: map[string]any{
			"service_id": "empty",
			"start":      "2026-12-20T08:20:00Z",
			"end":        "2026-12-20T11:20:00Z",
		},
	})
	if err != nil || emptyResult.IsError {
		t.Fatalf("empty incident_context failed: %v\n%s", err, stderr.String())
	}
	var emptyBody executableE2EResponse
	executableE2EDecode(t, mustJSON(t, emptyResult.StructuredContent), &emptyBody)
	sawEmpty := false
	for _, source := range emptyBody.Sources {
		if source.Kind == "grafana" {
			sawEmpty = true
			if source.Status != "ok" || source.Reason != "empty_result" || source.Complete {
				t.Fatalf("empty source outcome %+v", source)
			}
		}
	}
	if !sawEmpty || len(decode(emptyResult.StructuredContent)) != 0 {
		t.Fatalf("empty read %s", mustJSON(t, emptyResult.StructuredContent))
	}

	// A full page with a limit of 2 reports truncated and keeps 2 items.
	manyResult, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "incident_context", Arguments: map[string]any{
			"service_id": "many",
			"start":      "2026-12-20T08:20:00Z",
			"end":        "2026-12-20T11:20:00Z",
		},
	})
	if err != nil || manyResult.IsError {
		t.Fatalf("many incident_context failed: %v\n%s", err, stderr.String())
	}
	var manyBody executableE2EResponse
	executableE2EDecode(t, mustJSON(t, manyResult.StructuredContent), &manyBody)
	sawTruncated := false
	for _, source := range manyBody.Sources {
		if source.Kind == "grafana" {
			sawTruncated = true
			if source.Status != "ok" || source.Reason != "truncated" || source.Complete || !source.Truncated {
				t.Fatalf("truncated source outcome %+v", source)
			}
		}
	}
	if !sawTruncated || len(decode(manyResult.StructuredContent)) != 2 {
		t.Fatalf("truncated read %s", mustJSON(t, manyResult.StructuredContent))
	}

	// A credential in annotation text is redacted before it reaches evidence.
	redactResult, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "incident_context", Arguments: map[string]any{
			"service_id": "redact",
			"start":      "2026-12-20T08:20:00Z",
			"end":        "2026-12-20T11:20:00Z",
		},
	})
	if err != nil || redactResult.IsError {
		t.Fatalf("redact incident_context failed: %v\n%s", err, stderr.String())
	}
	redactJSON := string(mustJSON(t, redactResult.StructuredContent))
	if strings.Contains(redactJSON, token) {
		t.Fatal("annotation text shows the credential")
	}
	redacted := false
	for _, item := range decode(redactResult.StructuredContent) {
		if item.Source == "grafana" && item.RedactionsApplied > 0 {
			text, _ := item.Attributes["text"].(string)
			if strings.Contains(text, token) {
				t.Fatal("annotation text attribute shows the credential")
			}
			redacted = true
		}
	}
	if !redacted {
		t.Fatalf("redacted read has no redaction: %s", redactJSON)
	}

	// The dashboard scope comes from the binding only.
	beforeUI := len(requests)
	if dash, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "incident_context", Arguments: map[string]any{
			"service_id": "ui",
			"start":      "2026-12-20T08:20:00Z",
			"end":        "2026-12-20T11:20:00Z",
		},
	}); err != nil || dash.IsError {
		t.Fatalf("dashboard incident_context failed: %v\n%s", err, stderr.String())
	}
	mu.Lock()
	dashRead := requests[beforeUI:]
	mu.Unlock()
	if len(dashRead) != 1 || !strings.Contains(dashRead[0], "dashboardUID=ops-overview") || strings.Contains(dashRead[0], "tags=") {
		t.Fatalf("dashboard scope request %v", dashRead)
	}

	mu.Lock()
	failMode = true
	mu.Unlock()
	failed, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "incident_context", Arguments: map[string]any{
			"service_id": "api-err",
			"start":      "2026-12-20T08:20:00Z",
			"end":        "2026-12-20T11:20:00Z",
		},
	})
	if err != nil {
		t.Fatalf("failed incident_context transport error: %v", err)
	}
	var failedBody executableE2EResponse
	executableE2EDecode(t, mustJSON(t, failed.StructuredContent), &failedBody)
	foundError := false
	for _, source := range failedBody.Sources {
		if source.Kind != "grafana" {
			continue
		}
		foundError = true
		if source.Status != "error" || source.Complete {
			t.Fatalf("failed source %+v", source)
		}
		for _, forbidden := range []string{token, "upstream failure"} {
			if strings.Contains(source.Error, forbidden) {
				t.Fatalf("outcome error shows %q: %s", forbidden, source.Error)
			}
		}
	}
	if !foundError {
		t.Fatalf("failed read has no grafana outcome: %s", mustJSON(t, failed.StructuredContent))
	}

	mu.Lock()
	defer mu.Unlock()
	for _, request := range requests {
		method, uri, _ := strings.Cut(request, " ")
		if method != http.MethodGet {
			t.Fatalf("a non-GET request reached the server: %s", request)
		}
		if !strings.HasPrefix(uri, "/api/annotations?") {
			t.Fatalf("the adapter called a route outside the allowlist: %s", request)
		}
	}
	if logs := stderr.String(); strings.Contains(logs, token) {
		t.Fatalf("stderr shows the credential:\n%s", logs)
	}
}
