package mcpserver

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestStdioPromptsEndToEnd runs the real executable over stdio. It covers
// prompt discovery, arguments, and text output on the wire. It also checks
// that no prompt text contains a fixture destination, credential, service
// identifier, or evidence payload, and that the tool catalog does not change.
func TestStdioPromptsEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	fixture := newExecutableE2EFixture(t)
	binary := stdioTestBinary(t, ctx)
	configPath := fixture.writeConfig(t)
	t.Setenv("HEM_E2E_TOKEN", fixture.Credential)

	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Env = os.Environ()
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "stdio-prompts-e2e", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{
		Command:           command,
		TerminateDuration: stdioShutdownTimeout,
	}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v\nstderr:\n%s", err, stderr.String())
	}
	defer func() {
		if err := session.Close(); err != nil {
			t.Errorf("close MCP session: %v", err)
		}
	}()

	list, err := session.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatalf("list prompts: %v", err)
	}
	want := map[string]bool{
		"investigate_service":   false,
		"triage_failed_crons":   false,
		"explain_coverage_gaps": false,
	}
	if len(list.Prompts) != len(want) {
		t.Fatalf("prompt count=%d, want %d", len(list.Prompts), len(want))
	}
	for _, p := range list.Prompts {
		if _, ok := want[p.Name]; !ok {
			t.Fatalf("unexpected prompt %q", p.Name)
		}
		if p.Description == "" {
			t.Fatalf("prompt %q has no description", p.Name)
		}
		want[p.Name] = true
	}
	for name, found := range want {
		if !found {
			t.Fatalf("prompt %q is missing", name)
		}
	}

	// A call that omits a required argument fails on the wire.
	if _, err := session.GetPrompt(ctx, &mcp.GetPromptParams{Name: "investigate_service"}); err == nil {
		t.Fatal("investigate_service without service_id was accepted")
	}
	if _, err := session.GetPrompt(ctx, &mcp.GetPromptParams{Name: "no_such_prompt"}); err == nil {
		t.Fatal("unknown prompt was accepted")
	}

	for name := range want {
		args := map[string]string{}
		if name != "explain_coverage_gaps" {
			args["service_id"] = "e2e-service"
		}
		res, err := session.GetPrompt(ctx, &mcp.GetPromptParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("get prompt %s: %v", name, err)
		}
		if len(res.Messages) != 1 {
			t.Fatalf("prompt %s messages=%d, want 1", name, len(res.Messages))
		}
		if res.Messages[0].Role != mcp.Role("user") {
			t.Fatalf("prompt %s role=%q, want user", name, res.Messages[0].Role)
		}
		text, ok := res.Messages[0].Content.(*mcp.TextContent)
		if !ok {
			t.Fatalf("prompt %s content type=%T", name, res.Messages[0].Content)
		}
		raw := []byte(text.Text)
		executableE2EAssertNoSecrets(t, raw, fixture)
		for _, url := range fixture.URLs {
			if bytes.Contains(raw, []byte(url)) {
				t.Fatalf("prompt %s contains a fixture destination", name)
			}
		}
		// The text is static. It contains no configuration value, service
		// identifier, or evidence payload of the fixture.
		for _, leak := range []string{
			"e2e-service", "e2e-app", "e2e-host", "e2e-alerts", "media-cron",
			"HEM_E2E_TOKEN", "http://", "https://", "\u2014",
		} {
			if bytes.Contains(raw, []byte(leak)) {
				t.Fatalf("prompt %s text contains %q", name, leak)
			}
		}
		// The text requires partial coverage and missing data to stay visible,
		// and inspection of outcomes, warnings, freshness, omission fields,
		// and coverage fields.
		for _, phrase := range []string{
			"partial coverage", "missing data", "warnings",
			"observed_at", "retrieved_at", "truncated", "omitted",
			"has_more", "next_cursor",
			"coverage_unknown", "coverage_reason",
			"root cause", "read-only", "untrusted",
		} {
			if !bytes.Contains(raw, []byte(phrase)) {
				t.Fatalf("prompt %s text does not contain %q", name, phrase)
			}
		}
	}

	// The tool catalog is unchanged for a client that uses no prompt.
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	if len(tools.Tools) != 7 {
		t.Fatalf("tool count=%d, want 7", len(tools.Tools))
	}
}
