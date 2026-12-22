package mcpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/initconfig"
)

// initTemplateServers serves synthetic GET fixtures for every source kind of
// the stack templates. It counts every request, so a test can prove that the
// initializer and the validator send no request.
type initTemplateServers struct {
	base   map[string]string
	calls  atomic.Int64
	nonGET atomic.Int64
}

func fixtureCredential(index int) string {
	return strings.Repeat("f", 8) + "value" + strconv.Itoa(index)
}

func newInitTemplateServers(t *testing.T, env map[string]string) *initTemplateServers {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	t0 := now.Add(-2 * time.Minute)
	readFixture := func(kind, name string) string {
		raw, err := os.ReadFile(filepath.Join("..", "adapters", "upstream", "testdata", kind, name))
		if err != nil {
			t.Fatalf("read fixture %s/%s: %v", kind, name, err)
		}
		return string(raw)
	}
	gatusBody := fmt.Sprintf(`[{"name":"example-app","group":"example","key":"example-app","results":[{"success":false,"status":503,"timestamp":%q,"errors":["upstream unavailable"]}]}]`, t0.Format(time.RFC3339))
	dockerBody := fmt.Sprintf(`[{"Names":["/example-app"],"Image":"example/app:1","State":"restarting","Status":"Restarting (1) 2 seconds ago","Created":%d}]`, t0.Unix())
	lokiBody := fmt.Sprintf(`{"status":"success","data":{"resultType":"streams","result":[{"stream":{"container":"example-app"},"values":[[%q,"startup complete"]]}]}}`, strconv.FormatInt(t0.UnixNano(), 10))
	promQueryBody := fmt.Sprintf(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"__name__":"up","job":"example"},"value":[%d,"0"]}]}}`, t0.Unix())
	promRangeBody := fmt.Sprintf(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"__name__":"up","job":"example"},"values":[[%d,"1"],[%d,"0"]]}]}}`, t0.Add(-time.Minute).Unix(), t0.Unix())
	promRulesBody := `{"status":"success","data":{"groups":[{"rules":[{"name":"ExampleDown","type":"alerting","health":"ok"}]}]}}`
	promAlertsBody := fmt.Sprintf(`{"status":"success","data":{"alerts":[{"labels":{"alertname":"ExampleDown","severity":"critical"},"annotations":{"summary":"example alert"},"state":"firing","activeAt":%q,"value":"0"}]}}`, t0.Format(time.RFC3339))
	amStatusBody := `{"cluster":{"status":"ready"}}`
	amAlertsBody := fmt.Sprintf(`[{"labels":{"alertname":"ExampleDown","severity":"critical"},"annotations":{"summary":"example alert"},"startsAt":%q,"endsAt":"0001-01-01T00:00:00Z","fingerprint":"aa11bb22cc33dd44","status":{"state":"active","silencedBy":[],"inhibitedBy":[]}}]`, t0.Format(time.RFC3339))
	amSilencesBody := `[]`
	pveBodies := map[string]string{
		"/cluster/resources":       readFixture("proxmox", "cluster-resources-9.x.json"),
		"/nodes/example-a/status":  readFixture("proxmox", "node-status-9.x.json"),
		"/nodes/example-a/storage": readFixture("proxmox", "node-storage-9.x.json"),
		"/nodes/example-a/tasks":   readFixture("proxmox", "task-list-9.x.json"),
	}
	pbsBodies := map[string]string{
		"/status/datastore-usage": readFixture("proxmox-backup", "datastore-usage-4.2.15-1.json"),
		"/admin/datastore":        readFixture("proxmox-backup", "datastore-admin-4.2.15-1.json"),
		"/nodes/node-a/tasks":     readFixture("proxmox-backup", "tasks-success-4.2.15-1.json"),
	}
	expected := map[string]string{}
	if value := env["LOKI_TOKEN"]; value != "" {
		expected["loki"] = "Bearer " + value
	}
	if value := env["PROMETHEUS_PASSWORD"]; value != "" {
		expected["prometheus"] = "Basic " + base64.StdEncoding.EncodeToString([]byte("evidence-reader:"+value))
	}
	if value := env["ALERTMANAGER_PASSWORD"]; value != "" {
		expected["alertmanager"] = "Basic " + base64.StdEncoding.EncodeToString([]byte("am-reader:"+value))
	}
	if value := env["PROXMOX_TOKEN_SECRET"]; value != "" {
		expected["proxmox"] = "PVEAPIToken=monitoring@pve!readonly=" + value
	}
	if value := env["PBS_TOKEN_SECRET"]; value != "" {
		expected["proxmox_backup"] = "PBSAPIToken backup-reader@pbs!evidence:" + value
	}

	handlers := map[string]http.HandlerFunc{
		"gatus": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/endpoints/statuses" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(gatusBody))
		},
		"docker": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/containers/json" || r.URL.Query().Get("all") != "true" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(dockerBody))
		},
		"loki": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/loki/api/v1/query_range" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(lokiBody))
		},
		"prometheus": func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/query":
				_, _ = w.Write([]byte(promQueryBody))
			case "/api/v1/query_range":
				_, _ = w.Write([]byte(promRangeBody))
			case "/api/v1/rules":
				_, _ = w.Write([]byte(promRulesBody))
			case "/api/v1/alerts":
				_, _ = w.Write([]byte(promAlertsBody))
			default:
				http.NotFound(w, r)
			}
		},
		"alertmanager": func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v2/status":
				_, _ = w.Write([]byte(amStatusBody))
			case "/api/v2/alerts":
				_, _ = w.Write([]byte(amAlertsBody))
			case "/api/v2/silences":
				_, _ = w.Write([]byte(amSilencesBody))
			default:
				http.NotFound(w, r)
			}
		},
		"proxmox": func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/api2/json/") {
				http.NotFound(w, r)
				return
			}
			body, ok := pveBodies[strings.TrimPrefix(r.URL.Path, "/api2/json")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(body))
		},
		"proxmox_backup": func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/api2/json/") {
				http.NotFound(w, r)
				return
			}
			body, ok := pbsBodies[strings.TrimPrefix(r.URL.Path, "/api2/json")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write([]byte(body))
		},
	}

	servers := &initTemplateServers{base: map[string]string{}}
	kinds := make([]string, 0, len(handlers))
	for kind := range handlers {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	for _, kind := range kinds {
		handler := handlers[kind]
		wantAuth := expected[kind]
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			servers.calls.Add(1)
			if r.Method != http.MethodGet {
				servers.nonGET.Add(1)
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			if wantAuth != "" && r.Header.Get("Authorization") != wantAuth {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			handler(w, r)
		}))
		t.Cleanup(server.Close)
		if kind == "proxmox" || kind == "proxmox_backup" {
			servers.base[kind] = server.URL + "/api2/json"
		} else {
			servers.base[kind] = server.URL
		}
	}
	return servers
}

