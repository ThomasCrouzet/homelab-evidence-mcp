package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/audit"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// scopeTruth is the part of a scoped response that states coverage and loss.
type scopeTruth struct {
	Items            []evidence.Item          `json:"items"`
	Sources          []evidence.SourceOutcome `json:"sources"`
	OrderConfidence  string                   `json:"order_confidence"`
	OrderPairs       int                      `json:"approximate_order_pairs"`
	Complete         bool                     `json:"complete"`
	SourceComplete   bool                     `json:"source_complete"`
	DeliveryComplete bool                     `json:"delivery_complete"`
	Truncated        bool                     `json:"truncated"`
	Compact          bool                     `json:"compact"`
	ByteSize         int                      `json:"byte_size"`
	OmittedItems     int                      `json:"omitted_items"`
	OmittedSources   []string                 `json:"omitted_sources"`
	Reason           string                   `json:"reason"`
	Warnings         []string                 `json:"warnings"`
	FactualSummary   string                   `json:"factual_summary"`
	Scope            struct {
		OmittedMembers        []string `json:"omitted_members"`
		OmittedSourceOutcomes int      `json:"omitted_source_outcomes"`
		Members               []struct {
			ServiceID     string           `json:"service_id"`
			Outcome       string           `json:"outcome"`
			ItemCount     int              `json:"item_count"`
			OmittedItems  int              `json:"omitted_items"`
			Complete      bool             `json:"complete"`
			Reason        string           `json:"reason"`
			Sources       []map[string]any `json:"sources"`
			AbsentSources []string         `json:"absent_sources"`
		} `json:"members"`
	} `json:"scope"`
}

// newScopeLokiFixture serves query_range. The app label of the selector names
// the line count, for example app="lines-5-x". The lines are one second apart.
func newScopeLokiFixture(t *testing.T, base time.Time) *httptest.Server {
	t.Helper()
	label := regexp.MustCompile(`app="(lines-(\d+)[^"]*)"`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		match := label.FindStringSubmatch(r.URL.Query().Get("query"))
		if match == nil {
			http.NotFound(w, r)
			return
		}
		count := 0
		_, _ = fmt.Sscanf(match[2], "%d", &count)
		result := []any{}
		if count > 0 {
			values := make([][]string, 0, count)
			for index := range count {
				at := base.Add(time.Duration(index) * time.Second)
				values = append(values, []string{fmt.Sprint(at.UnixNano()), fmt.Sprintf("%s line %d", match[1], index)})
			}
			result = append(result, map[string]any{"stream": map[string]string{"app": match[1]}, "values": values})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success", "data": map[string]any{"resultType": "streams", "result": result},
		})
	}))
	t.Cleanup(server.Close)
	return server
}

// scopeMembersConfig gives one host "h" with one member for each binding. A
// binding is "<kind> <identity>". The members are m0, m1, and so on.
func scopeMembersConfig(limits, sources string, bindings ...string) string {
	var text strings.Builder
	fmt.Fprintf(&text, "version: 1\nlimits:\n  max_incident_window: 1h\n  source_cache_ttl: 0s\n%ssources:\n%sservices:\n", limits, sources)
	members := make([]string, 0, len(bindings))
	keys := map[string]string{"ntfy": "topic", "gatus": "endpoint_key", "loki": "selector"}
	for index, binding := range bindings {
		kind, identity, _ := strings.Cut(binding, " ")
		if kind == "loki" {
			identity = fmt.Sprintf(`'{app="%s"}'`, identity)
		}
		id := fmt.Sprintf("m%d", index)
		members = append(members, id)
		fmt.Fprintf(&text, "  - id: %s\n    sources:\n      %s: {source: %s-main, %s: %s}\n", id, kind, kind, keys[kind], identity)
	}
	fmt.Fprintf(&text, "hosts:\n  - {id: h, members: [%s]}\n", strings.Join(members, ", "))
	return text.String()
}

