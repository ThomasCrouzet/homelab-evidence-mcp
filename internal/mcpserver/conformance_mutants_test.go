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
		result.items = append(result.items, evidence.Item{ID: evidence.NewOpaqueID("ev"), ServiceID: serviceID,
			Source: "mutant", SourceID: "state", Kind: evidence.KindMetricSample, ObservedAt: at, RetrievedAt: retrieved,
			Severity: evidence.SeverityInfo, Summary: text, Freshness: evidence.FreshnessLive, Truncated: cut || ownerCut,
			RedactionsApplied: redactions + ownerRedactions,
			Order:             len(result.items),
			Attributes:        map[string]any{"source_time_known": !c.has("source time not declared"), "owner": owner}})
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

// mutantKind describes the synthetic kind of the mutant table.
func mutantKind(defects ...string) registry.Kind {
	return registry.Kind{
		Name:  "mutant",
		Tools: []registry.Tool{registry.ToolSearchLogs},
		Binding: config.BindingCodec{Kind: "mutant", Rank: 71, NewFileBinding: func() any { return &struct{}{} },
			Validate: func(any, string, map[string]config.Source) (config.Binding, config.ValidationErrors) { return nil, nil }},
		NewAdapter: func(env registry.AdapterEnv) (any, error) { return &mutantClient{env: env, defects: defects}, nil },
		Collector: registry.Collector{Logs: func(ctx context.Context, host registry.Host, serviceID string, binding config.Binding, window registry.Window) (evidence.SourceOutcome, []evidence.Item) {
			var result mutantResult
			outcome, items := host.RunSource(ctx, binding.SourceName(), "mutant", func(ctx context.Context) ([]evidence.Item, error) {
				client, err := adapterOf[mutantClient](host, "mutant", binding.SourceName())
				if err != nil {
					return nil, err
				}
				result, err = client.read(ctx, serviceID, window.LogLimit)
				return result.items, err
			})
			markTruncated(&outcome, false, result.truncated)
			markDiscarded(&outcome, result.discarded)
			return outcome, items
		}},
	}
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
		{"source-time", "read time as source time", "observed_at", nil},
		{"source-time", "source time as read time", "retrieved_at", nil},
		{"source-time", "source time not declared", "time quality", nil},
		{"source-time", "wrong case time", "newest observed_at", func(c *conformanceCase) { c.SourceTime = c.SourceTime.Add(-time.Minute) }},
		{"source-cache", "collection time as read time", "before the current read", nil},
		{"source-cache", "read time as source time", "moves observed_at", nil},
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
			c := mutantCase()
			if row.tune != nil {
				row.tune(&c)
			}
			problems := conformanceProblems(t, mutantKind(row.defect), c, row.check)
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
