package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
)

// scopeGatusFixture serves the gatus statuses route for a fixed set of endpoint
// keys and counts every upstream request.
type scopeGatusFixture struct {
	server *httptest.Server
	mu     sync.Mutex
	hits   int
}

func newScopeGatusFixture(t *testing.T, observed time.Time, keys ...string) *scopeGatusFixture {
	t.Helper()
	f := &scopeGatusFixture{}
	endpoints := make([]map[string]any, 0, len(keys))
	for _, key := range keys {
		endpoints = append(endpoints, map[string]any{
			"name": "scope " + key, "group": "scope", "key": key,
			"results": []map[string]any{
				{"success": true, "status": 200, "timestamp": observed.Format(time.RFC3339)},
			},
		})
	}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/endpoints/statuses" {
			http.NotFound(w, r)
			return
		}
		f.mu.Lock()
		f.hits++
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(endpoints)
	}))
	t.Cleanup(f.server.Close)
	return f
}

// calls gives the number of upstream requests that the fixture received.
func (f *scopeGatusFixture) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits
}

// scopeNtfyFixture serves the ntfy replay route for any topic. It counts one
// call for each topic, delays the slow topic, and fails the fail topic.
type scopeNtfyFixture struct {
	server *httptest.Server
	mu     sync.Mutex
	hits   map[string]int
	base   time.Time
	lines  int
	// counts and delays replace the defaults of one topic. A topic in counts
	// sends one message for each second.
	counts map[string]int
	delays map[string]time.Duration
	active int
	peak   int
}

