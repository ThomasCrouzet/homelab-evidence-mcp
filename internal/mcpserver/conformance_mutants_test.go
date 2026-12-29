package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/config"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/evidence"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/httpx"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/redaction"
	"github.com/ThomasCrouzet/homelab-evidence-mcp/internal/registry"
)

// The mutant adapter uses every part of the contract: pages, a second endpoint,
// a record bound, partial records, and an error with status 200. Each defect
// breaks one rule. TestConformanceMutantBaseline proves that the adapter
// passes without a defect, so a row cannot fail for another reason.

type mutantClient struct {
	env     registry.AdapterEnv
	kind    evidence.SourceKind
	defects []string
	// collectedAt is the time of the first response.
	collectedAt time.Time
	reads       int
}

func (c *mutantClient) has(defect string) bool { return slices.Contains(c.defects, defect) }

type mutantRecord struct {
	Text  string `json:"text"`
	Owner string `json:"owner"`
	Time  string `json:"time"`
}

type mutantPage struct {
	Error   string            `json:"error"`
	Pages   int               `json:"pages"`
	Records []json.RawMessage `json:"records"`
}

type mutantResult struct {
	items     []evidence.Item
	discarded int
	truncated bool
}

// get sends one request. The defects bypass the locked client, change the
// method, remove the credential, repeat a request, or ignore the deadline.
func (c *mutantClient) get(ctx context.Context, path string, out any) error {
	headers := c.env.Headers
	if c.has("no credential") {
		headers = nil
	}
	if c.has("fixed auth header") {
		headers = map[string]string{"Authorization": "Bearer " + conformanceToken}
	}
	if c.has("ignores the deadline") {
		ctx = context.WithoutCancel(ctx)
	}
	if c.has("POST request") {
		if resp, err := http.Post(c.env.Source.BaseURL+path, "", nil); err == nil {
			_ = resp.Body.Close()
		}
	}
	if c.has("response not stored") {
		ctx = httpx.WithoutStore(ctx)
	}
	resp, body, err := c.env.HTTP.Get(ctx, c.env.DestName, path, headers) //nolint:bodyclose
	if err == nil && resp.StatusCode >= http.StatusInternalServerError && c.has("own retry") {
		resp, body, err = c.env.HTTP.Get(ctx, c.env.DestName, path, headers) //nolint:bodyclose
	}
	if c.has("direct HTTP client") {
		direct, directErr := http.Get(c.env.Source.BaseURL + path)
		if directErr != nil {
			return directErr
		}
		defer func() { _ = direct.Body.Close() }()
		body, err = io.ReadAll(direct.Body)
		resp = direct
	}
	if err != nil {
		if c.has("limit error not wrapped") {
			return errors.New("mutant request: " + err.Error())
		}
		return err
	}
	switch {
	case c.has("status ignored"):
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		if c.has("authentication reason lost") {
			return fmt.Errorf("mutant request failed")
		}
		return fmt.Errorf("mutant authentication failed")
	case resp.StatusCode != http.StatusOK:
		return fmt.Errorf("mutant HTTP %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, out); err != nil && !c.has("decode error hidden") {
		return fmt.Errorf("mutant decode: invalid JSON")
	}
	return nil
}

// clean redacts and cuts one text.
func (c *mutantClient) clean(text string) (string, int, bool) {
	switch {
	case c.has("no redaction"):
		clean, cut := redaction.Truncate(redaction.SanitizeControl(text), 256)
		return clean, 0, cut
	case c.has("raw control characters"):
		clean, cut := redaction.Truncate(text, 256)
		return clean, 0, cut
	case c.has("lower case before the redaction"):
		return redaction.ApplyAndTruncate(c.env.Redact, strings.ToLower(text), 256)
	case c.has("cut before the redaction"):
		clean, cut := redaction.Truncate(text, 256)
		clean, redactions := c.env.Redact.Apply(clean)
		return clean, redactions, cut
	case c.has("text without a bound"):
		clean, redactions := c.env.Redact.Apply(text)
		return clean, redactions, false
	case c.has("cut not reported"):
		clean, redactions, _ := redaction.ApplyAndTruncate(c.env.Redact, text, 256)
		return clean, redactions, false
	case c.has("redaction not reported"):
		clean, _, cut := redaction.ApplyAndTruncate(c.env.Redact, text, 256)
		return clean, 0, cut
	}
	return redaction.ApplyAndTruncate(c.env.Redact, text, 256)
}

func (c *mutantClient) read(ctx context.Context, serviceID string, limit int) (mutantResult, error) {
	var result mutantResult
	if c.reads++; c.reads > 1 && c.has("no second read") {
		return result, errors.New("mutant second read failed")
	}
	if c.collectedAt.IsZero() {
		c.collectedAt = time.Now().UTC()
	}
	var meta struct{ Zone string }
	if err := c.get(ctx, "/v1/meta", &meta); err != nil && !c.has("endpoint failure hidden") {
		return result, err
	}
	var records []json.RawMessage
	for number, pages := 1, 1; number <= pages; number++ {
		request := number
		if c.has("one page twice") {
			request = 1
		}
		var page mutantPage
		if err := c.get(ctx, fmt.Sprintf("/v1/state?page=%d", request), &page); err != nil {
			if number > 1 && c.has("page failure hidden") {
				break
			}
			return result, err
		}
		if page.Error != "" && !c.has("error body ignored") {
			return result, fmt.Errorf("mutant source error")
		}
		if page.Records == nil && !c.has("decode error hidden") && !c.has("error body ignored") && !c.has("status ignored") {
			return result, fmt.Errorf("mutant decode: no records")
		}
		pages = page.Pages
		if c.has("no page bound") {
			pages = number + 1
		}
		if number > 1 && c.has("last page dropped") {
			continue
		}
		records = append(records, page.Records...)
		if c.has("first page only") {
			break
		}
	}
	for _, raw := range records {
		var record mutantRecord
		err := json.Unmarshal(raw, &record)
		at, timeErr := time.Parse(time.RFC3339, record.Time)
		if err != nil || timeErr != nil || record.Text == "" {
			if c.has("partial read fails") {
				return mutantResult{}, fmt.Errorf("mutant decode: invalid record")
			}
			if !c.has("invalid record hidden") {
				result.discarded++
			}
			continue
		}
		now := time.Now().UTC()
		if c.has("read time as source time") {
			at = now
		}
		retrieved := now
		if c.has("collection time as read time") {
			retrieved = c.collectedAt
		}
		if c.has("source time as read time") {
			retrieved = at
		}
		text, redactions, cut := c.clean(record.Text)
		owner, ownerRedactions, ownerCut := redaction.ApplyAndTruncate(c.env.Redact, record.Owner, 64)
		if c.has("one field without redaction") {
			owner = redaction.SanitizeControl(record.Owner)
		}
		if c.has("text not shown") {
			text = "state record"
		}
		id := evidence.NewOpaqueID("ev")
		if c.has("fixed item id") {
			id = "ev-fixed"
		}
		if c.has("member attribution lost") {
			serviceID = "mutant"
		}
		source := c.kind
		if source == "" {
			source = "mutant"
		}
		attrs := map[string]any{"source_time_known": !c.has("source time not declared"), "owner": owner}
		if c.has("undeclared attribute") {
			attrs["undeclared"] = "value"
		}
		result.items = append(result.items, evidence.Item{ID: id, ServiceID: serviceID,
			Source: source, SourceID: "state", Kind: evidence.KindMetricSample, ObservedAt: at, RetrievedAt: retrieved,
			Severity: evidence.SeverityInfo, Summary: text, Freshness: evidence.FreshnessLive, Truncated: cut || ownerCut,
			RedactionsApplied: redactions + ownerRedactions,
			Order:             len(result.items),
			Attributes:        attrs})
	}
	if len(result.items) > limit && !c.has("no record bound") {
		result.items = result.items[:limit]
		result.truncated = !c.has("record cut hidden")
		if c.has("no item above the bound") {
			result.items = nil
		}
	}
	return result, nil
}

// mutantRead reads the mutant source for one read function. The kind name
// keys the adapters of the source, so the read names its own kind.
func mutantRead(name string, defects ...string) func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
	kind := evidence.SourceKind(name)
	return func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
		var result mutantResult
		limit := window.Limit
		if limit <= 0 {
			limit = window.LogLimit
		}
		outcome, items := host.RunSource(ctx, binding.SourceName(), kind, func(ctx context.Context) ([]evidence.Item, error) {
			client, err := adapterOf[mutantClient](host, kind, binding.SourceName())
			if err != nil {
				return nil, err
			}
			result, err = client.read(ctx, serviceID, limit)
			return result.items, err
		})
		markTruncated(&outcome, false, result.truncated)
		markDiscarded(&outcome, result.discarded)
		return outcome, items
	}
}

