package mcpserver

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestPromptsViaMCPSession covers prompt discovery, arguments, and text output
// through an in-memory MCP session. It also checks that the tool catalog and
// the tool behavior do not change for a client that never uses a prompt.
func TestPromptsViaMCPSession(t *testing.T) {
	app := newTestApp(t, false)
	server := app.Server()

	t1, t2 := mcp.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := server.Connect(ctx, t1, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	defer func() { _ = ss.Close() }()

	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1.0"}, nil)
	session, err := client.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer func() { _ = session.Close() }()

	// A client without prompt support keeps the existing tool behavior.
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 7 {
		t.Fatalf("tools=%d, want 7", len(tools.Tools))
	}
	capRes, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "evidence_capabilities", Arguments: map[string]any{}})
	if err != nil {
		t.Fatalf("call evidence_capabilities: %v", err)
	}
	if capRes.IsError {
		t.Fatal("evidence_capabilities returned an error")
	}

	list, err := session.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatalf("list prompts: %v", err)
	}
	wantArgs := map[string]map[string]bool{
		"investigate_service":   {"service_id": true},
		"triage_failed_crons":   {"service_id": false},
		"explain_coverage_gaps": {},
	}
	if len(list.Prompts) != len(wantArgs) {
		t.Fatalf("prompts=%d, want %d", len(list.Prompts), len(wantArgs))
	}
	for _, p := range list.Prompts {
		args, ok := wantArgs[p.Name]
		if !ok {
			t.Fatalf("unexpected prompt %q", p.Name)
		}
		if p.Description == "" {
			t.Fatalf("prompt %q has no description", p.Name)
		}
		if len(p.Arguments) != len(args) {
			t.Fatalf("prompt %q arguments=%d, want %d", p.Name, len(p.Arguments), len(args))
		}
		for _, arg := range p.Arguments {
			required, ok := args[arg.Name]
			if !ok {
				t.Fatalf("prompt %q has unexpected argument %q", p.Name, arg.Name)
			}
			if arg.Required != required {
				t.Fatalf("prompt %q argument %q required=%v, want %v", p.Name, arg.Name, arg.Required, required)
			}
		}
		delete(wantArgs, p.Name)
	}
	for name := range wantArgs {
		t.Fatalf("prompt %q is missing", name)
	}

	// A call that omits a required argument is rejected.
	if _, err := session.GetPrompt(ctx, &mcp.GetPromptParams{Name: "investigate_service"}); err == nil {
		t.Fatal("investigate_service without service_id was accepted")
	}
	if _, err := session.GetPrompt(ctx, &mcp.GetPromptParams{Name: "no_such_prompt"}); err == nil {
		t.Fatal("unknown prompt was accepted")
	}

	getText := func(name string, args map[string]string) string {
		t.Helper()
		res, err := session.GetPrompt(ctx, &mcp.GetPromptParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("get prompt %s: %v", name, err)
		}
		if len(res.Messages) != 1 {
			t.Fatalf("prompt %s messages=%d, want 1", name, len(res.Messages))
		}
		msg := res.Messages[0]
		if msg.Role != mcp.Role("user") {
			t.Fatalf("prompt %s role=%q, want user", name, msg.Role)
		}
		text, ok := msg.Content.(*mcp.TextContent)
		if !ok {
			t.Fatalf("prompt %s content type=%T", name, msg.Content)
		}
		return text.Text
	}

	texts := map[string]string{
		"investigate_service":   getText("investigate_service", map[string]string{"service_id": "media"}),
		"triage_failed_crons":   getText("triage_failed_crons", map[string]string{"service_id": "media"}),
		"explain_coverage_gaps": getText("explain_coverage_gaps", nil),
	}
	// An optional argument can be omitted.
	_ = getText("triage_failed_crons", nil)

	// The service id of the fixture is a whole word. A substring check
	// would also match unrelated words such as "remediation".
	fixtureServiceID := regexp.MustCompile(`\bmedia\b`)

	for name, text := range texts {
		// The text requires partial coverage and missing data to stay visible.
		// It requires inspection of source outcomes, warnings, freshness,
		// omission fields, and coverage fields before a conclusion. It asks
		// for no root cause and no remediation action.
		for _, want := range []string{
			"partial coverage", "missing data", "warnings",
			"observed_at", "retrieved_at", "truncated", "omitted",
			"has_more", "next_cursor",
			"coverage_unknown", "coverage_reason",
			"root cause", "read-only", "untrusted",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("prompt %s text does not contain %q", name, want)
			}
		}
		// The text is static. It contains no destination, credential, service
		// topology, or evidence payload from the configuration or the fixtures.
		for _, leak := range []string{
			"http://", "https://", "HC_DEMO", "supersecret", "LEAKME",
			"docker-main", "gatus", "loki", "healthchecks",
			"127.0.0.1", "example.com",
		} {
			if strings.Contains(text, leak) {
				t.Fatalf("prompt %s text contains %q", name, leak)
			}
		}
		if fixtureServiceID.MatchString(text) {
			t.Fatalf("prompt %s text contains the fixture service id", name)
		}
		if strings.Contains(text, "\u2014") {
			t.Fatalf("prompt %s text contains an em dash", name)
		}
	}
}
