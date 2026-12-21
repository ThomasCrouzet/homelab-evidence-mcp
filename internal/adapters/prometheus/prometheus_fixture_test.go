package prometheus

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
)

// fixtureFile reads one recorded Prometheus response.
func fixtureFile(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "upstream", "testdata", "prometheus", name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return string(raw)
}

func TestSnapshotScalarFixture(t *testing.T) {
	client := snapshotClient(t, fixtureFile(t, "query-scalar-v3.17.0.json"), emptyRules(), emptyAlerts())
	res, err := client.Snapshot(context.Background(), testServiceID, testRef())
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].Attributes["value"] != "42.5" {
		t.Fatalf("scalar fixture gave %+v", res.Items)
	}
	if got := res.Items[0].ObservedAt.Unix(); got != 1795089600 {
		t.Fatalf("scalar sample time %d", got)
	}
}

func TestSnapshotEmptyFixture(t *testing.T) {
	client := snapshotClient(t, fixtureFile(t, "query-empty-v3.17.0.json"), emptyRules(), emptyAlerts())
	res, err := client.Snapshot(context.Background(), testServiceID, testRef())
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if len(res.Items) != 0 || res.Discarded != 0 || res.Truncated || res.Partial {
		t.Fatalf("empty fixture gave %+v", res)
	}
}

func TestSnapshotAnnotationIsRedacted(t *testing.T) {
	// The fake secret is built from parts, never as one literal.
	secret := strings.Join([]string{"prometheus", "annotation", "fixture"}, "-")
	alerts := `{"status":"success","data":{"alerts":[{"labels":{"alertname":"ApiDown"},` +
		`"annotations":{"summary":"the token ` + secret + ` leaked"},` +
		`"state":"firing","activeAt":"2026-11-19T11:55:00Z","value":"0"}]}}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/query":
			_, _ = w.Write([]byte(vectorBody(sampleRecord(`{"__name__":"up","job":"api"}`, "1", testNow.Add(-time.Minute)))))
		case "/api/v1/rules":
			_, _ = w.Write([]byte(emptyRules()))
		case "/api/v1/alerts":
			_, _ = w.Write([]byte(alerts))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	hc := httpx.NewLockedClient(httpx.Options{Timeout: 2 * time.Second, Now: func() time.Time { return testNow }})
	if err := hc.RegisterDestination(testDest, server.URL); err != nil {
		t.Fatal(err)
	}
	engine, err := redaction.New([]redaction.Rule{{Exact: secret}})
	if err != nil {
		t.Fatal(err)
	}
	client := &Client{HTTP: hc, DestName: testDest, Redact: engine, Now: func() time.Time { return testNow }}

	res, err := client.Snapshot(context.Background(), testServiceID, testRef())
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	for _, item := range res.Items {
		if item.SourceID != "alerts" {
			continue
		}
		text, ok := item.Attributes["annotation_summary"].(string)
		if !ok {
			t.Fatalf("the alert kept no annotation: %+v", item.Attributes)
		}
		if strings.Contains(text, secret) || !strings.Contains(text, "REDACTED") {
			t.Fatalf("the annotation was not redacted: %q", text)
		}
		if item.RedactionsApplied < 1 {
			t.Fatalf("the annotation redaction was not counted: %+v", item)
		}
		return
	}
	t.Fatalf("the alert produced no item: %+v", res.Items)
}