// TestStdioInitTemplateEvidence runs --init for every embedded template. It
// proves that --init and --validate send no request, that the generated file
// validates with its environment variables, and that the executable gets
// evidence from each source of the template against local fixture servers.
func TestStdioInitTemplateEvidence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	binary := stdioTestBinary(t, ctx)
	templates := initconfig.Templates()
	if len(templates) == 0 {
		t.Fatal("the embedded template list is empty")
	}
	for _, template := range templates {
		t.Run(template.Name, func(t *testing.T) {
			envMap := map[string]string{}
			var envList []string
			for index, name := range initconfig.EnvVars(template) {
				value := fixtureCredential(index)
				envMap[name] = value
				envList = append(envList, name+"="+value)
			}
			servers := newInitTemplateServers(t, envMap)
			dir := t.TempDir()
			configPath := filepath.Join(dir, "config.yaml")

			var initOut, initErr bytes.Buffer
			initCommand := exec.CommandContext(ctx, binary, "--init", template.Name, "--output", configPath)
			initCommand.Stdout = &initOut
			initCommand.Stderr = &initErr
			if err := initCommand.Run(); err != nil {
				t.Fatalf("--init failed: %v\nstderr: %s", err, initErr.String())
			}
			if !strings.Contains(initOut.String(), "--validate") {
				t.Fatalf("--init output has no --validate command: %s", initOut.String())
			}
			if servers.calls.Load() != 0 {
				t.Fatalf("--init sent %d network requests", servers.calls.Load())
			}

			content, err := os.ReadFile(configPath)
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := config.Parse(content)
			if err != nil {
				t.Fatalf("parse generated file: %v", err)
			}
			if len(parsed.Services) != 1 {
				t.Fatalf("service count=%d, want 1", len(parsed.Services))
			}
			replaced := string(content)
			kinds := make([]string, 0, len(parsed.Sources))
			for _, entry := range initconfig.BaseURLs(template) {
				source, ok := parsed.Sources[entry.Source]
				if !ok {
					t.Fatalf("base_url entry names unknown source %s", entry.Source)
				}
				replacement, ok := servers.base[source.Kind]
				if !ok {
					t.Fatalf("no fixture server for source kind %s", source.Kind)
				}
				if !strings.Contains(replaced, entry.URL) {
					t.Fatalf("generated file has no base_url %s", entry.URL)
				}
				replaced = strings.Replace(replaced, entry.URL, replacement, 1)
				kinds = append(kinds, source.Kind)
			}
			if len(kinds) != len(parsed.Sources) {
				t.Fatalf("base_url entries=%d, sources=%d", len(kinds), len(parsed.Sources))
			}
			if err := os.WriteFile(configPath, []byte(replaced), 0o600); err != nil {
				t.Fatal(err)
			}

			validateCommand := exec.CommandContext(ctx, binary, "--config", configPath, "--validate")
			validateCommand.Env = append(os.Environ(), envList...)
			var validateOut, validateErr bytes.Buffer
			validateCommand.Stdout = &validateOut
			validateCommand.Stderr = &validateErr
			if err := validateCommand.Run(); err != nil {
				t.Fatalf("--validate failed: %v\nstderr: %s", err, validateErr.String())
			}
			if !strings.Contains(validateOut.String(), "config ok") {
				t.Fatalf("--validate output=%s", validateOut.String())
			}
			if servers.calls.Load() != 0 {
				t.Fatalf("--validate sent %d network requests", servers.calls.Load())
			}

			command := exec.CommandContext(ctx, binary, "--config", configPath)
			command.Env = append(os.Environ(), envList...)
			var serverLog bytes.Buffer
			command.Stderr = &serverLog
			client := mcp.NewClient(&mcp.Implementation{Name: "init-template-fixture", Version: "1"}, nil)
			session, err := client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: stdioShutdownTimeout}, nil)
			if err != nil {
				t.Fatalf("connect to executable: %v\nstderr:\n%s", err, serverLog.String())
			}
			defer func() { _ = session.Close() }()

			serviceID := parsed.Services[0].ID
			raw := executableE2ECall(t, ctx, session, "service_status", map[string]any{"service_id": serviceID})
			var status executableE2EResponse
			executableE2EDecode(t, raw, &status)
			var logKinds []string
			for _, kind := range kinds {
				if kind == "loki" {
					logKinds = append(logKinds, kind)
					continue
				}
				executableE2EAssertSourceStatus(t, status.Sources, kind, "ok")
				for _, source := range status.Sources {
					if string(source.Kind) == kind && !source.Complete {
						t.Fatalf("the read of %s is not complete: %+v", kind, source)
					}
				}
				assertInitEvidence(t, status.Items, kind, raw)
			}
			for _, kind := range logKinds {
				logRaw := executableE2ECall(t, ctx, session, "search_logs", map[string]any{"service_id": serviceID, "duration": "1h", "limit": 10})
				var logs struct {
					Items  []evidence.Item        `json:"items"`
					Source evidence.SourceOutcome `json:"source"`
				}
				executableE2EDecode(t, logRaw, &logs)
				if string(logs.Source.Kind) != kind || logs.Source.Status != "ok" {
					t.Fatalf("search_logs source outcome=%s, want kind %s status ok", logRaw, kind)
				}
				assertInitEvidence(t, logs.Items, kind, logRaw)
				raw = append(raw, logRaw...)
			}
			for _, value := range envMap {
				if bytes.Contains(raw, []byte(value)) {
					t.Fatalf("MCP response discloses a fixture credential: %s", raw)
				}
			}
			if servers.nonGET.Load() != 0 {
				t.Fatalf("adapter sent %d non-GET requests", servers.nonGET.Load())
			}
		})
	}
}