// TestStdioScopeTruth detects a scoped response that claims more than the
// server read or returned.
func TestStdioScopeTruth(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	binary := stdioTestBinary(t, ctx)
	now := time.Now().UTC().Truncate(time.Second)
	base := now.Add(-20 * time.Minute)
	loki := newScopeLokiFixture(t, base)
	lokiSource := fmt.Sprintf("  loki-main: {kind: loki, base_url: %q}\n", loki.URL)
	ntfySource := func(f *scopeNtfyFixture, extra string) string {
		return fmt.Sprintf("  ntfy-main: {kind: ntfy, base_url: %q%s}\n", f.server.URL, extra)
	}
	call := func(t *testing.T, session *mcp.ClientSession, args map[string]any) scopeTruth {
		t.Helper()
		var out scopeTruth
		executableE2EDecode(t, executableE2ECall(t, ctx, session, "incident_context", args), &out)
		return out
	}
	read := func(t *testing.T, configText string) scopeTruth {
		t.Helper()
		session := startScopeSession(t, ctx, binary, writeScopeConfig(t, configText))
		return call(t, session, map[string]any{"host_id": "h"})
	}

	t.Run("a cut member is never complete", func(t *testing.T) {
		out := read(t, scopeMembersConfig("  max_evidence_items: 6\n", lokiSource, "loki lines-5-a", "loki lines-5-b"))
		if len(out.Items) != 6 || out.OmittedItems != 4 {
			t.Fatalf("items=%d omitted=%d, want 6 and 4", len(out.Items), out.OmittedItems)
		}
		if out.Complete || !out.SourceComplete || out.DeliveryComplete || !out.Truncated {
			t.Fatalf("complete=%v source=%v delivery=%v truncated=%v", out.Complete, out.SourceComplete, out.DeliveryComplete, out.Truncated)
		}
		for _, source := range out.Sources {
			if source.TimestampQuality != "exact" || source.ExactTimestamps != 5 {
				t.Fatalf("the time quality does not cover every retrieved item: %+v", source)
			}
		}
		for _, item := range out.Items {
			if item.ObservedAtQuality != evidence.TimeQualityExact {
				t.Fatalf("the item has no time quality: %+v", item)
			}
		}
		for _, member := range out.Scope.Members {
			if member.ItemCount != 3 || member.OmittedItems != 2 || member.Complete || member.Outcome != "partial" || member.Reason != "truncated" {
				t.Fatalf("the member row hides the cut: %+v", member)
			}
		}
	})

	t.Run("a small member leaves its share to the others", func(t *testing.T) {
		out := read(t, scopeMembersConfig("  max_evidence_items: 60\n", lokiSource, "loki lines-1-a", "loki lines-100-b"))
		rows := out.Scope.Members
		if len(out.Items) != 60 || rows[0].ItemCount != 1 || rows[1].ItemCount != 59 || rows[1].OmittedItems != 41 {
			t.Fatalf("items=%d rows=%+v", len(out.Items), rows)
		}
		if rows[0].Outcome != "ok" || !rows[0].Complete {
			t.Fatalf("the uncut member is not ok: %+v", rows[0])
		}
	})

	t.Run("the byte budget keeps the item of a small member", func(t *testing.T) {
		out := read(t, scopeMembersConfig("  max_incident_response_bytes: 16384\n", lokiSource, "loki lines-1-a", "loki lines-100-b"))
		rows := out.Scope.Members
		if rows[0].ItemCount != 1 || rows[1].ItemCount < 2 || rows[1].ItemCount+rows[1].OmittedItems != 100 {
			t.Fatalf("rows=%+v", rows)
		}
		if out.Complete || out.DeliveryComplete || out.ByteSize > 16384 || out.OmittedItems != rows[1].OmittedItems {
			t.Fatalf("complete=%v delivery=%v size=%d omitted=%d", out.Complete, out.DeliveryComplete, out.ByteSize, out.OmittedItems)
		}
	})

	t.Run("a member that loses all its evidence is reported", func(t *testing.T) {
		out := read(t, scopeMembersConfig("  max_evidence_items: 1\n", lokiSource, "loki lines-2-a", "loki lines-3-b"))
		lost := out.Scope.Members[1]
		if len(out.Items) != 1 || lost.ItemCount != 0 || lost.OmittedItems != 3 || lost.Complete || lost.Outcome == "ok" {
			t.Fatalf("items=%d row=%+v", len(out.Items), lost)
		}
		if !strings.Contains(strings.Join(out.Warnings, "\n"), "member m1: the response limits omitted all 3 retrieved item(s)") {
			t.Fatalf("no warning names the lost member: %q", out.Warnings)
		}
	})

	t.Run("a member without evidence does not look healthy", func(t *testing.T) {
		out := read(t, scopeMembersConfig("", lokiSource, "loki lines-0-a", "loki lines-1-b"))
		empty := out.Scope.Members[0]
		if empty.Outcome != "no_evidence" || empty.Reason != "empty_result" || empty.ItemCount != 0 {
			t.Fatalf("the empty member row is %+v", empty)
		}
		if !strings.Contains(out.FactualSummary, "1 member service(s) returned no evidence") {
			t.Fatalf("the summary hides the empty member: %s", out.FactualSummary)
		}
	})

	t.Run("a failed source gives the member reason", func(t *testing.T) {
		ntfy := newScopeNtfyFixture(t, base, 1)
		text := scopeMembersConfig("", lokiSource+ntfySource(ntfy, ""), "loki lines-0-a")
		text = strings.Replace(text, "hosts:", "      ntfy: {source: ntfy-main, topic: fail}\nhosts:", 1)
		member := read(t, text).Scope.Members[0]
		if member.Outcome != "partial" || member.Reason != "upstream_error" {
			t.Fatalf("outcome=%q reason=%q", member.Outcome, member.Reason)
		}
	})

	t.Run("slow members do not use the time of the others", func(t *testing.T) {
		ntfy := newScopeNtfyFixture(t, base, 1)
		ntfy.delays = map[string]time.Duration{}
		bindings := []string{}
		for index := range 5 {
			topic := fmt.Sprintf("late%d", index)
			ntfy.delays[topic] = time.Second
			bindings = append(bindings, "ntfy "+topic)
		}
		out := read(t, scopeMembersConfig("  per_source_timeout: 2500ms\n  total_timeout: 3s\n",
			lokiSource+ntfySource(ntfy, ""), append(bindings, "loki lines-1-a")...))
		for index, member := range out.Scope.Members {
			if member.ServiceID != fmt.Sprintf("m%d", index) || member.ItemCount != 1 {
				t.Fatalf("row %d is %+v", index, member)
			}
		}
	})

	t.Run("the read bound respects the in-flight limit of a source", func(t *testing.T) {
		ntfy := newScopeNtfyFixture(t, base, 1)
		ntfy.delays = map[string]time.Duration{}
		bindings := []string{}
		for index := range 6 {
			topic := fmt.Sprintf("late%d", index)
			ntfy.delays[topic] = 600 * time.Millisecond
			bindings = append(bindings, "ntfy "+topic)
		}
		out := read(t, scopeMembersConfig("  per_source_timeout: 1500ms\n  total_timeout: 10s\n",
			ntfySource(ntfy, ", max_concurrent_requests: 2"), bindings...))
		for _, member := range out.Scope.Members {
			if member.ItemCount != 1 {
				t.Fatalf("the scope used the time of its own reads: %+v", member)
			}
		}
		if ntfy.peak != 2 {
			t.Fatalf("peak=%d, want 2", ntfy.peak)
		}
	})

	t.Run("three members fit the minimum budget", func(t *testing.T) {
		ntfy := newScopeNtfyFixture(t, base, 2)
		text := scopeMembersConfig("  max_incident_response_bytes: 8192\n", ntfySource(ntfy, ""), "ntfy ok", "ntfy ok2", "ntfy fail")
		out := read(t, text)
		full := map[string]evidence.SourceOutcome{}
		for _, source := range out.Sources {
			full[source.ServiceID] = source
		}
		if out.ByteSize > 8192 || len(out.Scope.Members) != 3 || len(full)+out.Scope.OmittedSourceOutcomes != 3 {
			t.Fatalf("size=%d sources=%d omitted=%d", out.ByteSize, len(full), out.Scope.OmittedSourceOutcomes)
		}
		if full["m2"].Status != "error" || full["m2"].Error == "" {
			t.Fatalf("the budget dropped the detail of the failure: %+v", out.Sources)
		}
		for _, member := range out.Scope.Members {
			// Every other registered kind must appear as absent.
			if len(member.Sources) != 1 || len(member.AbsentSources) != len(builtinKinds())-1 {
				t.Fatalf("the row does not account for every kind: %+v", member)
			}
			reference := member.Sources[0]
			for key := range reference {
				if !slices.Contains([]string{"kind", "status", "reason", "item_count"}, key) {
					t.Fatalf("the source reference is not compact: %v", reference)
				}
			}
			if source, ok := full[member.ServiceID]; ok && (reference["status"] != source.Status || reference["reason"] != source.Reason) {
				t.Fatalf("reference=%v outcome=%+v", reference, source)
			}
		}
		if out.Complete || out.DeliveryComplete {
			t.Fatalf("a trimmed scope looks complete")
		}
	})

	t.Run("three members with several sources fit the minimum budget", func(t *testing.T) {
		ntfy := newScopeNtfyFixture(t, base, 2)
		text := scopeMembersConfig("  max_incident_response_bytes: 8192\n", lokiSource+ntfySource(ntfy, ""),
			"loki lines-2-a", "loki lines-2-b", "loki lines-2-c")
		text = strings.ReplaceAll(text, "    sources:\n", "    sources:\n      ntfy: {source: ntfy-main, topic: ok}\n")
		out := read(t, text)
		if out.ByteSize > 8192 || len(out.Sources)+out.Scope.OmittedSourceOutcomes != 6 {
			t.Fatalf("size=%d sources=%d omitted=%d", out.ByteSize, len(out.Sources), out.Scope.OmittedSourceOutcomes)
		}
		for _, member := range out.Scope.Members {
			if len(member.Sources) != 2 || member.ItemCount+member.OmittedItems != 4 {
				t.Fatalf("the row lost a source reference: %+v", member)
			}
		}
	})

	t.Run("each member retrieves its copy of a shared read", func(t *testing.T) {
		ntfy := newScopeNtfyFixture(t, base, 2)
		session := startScopeSession(t, ctx, binary, writeScopeConfig(t,
			scopeMembersConfig("", ntfySource(ntfy, ""), "ntfy same", "ntfy same", "ntfy same")))
		out := call(t, session, map[string]any{"host_id": "h"})
		if ntfy.calls("same") != 1 || len(out.Items) != 6 {
			t.Fatalf("requests=%d items=%d", ntfy.calls("same"), len(out.Items))
		}
		states := []string{}
		for _, source := range out.Sources {
			if source.Kind == evidence.SourceNtfy {
				states = append(states, source.ServiceID+"="+source.CacheState)
			}
		}
		if got := strings.Join(states, " "); got != "m0=disabled m1=coalesced m2=coalesced" {
			t.Fatalf("cache states=%q", got)
		}
		for _, item := range out.Items {
			var single struct {
				Item evidence.Item `json:"item"`
			}
			executableE2EDecode(t, executableE2ECall(t, ctx, session, "get_evidence", map[string]any{"id": item.ID}), &single)
			if single.Item.ServiceID != item.ServiceID || single.Item.Summary != item.Summary {
				t.Fatalf("get_evidence gave %+v for %+v", single.Item, item)
			}
		}
	})

	t.Run("order confidence covers different members", func(t *testing.T) {
		gatus := newScopeGatusFixture(t, base, "a", "b")
		gatusSource := fmt.Sprintf("  gatus-main: {kind: gatus, base_url: %q}\n", gatus.server.URL)
		// One Gatus instance dates both results with one clock.
		out := read(t, scopeMembersConfig("", gatusSource, "gatus a", "gatus b"))
		if out.OrderConfidence != "exact" || out.OrderPairs != 0 {
			t.Fatalf("one source clock: order=%q pairs=%d", out.OrderConfidence, out.OrderPairs)
		}
		// Loki clients date the lines, so two members can have two clocks.
		out = read(t, scopeMembersConfig("", lokiSource, "loki lines-2-a", "loki lines-2-b"))
		if out.OrderConfidence != "approximate" || out.OrderPairs == 0 {
			t.Fatalf("two client clocks: order=%q pairs=%d", out.OrderConfidence, out.OrderPairs)
		}
	})

	t.Run("compact keeps each source of a member", func(t *testing.T) {
		ntfy := newScopeNtfyFixture(t, base.Add(-5*time.Minute), 1)
		text := scopeMembersConfig("  max_evidence_items: 4\n", lokiSource+ntfySource(ntfy, ""), "loki lines-5-a", "loki lines-5-b")
		text = strings.Replace(text, "  - id: m1", "      ntfy: {source: ntfy-main, topic: ok}\n  - id: m1", 1)
		session := startScopeSession(t, ctx, binary, writeScopeConfig(t, text))
		plain := call(t, session, map[string]any{"host_id": "h"})
		compact := call(t, session, map[string]any{"host_id": "h", "compact": true})
		if plain.Compact || !slices.Equal(plain.OmittedSources, []string{"ntfy"}) {
			t.Fatalf("compact=%v omitted_sources=%v", plain.Compact, plain.OmittedSources)
		}
		if !compact.Compact || len(compact.OmittedSources) != 0 || len(compact.Items) != 4 {
			t.Fatalf("compact=%v omitted_sources=%v items=%d", compact.Compact, compact.OmittedSources, len(compact.Items))
		}
	})

	t.Run("delivery describes retrieved evidence only", func(t *testing.T) {
		text := scopeMembersConfig("  max_scope_members: 1\n", lokiSource, "loki lines-1-a", "loki lines-1-b") + "  - {id: none, members: []}\n"
		session := startScopeSession(t, ctx, binary, writeScopeConfig(t, text))
		limited := call(t, session, map[string]any{"host_id": "h"})
		if limited.Complete || limited.SourceComplete || !limited.DeliveryComplete || !limited.Truncated || limited.Reason != "member_limit" {
			t.Fatalf("member limit: %+v", limited)
		}
		empty := call(t, session, map[string]any{"host_id": "none"})
		if empty.Complete || empty.SourceComplete || !empty.DeliveryComplete || empty.Reason != "empty_scope" {
			t.Fatalf("empty scope: %+v", empty)
		}
	})

	t.Run("scope labels are redacted", func(t *testing.T) {
		secret := "ghp_" + strings.Repeat("a1B2", 9)
		text := scopeMembersConfig("", lokiSource, "loki lines-1-a") + fmt.Sprintf(
			"  - {id: h2, display_name: 'token=%[1]s', members: [m0]}\ndependency_groups:\n  - {id: g, display_name: 'token=%[1]s', dependency: 'token=%[1]s', members: [m0]}\n", secret)
		session := startScopeSession(t, ctx, binary, writeScopeConfig(t, text))
		for _, raw := range [][]byte{
			executableE2ECall(t, ctx, session, "list_services", map[string]any{}),
			executableE2ECall(t, ctx, session, "incident_context", map[string]any{"host_id": "h2"}),
			executableE2ECall(t, ctx, session, "incident_context", map[string]any{"group_id": "g"}),
		} {
			if strings.Contains(string(raw), secret) || !strings.Contains(string(raw), "[REDACTED]") {
				t.Fatalf("a configured label is not redacted: %s", raw)
			}
		}
	})
}

