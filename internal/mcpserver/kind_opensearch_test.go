package mcpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/adapters/opensearch"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// opensearchHost gives one OpenSearch client to the collector.
type opensearchHost struct {
	stubHost
	client *opensearch.Client
}

func (h *opensearchHost) Adapters(evidence.SourceKind) map[string]any {
	return map[string]any{"os": h.client}
}

// TestOpensearchWindowKeepsPartialHealthResult proves that a search read with a
// cluster health read reports a partial health answer. The health snapshot can
// answer with timed_out true and one item, and that loss must keep the combined
// read incomplete.
func TestOpensearchWindowKeepsPartialHealthResult(t *testing.T) {
	now := time.Now().UTC()
	root := `{"name":"node-1","cluster_name":"example-cluster","version":{"distribution":"opensearch","number":"3.10.1"}}`
	search := `{"took":4,"timed_out":false,"_shards":{"total":1,"successful":1,"skipped":0,"failed":0},"hits":{"total":{"value":1,"relation":"eq"},"hits":[{"_index":"app-logs","_id":"doc-1","_source":{"@timestamp":"` +
		now.Add(-time.Minute).Format("2006-01-02T15:04:05.000Z") +
		`","message":"line","level":"info"}}]}}`
	health := `{"status":"green","timed_out":true,"number_of_nodes":1,"number_of_data_nodes":1,` +
		`"active_primary_shards":1,"active_shards":2,"relocating_shards":0,"initializing_shards":0,` +
		`"unassigned_shards":0,"delayed_unassigned_shards":0,"active_shards_percent_as_number":100.0}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(root))
		case "/app-logs/_search":
			_, _ = w.Write([]byte(search))
		case "/_cluster/health":
			_, _ = w.Write([]byte(health))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	hc := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second})
	if err := hc.RegisterDestination("os", server.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	host := &opensearchHost{client: &opensearch.Client{
		HTTP:         hc,
		DestName:     "os",
		Redact:       engine,
		Now:          func() time.Time { return now },
		MaxLineBytes: 512,
	}}
	ref := config.OpensearchRef{
		Source:         "os",
		Indices:        []string{"app-logs"},
		Query:          "level:ERROR",
		TimeField:      "@timestamp",
		MessageField:   "message",
		Fields:         []string{"@timestamp", "message", "level"},
		Size:           10,
		Timeout:        time.Second,
		TerminateAfter: 10,
		MaxWindow:      24 * time.Hour,
	}
	outcome, items := opensearchKind().Collector.Window(context.Background(), host, "logs", ref,
		registry.Window{Start: now.Add(-5 * time.Minute), End: now, Limit: 10})
	if outcome.Status != "ok" || len(items) != 2 {
		t.Fatalf("outcome %+v, items %d", outcome, len(items))
	}
	if outcome.Complete || outcome.Reason != "partial_fetch" {
		t.Fatalf("health partial answer gave outcome %+v", outcome)
	}
}
