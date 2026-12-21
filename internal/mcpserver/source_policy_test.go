package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
)

// TestSourcePolicyAppliesToEveryKind sets an auth block, a retry block, and a
// request limit on one source of each kind. The source echoes its credential.
// The test detects a kind that loses one of these rules.
func TestSourcePolicyAppliesToEveryKind(t *testing.T) {
	const secret = "fixture-secret-value"
	t.Setenv("HEM_POLICY_TOKEN", secret)
	stamp := time.Now().UTC().Add(-time.Minute)
	tests := map[string]struct{ binding, body string }{
		"gatus":        {"endpoint_key: k", fmt.Sprintf(`[{"name":"echo","group":"g","key":"k","results":[{"success":false,"timestamp":%q,"errors":["echo"]}]}]`, stamp.Format(time.RFC3339))},
		"docker":       {"container_name: c", `[{"Names":["/c"],"Image":"echo","State":"exited","Status":"echo"}]`},
		"loki":         {`selector: '{a="b"}'`, fmt.Sprintf(`{"status":"success","data":{"result":[{"stream":{"a":"b"},"values":[["%d","echo"]]}]}}`, stamp.UnixNano())},
		"healthchecks": {"check_tags: [x]", `{"checks":[{"name":"echo","tags":"x","status":"down"}]}`},
		"beszel":       {"system_name: s", `{"items":[{"name":"s","status":"echo"}]}`},
		"ntfy":         {"topic: t", fmt.Sprintf(`{"id":"1","time":%d,"event":"message","topic":"t","message":"echo"}`, stamp.Unix())},
	}
	for _, kind := range config.BindingKinds() {
		test, ok := tests[kind]
		if !ok {
			t.Errorf("kind %s has no case", kind)
			continue
		}
		t.Run(kind, func(t *testing.T) {
			var requests atomic.Int64
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Policy-Key") != secret {
					t.Error("a request has no credential")
				}
				if requests.Add(1) == 1 {
					http.Error(w, secret, http.StatusServiceUnavailable)
					return
				}
				_, _ = io.WriteString(w, strings.ReplaceAll(test.body, "echo", secret))
			}))
			defer server.Close()
			cfg, err := config.Parse([]byte(fmt.Sprintf(`version: 1
limits: {source_cache_ttl: 0s}
sources:
  src:
    kind: %s
    base_url: %q
    max_requests_per_minute: 2
    retry: {max_attempts: 2, base_delay: 10ms, max_delay: 10ms}
    auth: {scheme: header, header: X-Policy-Key, token_env: HEM_POLICY_TOKEN}
services:
  - id: app
    display_name: App
    sources:
      %s: {source: src, %s}
`, kind, server.URL, kind, test.binding)))
			if err != nil {
				t.Fatal(err)
			}
			app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), audit.New(io.Discard))
			if err != nil {
				t.Fatal(err)
			}
			read := func() string {
				t.Helper()
				_, out, err := app.toolIncidentContext(context.Background(), nil, incidentIn{ServiceID: "app"})
				if err != nil {
					t.Fatal(err)
				}
				raw, err := json.Marshal(out)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(raw), secret) {
					t.Fatal("the output contains the credential")
				}
				return string(raw)
			}
			if got := read(); !strings.Contains(got, `"status":"ok"`) || !strings.Contains(got, "[REDACTED]") {
				t.Fatalf("the retry gave no redacted evidence: %s", got)
			}
			if got := read(); !strings.Contains(got, `"reason":"request_budget_exceeded"`) {
				t.Fatalf("the attempts did not use the source budget: %s", got)
			}
			if requests.Load() != 2 {
				t.Fatalf("the source received %d requests, want 2", requests.Load())
			}
		})
	}
}
