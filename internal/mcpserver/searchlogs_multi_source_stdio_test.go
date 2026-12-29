package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// searchLogsOutcome is the part of one source outcome that this test reads.
type searchLogsOutcome struct {
	Kind      string `json:"kind"`
	Status    string `json:"status"`
	Reason    string `json:"reason"`
	Complete  bool   `json:"complete"`
	ItemCount int    `json:"item_count"`
}

// searchLogsSourcedOut is a local copy of the search_logs output. It holds a
// pointer for sources, so the test can prove that the field is absent.
type searchLogsSourcedOut struct {
	ServiceID string `json:"service_id"`
	Items     []struct {
		Kind       string         `json:"kind"`
		Source     string         `json:"source"`
		Attributes map[string]any `json:"attributes"`
	} `json:"items"`
	Source           searchLogsOutcome    `json:"source"`
	Sources          *[]searchLogsOutcome `json:"sources"`
	Complete         bool                 `json:"complete"`
	SourceComplete   bool                 `json:"source_complete"`
	DeliveryComplete bool                 `json:"delivery_complete"`
	ByteBudget       int                  `json:"byte_budget"`
	ByteSize         int                  `json:"byte_size"`
	OmittedItems     int                  `json:"omitted_items"`
}

// lines gives the log line of each item.
func (out searchLogsSourcedOut) lines() []string {
	lines := make([]string, 0, len(out.Items))
	for _, item := range out.Items {
		line, _ := item.Attributes["line"].(string)
		lines = append(lines, line)
	}
	return lines
}

// hasLine reports whether a log line holds the text.
func (out searchLogsSourcedOut) hasLine(text string) bool {
	for _, line := range out.lines() {
		if strings.Contains(line, text) {
			return true
		}
	}
	return false
}

// outcome gives one per-source outcome.
func (out searchLogsSourcedOut) outcome(t *testing.T, kind string) searchLogsOutcome {
	t.Helper()
	if out.Sources == nil {
		t.Fatalf("the response has no sources field")
	}
	for _, source := range *out.Sources {
		if source.Kind == kind {
			return source
		}
	}
	t.Fatalf("the response has no %s source: %+v", kind, *out.Sources)
	return searchLogsOutcome{}
}

