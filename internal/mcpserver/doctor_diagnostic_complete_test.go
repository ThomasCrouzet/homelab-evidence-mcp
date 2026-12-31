package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type diagnosticReport struct {
	Complete bool `json:"complete"`
	Sources  []struct {
		Name     string `json:"name"`
		Status   string `json:"status"`
		Reason   string `json:"reason"`
		Complete bool   `json:"complete"`
	} `json:"sources"`
}

// runDiagnostic starts one fixture server and runs the doctor on one binding.
// Exit code 1 is the documented code of an incomplete report.
func runDiagnostic(t *testing.T, kind, limits, binding, contentType, body string) diagnosticReport {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", contentType)
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configText := fmt.Sprintf(`version: 1
limits: { per_source_timeout: 30s, total_timeout: 60s%s }
sources:
  live: { kind: %s, base_url: %q }
services:
  - id: app
    sources:
      %s: { source: live, %s }
`, limits, kind, server.URL, kind, binding)
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr strings.Builder
	command := exec.CommandContext(ctx, stdioTestBinary(t, ctx), "--config", configPath, "--doctor", "--json")
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	var exitErr *exec.ExitError
	if err != nil && (!errors.As(err, &exitErr) || exitErr.ExitCode() != 1) {
		t.Fatalf("doctor exit=%v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	var report diagnosticReport
	if err := json.Unmarshal([]byte(stdout.String()), &report); err != nil {
		t.Fatalf("doctor JSON: %v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
	}
	if len(report.Sources) != 1 {
		t.Fatalf("sources: %+v", report)
	}
	return report
}

// A healthy binding with more than one record is not a diagnostic fault.
func TestStdioDoctorHealthyBindingIsComplete(t *testing.T) {
	now := time.Now().UTC().Add(-time.Minute)
	date := now.Format(time.RFC3339)
	old := now.Add(-time.Hour).Format(time.RFC3339)
	const gotifyPage = `{"paging":{"size":2,"limit":200,"since":%d%s},"messages":[` +
		`{"id":9,"appid":7,"title":"a","message":"a","priority":4,"date":"%s"},` +
		`{"id":8,"appid":7,"title":"b","message":"b","priority":4,"date":"%s"}]}`
	for name, test := range map[string]struct{ kind, binding, contentType, body string }{
		"metrics": {"metrics", "families: [lane_metric], labels: []", "text/plain; version=0.0.4",
			"# TYPE lane_metric gauge\nlane_metric{site=\"one\"} 1\nlane_metric{site=\"two\"} 2\n"},
		"grafana": {"grafana", `tags: ["env:test"]`, "application/json",
			fmt.Sprintf(`[{"id":2,"time":%d,"tags":["env:test"],"text":"b"},{"id":1,"time":%d,"tags":["env:test"],"text":"a"}]`,
				now.UnixMilli(), now.UnixMilli()-1000)},
		"loki": {"loki", `selector: '{container="app"}'`, "application/json",
			fmt.Sprintf(`{"status":"success","data":{"resultType":"streams","result":[{"stream":{"container":"app"},"values":[["%d","b"],["%d","a"]]}]}}`,
				now.UnixNano(), now.UnixNano()-1000)},
		// One line fits the diagnostic limit of one, so no truncation masks the
		// history coverage. The doctor clears the unknown history coverage of a
		// binding without retention, because it is not a diagnostic fault.
		"loki without retention": {"loki", `selector: '{container="app"}'`, "application/json",
			fmt.Sprintf(`{"status":"success","data":{"resultType":"streams","result":[{"stream":{"container":"app"},"values":[["%d","a"]]}]}}`,
				now.UnixNano())},
		"gotify": {"gotify", "application_id: 7", "application/json",
			fmt.Sprintf(gotifyPage, 0, "", date, date)},
		"gotify with older messages": {"gotify", "application_id: 7, retention: 24h", "application/json",
			fmt.Sprintf(gotifyPage, 8, `,"next":"/application/7/message?limit=200&since=8"`, date, old)},
	} {
		t.Run(name, func(t *testing.T) {
			report := runDiagnostic(t, test.kind, "", test.binding, test.contentType, test.body)
			if source := report.Sources[0]; !report.Complete || source.Status != "ok" || source.Reason != "" || !source.Complete {
				t.Fatalf("the doctor reports a healthy binding as incomplete: %+v", report)
			}
		})
	}
}

// A response above the body limit and an invalid record are real losses. The
// doctor must report them.
func TestStdioDoctorReportsRealLoss(t *testing.T) {
	now := time.Now().UTC().Add(-time.Minute)
	date := now.Format(time.RFC3339)
	const lokiPage = `{"status":"success","data":{"resultType":"streams","result":[{"stream":{"container":"app"},"values":[["%d","b"],["%d","a"]%s]}]}}`
	for name, test := range map[string]struct{ kind, limits, binding, contentType, body, reason string }{
		"metrics cut body": {"metrics", ", max_body_bytes: 4096", "families: [lane_metric], labels: []", "text/plain; version=0.0.4",
			"# TYPE lane_metric gauge\nlane_metric 1\n# TYPE other_metric gauge\n" + strings.Repeat("other_metric 1\n", 1000), "truncated"},
		"gotify invalid record": {"gotify", "", "application_id: 7", "application/json",
			`{"paging":{"size":2,"limit":200,"since":0},"messages":[{"id":9,"appid":7,"title":"a","message":"a","priority":4,"date":"` + date + `"},{"id":"bad"}]}`,
			"partial_invalid_records"},
		"gotify above the item limit": {"gotify", ", max_evidence_items: 1", "application_id: 7", "application/json",
			`{"paging":{"size":2,"limit":200,"since":0},"messages":[` +
				`{"id":9,"appid":7,"title":"a","message":"a","priority":4,"date":"` + date + `"},` +
				`{"id":8,"appid":7,"title":"b","message":"b","priority":4,"date":"` + date + `"}]}`,
			"truncated"},
		"loki invalid record": {"loki", "", `selector: '{container="app"}'`, "application/json",
			fmt.Sprintf(lokiPage, now.UnixNano(), now.UnixNano()-1000, `,["bad","c"]`), "partial_invalid_records"},
		"loki cut body": {"loki", ", max_body_bytes: 1024", `selector: '{container="app"}'`, "application/json",
			fmt.Sprintf(lokiPage, now.UnixNano(), now.UnixNano()-1000, "") + strings.Repeat(" ", 4096), "upstream_error"},
		"grafana invalid record": {"grafana", "", `tags: ["env:test"]`, "application/json",
			fmt.Sprintf(`[{"id":2,"time":%d,"tags":["env:test"],"text":"b"},{"id":"bad"}]`, now.UnixMilli()), "partial_invalid_records"},
		"grafana cut body": {"grafana", ", max_body_bytes: 1024", `tags: ["env:test"]`, "application/json",
			fmt.Sprintf(`[{"id":2,"time":%d,"tags":["env:test"],"text":"b"}]`, now.UnixMilli()) + strings.Repeat(" ", 4096), "upstream_error"},
		"grafana record outside the window": {"grafana", "", `tags: ["env:test"]`, "application/json",
			fmt.Sprintf(`[{"id":2,"time":%d,"tags":["env:test"],"text":"b"}]`, now.Add(-time.Hour).UnixMilli()), "truncated"},
		"grafana empty list": {"grafana", "", `tags: ["env:test"]`, "application/json", `[]`, "empty_result"},
	} {
		t.Run(name, func(t *testing.T) {
			report := runDiagnostic(t, test.kind, test.limits, test.binding, test.contentType, test.body)
			if source := report.Sources[0]; report.Complete || source.Complete || source.Reason != test.reason {
				t.Fatalf("the doctor hides a loss: %+v", report)
			}
		})
	}
}

// An empty Gotify history is a healthy binding, and the report must state that
// the read gave no message.
func TestStdioDoctorStatesAnEmptyGotifyHistory(t *testing.T) {
	report := runDiagnostic(t, "gotify", "", "application_id: 7", "application/json",
		`{"paging":{"size":0,"limit":200,"since":0},"messages":[]}`)
	if source := report.Sources[0]; !report.Complete || source.Status != "ok" || source.Reason != "empty_result" {
		t.Fatalf("empty Gotify history: %+v", report)
	}
}