// mutantAttributeSchemas gives the attribute contract of the mutant items.
func mutantAttributeSchemas() map[evidence.Kind]evidence.AttributeSchema {
	return map[evidence.Kind]evidence.AttributeSchema{
		evidence.KindMetricSample: {
			Version: evidence.AttributeSchemaVersion,
			Rules: map[string]evidence.AttrRule{
				"source_time_known": {Shape: evidence.ShapeBool},
				"owner":             {Shape: evidence.ShapeString, Upstream: true},
			},
		},
	}
}

// mutantKind describes the synthetic kind of the mutant table.
func mutantKind(defects ...string) registry.Kind {
	read := mutantRead("mutant", defects...)
	return registry.Kind{
		Name:             "mutant",
		AttributeSchemas: mutantAttributeSchemas(),
		Tools:            []registry.Tool{registry.ToolSearchLogs},
		Binding: config.BindingCodec{Kind: "mutant", Rank: 71, NewFileBinding: func() any { return &struct{}{} },
			Validate: func(any, string, map[string]config.Source) (config.Binding, config.ValidationErrors) { return nil, nil }},
		NewAdapter: func(env registry.AdapterEnv) (any, error) { return &mutantClient{env: env, defects: defects}, nil },
		Collector:  registry.Collector{Logs: read, Window: read},
	}
}