// TestStdioSearchLogsSources covers issue 264. It proves the per-source
// outcomes, the records of both sources, one failed source, the fair line
// share, and the local OpenSearch filter.
func TestStdioSearchLogsSources(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	// The fake credential comes from parts. The runtime adds it to the
	// redaction rules, so a search argument cannot probe it.
	secret := strings.Join([]string{"fixture", "search", "credential", "quartz"}, "-")
	t.Setenv("SEARCHLOGS_OS_TOKEN", secret)

	t0 := time.Now().UTC().Truncate(time.Second).Add(-5 * time.Minute)
	var lokiFails, searchFails, searchMore, lokiLong, lokiFew, lokiSlow atomic.Bool

	lokiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/loki/api/v1/query_range" {
			http.NotFound(w, r)
			return
		}
		if lokiFails.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if lokiSlow.Load() {
			select {
			case <-time.After(10 * time.Second):
			case <-r.Context().Done():
				return
			}
		}
		limit := 0
		if value := r.URL.Query().Get("limit"); value != "" {
			limit, _ = strconv.Atoi(value)
		}
		// Six somewhat noisy lines, so this source has more than its share.
		var values [][]string
		for index := 0; index < 6; index++ {
			at := t0.Add(time.Duration(index) * time.Second)
			line := fmt.Sprintf("loki-noisy line %d", index)
			if lokiLong.Load() {
				line += strings.Repeat(" padding", 400)
			}
			values = append(values, []string{strconv.FormatInt(at.UnixNano(), 10), line})
		}
		if lokiFew.Load() {
			values = values[:2]
		}
		if limit > 0 && len(values) > limit {
			values = values[:limit]
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "streams",
				"result":     []map[string]any{{"stream": map[string]string{"app": "example"}, "values": values}},
			},
		})
	}))
	defer lokiServer.Close()

	opensearchServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "only GET", http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`{"name":"node-1.example.internal","cluster_name":"example-cluster","version":{"distribution":"opensearch","number":"3.10.1"}}`))
		case "/app-logs/_search":
			if searchFails.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			// The request keeps the fixed query of the binding.
			if !strings.Contains(r.URL.Query().Get("q"), "level:ERROR AND service:api") {
				http.Error(w, "the request does not use the binding query", http.StatusBadRequest)
				return
			}
			limit := 100
			if value := r.URL.Query().Get("size"); value != "" {
				if size, err := strconv.Atoi(value); err == nil {
					limit = size
				}
			}
			messages := []string{"alpha request ok", "beta token=" + secret, "gamma timeout"}
			hits := make([]map[string]any, 0, len(messages))
			for index, message := range messages {
				at := t0.Add(time.Duration(index+10) * time.Second).Format("2006-01-02T15:04:05.000Z")
				hits = append(hits, map[string]any{
					"_index": "app-logs", "_id": fmt.Sprintf("doc-%d", index),
					"_source": map[string]any{"@timestamp": at, "message": message, "level": "info", "service": "api"},
				})
			}
			if len(hits) > limit {
				hits = hits[:limit]
			}
			total := len(messages)
			if searchMore.Load() {
				total = 50
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"took": 4, "timed_out": false,
				"_shards": map[string]any{"total": 1, "successful": 1, "skipped": 0, "failed": 0},
				"hits": map[string]any{
					"total": map[string]any{"value": total, "relation": "eq"},
					"hits":  hits,
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer opensearchServer.Close()

	binding := `{ source: search, indices: [app-logs], query: "level:ERROR AND service:api", time_field: "@timestamp", message_field: message, fields: ["@timestamp", message, level, service] }`
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := fmt.Sprintf(`version: 1
limits:
  default_window: 15m
  max_log_lines: 20
  total_timeout: 3s
  max_incident_response_bytes: 16384
sources:
  loki:
    kind: loki
    base_url: %s
  search:
    kind: opensearch
    base_url: %s
    auth:
      scheme: bearer
      token_env: SEARCHLOGS_OS_TOKEN
services:
  - id: both
    sources:
      loki: { source: loki, selector: '{app="example"}', retention: 24h }
      opensearch: %s
  - id: loki-only
    sources:
      loki: { source: loki, selector: '{app="example"}', retention: 24h }
  - id: search-only
    sources:
      opensearch: %s
  - id: loki-and-health
    sources:
      loki: { source: loki, selector: '{app="example"}', retention: 24h }
      opensearch: { source: search }
  - id: search-no-indices
    sources:
      opensearch: { source: search }
`, lokiServer.URL, opensearchServer.URL, binding, binding)
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}

	binary := stdioTestBinary(t, ctx)
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "search-logs-sources", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v\nstderr:\n%s", err, stderr.String())
	}
	defer func() { _ = session.Close() }()

	search := func(t *testing.T, service string, args map[string]any) (searchLogsSourcedOut, []byte, bool) {
		t.Helper()
		arguments := map[string]any{"service_id": service, "duration": "1h"}
		for key, value := range args {
			arguments[key] = value
		}
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "search_logs", Arguments: arguments})
		if err != nil {
			t.Fatalf("call search_logs: %v", err)
		}
		var raw []byte
		if result.IsError && len(result.Content) == 1 {
			if content, ok := result.Content[0].(*mcp.TextContent); ok {
				raw = []byte(content.Text)
			}
		} else {
			raw = mustJSON(t, result.StructuredContent)
		}
		var out searchLogsSourcedOut
		executableE2EDecode(t, raw, &out)
		return out, raw, result.IsError
	}

	t.Run("a single log source keeps the present output", func(t *testing.T) {
		out, raw, isError := search(t, "loki-only", map[string]any{"limit": 10})
		if isError {
			t.Fatalf("the read failed: %s", raw)
		}
		if out.Sources != nil {
			t.Fatalf("a one-source read has a sources field: %s", raw)
		}
		if !out.Complete || out.Source.Kind != "loki" || len(out.Items) != 6 {
			t.Fatalf("one-source read=%+v", out)
		}
	})

	t.Run("two sources report each outcome", func(t *testing.T) {
		out, raw, isError := search(t, "both", map[string]any{"limit": 20})
		if isError {
			t.Fatalf("the read failed: %s", raw)
		}
		if out.Sources == nil || len(*out.Sources) != 2 {
			t.Fatalf("the per-source outcomes are missing: %s", raw)
		}
		if kinds := []string{(*out.Sources)[0].Kind, (*out.Sources)[1].Kind}; kinds[0] != "loki" || kinds[1] != "opensearch" {
			t.Fatalf("source kinds=%v: %s", kinds, raw)
		}
		if out.Source.Kind != "loki" {
			t.Fatalf("source names %q, want the first log source loki", out.Source.Kind)
		}
		if !out.Complete || !out.hasLine("loki-noisy") || !out.hasLine("alpha request ok") {
			t.Fatalf("the records of both sources are missing: %s", raw)
		}
		for _, item := range out.Items {
			if item.Kind != "log_line" {
				t.Fatalf("search_logs returned a %s item: %s", item.Kind, raw)
			}
		}
	})

	t.Run("an OpenSearch service reads its records", func(t *testing.T) {
		out, raw, isError := search(t, "search-only", map[string]any{"limit": 20})
		if isError {
			t.Fatalf("the read failed: %s", raw)
		}
		if out.Sources != nil {
			t.Fatalf("a one-source read has a sources field: %s", raw)
		}
		if out.Source.Kind != "opensearch" || !out.Complete || len(out.Items) != 3 {
			t.Fatalf("opensearch read=%+v: %s", out, raw)
		}
	})

	t.Run("a failed source keeps the other records", func(t *testing.T) {
		lokiFails.Store(true)
		defer lokiFails.Store(false)
		out, raw, isError := search(t, "both", map[string]any{"limit": 20})
		if isError {
			t.Fatalf("one failed source made the tool an error: %s", raw)
		}
		failed := out.outcome(t, "loki")
		if failed.Status != "error" || failed.Reason == "" {
			t.Fatalf("loki outcome=%+v: %s", failed, raw)
		}
		if out.Complete || out.SourceComplete {
			t.Fatalf("an incomplete source gave complete=true: %s", raw)
		}
		if len(out.Items) == 0 || !out.hasLine("alpha request ok") {
			t.Fatalf("the records of the other source are missing: %s", raw)
		}
	})

	t.Run("the search source failure keeps the Loki records", func(t *testing.T) {
		searchFails.Store(true)
		defer searchFails.Store(false)
		out, raw, isError := search(t, "both", map[string]any{"limit": 20})
		if isError {
			t.Fatalf("one failed source made the tool an error: %s", raw)
		}
		failed := out.outcome(t, "opensearch")
		if failed.Status == "ok" {
			t.Fatalf("opensearch outcome=%+v: %s", failed, raw)
		}
		if out.Complete || !out.hasLine("loki-noisy") {
			t.Fatalf("the Loki records are lost: %s", raw)
		}
	})

	t.Run("no source left is an error", func(t *testing.T) {
		lokiFails.Store(true)
		searchFails.Store(true)
		defer lokiFails.Store(false)
		defer searchFails.Store(false)
		_, raw, isError := search(t, "both", map[string]any{"limit": 20})
		if !isError {
			t.Fatalf("two failed sources did not give an error: %s", raw)
		}
		var failure struct{ Error, Reason string }
		executableE2EDecode(t, raw, &failure)
		if failure.Reason != "upstream_error" || !strings.Contains(failure.Error, "loki: ") || !strings.Contains(failure.Error, "opensearch: ") {
			t.Fatalf("the error does not give the reason and each source: %s", raw)
		}
	})

	t.Run("the limit is shared and the spare goes to the other source", func(t *testing.T) {
		// Loki returns two lines, so it does not fill its own page. The
		// OpenSearch page holds three hits. The share takes one line of each
		// source in a round, so Loki keeps both lines and OpenSearch keeps the
		// first line of its page.
		lokiFew.Store(true)
		defer lokiFew.Store(false)
		out, raw, isError := search(t, "both", map[string]any{"limit": 3})
		if isError {
			t.Fatalf("search failed: %s", raw)
		}
		if len(out.Items) > 3 {
			t.Fatalf("%d items for the limit 3: %s", len(out.Items), raw)
		}
		loki := out.outcome(t, "loki")
		if loki.ItemCount != 2 || !loki.Complete {
			t.Fatalf("loki keeps %+v, want both lines complete", loki)
		}
		searchKind := out.outcome(t, "opensearch")
		if searchKind.ItemCount != 1 {
			t.Fatalf("OpenSearch keeps %d lines, want 1: %s", searchKind.ItemCount, raw)
		}
		if !out.hasLine("gamma timeout") {
			t.Fatalf("the share does not keep the newest OpenSearch line: %s", raw)
		}
		if searchKind.Complete || searchKind.Reason != "truncated" {
			t.Fatalf("the source that lost records reports %+v: %s", searchKind, raw)
		}
		if out.Complete {
			t.Fatalf("an omitted record gave complete=true: %s", raw)
		}
	})

	t.Run("the text filter runs on the redacted record", func(t *testing.T) {
		out, raw, isError := search(t, "both", map[string]any{"limit": 20, "text": "alpha"})
		if isError {
			t.Fatalf("the filtered read failed: %s", raw)
		}
		filtered := searchLogsSourceItems(out, "opensearch")
		if len(filtered) != 1 || !strings.Contains(filtered[0], "alpha request ok") {
			t.Fatalf("the filtered records are %v", filtered)
		}
		// The credential is a redaction rule, so a text argument cannot find
		// the value that the redaction removed.
		probe, probeRaw, probeFailed := search(t, "both", map[string]any{"limit": 20, "text": secret})
		if probeFailed {
			t.Fatalf("the probe read failed: %s", probeRaw)
		}
		if len(searchLogsSourceItems(probe, "opensearch")) != 0 {
			t.Fatalf("a text argument probed a redacted value: %s", probeRaw)
		}
		if bytes.Contains(probeRaw, []byte(secret)) {
			t.Fatalf("the response holds the credential: %s", probeRaw)
		}
	})

	t.Run("the regex filter reaches the search source", func(t *testing.T) {
		out, raw, isError := search(t, "both", map[string]any{"limit": 20, "regex": "^(alpha|gamma) "})
		if isError {
			t.Fatalf("the filtered read failed: %s", raw)
		}
		if lines := searchLogsSourceItems(out, "opensearch"); len(lines) != 2 || !out.Complete {
			t.Fatalf("complete=%t, the filtered records are %v", out.Complete, lines)
		}
	})

	t.Run("a filter on one page of more hits is incomplete", func(t *testing.T) {
		searchMore.Store(true)
		defer searchMore.Store(false)
		for text, items := range map[string]int{"alpha": 1, "absent": 0} {
			out, raw, isError := search(t, "search-only", map[string]any{"limit": 20, "text": text})
			if isError {
				t.Fatalf("the filtered read failed: %s", raw)
			}
			if len(out.Items) != items || out.Complete || out.Source.Reason != "truncated" {
				t.Fatalf("text %q: complete=%t items=%d: %s", text, out.Complete, len(out.Items), raw)
			}
		}
	})

	t.Run("one total timeout covers both sources", func(t *testing.T) {
		// Loki does not answer. The OpenSearch read still returns its records
		// inside the one timeout of the call.
		lokiSlow.Store(true)
		defer lokiSlow.Store(false)
		started := time.Now()
		out, raw, isError := search(t, "both", map[string]any{"limit": 20})
		if elapsed := time.Since(started); elapsed > 8*time.Second {
			t.Fatalf("the read took %s", elapsed)
		}
		if isError {
			t.Fatalf("a slow source made the tool an error: %s", raw)
		}
		loki := out.outcome(t, "loki")
		if loki.Status == "ok" {
			t.Fatalf("loki answered after the timeout: %+v", loki)
		}
		if out.Complete || !out.hasLine("alpha request ok") {
			t.Fatalf("the records of the other source are missing: %s", raw)
		}
	})

	t.Run("a binding without indices is not a log source", func(t *testing.T) {
		_, raw, isError := search(t, "search-no-indices", map[string]any{})
		if !isError || !bytes.Contains(raw, []byte("binding_missing")) {
			t.Fatalf("the read gave isError=%t: %s", isError, raw)
		}
		out, raw, isError := search(t, "loki-and-health", map[string]any{"limit": 10})
		if isError || out.Sources != nil || out.Source.Kind != "loki" || !out.Complete || len(out.Items) != 6 {
			t.Fatalf("a health binding changes the Loki read, isError=%t: %s", isError, raw)
		}
	})

	t.Run("the byte budget covers the full response", func(t *testing.T) {
		// The long Loki lines are the oldest ones, so the budget removes them.
		lokiLong.Store(true)
		defer lokiLong.Store(false)
		out, raw, isError := search(t, "both", map[string]any{"limit": 20})
		if isError {
			t.Fatalf("the read failed: %s", raw)
		}
		if out.ByteBudget != 16384 || out.ByteSize > out.ByteBudget || len(raw) > out.ByteBudget {
			t.Fatalf("byte_size=%d, %d bytes, budget=%d", out.ByteSize, len(raw), out.ByteBudget)
		}
		loki, search := out.outcome(t, "loki"), out.outcome(t, "opensearch")
		if out.OmittedItems == 0 || out.DeliveryComplete || loki.ItemCount+out.OmittedItems != 6 || search.ItemCount != 3 {
			t.Fatalf("omitted=%d loki=%d opensearch=%d delivery_complete=%t", out.OmittedItems, loki.ItemCount, search.ItemCount, out.DeliveryComplete)
		}
		if out.Source != loki {
			t.Fatalf("source=%+v, want the first of sources %+v", out.Source, loki)
		}
	})
}

// searchLogsSourceItems gives the log lines that one source contributed.
func searchLogsSourceItems(out searchLogsSourcedOut, source string) []string {
	lines := []string{}
	for _, item := range out.Items {
		if item.Source != source {
			continue
		}
		line, _ := item.Attributes["line"].(string)
		lines = append(lines, line)
	}
	return lines
}