func newScopeNtfyFixture(t *testing.T, base time.Time, lines int) *scopeNtfyFixture {
	t.Helper()
	f := &scopeNtfyFixture{hits: map[string]int{}, base: base, lines: lines}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) != 2 || parts[1] != "json" || r.URL.Query().Get("poll") != "1" {
			http.NotFound(w, r)
			return
		}
		topic := parts[0]
		f.mu.Lock()
		f.hits[topic]++
		f.active++
		f.peak = max(f.peak, f.active)
		f.mu.Unlock()
		defer func() {
			f.mu.Lock()
			f.active--
			f.mu.Unlock()
		}()
		if delay := f.delays[topic]; delay > 0 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(delay):
			}
		}
		lines, step := f.lines, time.Minute
		if count, ok := f.counts[topic]; ok {
			lines, step = count, time.Second
		}
		switch topic {
		case "fail":
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		case "slow":
			select {
			case <-r.Context().Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
		for index := 0; index < lines; index++ {
			_, _ = fmt.Fprintf(w,
				"{\"id\":\"%s-%d\",\"time\":%d,\"event\":\"message\",\"topic\":\"%s\",\"message\":\"%s notice %d\",\"priority\":3}\n",
				topic, index, f.base.Add(time.Duration(index)*step).Unix(), topic, topic, index,
			)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}

// calls gives the number of upstream requests for one topic.
func (f *scopeNtfyFixture) calls(topic string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[topic]
}

// total gives the number of upstream requests for every topic.
func (f *scopeNtfyFixture) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	total := 0
	for _, count := range f.hits {
		total += count
	}
	return total
}

// scopeResponse is the incident_context wire shape of a scoped call.
type scopeResponse struct {
	ServiceID string `json:"service_id"`
	Scope     *struct {
		Kind              string   `json:"kind"`
		ID                string   `json:"id"`
		DisplayName       string   `json:"display_name"`
		ConfiguredMembers []string `json:"configured_members"`
		OmittedMembers    []string `json:"omitted_members"`
		MemberLimit       int      `json:"member_limit"`
		Note              string   `json:"note"`
		Dependency        *struct {
			Name      string `json:"name"`
			Kind      string `json:"kind"`
			ServiceID string `json:"service_id"`
		} `json:"dependency"`
		Members []struct {
			ServiceID   string `json:"service_id"`
			DisplayName string `json:"display_name"`
			Outcome     string `json:"outcome"`
			ItemCount   int    `json:"item_count"`
			Complete    bool   `json:"complete"`
			Reason      string `json:"reason"`
		} `json:"members"`
	} `json:"scope"`
	Items               []evidence.Item          `json:"items"`
	Sources             []evidence.SourceOutcome `json:"sources"`
	Complete            bool                     `json:"complete"`
	SourceComplete      bool                     `json:"source_complete"`
	DeliveryComplete    bool                     `json:"delivery_complete"`
	Truncated           bool                     `json:"truncated"`
	SelectionTruncated  bool                     `json:"selection_truncated"`
	ByteBudgetTruncated bool                     `json:"byte_budget_truncated"`
	OmittedItems        int                      `json:"omitted_items"`
	ByteBudget          int                      `json:"byte_budget"`
	ByteSize            int                      `json:"byte_size"`
	Reason              string                   `json:"reason"`
	FactualSummary      string                   `json:"factual_summary"`
	Warnings            []string                 `json:"warnings"`
}

// TestStdioIncidentScopes detects the host and dependency-group scope behavior
// of the executable: membership, discovery, bounded reads, per-member outcomes,
// member omission, and service-scope compatibility.
func TestStdioIncidentScopes(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	binary := stdioTestBinary(t, ctx)

	now := time.Now().UTC().Truncate(time.Second)
	window := map[string]any{
		"start": now.Add(-30 * time.Minute).Format(time.RFC3339),
		"end":   now.Add(time.Minute).Format(time.RFC3339),
	}

	t.Run("host scope returns every configured member", func(t *testing.T) {
		gatus := newScopeGatusFixture(t, now.Add(-5*time.Minute), "a", "b", "c")
		configPath := writeScopeConfig(t, fmt.Sprintf(`version: 1
limits:
  default_window: 30m
  max_incident_window: 1h
  max_evidence_items: 20
  per_source_timeout: 30s
  total_timeout: 60s
  max_scope_members: 8
  source_cache_ttl: 15s
sources:
  gatus-main:
    kind: gatus
    base_url: %s
services:
  - id: svc-a
    display_name: Service A
    sources:
      gatus:
        source: gatus-main
        endpoint_key: a
  - id: svc-b
    sources:
      gatus:
        source: gatus-main
        endpoint_key: b
  - id: svc-c
    sources:
      gatus:
        source: gatus-main
        endpoint_key: c
hosts:
  - id: host-main
    display_name: Main host
    members: [svc-a, svc-b, svc-c]
dependency_groups:
  - id: shared-dns
    display_name: Shared DNS
    dependency: svc-a
    members: [svc-a, svc-b]
  - id: upstream-dns
    dependency: external-resolver
    members: [svc-c]
`, gatus.server.URL))
		session := startScopeSession(t, ctx, binary, configPath)

		args := map[string]any{"host_id": "host-main"}
		for key, value := range window {
			args[key] = value
		}
		raw := executableE2ECall(t, ctx, session, "incident_context", args)
		var out scopeResponse
		executableE2EDecode(t, raw, &out)
		if out.Scope == nil {
			t.Fatalf("host scope is missing: %s", raw)
		}
		if out.Scope.Kind != "host" || out.Scope.ID != "host-main" || out.Scope.DisplayName != "Main host" {
			t.Fatalf("unexpected host scope identity: %s", raw)
		}
		if got := strings.Join(out.Scope.ConfiguredMembers, ","); got != "svc-a,svc-b,svc-c" {
			t.Fatalf("configured members=%q: %s", got, raw)
		}
		if len(out.Scope.Members) != 3 || len(out.Scope.OmittedMembers) != 0 {
			t.Fatalf("member rows=%d omitted=%v: %s", len(out.Scope.Members), out.Scope.OmittedMembers, raw)
		}
		if out.Scope.MemberLimit != 8 || out.Scope.Dependency != nil {
			t.Fatalf("unexpected host scope bounds or dependency: %s", raw)
		}
		var members []string
		for _, member := range out.Scope.Members {
			if member.Outcome != "partial" || member.Complete || member.ItemCount != 1 {
				t.Fatalf("member %s outcome=%q complete=%v items=%d: %s",
					member.ServiceID, member.Outcome, member.Complete, member.ItemCount, raw)
			}
			if member.Reason != "retention_limited" {
				t.Fatalf("member %s reason=%q: %s", member.ServiceID, member.Reason, raw)
			}
			members = append(members, member.ServiceID)
		}
		sort.Strings(members)
		if strings.Join(members, ",") != "svc-a,svc-b,svc-c" {
			t.Fatalf("member ids=%v: %s", members, raw)
		}
		if len(out.Items) != 3 {
			t.Fatalf("item count=%d, want 3: %s", len(out.Items), raw)
		}
		attributed := map[string]bool{}
		for _, item := range out.Items {
			attributed[item.ServiceID] = true
		}
		for _, want := range []string{"svc-a", "svc-b", "svc-c"} {
			if !attributed[want] {
				t.Fatalf("evidence for %s is missing: %s", want, raw)
			}
		}
		for _, item := range out.Items {
			if item.Source != evidence.SourceGatus {
				t.Fatalf("unexpected item source %q: %s", item.Source, raw)
			}
		}
		if out.Complete || out.SourceComplete || !out.DeliveryComplete || out.Truncated {
			t.Fatalf("unexpected completeness: %s", raw)
		}
		if out.FactualSummary == "" || out.Scope.Note == "" {
			t.Fatalf("the scope statement is missing: %s", raw)
		}
		executableE2EAssertContains(t, raw, "configuration")

		groupRaw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
			"group_id": "shared-dns", "start": window["start"], "end": window["end"],
		})
		var group scopeResponse
		executableE2EDecode(t, groupRaw, &group)
		if group.Scope == nil || group.Scope.Kind != "dependency_group" || group.Scope.ID != "shared-dns" {
			t.Fatalf("unexpected dependency group scope: %s", groupRaw)
		}
		if group.Scope.Dependency == nil || group.Scope.Dependency.Name != "svc-a" ||
			group.Scope.Dependency.Kind != "service" || group.Scope.Dependency.ServiceID != "svc-a" {
			t.Fatalf("the configured dependency is not identified as a service: %s", groupRaw)
		}
		if len(group.Scope.Members) != 2 {
			t.Fatalf("group member rows=%d: %s", len(group.Scope.Members), groupRaw)
		}
		for _, forbidden := range []string{"caused", "because"} {
			if bytes.Contains(bytes.ToLower(groupRaw), []byte(forbidden)) {
				t.Fatalf("the group response claims a cause: %s", groupRaw)
			}
		}

		labelRaw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
			"group_id": "upstream-dns", "start": window["start"], "end": window["end"],
		})
		var label scopeResponse
		executableE2EDecode(t, labelRaw, &label)
		if label.Scope == nil || label.Scope.Dependency == nil ||
			label.Scope.Dependency.Kind != "label" || label.Scope.Dependency.Name != "external-resolver" {
			t.Fatalf("the plain dependency label is not reported: %s", labelRaw)
		}
	})

	t.Run("empty host states that there is nothing to read", func(t *testing.T) {
		gatus := newScopeGatusFixture(t, now.Add(-5*time.Minute), "a")
		configPath := writeScopeConfig(t, fmt.Sprintf(`version: 1
limits:
  default_window: 30m
  max_incident_window: 1h
  max_evidence_items: 20
  per_source_timeout: 30s
  total_timeout: 60s
  source_cache_ttl: 15s
sources:
  gatus-main:
    kind: gatus
    base_url: %s
services:
  - id: svc-a
    sources:
      gatus:
        source: gatus-main
        endpoint_key: a
hosts:
  - id: host-empty
    display_name: Empty host
    members: []
`, gatus.server.URL))
		session := startScopeSession(t, ctx, binary, configPath)
		raw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
			"host_id": "host-empty", "start": window["start"], "end": window["end"],
		})
		var out scopeResponse
		executableE2EDecode(t, raw, &out)
		if out.Scope == nil || len(out.Scope.Members) != 0 || len(out.Items) != 0 {
			t.Fatalf("the empty scope returned data: %s", raw)
		}
		if out.Complete || out.SourceComplete || !out.DeliveryComplete {
			t.Fatalf("the empty scope looks healthy: %s", raw)
		}
		if out.Reason != "empty_scope" {
			t.Fatalf("reason=%q, want empty_scope: %s", out.Reason, raw)
		}
		if !strings.Contains(strings.ToLower(out.FactualSummary), "nothing to read") {
			t.Fatalf("the summary does not state that there is nothing to read: %s", raw)
		}
		if len(out.Warnings) == 0 {
			t.Fatalf("the empty scope has no warning: %s", raw)
		}
		if !bytes.Contains(raw, []byte(`"members": []`)) {
			t.Fatalf("the member list is not an empty array: %s", raw)
		}
		if gatus.calls() != 0 {
			t.Fatalf("the empty scope sent %d upstream request(s)", gatus.calls())
		}
	})

	t.Run("large host reports the omitted members", func(t *testing.T) {
		gatus := newScopeGatusFixture(t, now.Add(-5*time.Minute), "a", "b", "c")
		configPath := writeScopeConfig(t, fmt.Sprintf(`version: 1
limits:
  default_window: 30m
  max_incident_window: 1h
  max_evidence_items: 20
  per_source_timeout: 30s
  total_timeout: 60s
  max_scope_members: 2
  source_cache_ttl: 15s
sources:
  gatus-main:
    kind: gatus
    base_url: %s
services:
  - id: svc-a
    sources:
      gatus:
        source: gatus-main
        endpoint_key: a
  - id: svc-b
    sources:
      gatus:
        source: gatus-main
        endpoint_key: b
  - id: svc-c
    sources:
      gatus:
        source: gatus-main
        endpoint_key: c
hosts:
  - id: host-main
    members: [svc-a, svc-b, svc-c]
`, gatus.server.URL))
		session := startScopeSession(t, ctx, binary, configPath)
		raw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
			"host_id": "host-main", "start": window["start"], "end": window["end"],
		})
		var out scopeResponse
		executableE2EDecode(t, raw, &out)
		if out.Scope == nil || len(out.Scope.Members) != 3 {
			t.Fatalf("the member limit was not applied: %s", raw)
		}
		omittedRow := out.Scope.Members[2]
		if omittedRow.ServiceID != "svc-c" || omittedRow.Outcome != "omitted" || omittedRow.ItemCount != 0 {
			t.Fatalf("the omitted member row is %+v: %s", omittedRow, raw)
		}
		if len(out.Scope.OmittedMembers) != 1 || out.Scope.OmittedMembers[0] != "svc-c" {
			t.Fatalf("omitted members=%v, want [svc-c]: %s", out.Scope.OmittedMembers, raw)
		}
		if !out.Truncated || out.Complete || out.SourceComplete || !out.DeliveryComplete {
			t.Fatalf("the omitted member did not change the result state: %s", raw)
		}
		if out.Reason != "member_limit" {
			t.Fatalf("reason=%q, want member_limit: %s", out.Reason, raw)
		}
		if len(out.Items) != 2 {
			t.Fatalf("item count=%d, want 2: %s", len(out.Items), raw)
		}
	})

	t.Run("duplicate member is a configuration error", func(t *testing.T) {
		configPath := writeScopeConfig(t, `version: 1
sources:
  gatus-main:
    kind: gatus
    base_url: http://127.0.0.1:1
services:
  - id: svc-a
    sources:
      gatus:
        source: gatus-main
        endpoint_key: a
hosts:
  - id: host-dup
    members: [svc-a, svc-a]
`)
		command := exec.CommandContext(ctx, binary, "--config", configPath, "--validate")
		output, err := command.CombinedOutput()
		if err == nil {
			t.Fatalf("the duplicate member was accepted: %s", output)
		}
		text := string(output)
		for _, want := range []string{"hosts[0].members[1]", "duplicate member"} {
			if !strings.Contains(text, want) {
				t.Fatalf("the validation error does not contain %q: %s", want, text)
			}
		}
	})

	t.Run("item budget keeps each member represented", func(t *testing.T) {
		ntfy := newScopeNtfyFixture(t, now.Add(-20*time.Minute), 6)
		session := startScopeSession(t, ctx, binary, writeScopeConfig(t, scopeNtfyConfig(ntfy.server.URL, 2, 8, 262144)))
		raw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
			"host_id": "host-main", "start": window["start"], "end": window["end"],
		})
		var out scopeResponse
		executableE2EDecode(t, raw, &out)
		if len(out.Items) != 2 {
			t.Fatalf("item count=%d, want 2: %s", len(out.Items), raw)
		}
		if !out.SelectionTruncated || out.OmittedItems == 0 {
			t.Fatalf("the item budget did not report its loss: %s", raw)
		}
		if out.Complete || out.DeliveryComplete {
			t.Fatalf("a truncated scope looks complete: %s", raw)
		}
		kept := map[string]bool{}
		for _, item := range out.Items {
			kept[item.ServiceID] = true
		}
		if len(kept) != 2 {
			t.Fatalf("the item budget starved a member: %s", raw)
		}
		if out.Scope == nil || len(out.Scope.Members) != 3 {
			t.Fatalf("every configured member must stay reported: %s", raw)
		}
		total := 0
		for _, member := range out.Scope.Members {
			total += member.ItemCount
		}
		if total != len(out.Items) {
			t.Fatalf("member item counts=%d, retained items=%d: %s", total, len(out.Items), raw)
		}
	})

	t.Run("byte budget bounds the scoped response", func(t *testing.T) {
		ntfy := newScopeNtfyFixture(t, now.Add(-20*time.Minute), 6)
		session := startScopeSession(t, ctx, binary, writeScopeConfig(t, scopeNtfyConfig(ntfy.server.URL, 20, 8, 20480)))
		raw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
			"host_id": "host-main", "start": window["start"], "end": window["end"],
		})
		var out scopeResponse
		executableE2EDecode(t, raw, &out)
		if out.ByteBudget != 20480 || out.ByteSize > out.ByteBudget {
			t.Fatalf("byte_size=%d budget=%d: %s", out.ByteSize, out.ByteBudget, raw)
		}
		if !out.ByteBudgetTruncated || !out.Truncated || out.DeliveryComplete {
			t.Fatalf("the byte budget did not report its loss: %s", raw)
		}
		if out.Scope == nil || len(out.Scope.Members) != 3 {
			t.Fatalf("every configured member must stay reported: %s", raw)
		}
		if len(out.Items) == 0 {
			t.Fatalf("the byte budget dropped all evidence: %s", raw)
		}
		if got := ntfy.total(); got != 3 {
			t.Fatalf("the scope sent %d request(s) for 3 members: %s", got, raw)
		}
	})

	t.Run("one failing member keeps its outcome", func(t *testing.T) {
		ntfy := newScopeNtfyFixture(t, now.Add(-20*time.Minute), 2)
		session := startScopeSession(t, ctx, binary, writeScopeConfig(t, scopeNtfyConfig(ntfy.server.URL, 20, 8, 262144)))
		raw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
			"host_id": "host-failing", "start": window["start"], "end": window["end"],
		})
		var out scopeResponse
		executableE2EDecode(t, raw, &out)
		if out.Scope == nil || len(out.Scope.Members) != 2 {
			t.Fatalf("the member rows are incomplete: %s", raw)
		}
		rows := map[string]int{}
		for index, member := range out.Scope.Members {
			rows[member.ServiceID] = index
		}
		failing := out.Scope.Members[rows["svc-fail"]]
		if failing.Outcome != "failed" || failing.Complete || failing.ItemCount != 0 {
			t.Fatalf("the failing member outcome is %q complete=%v items=%d: %s",
				failing.Outcome, failing.Complete, failing.ItemCount, raw)
		}
		failed := false
		for _, source := range out.Sources {
			if source.ServiceID == "svc-fail" && source.Kind == evidence.SourceNtfy && source.Status == "error" && source.Error != "" {
				failed = true
			}
		}
		if !failed {
			t.Fatalf("the failing member lost its source outcome: %s", raw)
		}
		healthy := out.Scope.Members[rows["svc-ok"]]
		if healthy.ItemCount == 0 {
			t.Fatalf("the other member lost its evidence: %s", raw)
		}
		if len(out.Items) == 0 || out.Items[0].ServiceID != "svc-ok" {
			t.Fatalf("the failing member erased the other evidence: %s", raw)
		}
		if out.Complete {
			t.Fatalf("a failed member looks complete: %s", raw)
		}
	})

	t.Run("one slow member times out alone", func(t *testing.T) {
		ntfy := newScopeNtfyFixture(t, now.Add(-20*time.Minute), 2)
		configText := strings.Replace(scopeNtfyConfig(ntfy.server.URL, 20, 8, 262144),
			"per_source_timeout: 30s", "per_source_timeout: 300ms", 1)
		session := startScopeSession(t, ctx, binary, writeScopeConfig(t, configText))
		started := time.Now()
		raw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
			"host_id": "host-slow", "start": window["start"], "end": window["end"],
		})
		elapsed := time.Since(started)
		var out scopeResponse
		executableE2EDecode(t, raw, &out)
		if elapsed > 5*time.Second {
			t.Fatalf("the slow member held the call for %s", elapsed)
		}
		rows := map[string]int{}
		for index, member := range out.Scope.Members {
			rows[member.ServiceID] = index
		}
		slow := out.Scope.Members[rows["svc-slow"]]
		if slow.Outcome != "failed" || slow.Complete {
			t.Fatalf("the slow member outcome is %q complete=%v: %s", slow.Outcome, slow.Complete, raw)
		}
		timedOut := false
		for _, source := range out.Sources {
			if source.ServiceID == "svc-slow" && source.Kind == evidence.SourceNtfy && source.Status == "timeout" {
				timedOut = true
			}
		}
		if !timedOut {
			t.Fatalf("the slow member did not report a timeout: %s", raw)
		}
		if healthy := out.Scope.Members[rows["svc-ok"]]; healthy.ItemCount == 0 {
			t.Fatalf("the slow member erased the other evidence: %s", raw)
		}
	})

	t.Run("shared binding sends one request", func(t *testing.T) {
		ntfy := newScopeNtfyFixture(t, now.Add(-20*time.Minute), 2)
		configText := strings.Replace(scopeNtfyConfig(ntfy.server.URL, 20, 8, 262144),
			"source_cache_ttl: 15s", "source_cache_ttl: 0s", 1)
		configText += `dependency_groups:
  - id: shared-group
    display_name: Shared binding group
    dependency: shared-topic
    members: [svc-shared-a, svc-shared-b]
`
		session := startScopeSession(t, ctx, binary, writeScopeConfig(t, configText))
		raw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
			"group_id": "shared-group", "start": window["start"], "end": window["end"],
		})
		var out scopeResponse
		executableE2EDecode(t, raw, &out)
		if got := ntfy.calls("shared"); got != 1 {
			t.Fatalf("the shared binding sent %d request(s), want 1: %s", got, raw)
		}
		if len(out.Items) != 4 {
			t.Fatalf("item count=%d, want 4: %s", len(out.Items), raw)
		}
		ids := map[string]map[string]bool{}
		for _, item := range out.Items {
			if ids[item.ServiceID] == nil {
				ids[item.ServiceID] = map[string]bool{}
			}
			if ids[item.ServiceID][item.ID] {
				t.Fatalf("duplicate evidence id for %s: %s", item.ServiceID, raw)
			}
			ids[item.ServiceID][item.ID] = true
		}
		if len(ids["svc-shared-a"]) != 2 || len(ids["svc-shared-b"]) != 2 {
			t.Fatalf("the shared binding lost a member attribution: %s", raw)
		}
		for id := range ids["svc-shared-a"] {
			if ids["svc-shared-b"][id] {
				t.Fatalf("both members share one evidence id: %s", raw)
			}
		}
	})

	t.Run("one scope per call and unknown ids", func(t *testing.T) {
		ntfy := newScopeNtfyFixture(t, now.Add(-20*time.Minute), 1)
		session := startScopeSession(t, ctx, binary, writeScopeConfig(t, scopeNtfyConfig(ntfy.server.URL, 20, 8, 262144)))
		cases := []struct {
			name string
			args map[string]any
			want string
		}{
			{"no scope", map[string]any{}, "invalid_arguments"},
			{"two scopes", map[string]any{"service_id": "svc-ok", "host_id": "host-main"}, "invalid_arguments"},
			{"unknown host", map[string]any{"host_id": "absent-host"}, "unknown_host"},
			{"unknown group", map[string]any{"group_id": "absent-group"}, "unknown_group"},
			{"unknown service", map[string]any{"service_id": "absent-service"}, "unknown_service"},
		}
		for _, tc := range cases {
			reason, text := scopeCallError(t, ctx, session, "incident_context", tc.args)
			if reason != tc.want {
				t.Fatalf("%s: reason=%q, want %q: %s", tc.name, reason, tc.want, text)
			}
		}
	})

	t.Run("scopes are discoverable", func(t *testing.T) {
		ntfy := newScopeNtfyFixture(t, now.Add(-20*time.Minute), 1)
		session := startScopeSession(t, ctx, binary, writeScopeConfig(t, scopeNtfyConfig(ntfy.server.URL, 20, 8, 262144)))
		listRaw := executableE2ECall(t, ctx, session, "list_services", map[string]any{})
		var listed struct {
			Hosts []struct {
				ID      string   `json:"id"`
				Members []string `json:"members"`
			} `json:"hosts"`
			Groups []struct {
				ID         string `json:"id"`
				Dependency struct {
					Name string `json:"name"`
					Kind string `json:"kind"`
				} `json:"dependency"`
			} `json:"dependency_groups"`
		}
		executableE2EDecode(t, listRaw, &listed)
		if len(listed.Hosts) != 4 || len(listed.Groups) != 0 {
			t.Fatalf("list_services does not report the hosts: %s", listRaw)
		}
		if len(listed.Hosts[0].Members) != 3 {
			t.Fatalf("list_services hides the host members: %s", listRaw)
		}
		capRaw := executableE2ECall(t, ctx, session, "evidence_capabilities", map[string]any{})
		var caps struct {
			Hosts []string `json:"hosts"`
			Scope *struct {
				MaxScopeMembers int `json:"max_scope_members"`
			} `json:"scope_limits"`
		}
		executableE2EDecode(t, capRaw, &caps)
		if len(caps.Hosts) != 4 || caps.Scope == nil || caps.Scope.MaxScopeMembers != 8 {
			t.Fatalf("evidence_capabilities hides the scope support: %s", capRaw)
		}
	})
}