// TestStdioUnscopedContract detects a change of the tool contract for a
// configuration without hosts and groups.
func TestStdioUnscopedContract(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	binary := stdioTestBinary(t, ctx)
	source := "  loki-main: {kind: loki, base_url: 'http://127.0.0.1:1'}\n"
	scoped := scopeMembersConfig("", source, "loki lines-1-a")
	unscoped, _, _ := strings.Cut(scoped, "hosts:")
	tools := func(t *testing.T, text string) (*mcp.ClientSession, string) {
		t.Helper()
		session := startScopeSession(t, ctx, binary, writeScopeConfig(t, text))
		list, err := session.ListTools(ctx, nil)
		if err != nil {
			t.Fatalf("list the tools: %v", err)
		}
		encoded, err := json.Marshal(list.Tools)
		if err != nil {
			t.Fatalf("encode the tools: %v", err)
		}
		return session, string(encoded)
	}
	words := []string{"host_id", "group_id", `"hosts"`, "dependency_groups", "scope_limits", `"scope"`, "empty_scope", "member_limit", "unresolved_member"}
	_, listed := tools(t, scoped)
	for _, word := range words {
		if !strings.Contains(listed, word) {
			t.Fatalf("the scoped tool list does not declare %s", word)
		}
	}
	session, listed := tools(t, unscoped)
	for _, word := range words {
		if strings.Contains(listed, word) {
			t.Fatalf("the unscoped tool list declares %s", word)
		}
	}
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{}, `missing properties: ["service_id"]`},
		{map[string]any{"service_id": "m0", "host_id": "h"}, `unexpected additional properties ["host_id"]`},
		{map[string]any{"service_id": " "}, "unknown service_id; use list_services to find a configured service"},
	} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "incident_context", Arguments: tc.args})
		if err != nil || !result.IsError {
			t.Fatalf("args %v: result=%+v err=%v", tc.args, result, err)
		}
		if text := result.Content[0].(*mcp.TextContent).Text; !strings.Contains(text, tc.want) {
			t.Fatalf("args %v: error=%s, want %s", tc.args, text, tc.want)
		}
	}
}

