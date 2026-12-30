package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const goldenDir = "golden"

// galleryNames lists the scenarios that the gallery adds to the quickstart
// default. The test fails when one of them is absent or not selectable.
var galleryNames = []string{"full-disk", "failed-backup", "dns-outage", "clock-skew", "hostile-log"}

// TestScenarioGallery runs each gallery scenario through the selector and
// compares the output with its golden file. It also checks every printed
// field against the tool schemas of a live session, so a golden file cannot
// drift from the current schemas.
func TestScenarioGallery(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	binary := buildTestBinary(t, ctx)
	tools := liveToolSchemas(t, ctx, binary)
	for _, name := range galleryNames {
		t.Run(name, func(t *testing.T) {
			sc, err := selectScenario(name)
			if err != nil {
				t.Fatalf("select scenario: %v", err)
			}
			var out bytes.Buffer
			if err := runScenario(ctx, &out, binary, t.TempDir(), sc); err != nil {
				t.Fatalf("run scenario: %v", err)
			}
			golden := readFile(t, filepath.Join(goldenDir, name+".txt"))
			if out.String() != golden {
				t.Errorf("the golden output is not current for %s\n%s", name, firstDifference(golden, out.String()))
			}
			checkGoldenCalls(t, name, golden, tools)
		})
	}
}

// TestScenarioGalleryHidesPrivateValues detects a planted fixture secret, a
// local path, or an address in the golden output of each scenario. A planted
// value must sit in the fixtures of its scenario, so the check proves
// something.
func TestScenarioGalleryHidesPrivateValues(t *testing.T) {
	for _, name := range galleryNames {
		t.Run(name, func(t *testing.T) {
			sc, err := selectScenario(name)
			if err != nil {
				t.Fatalf("select scenario: %v", err)
			}
			golden := readFile(t, filepath.Join(goldenDir, name+".txt"))
			var planted string
			for _, source := range sc.fixtures {
				planted += readFile(t, source.file)
			}
			for _, value := range sc.planted {
				if !strings.Contains(planted, value) {
					t.Errorf("no fixture of %s holds %q, so the check proves nothing", name, value)
				}
				if strings.Contains(golden, value) {
					t.Errorf("the output of %s shows the fixture value %q", name, value)
				}
			}
			if found := regexp.MustCompile(token + `|/home/|/Users/|/tmp/|\b\d+\.\d+\.\d+\.\d+\b|\.ts\.net`).FindString(golden); found != "" {
				t.Errorf("the output of %s shows %q", name, found)
			}
		})
	}
}

// TestScenarioSelector checks the name lookup and the list output.
func TestScenarioSelector(t *testing.T) {
	if _, err := selectScenario(""); err != nil {
		t.Errorf("the default scenario: %v", err)
	}
	if _, err := selectScenario("no-such-scenario"); err == nil {
		t.Error("an unknown scenario name gives no error")
	}
	var out bytes.Buffer
	listScenarios(&out)
	for _, sc := range scenarios {
		if !strings.Contains(out.String(), sc.name) {
			t.Errorf("the list output omits %s", sc.name)
		}
	}
	for _, name := range galleryNames {
		if !strings.Contains(out.String(), name) {
			t.Errorf("the list output omits the gallery scenario %s", name)
		}
	}
}

// buildTestBinary compiles the server executable once for the gallery tests.
func buildTestBinary(t *testing.T, ctx context.Context) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "homelab-evidence-mcp")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if err := buildBinary(ctx, binary); err != nil {
		t.Fatalf("build the binary: %v", err)
	}
	return binary
}

// liveToolSchemas starts the binary with the quickstart configuration and
// returns the input and output schema of each tool.
func liveToolSchemas(t *testing.T, ctx context.Context, binary string) map[string]*mcp.Tool {
	t.Helper()
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	raw, err := files.ReadFile("quickstart/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	session, err := connect(ctx, binary, configPath, io.Discard)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = session.Close() }()
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	tools := make(map[string]*mcp.Tool, len(list.Tools))
	for _, tool := range list.Tools {
		tools[tool.Name] = tool
	}
	return tools
}

// callBlockRe matches one printed call of a golden output: the call line, the
// arguments, and the selected fields of the response.
var callBlockRe = regexp.MustCompile(`(?s)call: ([a-z_]+) (\{[^\n]*\})\n(\{.*?\})\n\n`)

// checkGoldenCalls checks the arguments and the printed fields of each call
// block against the schemas of the live tools.
func checkGoldenCalls(t *testing.T, name, golden string, tools map[string]*mcp.Tool) {
	t.Helper()
	blocks := callBlockRe.FindAllStringSubmatch(golden, -1)
	if len(blocks) == 0 {
		t.Fatalf("the golden output of %s has no call block", name)
	}
	for _, block := range blocks {
		tool, ok := tools[block[1]]
		if !ok {
			t.Errorf("the golden output of %s calls the unknown tool %s", name, block[1])
			continue
		}
		checkFields(t, block[1]+" arguments", decode(t, block[2]), tool.InputSchema)
		checkFields(t, block[1], decode(t, block[3]), tool.OutputSchema)
	}
}