// scopeNtfyConfig gives a scope configuration with one host of three members.
func scopeNtfyConfig(baseURL string, maxItems, maxMembers int, byteBudget int) string {
	return fmt.Sprintf(`version: 1
limits:
  default_window: 30m
  max_incident_window: 1h
  max_evidence_items: %d
  max_incident_response_bytes: %d
  per_source_timeout: 30s
  total_timeout: 60s
  max_scope_members: %d
  source_cache_ttl: 15s
sources:
  ntfy-main:
    kind: ntfy
    base_url: %s
services:
  - id: svc-ok
    sources:
      ntfy:
        source: ntfy-main
        topic: ok
  - id: svc-slow
    sources:
      ntfy:
        source: ntfy-main
        topic: slow
  - id: svc-fail
    sources:
      ntfy:
        source: ntfy-main
        topic: fail
  - id: svc-ok2
    sources:
      ntfy:
        source: ntfy-main
        topic: ok2
  - id: svc-ok3
    sources:
      ntfy:
        source: ntfy-main
        topic: ok3
  - id: svc-shared-a
    sources:
      ntfy:
        source: ntfy-main
        topic: shared
  - id: svc-shared-b
    sources:
      ntfy:
        source: ntfy-main
        topic: shared
hosts:
  - id: host-main
    display_name: Main host
    members: [svc-ok, svc-ok2, svc-ok3]
  - id: host-mixed
    display_name: Mixed host
    members: [svc-ok, svc-slow, svc-fail]
  - id: host-failing
    display_name: Failing host
    members: [svc-ok, svc-fail]
  - id: host-slow
    display_name: Slow host
    members: [svc-ok, svc-slow]
`, maxItems, byteBudget, maxMembers, baseURL)
}