// TestScopeUnresolvedMember detects a silent omission of a member that the
// registry cannot resolve. The parser refuses such a file, so the test changes
// the parsed configuration.
func TestScopeUnresolvedMember(t *testing.T) {
	loki := newScopeLokiFixture(t, time.Now().Add(-10*time.Minute))
	cfg, err := config.Parse([]byte(scopeMembersConfig("",
		fmt.Sprintf("  loki-main: {kind: loki, base_url: %q}\n", loki.URL), "loki lines-1-a")))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	cfg.Hosts[0].Members = []string{"ghost", "m0"}
	app, err := NewApp(cfg, slog.New(slog.DiscardHandler), audit.New(nil, nil))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	result, _, err := app.toolIncidentScope(context.Background(), scopeKindHost, "h", incidentIn{}, time.Now())
	if err != nil || result.IsError {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	var out scopeTruth
	executableE2EDecode(t, []byte(result.Content[0].(*mcp.TextContent).Text), &out)
	ghost := out.Scope.Members[0]
	if ghost.ServiceID != "ghost" || ghost.Outcome != "unresolved" || ghost.Reason != "unresolved_member" || ghost.Complete {
		t.Fatalf("the unresolved member row is %+v", ghost)
	}
	if len(out.Scope.OmittedMembers) != 0 || out.Complete || out.SourceComplete || out.Reason != "unresolved_member" {
		t.Fatalf("omitted=%v complete=%v reason=%q", out.Scope.OmittedMembers, out.Complete, out.Reason)
	}
	if out.Scope.Members[1].ItemCount != 1 {
		t.Fatalf("the resolved member lost its evidence: %+v", out.Scope.Members[1])
	}
}