// mutantScopeBinding is the binding of the scope mutant kind. The kind name
// of the binding finds the binding of a service, so it names the kind.
type mutantScopeBinding struct{ source string }

func (b mutantScopeBinding) Kind() string       { return "mutantscope" }
func (b mutantScopeBinding) SourceName() string { return b.source }

// mutantScopeKind describes a synthetic kind that serves incident_context, so
// the scope checks run on a source that the mutant table controls.
func mutantScopeKind(defects ...string) registry.Kind {
	read := mutantRead("mutantscope", defects...)
	return registry.Kind{
		Name:             "mutantscope",
		AttributeSchemas: mutantAttributeSchemas(),
		Tools:            []registry.Tool{registry.ToolIncidentContext},
		Binding: config.BindingCodec{Kind: "mutantscope", Rank: 72, NewFileBinding: func() any { return &struct{}{} },
			Validate: func(any, string, map[string]config.Source) (config.Binding, config.ValidationErrors) { return nil, nil }},
		NewAdapter: func(env registry.AdapterEnv) (any, error) {
			return &mutantClient{env: env, kind: "mutantscope", defects: defects}, nil
		},
		Collector: registry.Collector{Logs: read, Window: read},
	}
}

// mutantScopeCase gives the case of the scope mutant kind.
func mutantScopeCase() conformanceCase {
	c := mutantCase()
	c.Kind = "mutantscope"
	c.Binding = func(source string) config.Binding { return mutantScopeBinding{source: source} }
	return c
}

