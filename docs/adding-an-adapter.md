# Adding an adapter

This page lists the steps to add a source kind. A new kind adds its own files,
one entry in `builtinKinds`, and one shape in `config.schema.json`. It does not
edit a switch, a count, or a field list in another package.

## How the source kinds connect

- `config.BindingCodec` decodes and validates the service binding. Each kind
  registers its codec in its own file.
- `registry.Kind` describes one source kind. It holds the name, the tools, the
  counted severities, the capability words, the codec, the client constructor,
  and the read functions.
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

A new kind appears in `coverage` for every service. Its value is `false` when
the service has no binding of that kind.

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
   - `Tools`: the tools that read the kind.
   - `SummarySeverities`: the severities that `factual_summary` counts.
   - `Capabilities`: the doctor capability words.
   - `Feature`: an optional word for `evidence_capabilities.features`.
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

7. Add the kind to `config.example.yaml`, `README.md`,
   `docs/api-compatibility.md`, `docs/configuration-example.md`, and
   `docs/upstream-fixtures.md`.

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

- `search_logs` returns one source. If a service binds two log kinds, the kind
  with the lower rank answers, and the tool does not read the other kind.
- `failed_crons` reads each cron kind that the service binds.
- The default token header is `Authorization` with a bearer token.
  `config.AuthHeaders` holds the exception for `healthchecks`.

## Rules for the descriptor

- `Catalog.Validate` refuses a duplicate kind and a name that does not match
  `^[a-z][a-z0-9_]{0,63}$`. It also refuses a missing tool, capability word,
  severity, codec, rank, or client constructor.
- It refuses a tool without its read functions, and a kind that the doctor
  cannot check.
- Do not report a complete read when data is missing. A partial read sets
  `complete` to `false` and gives a reason.

## Checks

These tests fail when a step is missing:

| Missing step | Test |
| --- | --- |
| 2 or 4 | `TestCodecsAndDescriptorsMatch` |
| 5, kind name | `TestConfigSchemaListsEveryRegisteredKind` |
| 5, binding keys | `TestServiceSchemaExposesEverySourceShape` |

Run these commands before you commit:

```bash
make lint
make lint-docs
make lint-private
make test
```