// writeScopeConfig writes a configuration file that only the owner can read.
func writeScopeConfig(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatalf("write scope configuration: %v", err)
	}
	return path
}

// startScopeSession starts the executable with a configuration and returns the
// MCP session. The session closes when the test ends.
func startScopeSession(t *testing.T, ctx context.Context, binary, configPath string) *mcp.ClientSession {
	t.Helper()
	var stderr bytes.Buffer
	command := exec.CommandContext(ctx, binary, "--config", configPath)
	command.Env = os.Environ()
	command.Stderr = &stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "scope-e2e", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{
		Command:           command,
		TerminateDuration: stdioShutdownTimeout,
	}, nil)
	if err != nil {
		t.Fatalf("connect to executable: %v\nstderr:\n%s", err, stderr.String())
	}
	t.Cleanup(func() {
		// A canceled test context kills the child process first, so a close
		// error here does not report a server defect.
		if err := session.Close(); err != nil {
			t.Logf("close MCP session: %v", err)
		}
	})
	return session
}

// scopeCallError calls a tool that must fail and returns its stable reason code.
func scopeCallError(t *testing.T, ctx context.Context, session *mcp.ClientSession, name string, args map[string]any) (string, string) {
	t.Helper()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("call %s: %v", name, err)
	}
	if !result.IsError || len(result.Content) != 1 {
		encoded, _ := json.Marshal(result)
		t.Fatalf("call %s did not fail: %s", name, encoded)
	}
	content, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("call %s content type=%T", name, result.Content[0])
	}
	var envelope struct {
		Error  string `json:"error"`
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(content.Text), &envelope); err != nil {
		t.Fatalf("decode error envelope: %v\n%s", err, content.Text)
	}
	if envelope.Error == "" {
		t.Fatalf("call %s returned no error message: %s", name, content.Text)
	}
	return envelope.Reason, content.Text
}