// mutantCase gives a complete case for the synthetic kind.
func mutantCase() conformanceCase {
	const at = `"time":"2026-10-20T10:05:00Z"`
	page := func(pages int, records ...string) string {
		return fmt.Sprintf(`{"pages":%d,"records":[%s]}`, pages, strings.Join(records, ","))
	}
	record := func(text string) string { return `{"text":"` + text + `","owner":"ops",` + at + `}` }
	return conformanceCase{
		Kind:            "mutant",
		Binding:         func(source string) config.Binding { return synthRef{source: source} },
		Path:            "/v1/state",
		Routes:          map[string]string{"/v1/meta": `{"zone":"UTC","release":"4.2"}`},
		Pages:           []string{page(2, record("first")), page(2, record("second"))},
		LastPageText:    "second",
		RequestsPerRead: 3,
		Text:            func(value string) string { return page(1, record(value)) },
		WrongTypes:      page(1, `{"text":["nope"],`+at+`}`),
		Partial:         page(1, record("valid"), `{"text":"invalid","time":"not-a-time"}`),
		ManyLimit:       2,
		Many: func(records int) string {
			return page(1, slices.Repeat([]string{record("line")}, records)...)
		},
		ErrorBody:  func(message string) string { return `{"error":"` + message + `","pages":1}` },
		SourceTime: time.Date(2026, 10, 20, 10, 5, 0, 0, time.UTC),
		E2EReason:  "the server executable does not hold the mutant kind",
	}
}

// conformanceProblems runs the named checks, or every check.
func conformanceProblems(t *testing.T, kind registry.Kind, c conformanceCase, names ...string) []string {
	t.Helper()
	var problems []string
	run := newConformanceRun(kind, conformanceReads(kind)[0], c)
	for _, check := range conformanceChecks {
		if len(names) == 0 || slices.Contains(names, check.name) {
			for _, problem := range run.run(t, check.run) {
				problems = append(problems, check.name+": "+problem)
			}
		}
	}
	return problems
}

// TestConformanceMutantBaseline proves that the synthetic kind passes when it
// keeps the contract.
func TestConformanceMutantBaseline(t *testing.T) {
	if problems := conformanceProblems(t, mutantKind(), mutantCase()); len(problems) > 0 {
		t.Fatalf("the adapter without a defect fails:\n%s", strings.Join(problems, "\n"))
	}
}

