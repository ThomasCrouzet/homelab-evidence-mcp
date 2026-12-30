package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	pagePath = "../docs/quickstart.md"
	castPath = "quickstart.cast"
)

// step is one bash block of the page and the output blocks that follow it.
type step struct {
	commands string
	want     []string
	exitCode string
	got      string
}

// TestQuickstartPage runs the bash blocks of the page as written, in one shell,
// from an empty directory. Only the download is local: git clone copies this
// source tree. The test detects a step that needs knowledge from outside the
// page, and an output, an error text, or a recording that is not current.
func TestQuickstartPage(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not available")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	page := readFile(t, pagePath)
	steps, yamlBlocks := parsePage(t, page)
	workDir := t.TempDir()
	runSteps(t, ctx, workDir, steps)
	checkout := filepath.Join(workDir, "homelab-evidence-mcp")

	t.Run("output", func(t *testing.T) {
		for _, step := range steps {
			want := strings.Join(step.want, "\n\n")
			if failed := step.exitCode != "0"; failed != strings.HasPrefix(want, "error: ") {
				t.Errorf("exit code %s for:\n%s\noutput:\n%s", step.exitCode, step.commands, step.got)
			}
			if want != "" && step.got != want {
				t.Errorf("the page is not current for:\n%s\n%s", step.commands, firstDifference(want, step.got))
			}
		}
	})

	t.Run("configuration", func(t *testing.T) {
		if len(yamlBlocks) == 0 || yamlBlocks[0]+"\n" != readFile(t, "quickstart/config.yaml") {
			t.Fatal("the first YAML block differs from quickstart/config.yaml")
		}
		broken := readFile(t, "quickstart/broken/unknown-source-field.yaml") +
			readFile(t, "quickstart/broken/query-in-base-url.yaml")
		for _, block := range yamlBlocks[1:] {
			if !strings.Contains(broken, block+"\n") {
				t.Errorf("no broken configuration holds:\n%s", block)
			}
		}
	})

	t.Run("schemas", func(t *testing.T) {
		configPath := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(configPath, []byte(readFile(t, "quickstart/config.yaml")), 0o600); err != nil {
			t.Fatal(err)
		}
		session, err := connect(ctx, filepath.Join(checkout, "bin", "homelab-evidence-mcp"), configPath, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = session.Close() }()
		list, err := session.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		examples := 0
		for _, tool := range list.Tools {
			call := regexp.MustCompile("(?s)```text\ncall: " + tool.Name + " (\\{[^\n]*\\})\n(.*?)\n```").FindStringSubmatch(page)
			if call == nil {
				continue
			}
			examples++
			checkFields(t, tool.Name+" arguments", decode(t, call[1]), tool.InputSchema)
			checkFields(t, tool.Name, decode(t, call[2]), tool.OutputSchema)
		}
		if examples != len(quickstartCalls) {
			t.Fatalf("the page shows %d tool calls, the demo makes %d", examples, len(quickstartCalls))
		}
	})

	t.Run("recording", func(t *testing.T) {
		recorded := readFile(t, castPath)
		// The page command wrote this file again in the copy.
		if current := readFile(t, filepath.Join(checkout, "demo", castPath)); recorded != current {
			t.Errorf("run go run ./demo -cast demo/%s\n%s", castPath, firstDifference(recorded, current))
		}
		for _, line := range strings.Split(strings.TrimSpace(recorded), "\n")[1:] {
			var event []any
			if err := json.Unmarshal([]byte(line), &event); err != nil || len(event) != 3 {
				t.Errorf("not an asciicast v2 event: %s", line)
			}
		}
	})
}

// TestQuickstartOutputHidesPrivateValues detects a planted fixture secret, a
// local path, or an address in the recording and in the page output.
func TestQuickstartOutputHidesPrivateValues(t *testing.T) {
	steps, _ := parsePage(t, readFile(t, pagePath))
	public := readFile(t, castPath)
	for _, step := range steps {
		public += strings.Join(step.want, "\n")
	}
	var planted string
	for _, name := range []string{"gatus", "docker", "loki", "healthchecks"} {
		planted += readFile(t, "quickstart/fixtures/"+name+".json")
	}
	for _, value := range []string{"demo-not-a-real-secret", "demo-not-a-real-token", "demo-ping-key-not-real",
		"203.0.113.10", "/srv/media", "media-01"} {
		if !strings.Contains(planted, value) {
			t.Errorf("no fixture holds %q, so the check proves nothing", value)
		}
		if strings.Contains(public, value) {
			t.Errorf("the output shows the fixture value %q", value)
		}
	}
	if found := regexp.MustCompile(token + `|/home/|/Users/|/tmp/|\b\d+\.\d+\.\d+\.\d+\b|\.ts\.net`).FindString(public); found != "" {
		t.Errorf("the output shows %q", found)
	}
}

