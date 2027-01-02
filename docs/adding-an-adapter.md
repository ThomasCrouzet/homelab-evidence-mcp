# Adding an adapter

This page lists the steps to add a source kind. A new kind adds its own files,
one entry in `builtinKinds`, and one shape in `config.schema.json`. It does not
edit a switch, a count, or a field list in another package. Its proof is one
conformance case file. See [conformance suite](#conformance-suite).

## How the source kinds connect

- `config.BindingCodec` decodes and validates the service binding. Each kind
  registers its codec in its own file.
- `registry.Kind` describes one source kind. It holds the name, the tools, the
  counted severities, the capability words, the attribute schemas, the codec,
  the client constructor, and the read functions.
- `registry.Catalog` holds the descriptors in rank order. `Catalog.Validate`
  reports every incomplete or duplicate descriptor.
- `builtinKinds` in `internal/mcpserver/kinds.go` lists the descriptors. The
  server does not start when the catalog is not valid.

The server reads the catalog for these outputs and decisions:

- the `coverage` object of `list_services` and its schema, in rank order
- the source kind enum of the output schemas
- `evidence_capabilities.adapter_kinds`, `features`, and `compatibility_notes`
- the dispatch of `service_status`, `incident_context`, `search_logs`, and
  `failed_crons`
- the doctor checks and the doctor capability words
- the counts of `factual_summary`

A new kind appears in `coverage` and in the source outcomes only when the
configuration has a source of that kind. A service without a binding then
reports `false` and `absent`. Do not set `AlwaysReported`: it keeps the output of
the first six kinds compatible. Set `InstanceClock` when one instance dates its
records itself.

## Steps

The examples use the kind `prom`.

1. Create `internal/adapters/prom/`. Write the client and its tests. Declare the
   kind name in this package:

   ```go
   const Kind evidence.SourceKind = "prom"
   ```

   Use lower-case letters, digits, and underscores. Set `Source` of each
   evidence item to this constant, and set the attributes in
   [Event time](#event-time). Send each request through the
   `httpx.LockedClient` that the server supplies.

2. Create `internal/config/binding_prom.go`. Add these items:

   - the typed reference, for example `PromRef`, with the methods `Kind` and
     `SourceName`
   - the YAML struct, for example `filePromRef`, with one `yaml` tag for each
     permitted key
   - the validator, which calls `checkSourceRef` and returns a `Binding` or
     `ValidationErrors`
   - an `init` function that calls `registerBindingCodec` with `Kind`, `Rank`,
     `NewFileBinding`, and `Validate`

   Use a rank above the rank of each existing kind. The rank sets the order in
   each output and in configuration errors. The strict parser refuses each key
   that the YAML struct does not declare. Start each error path with the `path`
   argument, for example `services[0].sources.prom.query`.

3. Create `internal/mcpserver/kind_prom.go`. Write the function `promKind`. It
   returns a `registry.Kind` with these fields:

   - `Name`: the constant from step 1.
   - `AttributeSchemas`: the permitted attribute keys of each evidence kind
     that the adapter emits. Give each key its value shape and its provenance.
     See [attribute schemas](attribute-schemas.md). The allowlist omits and
     counts each attribute that this map does not declare. For a prefix rule,
     allowlist the dynamic part of the key before the adapter builds it.
   - `Tools`: the tools that read the kind.
   - `SummarySeverities`: the severities that `factual_summary` counts.
   - `Capabilities`: the doctor capability words.
   - `Feature`: the `evidence_capabilities.features` word. Set it to the kind
     name.
   - `CompatibilityNote`: the method, the path, and the read limits.
   - `Binding`: `config.BindingCodecFor("prom")`.
   - `NewAdapter`: the client constructor. It receives `registry.AdapterEnv`.
   - `Collector`: the read functions.

   Set the read functions that each tool needs:

   | Tool | Read functions |
   | --- | --- |
   | `ToolServiceStatus` | `Snapshot` |
   | `ToolIncidentContext` | `Window` |
   | `ToolSearchLogs` | `Logs` |
   | `ToolFailedCrons` | `Window` and `Crons` |

   The doctor calls `Diagnostic`. If it is nil, the doctor calls `Snapshot`,
   then `Window`.

   Put the read functions in the same file. Call `host.RunSource` for each read,
   and get the client with `adapterOf`.

4. Add `promKind()` to the end of `builtinKinds`.

5. Edit `config.schema.json`. Add the binding shape below
   `properties.services.items.properties.sources.properties`. List the required
   keys, and set `additionalProperties` to `false`. Add the kind name to the
   `kind` enum below `properties.sources.additionalProperties`.

6. Add a `TestStdio*` test in `internal/mcpserver`, in its own file. Use a local
   `httptest` server. Cover the read, the missing data, the truncation, the
   redaction, and `coverage`.

7. Add a replay fixture below `internal/adapters/upstream/testdata/`, and add it
   to `PROVENANCE.md` in that directory. Then add
   `internal/mcpserver/conformance_case_prom_test.go`. See
   [conformance suite](#conformance-suite).

8. Write `docs/sources/prom.md`, with an underscore in the kind name as a
   hyphen in the file name. Add the kind to `config.example.yaml`, `README.md`,
   `docs/api-compatibility.md`, `docs/configuration-example.md`, and
   `docs/upstream-fixtures.md`. The matrix row in `docs/upstream-fixtures.md`
   needs the lines `Compatibility:`, `Upstream version:`, and `Evidence:`.

## Shared vocabulary

Use the existing values when they are correct. These values are closed enums in
the output schemas, so a new value changes a shared file:

- An evidence item `Kind` needs a constant in `internal/evidence/evidence.go`
  and an entry in `evidenceKindEnum`.
- A source `reason` needs an entry in `applyStatusEnum`.

Both functions are in `internal/mcpserver/outputs.go`.

To select a reason code for a failed read, return an error with the method
`Reason() string`. Without this method, the server uses `timeout`,
`authentication_failed`, or `upstream_error`. The HTTP client supplies
`request_budget_exceeded`, `source_concurrency_limited`, and `retry_exhausted`.
Wrap its errors with `%w`, so that the server can find these codes. If the
adapter can use more than one route, do not try the next route after one of
these three errors.

The server applies the `auth` block, the request limits, and the `retry` block
to each kind. An adapter does not read a secret, and it does not repeat a
request. See `docs/authentication.md` and `docs/source-limits.md`.

## Event time

The server derives `observed_at_quality` and `order_confidence` from the item
attributes. State the origin of `ObservedAt` in these attributes:

- Set `source_time_known` to `true` when the source supplied the event time.
  Without this attribute, the item reports `collection_derived`.
- Also set `source_zone_known` to `false` when the source time has no zone.
- For a kind with `ToolFailedCrons`, set `current` to `true` for a snapshot and
  to `false` for a past transition. `time_basis` uses this attribute.

See [timestamp quality](evidence-model.md#timestamp-quality).

## Limits

- `search_logs` reads every bound log kind of the service at the same time,
  within the one total timeout. `source` holds the first kind in rank order,
  and `sources` holds each outcome when the service has two or more log
  sources. The line limit is shared in rounds, so a source that returns fewer
  lines gives its unused share to the other one.
- `failed_crons` reads each cron kind that the service binds. With a
  `service_id`, it calls `Window` with `FailedOnly`. A kind whose window holds
  other records must then give the failed jobs only.
- The default token header is `Authorization` with a bearer token.
  `config.AuthHeaders` holds the exception for `healthchecks`.

## Rules for the descriptor

- `Catalog.Validate` refuses a duplicate kind and a name that does not match
  `^[a-z][a-z0-9_]{0,63}$`. It also refuses a missing tool, capability word,
  severity, codec, rank, attribute schema, or client constructor.
- It refuses a tool without its read functions, and a kind that the doctor
  cannot check.
- It refuses a kind without a feature word. Each kind gives its own kind name,
  so `features` holds one word for each kind. `adapter_kinds` stays the only
  list of kinds. `TestFeatureWordsMatchKindNames` fails when a word does not
  equal the kind name.
- Do not report a complete read when data is missing. A partial read sets
  `complete` to `false` and gives a reason.

## Checks

These tests fail when a step is missing:

| Missing step | Test |
| --- | --- |
| 2 or 4 | `TestCodecsAndDescriptorsMatch` |
| 3, `Feature` | `TestFeatureWordsMatchKindNames` |
| 5, kind name | `TestConfigSchemaListsEveryRegisteredKind` |
| 5, binding keys | `TestServiceSchemaExposesEverySourceShape` |
| 6 or 7, case file | `TestAdapterConformance` |
| 8, matrix row | `TestRepositoryPages` |

Run these commands before you commit:

```bash
make lint
make lint-docs
make lint-private
make test
```

## Fast per-adapter tests

While you work on one kind, `make test-adapter KIND=<kind>` runs three
phases: the package tests of `internal/adapters/<dir>`, the conformance cases
of the kind (`TestAdapterConformance/<kind>`), and the stdio tests whose
source file configures a source of the kind. The command uses local fixtures
and needs no credential.

The fast command has limits. It selects stdio tests by a `kind:` line in the
test source file, so a test that reads the kind without that line does not
run. The conformance case of each kind names its executable test. A rule
refuses the kind when the file of that test holds no `kind:` line for it.
Every kind therefore keeps at least its declared test in a fast run. It runs
one kind, not the interactions between kinds. An unexpected skip fails the
run. The runner records the skipped tests and the expected skips in its
metadata. Run `make test` before you commit: it runs every package and the
full executable E2E suite.

The script `scripts/test-adapter.sh` holds the kind list. The tests
`TestTestAdapterScriptListsEveryKind` and
`TestTestAdapterScriptMapsKindToItsAdapter` refuse a drift between this list
and the source kind catalog. An unknown kind exits 2 with the list of valid
kinds. The executable E2E runner reads the same list and refuses an unknown
`HEM_E2E_KIND` before it builds.

## Conformance suite

The suite is `TestAdapterConformance` in
`internal/mcpserver/conformance_test.go`. It runs offline in `make test`. It
uses the real adapter, the real HTTP client, the real source limits, and a local
fixture server. The `e2e` check names the test that starts the executable.

Add one file, `internal/mcpserver/conformance_case_<kind>_test.go`, with one
`init` function that calls `registerConformanceCase`. Do not edit a shared
table. A registered kind without a case fails the test.

```bash
go test ./internal/mcpserver -run 'TestAdapterConformance/prom' -count=1 -v
```

The suite runs every check for every read function of the kind: `snapshot`,
`window`, `logs`, and `crons`. If a read needs other bodies or limits, change
the case in `Reads`.

### Rules for every read

- The adapter sends only `GET` requests, and only through the HTTP client of
  the server.
- Each request has the configured credential.
- The credential does not reach the evidence. Its first characters and its
  lower-case form do not reach the evidence.
- The evidence has no control character and no text above 16 KiB.
- Each item has an identifier, a source, a service, a summary, a severity, and
  two times.
- One read sends a maximum of 200 requests. Set a bound on each page walk.

### Checks

- `fixture`: the normal read gives complete evidence. It uses each declared
  endpoint and sends the declared number of requests.
- `source-time`: `observed_at` is the source time, and `retrieved_at` is the
  read time. A kind without a source time reports `collection_derived`.
- `source-cache`: a second read that the source cache answers gives the same
  evidence. `observed_at` stays the same, and `retrieved_at` is the time of the
  current read. Use `httpx.CollectionTime` for `observed_at` when the source has
  no time. A read that uses `httpx.WithoutStore` for each response gives its
  reason in `NoSourceCacheReason`, and the check then requires new requests.
- `scope`: every kind that serves `incident_context` runs through a host scope
  and through a dependency-group scope. The scope holds three members: two
  members share one binding, and the third member has another binding of the
  same kind. The two bindings send one read each, so a shared binding sends no
  second request. Each member gets its own items with its own `service_id` and
  its own evidence identifiers, and no item of one member mixes with another
  member. Each member reports the outcome and the completeness of one service
  read. `observed_at`, `retrieved_at`, and the time origin are those of the
  service read.
- `scope-cache`: a second scope read that the source cache answers gives the
  same evidence as the first read, with the read time of the current read. A
  kind declares `NoSourceCacheReason` when it does not keep its responses.
- `hostile`: unsafe text, long text, deep nesting, and wrong value types.
  The adapter removes control characters. It keeps markup, because the evidence
  is marked untrusted. It reports a cut text with `truncated`.
- `truncated`: a body that stops inside a record, and an interrupted transfer.
- `body-budget`: a body above `max_body_bytes`.
- `item-budget`: the record bound, and one record above it. The read reports
  `truncated`.
- `policy`: one failed attempt with the retry policy, a read above
  `max_requests_per_minute`, a header credential, and no credential.
- `redaction`: the credential in each text of the source, and across each limit
  where the adapter cuts a text. The item reports `redactions_applied`.
- `status-codes`: status 401 and 403 give `authentication_failed`. Status 404
  and 500 give an error. The adapter does not repeat the request. A failure of
  one endpoint does not look complete.
- `error-body`: a body with status 200 that reports an error.
- `timeout`: a stalled source gives `timeout` at the source deadline.
- `partial`: valid records stay beside an invalid record, and the outcome shows
  the loss.
- `pagination`: the read gets each page one time and shows the last page. A lost
  page does not look complete.
- `e2e`: the package has the named `TestStdio*` test, and its file configures a
  source of this kind.

The suite compares each damaged read with the normal read. A read that looks
normal fails. A read that never shows the test text also fails, because it
proves nothing.

### Case fields

`conformanceCase` documents each field. These fields fit special sources:

| Source | Fields |
| --- | --- |
| Several pages | `Pages`, `LastPageText` |
| Several endpoints | `Routes`, `RequestsPerRead` |
| Error with status 200 | `ErrorBody` |
| Plain text, for example Prometheus | `PlainText`, `Truncated` |
| Logs and a snapshot | `Reads` |
| Source time without a zone | `NoZoneReason` |

`Text` puts a value into a text field that the evidence shows. The suite also
puts the value into each quoted string of the normal body, so put every field
that the adapter reads into the fixture.

If a check does not apply, set the related `Reason` field. The test prints the
reason with `-v`, and a reviewer must agree with it. The suite refuses a false
reason when it can detect one:

- a kind in the executable without an executable test
- a log read without a record bound, or more than one item without a bound
- `NoTextReason` when the evidence shows source text
- `PartialReason` when an invalid record does not fail the read
- `CredentialRequiredReason` when the server starts without a credential

## Example adapter

This adapter passes every check. The test code compiles it, and the docscheck
test refuses a difference between this page and
`internal/mcpserver/example_adapter_test.go`.

<!-- markdownlint-disable MD010 MD013 -->
<!-- conformance-example:start -->
```go
// exampleRef binds one target of the example kind.
type exampleRef struct {
	Source string
	Target string
}

// Kind gives the source kind of the binding.
func (r exampleRef) Kind() string { return "example" }

// SourceName gives the configured source of the binding.
func (r exampleRef) SourceName() string { return r.Source }

// exampleClient reads the state of one target.
type exampleClient struct {
	http    *httpx.LockedClient
	dest    string
	headers map[string]string
	redact  *redaction.Engine
}

// newExampleClient builds the client of one configured source.
func newExampleClient(env registry.AdapterEnv) (any, error) {
	return &exampleClient{http: env.HTTP, dest: env.DestName, headers: env.Headers, redact: env.Redact}, nil
}

// exampleState is the decoded response of one target.
type exampleState struct {
	Target string `json:"target"`
	Value  string `json:"value"`
	Time   string `json:"time"`
}

// exampleSnapshot reads the state and gives one evidence item.
func exampleSnapshot(ctx context.Context, host registry.Host, serviceID string,
	binding config.Binding, _ registry.Window) (evidence.SourceOutcome, []evidence.Item) {
	ref, ok := binding.(exampleRef)
	if !ok {
		return evidence.SourceOutcome{Status: "error", Reason: "invalid_binding"}, nil
	}
	return host.RunSource(ctx, ref.Source, "example", func(ctx context.Context) ([]evidence.Item, error) {
		client, err := adapterOf[exampleClient](host, "example", ref.Source)
		if err != nil {
			return nil, err
		}
		return client.read(ctx, serviceID, ref.Target)
	})
}

// read sends one GET request and decodes the response.
func (c *exampleClient) read(ctx context.Context, serviceID, target string) ([]evidence.Item, error) {
	path := "/v1/state?target=" + url.QueryEscape(target)
	resp, body, err := c.http.Get(ctx, c.dest, path, c.headers) //nolint:bodyclose
	if err != nil {
		return nil, err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, fmt.Errorf("example authentication failed")
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("example HTTP %d", resp.StatusCode)
	}
	var state exampleState
	if err := json.Unmarshal(body, &state); err != nil {
		return nil, fmt.Errorf("example decode: %w", err)
	}
	if state.Value == "" {
		return nil, fmt.Errorf("example decode: the response has no value")
	}
	retrieved := time.Now().UTC()
	observed, err := time.Parse(time.RFC3339, state.Time)
	if err != nil {
		// A cache hit keeps the time of the upstream read.
		observed = httpx.CollectionTime(resp, retrieved)
	}
	summary, redactions, truncated := redaction.ApplyAndTruncate(c.redact, strings.TrimSpace(state.Value), 256)
	return []evidence.Item{{
		ID:          evidence.NewOpaqueID("ev"),
		ServiceID:   serviceID,
		Source:      "example",
		SourceID:    target,
		Kind:        evidence.KindMetricSample,
		ObservedAt:  observed.UTC(),
		RetrievedAt: retrieved,
		Severity:    evidence.SeverityInfo,
		Summary:     summary,
		Freshness:   evidence.FreshnessLive,
		// Report each change of the source text.
		Truncated:         truncated,
		RedactionsApplied: redactions,
		Attributes: map[string]any{
			"source_time_known": err == nil,
			"source_zone_known": true,
		},
	}}, nil
}

// exampleKind describes the example kind.
func exampleKind() registry.Kind {
	return registry.Kind{
		Name: "example",
		AttributeSchemas: map[evidence.Kind]evidence.AttributeSchema{
			evidence.KindMetricSample: {
				Version: evidence.AttributeSchemaVersion,
				Rules: map[string]evidence.AttrRule{
					"source_time_known": {Shape: evidence.ShapeBool},
					"source_zone_known": {Shape: evidence.ShapeBool},
				},
			},
		},
		Tools:             []registry.Tool{registry.ToolServiceStatus},
		SummarySeverities: []evidence.Severity{evidence.SeverityInfo, evidence.SeverityWarning},
		Capabilities:      []string{"state"},
		Feature:           "example",
		CompatibilityNote: "GET /v1/state returns the state of one target",
		Binding: config.BindingCodec{
			Kind: "example",
			Rank: 1000,
			NewFileBinding: func() any {
				return &fileExampleRef{}
			},
			Validate: func(file any, path string, sources map[string]config.Source) (config.Binding, config.ValidationErrors) {
				typed, ok := file.(*fileExampleRef)
				if !ok {
					return nil, config.ValidationErrors{config.ValidationError{Path: path, Message: "binding is not an example binding"}}
				}
				var problems config.ValidationErrors
				if _, ok := sources[typed.Source]; !ok {
					problems = append(problems, config.ValidationError{Path: path + ".source", Message: "source is not configured"})
				}
				if typed.Target == "" {
					problems = append(problems, config.ValidationError{Path: path + ".target", Message: "target is required"})
				}
				if len(problems) > 0 {
					return nil, problems
				}
				return exampleRef{Source: typed.Source, Target: typed.Target}, nil
			},
		},
		NewAdapter: newExampleClient,
		Collector:  registry.Collector{Snapshot: exampleSnapshot},
	}
}

// fileExampleRef holds the YAML keys of one example binding.
type fileExampleRef struct {
	Source string `yaml:"source"`
	Target string `yaml:"target"`
}
```
<!-- conformance-example:end -->
<!-- markdownlint-enable MD010 MD013 -->

## Review checklist

The suite cannot prove these items. Examine each one:

- Each `Reason` field of the case is true for the upstream release.
- The fixture follows the identified upstream document, and `PROVENANCE.md`
  names the release and the level. The fixture has every field that the adapter
  reads.
- The adapter redacts a text before it cuts the text or changes its case.
- The adapter reports an empty value, a missing record, and an unknown state as
  such. It does not report them as healthy.
- Each page walk has a bound, and the adapter reports the bound.
- The severity and the summary state facts and no cause.
- The executable test reads the kind and examines the result.
- The binding cannot select a URL, a path, or a query from a tool argument.
- The compatibility note and the documents name the same routes as the adapter.
- The matrix row states `Compatibility: unverified` until a record exists. Then
  it names the tested release, for example
  `Compatibility: live-verified on v0.4.0`, and the source page names the same
  release. See [verification records](verification-records.md).
- No file has a private address, a credential, or a private hostname.