// TestConformanceChecksRejectBadAdapters breaks one rule for each row. The
// named check must report the text of want.
func TestConformanceChecksRejectBadAdapters(t *testing.T) {
	type tune = func(*conformanceCase)
	table := []struct {
		check, defect, want string
		tune                tune
	}{
		{"fixture", "POST request", "non-GET", nil},
		{"fixture", "direct HTTP client", "locked HTTP client", nil},
		{"fixture", "no credential", "no credential", nil},
		{"fixture", "no page bound", "has no bound", nil},
		{"fixture", "undeclared requests", "the case declares 1", func(c *conformanceCase) { c.RequestsPerRead = 1 }},
		{"fixture", "undeclared endpoint", "does not declare the endpoint", func(c *conformanceCase) { c.Routes = nil }},
		{"fixture", "unused endpoint", "no request uses", func(c *conformanceCase) { c.Routes["/v1/unused"] = "{}" }},
		{"fixture", "old reason", "case reason", func(c *conformanceCase) { c.MayBeIncompleteReason = "the source is a cache" }},
		{"fixture", "undeclared attribute", "the schema does not declare every key", nil},
		{"source-time", "read time as source time", "observed_at", nil},
		{"source-time", "source time as read time", "retrieved_at", nil},
		{"source-time", "source time not declared", "time quality", nil},
		{"source-time", "wrong case time", "newest observed_at", func(c *conformanceCase) { c.SourceTime = c.SourceTime.Add(-time.Minute) }},
		{"source-cache", "collection time as read time", "before the current read", nil},
		{"source-cache", "read time as source time", "moves observed_at", nil},
		{"scope-cache", "read time as source time", "moves observed_at", nil},
		{"scope", "member attribution lost", "wrong member attribution", nil},
		{"scope-cache", "collection time as read time", "before the current read", nil},
		{"scope-cache", "response not stored", "comes from the source cache", nil},
		{"scope", "fixed item id", "two items with the identifier", nil},
		{"source-cache", "no second read", "the second read gives status", nil},
		{"source-cache", "response not stored", "comes from the source cache", nil},
		{"hostile", "raw control characters", "control character", nil},
		{"hostile", "text without a bound", "bytes", nil},
		{"hostile", "cut not reported", "without truncated=true", nil},
		{"hostile", "decode error hidden", "deep nesting is reported as a complete success", nil},
		{"hostile", "invalid record hidden", "wrong value types is reported as a complete success", nil},
		{"hostile", "text not shown", "did not reach the evidence", nil},
		{"truncated", "decode error hidden", "complete success", nil},
		{"truncated", "not a prefix", "not a prefix", func(c *conformanceCase) { c.Truncated = "other" }},
		{"body-budget", "direct HTTP client", "complete success", nil},
		{"item-budget", "no record bound", "3 items for the bound 2", nil},
		{"item-budget", "record cut hidden", "truncated=true", nil},
		{"item-budget", "no item above the bound", "0 items", nil},
		{"item-budget", "omitted bound", "a log read always has a record bound", func(c *conformanceCase) { c.Many, c.ManyLimit, c.ManyReason = nil, 0, "one record" }},
		{"policy", "fixed auth header", "no credential in " + conformanceHeader, nil},
		{"policy", "limit error not wrapped", "above max_requests_per_minute", nil},
		{"policy", "credential not required", "starts without the credential", func(c *conformanceCase) { c.CredentialRequiredReason = "no anonymous access" }},
		{"redaction", "no redaction", "discloses", nil},
		{"redaction", "one field without redaction", "discloses", nil},
		{"redaction", "lower case before the redaction", "discloses", nil},
		{"redaction", "cut before the redaction", "discloses", nil},
		{"redaction", "redaction not reported", "redactions_applied", nil},
		{"redaction", "text not shown", "does not reach the evidence", nil},
		{"redaction", "false text reason", "needs Text", func(c *conformanceCase) { c.Text, c.NoTextReason = nil, "numbers only" }},
		{"status-codes", "status ignored", "HTTP 401 gives status", nil},
		{"status-codes", "authentication reason lost", "authentication_failed", nil},
		{"status-codes", "own retry", "repeats a request", nil},
		{"status-codes", "endpoint failure hidden", "endpoint /v1/meta", nil},
		{"error-body", "error body ignored", "HTTP 200", nil},
		{"timeout", "ignores the deadline", "after the source deadline", nil},
		{"partial", "invalid record hidden", "complete success", nil},
		{"partial", "partial read fails", "valid records are lost", nil},
		{"partial", "false reason", "the status is \"ok\"", func(c *conformanceCase) { c.Partial, c.PartialReason = "", "one record fails the read" }},
		{"pagination", "first page only", "1 of 2 pages", nil},
		{"pagination", "one page twice", "one page twice", nil},
		{"pagination", "last page dropped", "does not show", nil},
		{"pagination", "page failure hidden", "failure of page 2 is reported as a complete success", nil},
		{"pagination", "no reason", "no pages and no reason", func(c *conformanceCase) { c.Pages, c.Fixture = nil, c.Text("one") }},
		{"e2e", "absent test", "has no test", func(c *conformanceCase) { c.E2E, c.E2EReason = "TestStdioAbsent", "" }},
		{"e2e", "in-process test", "is not a TestStdio test", func(c *conformanceCase) { c.E2E, c.E2EReason = "TestAdapterConformance", "" }},
		{"e2e", "test of another kind", "no source of the kind", func(c *conformanceCase) { c.E2E, c.E2EReason = "TestStdioLokiStableOrdering", "" }},
	}
	covered := map[string]bool{}
	for _, row := range table {
		covered[row.check] = true
		t.Run(row.check+"/"+row.defect, func(t *testing.T) {
			t.Parallel()
			// The scope checks need a kind that serves incident_context.
			kind, makeCase := mutantKind, mutantCase
			if strings.HasPrefix(row.check, "scope") {
				kind, makeCase = mutantScopeKind, mutantScopeCase
			}
			c := makeCase()
			if row.tune != nil {
				row.tune(&c)
			}
			problems := conformanceProblems(t, kind(row.defect), c, row.check)
			if !strings.Contains(strings.Join(problems, "\n"), row.want) {
				t.Fatalf("the check does not report %q: %q", row.want, problems)
			}
		})
	}
	for _, check := range conformanceChecks {
		if !covered[check.name] {
			t.Errorf("no bad adapter proves the check %s", check.name)
		}
	}
}

