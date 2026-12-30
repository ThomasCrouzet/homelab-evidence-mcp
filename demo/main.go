// Command demo replays the quickstart stack against the real executable.
//
// It serves four local fixtures, builds the binary, starts it as an MCP stdio
// child, and prints selected fields of the real responses. docs/quickstart.md
// shows this output. A value from the run clock prints as a placeholder. The
// -scenario flag selects another offline scenario from the gallery that
// scenarios.go defines. docs/scenario-gallery.md describes each scenario.
package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	binaryPackage = "github.com/ThomasCrouzet/homelab-evidence-mcp/cmd/homelab-evidence-mcp"
	tokenEnv      = "HEM_QUICKSTART_TOKEN"
	// token is a documented placeholder, not a credential of a service.
	token = "quickstart-placeholder-token"
)

//go:embed quickstart/config.yaml quickstart/fixtures gallery
var files embed.FS

// fixture answers one GET route of one source with a file.
type fixture struct {
	configured string // base_url in quickstart/config.yaml
	path       string
	query      string // required raw query, when the route has a fixed one
	file       string // embedded path of the fixture body
	header     string // header that must carry the placeholder token
	served     atomic.Int64
	refused    atomic.Int64
}

// toolCall is one step of the replay. fields selects the printed root fields.
type toolCall struct {
	name   string
	args   string
	fields []string
}

func main() {
	log.SetFlags(0)
	castPath := flag.String("cast", "", "also write the output as an asciicast v2 file")
	scenarioName := flag.String("scenario", "", "run one named scenario; -scenario list shows the names")
	flag.Parse()
	if *scenarioName == "list" {
		listScenarios(os.Stdout)
		return
	}
	sc, err := selectScenario(*scenarioName)
	if err != nil {
		log.Fatalf("demo: %v", err)
	}
	command := "$ go run ./demo"
	if *scenarioName != "" {
		command += " -scenario " + *scenarioName
	}
	var transcript bytes.Buffer
	if err := run(io.MultiWriter(os.Stdout, &transcript), sc); err != nil {
		log.Fatalf("demo: %v", err)
	}
	if *castPath != "" {
		if err := os.WriteFile(*castPath, cast(command, transcript.String()), 0o644); err != nil {
			log.Fatalf("demo: %v", err)
		}
	}
}

// run builds the binary and replays one scenario against it.
func run(out io.Writer, sc scenario) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	dir, err := os.MkdirTemp("", "hem-demo-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()

	binary := filepath.Join(dir, "homelab-evidence-mcp")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if err := buildBinary(ctx, binary); err != nil {
		return err
	}
	return runScenario(ctx, out, binary, dir, sc)
}

// buildBinary compiles the server executable to the given path.
func buildBinary(ctx context.Context, binary string) error {
	build := exec.CommandContext(ctx, "go", "build", "-trimpath", "-o", binary, binaryPackage)
	if output, err := build.CombinedOutput(); err != nil {
		return fmt.Errorf("build the binary: %w\n%s", err, output)
	}
	return nil
}

// runScenario serves the fixtures of one scenario, starts the binary as an
// MCP stdio child, and replays the calls of the scenario.
func runScenario(ctx context.Context, out io.Writer, binary, dir string, sc scenario) error {
	configPath := filepath.Join(dir, "config.yaml")
	fixtures, stop, err := serveStack(configPath, sc.fixtures)
	if err != nil {
		return err
	}
	defer stop()

	var serverLog bytes.Buffer
	session, err := connect(ctx, binary, configPath, &serverLog)
	if err == nil {
		err = replay(ctx, out, session, sc)
		err = errors.Join(err, session.Close())
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, serverLog.String())
	}
	for _, source := range fixtures {
		if source.served.Load() == 0 || source.refused.Load() != 0 {
			return fmt.Errorf("%s: %d expected and %d unexpected requests",
				source.file, source.served.Load(), source.refused.Load())
		}
	}
	_, err = fmt.Fprintln(out, "demo: ok")
	return err
}

// serveStack serves each fixture on a free loopback port. It writes a private
// copy of the quickstart configuration that names these ports.
func serveStack(configPath string, specs []*fixture) ([]*fixture, func(), error) {
	fixtures := specs
	raw, err := files.ReadFile("quickstart/config.yaml")
	if err != nil {
		return nil, nil, err
	}
	text := string(raw)
	var servers []*httptest.Server
	stop := func() {
		for _, server := range servers {
			server.Close()
		}
	}
	for _, source := range fixtures {
		body, err := files.ReadFile(source.file)
		if err == nil && strings.Count(text, source.configured+"\n") != 1 {
			err = fmt.Errorf("the configuration must name %s once", source.configured)
		}
		if err != nil {
			stop()
			return nil, nil, err
		}
		server := httptest.NewServer(source.handler(body))
		servers = append(servers, server)
		text = strings.Replace(text, source.configured, server.URL, 1)
	}
	if err := os.WriteFile(configPath, []byte(text), 0o600); err != nil {
		stop()
		return nil, nil, err
	}
	return fixtures, stop, nil
}

// handler refuses each other method, route, and credential.
func (f *fixture) handler(body []byte) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != f.path ||
			(f.query != "" && r.URL.RawQuery != f.query) ||
			(f.header != "" && r.Header.Get(f.header) != token) {
			f.refused.Add(1)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		f.served.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	})
}