// assertInitEvidence refuses a missing item: a binding that matches nothing
// also gives an item and the source status ok.
func assertInitEvidence(t *testing.T, items []evidence.Item, kind string, raw []byte) {
	t.Helper()
	found := false
	for _, item := range items {
		if string(item.Source) != kind {
			continue
		}
		if item.Freshness == evidence.FreshnessMissing || item.Attributes["found"] == false {
			t.Fatalf("the binding of %s does not match: %s", kind, raw)
		}
		found = true
	}
	if !found {
		t.Fatalf("no item from %s: %s", kind, raw)
	}
}

// TestStdioInitWriteFailure stops the write after the file creation with a file
// size limit. The next run must not find a partial file.
func TestStdioInitWriteFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("ulimit is not available")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	binary := stdioTestBinary(t, ctx)
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprintf("force=%v", force), func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.yaml")
			args := []string{"-c", `ulimit -f 1 && exec "$@"`, "sh", binary, "--init", "containers", "--output", path}
			want := 0
			if force {
				args = append(args, "--force")
				want = 1
				if err := os.WriteFile(path, []byte("old content\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			output, err := exec.CommandContext(ctx, "sh", args...).CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(string(output), "file too large") {
				t.Fatalf("error=%v output=%s", err, output)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != want {
				t.Fatalf("directory entries=%v error=%v, want %d", entries, err, want)
			}
			if force {
				if content, err := os.ReadFile(path); err != nil || string(content) != "old content\n" {
					t.Fatalf("old file changed: %q %v", content, err)
				}
			}
		})
	}
}