// TestStdioIncidentServiceScopeCompatibility detects a change to a call with
// only service_id. The golden file is the output of an executable of commit
// d80d331, captured with HEM_E2E_BINARY set and HEM_SCOPE_CAPTURE=1. Recapture
// it after an output change, and name the new revision here.
func TestStdioIncidentServiceScopeCompatibility(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	binary := stdioTestBinary(t, ctx)

	now := time.Now().UTC().Truncate(time.Second)
	gatus := newScopeGatusFixture(t, now.Add(-5*time.Minute), "a")
	configPath := writeScopeConfig(t, fmt.Sprintf(`version: 1
limits:
  default_window: 30m
  max_incident_window: 1h
  max_evidence_items: 20
  per_source_timeout: 30s
  total_timeout: 60s
  source_cache_ttl: 15s
sources:
  gatus-main:
    kind: gatus
    base_url: %s
services:
  - id: svc-a
    display_name: Service A
    sources:
      gatus:
        source: gatus-main
        endpoint_key: a
`, gatus.server.URL))
	session := startScopeSession(t, ctx, binary, configPath)
	raw := executableE2ECall(t, ctx, session, "incident_context", map[string]any{
		"service_id": "svc-a",
		"start":      now.Add(-30 * time.Minute).Format(time.RFC3339),
		"end":        now.Add(time.Minute).Format(time.RFC3339),
	})

	// byte_size counts the text block, the compact structured block, and the
	// 512-byte envelope allowance. The exact check needs no stable clock.
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err != nil {
		t.Fatalf("compact the response: %v", err)
	}
	var sized struct {
		ByteSize int `json:"byte_size"`
	}
	executableE2EDecode(t, raw, &sized)
	if want := len(raw) + compact.Len() + 512; sized.ByteSize != want {
		t.Fatalf("byte_size=%d, want %d", sized.ByteSize, want)
	}

	normalized := normalizeScopeVolatile(raw)
	goldenPath := filepath.Join("testdata", "incident_service_base.json")
	if os.Getenv("HEM_SCOPE_CAPTURE") == "1" {
		if err := os.WriteFile(goldenPath, []byte(normalized), 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
		t.Skipf("captured %s from the executable", goldenPath)
	}
	golden, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden: %v", err)
	}
	if normalized != string(golden) {
		t.Fatalf("a service-scoped call changed.\n got: %s\nwant: %s", normalized, golden)
	}
}

// scopeVolatile matches the values that vary between two runs of one read: the
// clock stamps, the opaque ids, the durations, and the size that follows them.
var scopeVolatile = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z|"ev_[^"]+"|"(?:duration_ms|byte_size)": \d+`)

// normalizeScopeVolatile replaces the volatile values in the text. Every other
// byte, the field order, and the indentation stay.
func normalizeScopeVolatile(raw []byte) string {
	return scopeVolatile.ReplaceAllStringFunc(string(raw), func(match string) string {
		if name, _, ok := strings.Cut(match, ": "); ok {
			return name + ": 0"
		}
		if strings.HasPrefix(match, `"ev_`) {
			return `"ID"`
		}
		return "TIME"
	}) + "\n"
}