// parsePage gives the bash blocks with their output blocks, and the YAML blocks.
func parsePage(t *testing.T, page string) ([]*step, []string) {
	t.Helper()
	var steps []*step
	var yamlBlocks []string
	for _, block := range regexp.MustCompile("(?s)```([a-z]+)\n(.*?)\n```").FindAllStringSubmatch(page, -1) {
		switch language, body := block[1], block[2]; {
		case language == "bash":
			steps = append(steps, &step{commands: body})
		case language == "yaml":
			yamlBlocks = append(yamlBlocks, body)
		case language == "text" && len(steps) > 0:
			last := steps[len(steps)-1]
			last.want = append(last.want, body)
		default:
			t.Fatalf("a %s block has no command before it:\n%s", language, body)
		}
	}
	if len(steps) == 0 {
		t.Fatal("the page has no bash block")
	}
	return steps, yamlBlocks
}

// runSteps runs all the blocks in one bash session and records each result.
func runSteps(t *testing.T, ctx context.Context, workDir string, steps []*step) {
	t.Helper()
	source, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	const marker = "@@step-end "
	script := `git() {
  [ "$1" = clone ] || return 1
  mkdir homelab-evidence-mcp &&
    tar -C "$HEM_TEST_SOURCE" --exclude=./.git --exclude=./bin --exclude=./dist -cf - . | tar -xf - -C homelab-evidence-mcp
}
`
	for _, step := range steps {
		script += fmt.Sprintf("%s\necho \"%s$?\"\n", step.commands, marker)
	}
	command := exec.CommandContext(ctx, "bash", "-c", script)
	command.Dir = workDir
	command.Env = append(os.Environ(), "HEM_TEST_SOURCE="+source, "TMPDIR="+t.TempDir())
	var output bytes.Buffer
	command.Stdout, command.Stderr = &output, &output
	if err := command.Run(); err != nil {
		t.Fatalf("bash: %v\n%s", err, output.String())
	}
	index, lines := 0, []string{}
	for _, line := range strings.Split(output.String(), "\n") {
		if code, ok := strings.CutPrefix(line, marker); ok {
			steps[index].exitCode = code
			steps[index].got = strings.TrimSpace(strings.Join(lines, "\n"))
			index, lines = index+1, nil
		} else if !strings.HasPrefix(line, "time=") {
			lines = append(lines, line)
		}
	}
	if index != len(steps) {
		t.Fatalf("%d of %d steps finished:\n%s", index, len(steps), output.String())
	}
}

// checkFields reports each field that the schema does not publish at that path.
func checkFields(t *testing.T, path string, value, schema any) {
	t.Helper()
	node, _ := schema.(map[string]any)
	switch value := value.(type) {
	case map[string]any:
		properties, _ := node["properties"].(map[string]any)
		for name, child := range value {
			childSchema, ok := properties[name]
			if !ok {
				childSchema, ok = node["additionalProperties"].(map[string]any)
			}
			if !ok {
				t.Errorf("the schema has no field %s.%s", path, name)
				continue
			}
			checkFields(t, path+"."+name, child, childSchema)
		}
	case []any:
		for _, child := range value {
			checkFields(t, path+"[]", child, node["items"])
		}
	}
}

func decode(t *testing.T, text string) any {
	t.Helper()
	var value any
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		t.Fatalf("%v:\n%s", err, text)
	}
	return value
}

func firstDifference(recorded, current string) string {
	left, right := strings.Split(recorded, "\n"), strings.Split(current, "\n")
	for index := 0; index < len(left) && index < len(right); index++ {
		if left[index] != right[index] {
			return fmt.Sprintf("line %d\nrecorded: %s\ncurrent:  %s", index+1, left[index], right[index])
		}
	}
	return fmt.Sprintf("recorded %d lines, current %d lines", len(left), len(right))
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}
