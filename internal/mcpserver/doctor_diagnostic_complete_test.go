package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A doctor read asks for one record to prove reachability, decoding, and a
// matching binding. More available records are not a diagnostic fault.
func TestStdioDoctorDiagnosticLimitIsComplete(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	metrics := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte("# HELP lane_metric Synthetic metric.\n# TYPE lane_metric gauge\nlane_metric{site=\"one\"} 1\nlane_metric{site=\"two\"} 2\n"))
	}))
	defer metrics.Close()
	now := time.Now().UTC().UnixMilli()
	grafana := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_, _ = w.Write([]byte(`[{"id":1,"time":` + doctorJSONNumber(now) + `,"timeEnd":` + doctorJSONNumber(now) + `,"tags":["env:test"],"text":"synthetic"}]`))
	}))
	defer grafana.Close()

	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	configText := `version: 1
limits:
  per_source_timeout: 5s
  total_timeout: 10s
sources:
  metrics-live:
    kind: metrics
    base_url: ` + metrics.URL + `
  grafana-live:
    kind: grafana
    base_url: ` + grafana.URL + `
services:
  - id: exporter
    sources:
      metrics: { source: metrics-live, families: [lane_metric], labels: [] }
  - id: annotations
    sources:
      grafana: { source: grafana-live, tags: ["env:test"] }
`
	if err := os.WriteFile(configPath, []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}
	binary := stdioTestBinary(t, ctx)
	var stdout, stderr strings.Builder
	command := exec.CommandContext(ctx, binary, "--config", configPath, "--doctor", "--json")
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	var report struct {
		Complete bool `json:"complete"`
		Sources  []struct {
			Name     string `json:"name"`
			Status   string `json:"status"`
			Reason   string `json:"reason"`
			Complete bool   `json:"complete"`
		} `json:"sources"`
	}
	if decodeErr := json.Unmarshal([]byte(stdout.String()), &report); decodeErr != nil {
		t.Fatalf("doctor JSON: %v\nstdout=%s\nstderr=%s", decodeErr, stdout.String(), stderr.String())
	}
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			t.Fatalf("doctor exit=%v\nstdout=%s\nstderr=%s", err, stdout.String(), stderr.String())
		}
	}
	if !report.Complete || len(report.Sources) != 2 {
		t.Fatalf("doctor report incomplete: %+v", report)
	}
	for _, source := range report.Sources {
		if source.Status != "ok" || source.Reason != "" || !source.Complete {
			t.Fatalf("source %s: status=%s reason=%s complete=%t", source.Name, source.Status, source.Reason, source.Complete)
		}
	}
}

func doctorJSONNumber(value int64) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}