// scopeCopy copies one scope read, so a mutant changes its own evidence.
func scopeCopy(ev conformanceScopeRead) conformanceScopeRead {
	out := ev
	out.bundle = ev.bundle
	out.bundle.Items = slices.Clone(ev.bundle.Items)
	out.bundle.Sources = slices.Clone(ev.bundle.Sources)
	if ev.bundle.Scope != nil {
		scope := *ev.bundle.Scope
		scope.Members = slices.Clone(ev.bundle.Scope.Members)
		out.bundle.Scope = &scope
	}
	out.requests = slices.Clone(ev.requests)
	return out
}

// TestConformanceScopeRejectsMutatedEvidence proves that each rule of the scope
// checks fails on a changed copy of one real scope read. A read without a
// change passes, so a row cannot fail for another reason.
func TestConformanceScopeRejectsMutatedEvidence(t *testing.T) {
	run := newConformanceRun(mutantScopeKind(), readWindow, mutantScopeCase())
	run.t = t
	probe := run.probe(conformanceOptions{Scope: true})
	service := probe.readService()
	got := probe.readScope(conformanceGroupID)
	if len(service.bundle.Items) == 0 || len(got.bundle.Items) == 0 {
		t.Fatalf("the synthetic kind gives %d items in the service read and %d in the scope read",
			len(service.bundle.Items), len(got.bundle.Items))
	}
	want := scopeWantOf(run, service, scopeKindGroup, conformanceGroupID, conformanceServiceID)
	if problems := scopeProblems(run, got, want); len(problems) > 0 {
		t.Fatalf("the scope read without a change fails:\n%s", strings.Join(problems, "\n"))
	}

	table := []struct {
		name, want string
		change     func(*conformanceScopeRead)
	}{
		{"wrong member attribution", "wrong member attribution", func(ev *conformanceScopeRead) {
			for index := range ev.bundle.Items {
				if ev.bundle.Items[index].ServiceID == conformanceServiceID {
					ev.bundle.Items[index].ServiceID = conformanceMemberOther
					return
				}
			}
		}},
		{"one identifier for two members", "share the identifier", func(ev *conformanceScopeRead) {
			shared, other := -1, -1
			for index, item := range ev.bundle.Items {
				if shared < 0 && item.ServiceID == conformanceServiceID {
					shared = index
				}
				if other < 0 && item.ServiceID == conformanceMemberSame {
					other = index
				}
			}
			if shared < 0 || other < 0 {
				t.Fatalf("the scope read does not hold one item for each shared member")
			}
			ev.bundle.Items[other].ID = ev.bundle.Items[shared].ID
		}},
		{"two upstream reads for a shared binding", "need one read each", func(ev *conformanceScopeRead) {
			ev.requests = append(ev.requests, ev.requests...)
		}},
		{"wrong scope kind", "the scope has the kind", func(ev *conformanceScopeRead) {
			ev.bundle.Scope.Kind = scopeKindHost
		}},
		{"wrong member item count", "and one service read gives", func(ev *conformanceScopeRead) {
			ev.bundle.Scope.Members[0].ItemCount++
		}},
		{"wrong member outcome", "has the outcome", func(ev *conformanceScopeRead) {
			ev.bundle.Scope.Members[0].Outcome = evidence.ScopeOutcomeFailed
		}},
		{"stale retrieved_at in the scope", "which is not the time of the scope read", func(ev *conformanceScopeRead) {
			ev.bundle.Items[0].RetrievedAt = ev.bundle.Items[0].RetrievedAt.Add(-time.Hour)
		}},
		{"read of another member", "needs a copied read=false", func(ev *conformanceScopeRead) {
			for index := range ev.bundle.Sources {
				if ev.bundle.Sources[index].ServiceID == conformanceMemberOther {
					ev.bundle.Sources[index].CacheState = "coalesced"
				}
			}
		}},
		{"source outcome of another member", "source outcomes, not one", func(ev *conformanceScopeRead) {
			for index := range ev.bundle.Sources {
				ev.bundle.Sources[index].ServiceID = conformanceServiceID
			}
		}},
		{"collection time of another read", "has the collection time", func(ev *conformanceScopeRead) {
			ev.bundle.Items[0].Attributes = nil
			ev.bundle.Items[0].ObservedAt = ev.started.Add(-time.Millisecond)
		}},
		{"wrong order confidence", "the scope states order_confidence", func(ev *conformanceScopeRead) {
			if ev.bundle.OrderConfidence == evidence.OrderConfidenceExact {
				ev.bundle.OrderConfidence, ev.bundle.ApproximateOrderPairs = evidence.OrderConfidenceApproximate, 3
				return
			}
			ev.bundle.OrderConfidence, ev.bundle.ApproximateOrderPairs = evidence.OrderConfidenceExact, 0
		}},
		{"wrong observed_at in the scope", "which the service read does not give", func(ev *conformanceScopeRead) {
			ev.bundle.Items[0].ObservedAt = ev.bundle.Items[0].ObservedAt.Add(time.Minute)
		}},
	}
	for _, row := range table {
		t.Run(row.name, func(t *testing.T) {
			ev := scopeCopy(got)
			row.change(&ev)
			problems := scopeProblems(run, ev, want)
			if !strings.Contains(strings.Join(problems, "\n"), row.want) {
				t.Fatalf("the scope check does not report %q: %q", row.want, problems)
			}
		})
	}

	// The source cache answers the second scope read.
	cacheRun := newConformanceRun(mutantScopeKind(), readWindow, mutantScopeCase())
	cacheRun.t = t
	cacheProbe := cacheRun.probe(conformanceOptions{Scope: true, SourceCache: true})
	first := cacheProbe.readScope(conformanceGroupID)
	second := cacheProbe.readScope(conformanceGroupID)
	if problems := scopeCacheProblems(first, second, true); len(problems) > 0 {
		t.Fatalf("the cached scope read without a change fails:\n%s", strings.Join(problems, "\n"))
	}
	if len(second.requests) != 0 {
		t.Fatalf("the second scope read sends %d request(s), so the source cache answers none", len(second.requests))
	}
	t.Run("wrong time origin after the cache", func(t *testing.T) {
		ev := scopeCopy(second)
		ev.bundle.Items[0].ObservedAt = ev.bundle.Items[0].ObservedAt.Add(time.Minute)
		problems := scopeCacheProblems(first, ev, true)
		if !strings.Contains(strings.Join(problems, "\n"), "moves observed_at") {
			t.Fatalf("the scope cache check does not report the moved observed_at: %q", problems)
		}
	})
	t.Run("item lost after the cache", func(t *testing.T) {
		ev := scopeCopy(second)
		ev.bundle.Items = ev.bundle.Items[1:]
		problems := scopeCacheProblems(first, ev, true)
		if !strings.Contains(strings.Join(problems, "\n"), "and the first read gives") {
			t.Fatalf("the scope cache check does not report the lost item: %q", problems)
		}
	})
	t.Run("stale retrieved_at after the cache", func(t *testing.T) {
		ev := scopeCopy(second)
		ev.bundle.Items[0].RetrievedAt = first.started.Add(-time.Minute)
		problems := scopeCacheProblems(first, ev, true)
		if !strings.Contains(strings.Join(problems, "\n"), "before the current read") {
			t.Fatalf("the scope cache check does not report the old read time: %q", problems)
		}
	})
}
