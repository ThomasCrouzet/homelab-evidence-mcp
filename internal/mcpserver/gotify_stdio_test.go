package mcpserver

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestStdioGotifyEvidence drives the executable against the documented Gotify
// message fixtures. The fixtures are synthetic and the server checks the
// X-Gotify-Key header on each request.
func TestStdioGotifyEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	token := "got" + "ify" + "fixture" + "value" + "9"
	leak := "gotify" + "-leak-" + "marker"
	dir := filepath.Join("..", "adapters", "upstream", "testdata", "gotify")
	page1, err := os.ReadFile(filepath.Join(dir, "messages-page-1-v3.2.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	page2, err := os.ReadFile(filepath.Join(dir, "messages-page-2-v3.2.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	errorBody, err := os.ReadFile(filepath.Join(dir, "error-application-404-v3.2.0.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page1), "backup job media-daily finished") {
		t.Fatal("the page fixture has no message to extend")
	}
	page1Text := strings.Replace(string(page1), "backup job media-daily finished", "backup job media-daily finished "+leak, 1)

	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("X-Gotify-Key") != token || r.Header.Get("Authorization") != "" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"unauthorized","errorCode":401,"errorDescription":""}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		query := r.URL.Query()
		switch r.URL.Path {
		case "/application/7/message":
			if query.Get("limit") != "200" {
				http.Error(w, "limit", http.StatusBadRequest)
				return
			}
			if !query.Has("since") {
				_, _ = w.Write([]byte(page1Text))
				return
			}
			if query.Get("since") == "2" {
				_, _ = w.Write(page2)
				return
			}
			http.NotFound(w, r)
		case "/application/8/message":
			id := 500
			if query.Has("since") {
				previous, convErr := strconv.Atoi(query.Get("since"))
				if convErr != nil || previous < 2 {
					http.Error(w, "since", http.StatusBadRequest)
					return
				}
				id = previous - 1
			}
			body := fmt.Sprintf(`{"paging":{"size":1,"limit":200,"since":%d,"next":"/application/8/message?limit=200&since=%d"},`+
				`"messages":[{"id":%d,"appid":8,"title":"Bounded","message":"message","priority":4,"date":"2026-12-04T08:45:00Z"}]}`,
				id, id, id)
			_, _ = w.Write([]byte(body))
		case "/application/11/message":
			_, _ = w.Write([]byte(`{"paging":{"size":0,"limit":200,"since":0},"messages":[]}`))
		case "/application/99/message":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write(errorBody)
		default:
			http.Error(w, "unexpected path "+r.URL.Path, http.StatusNotFound)
		}
	}))
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := `version: 1
limits:
  default_window: 1h
  max_incident_window: 24h
sources:
  got:
    kind: "gotify"
    base_url: ` + server.URL + `
    auth:
      scheme: "header"
      header: "X-Gotify-Key"
      token_env: "HEM_GOTIFY_TOKEN"
services:
  - id: app
    sources:
      gotify:
        source: got
        application_id: 7
        include_title: true
        include_message: true
  - id: absent
    sources:
      gotify:
        source: got
        application_id: 99
        include_title: true
        include_message: true
  - id: bounded
    sources:
      gotify:
        source: got
        application_id: 8
  - id: quiet
    sources:
      gotify:
        source: got
        application_id: 11
redact:
  - exact: ` + leak + `
`
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Env = append(os.Environ(), "HEM_GOTIFY_TOKEN="+token)
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "gotify-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v\nstderr:\n%s", err, stderr.String())
	}
	defer func() { _ = session.Close() }()

	type item struct {
		Source            string         `json:"source"`
		Kind              string         `json:"kind"`
		Severity          string         `json:"severity"`
		Summary           string         `json:"summary"`
		RedactionsApplied int            `json:"redactions_applied"`
		Attributes        map[string]any `json:"attributes"`
		ObservedAt        time.Time      `json:"observed_at"`
	}
	type outcome struct {
		Kind             string `json:"kind"`
		Status           string `json:"status"`
		Reason           string `json:"reason"`
		Complete         bool   `json:"complete"`
		Discarded        int    `json:"discarded"`
		RetentionLimited bool   `json:"retention_limited"`
		Truncated        bool   `json:"truncated"`
	}
	type result struct {
		Items   []item    `json:"items"`
		Sources []outcome `json:"sources"`
	}
	call := func(service string) (result, string) {
		t.Helper()
		response, callErr := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "incident_context", Arguments: map[string]any{
				"service_id": service,
				"start":      "2026-12-04T07:00:00Z",
				"end":        "2026-12-04T09:00:00Z",
			},
		})
		if callErr != nil || response.IsError {
			t.Fatalf("%s failed: %v\n%s", service, callErr, stderr.String())
		}
		raw := string(mustJSON(t, response.StructuredContent))
		var out result
		executableE2EDecode(t, []byte(raw), &out)
		return out, raw
	}
	gotifySource := func(t *testing.T, out result) outcome {
		t.Helper()
		for _, entry := range out.Sources {
			if entry.Kind == "gotify" {
				return entry
			}
		}
		t.Fatalf("the gotify source is missing: %+v", out.Sources)
		return outcome{}
	}

	app, appRaw := call("app")
	if len(app.Items) != 3 {
		t.Fatalf("the app read gives %d items: %s", len(app.Items), appRaw)
	}
	if strings.Contains(appRaw, leak) || strings.Contains(appRaw, token) {
		t.Fatalf("the evidence shows a secret: %s", appRaw)
	}
	if !strings.Contains(appRaw, "[REDACTED]") {
		t.Fatalf("the redaction marker is missing: %s", appRaw)
	}
	for _, forbidden := range []string{"home::appliances", "brightness", "older-page-marker"} {
		if forbidden == "older-page-marker" {
			if !strings.Contains(appRaw, forbidden) {
				t.Fatalf("the last page text is missing: %s", appRaw)
			}
			continue
		}
		if strings.Contains(appRaw, forbidden) {
			t.Fatalf("the evidence shows extras %q: %s", forbidden, appRaw)
		}
	}
	severities := map[string]bool{"warning": true, "error": true, "info": true}
	foundRedaction := false
	for _, entry := range app.Items {
		if entry.Source != "gotify" || entry.Kind != "notification" {
			t.Fatalf("item identity: %+v", entry)
		}
		if !severities[entry.Severity] {
			t.Fatalf("item severity: %+v", entry)
		}
		if entry.RedactionsApplied > 0 {
			foundRedaction = true
		}
		if entry.Attributes["application_id"] != float64(7) {
			t.Fatalf("item application: %+v", entry.Attributes)
		}
	}
	if !foundRedaction {
		t.Fatalf("no item reports the redaction")
	}
	appSource := gotifySource(t, app)
	if appSource.Status != "ok" || appSource.Reason != "retention_limited" || appSource.Complete || !appSource.RetentionLimited || appSource.Truncated {
		t.Fatalf("app coverage: %+v", appSource)
	}

	absent, _ := call("absent")
	if len(absent.Items) != 0 {
		t.Fatalf("the absent application gives %d items", len(absent.Items))
	}
	absentSource := gotifySource(t, absent)
	if absentSource.Status != "error" || absentSource.Reason != "unmatched_binding" || absentSource.Complete {
		t.Fatalf("absent coverage: %+v", absentSource)
	}

	bounded, boundedRaw := call("bounded")
	boundedSource := gotifySource(t, bounded)
	if len(bounded.Items) != 5 || !boundedSource.Truncated || boundedSource.Complete || boundedSource.Reason != "truncated" {
		t.Fatalf("bounded coverage: %+v items=%d\n%s", boundedSource, len(bounded.Items), boundedRaw)
	}

	quiet, _ := call("quiet")
	quietSource := gotifySource(t, quiet)
	if len(quiet.Items) != 0 || quietSource.Complete || !quietSource.RetentionLimited || quietSource.Reason != "retention_limited" {
		t.Fatalf("quiet coverage: %+v items=%d", quietSource, len(quiet.Items))
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) < 5 {
		t.Fatalf("the server saw %d requests", len(requests))
	}
	for _, request := range requests {
		if !strings.HasPrefix(request, "GET /application/") {
			t.Fatalf("unexpected request: %s", request)
		}
		if !strings.Contains(request, "/message?") {
			t.Fatalf("a request does not use the message route: %s", request)
		}
		if strings.Contains(request, "/application?") || strings.Contains(request, "limit=100") || strings.Contains(request, "next=") {
			t.Fatalf("a request leaves the bounded page walk: %s", request)
		}
	}
}