// connect starts the binary as an MCP stdio child.
func connect(ctx context.Context, binary, configPath string, serverLog io.Writer) (*mcp.ClientSession, error) {
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Env = append(os.Environ(), tokenEnv+"="+token)
	command.Stderr = serverLog
	client := mcp.NewClient(&mcp.Implementation{Name: "demo", Version: "1"}, nil)
	return client.Connect(ctx, &mcp.CommandTransport{Command: command, TerminateDuration: 5 * time.Second}, nil)
}

// replay prints the tool list, each call, and the incident timeline. A blank
// line ends each part.
func replay(ctx context.Context, out io.Writer, session *mcp.ClientSession, sc scenario) error {
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(list.Tools))
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	_, _ = fmt.Fprintf(out, "tools: %s\n\n", strings.Join(names, ", "))

	var incident []byte
	for _, call := range sc.calls {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: call.name, Arguments: json.RawMessage(call.args)})
		if err != nil {
			return fmt.Errorf("%s: %w", call.name, err)
		}
		if len(result.Content) != 1 {
			return fmt.Errorf("%s returned %d content blocks", call.name, len(result.Content))
		}
		text, ok := result.Content[0].(*mcp.TextContent)
		if !ok || result.IsError {
			return fmt.Errorf("%s returned an error: %+v", call.name, result.Content[0])
		}
		if call.name == "incident_context" {
			incident = []byte(text.Text)
		}
		selected, err := selectFields([]byte(text.Text), call.fields, strings.Contains(call.args, `"duration":"1h"`), sc.listFields)
		if err != nil {
			return fmt.Errorf("%s: %w", call.name, err)
		}
		var indented bytes.Buffer
		if err := json.Indent(&indented, selected, "", "  "); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "call: %s %s\n%s\n\n", call.name, call.args, indented.String())
	}
	if incident == nil {
		return nil
	}
	return printTimeline(out, incident)
}

// selectFields keeps the named fields of one object, in the given order. It
// replaces each time that comes from the run clock. lf selects the printed
// fields of a nested list or object.
func selectFields(raw []byte, fields []string, lastHour bool, lf map[string][]string) ([]byte, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, err
	}
	var parts []string
	for _, field := range fields {
		value, ok := object[field]
		if !ok {
			continue // The server omits an empty optional field.
		}
		derived := string(object["observed_at_quality"]) == `"collection_derived"`
		switch {
		case field == "retrieved_at", field == "observed_at" && derived, field == "effective_end" && lastHour:
			value = json.RawMessage(`"<read time>"`)
		case field == "effective_start" && lastHour:
			value = json.RawMessage(`"<read time - 1h>"`)
		case lf[field] != nil:
			trimmed := bytes.TrimSpace(value)
			if len(trimmed) == 0 || trimmed[0] != '{' && trimmed[0] != '[' {
				// A scalar keeps its raw value. The selection applies to
				// list and object values only.
				parts = append(parts, fmt.Sprintf("%q:%s", field, value))
				continue
			}
			if trimmed[0] == '{' {
				selected, err := selectFields(value, lf[field], false, lf)
				if err != nil {
					return nil, err
				}
				value = selected
			} else {
				var list []json.RawMessage
				if err := json.Unmarshal(value, &list); err != nil {
					return nil, err
				}
				for index, entry := range list {
					selected, err := selectFields(entry, lf[field], false, lf)
					if err != nil {
						return nil, err
					}
					list[index] = selected
				}
				value = append(append([]byte("["), bytes.Join(rawParts(list), []byte(","))...), ']')
			}
		}
		parts = append(parts, fmt.Sprintf("%q:%s", field, value))
	}
	return []byte("{" + strings.Join(parts, ",") + "}"), nil
}

func rawParts(list []json.RawMessage) [][]byte {
	out := make([][]byte, len(list))
	for index, entry := range list {
		out[index] = entry
	}
	return out
}

// printTimeline prints one line per item of the incident response, in the
// order of the response.
func printTimeline(out io.Writer, incident []byte) error {
	var body struct {
		Items []struct {
			ObservedAt string `json:"observed_at"`
			Source     string `json:"source"`
			Severity   string `json:"severity"`
			Summary    string `json:"summary"`
		} `json:"items"`
	}
	if err := json.Unmarshal(incident, &body); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "timeline: %d items\n", len(body.Items))
	for _, item := range body.Items {
		_, _ = fmt.Fprintf(out, "%s  %-6s %-6s %s\n", item.ObservedAt, item.Source, item.Severity, item.Summary)
	}
	_, err := fmt.Fprintln(out)
	return err
}

// cast gives the complete output as an asciicast v2 file. The delays are fixed,
// so the file changes only when the output changes. command is the first line
// of the recording.
func cast(command, transcript string) []byte {
	var out bytes.Buffer
	out.WriteString(`{"version": 2, "width": 100, "height": 32}` + "\n")
	at := 0.5
	for _, line := range strings.Split(strings.TrimSuffix(command+"\n"+transcript, "\n"), "\n") {
		if strings.HasPrefix(line, "call: ") || strings.HasPrefix(line, "timeline: ") {
			at += 1.5
		}
		text, _ := json.Marshal(line + "\r\n")
		fmt.Fprintf(&out, "[%.2f, \"o\", %s]\n", at, text)
		at += 0.04
	}
	return out.Bytes()
}
