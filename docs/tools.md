# Tools

All seven tools declare read-only behavior.
Collection tools query their configured sources and cache returned evidence.
Every tool uses call budgets and emits audit events.

| Tool | Input | Result |
| --- | --- | --- |
| `evidence_capabilities` | None | Version, sources, limits, caches, metrics |
| `list_services` | Optional `prefix`, `offset`, `limit` | IDs and coverage |
| `service_status` | `service_id`, optional `cursor` | Status snapshot |
| `incident_context` | Scope, window, limits, `cursor` | Timeline |
| `search_logs` | `service_id`, filters, window, `cursor` | Log lines |
| `failed_crons` | Optional `service_id`, window, `cursor` | Failed checks |
| `get_evidence` | Opaque `id` from a previous result | Temporary cached item |

`evidence_capabilities` reports the project version as `version` and the
public schema version as `schema_version`. The two versions are independent.
[Tool output schemas](tool-output-schemas.md) describes the public schema
version and the deprecation policy.

The scope id of `incident_context` is `service_id`. With configured hosts or
dependency groups, it can be `host_id` or `group_id` instead. Set exactly one.
The other `incident_context` inputs are optional.

## Cursor pagination

`service_status`, `incident_context`, `search_logs`, and `failed_crons` can omit
retained items because of item or byte budgets. When items are omitted, the
response states `has_more: true` and carries a signed `next_cursor`. Pass the
cursor as the `cursor` argument of the same tool to read the next page. An
empty `cursor` argument counts as no cursor. The call then runs the original
query again and reads the upstream sources. Send
the same scope id with the cursor. `failed_crons` also accepts a cursor with
no scope id. `incident_context` also accepts a cursor with no scope id when
the configuration defines hosts or dependency groups. In both cases the
verified cursor names the scope of the original call. `service_status` and
`search_logs` require the `service_id` argument. A call that omits it fails
the argument schema before the tool handler runs. A call that sends an empty
id fails with `invalid_arguments`. `incident_context` refuses a cursor the
same way when the configuration defines no host or dependency group. A scope id
that differs from the cursor scope fails with `invalid_cursor`. The cursor reads
no upstream source: it returns a
slice of the omitted items that the original call stored in a process-local
page store. The cursor is a
base64-encoded, HMAC-signed payload. A client can decode it, but it must treat
it as opaque and not parse or change it. It names no secret and no address.

A cursor binds to the tool, the scope, the window, the filters, the limits, and
the configuration revision with a process-local HMAC. A cursor cannot change a
URL, selector, index, topic, scope, filter, or window. A forged or expired
cursor fails with `invalid_cursor` or `cursor_expired` before any upstream
request. A cursor bound to another tool, scope, or configuration revision fails
with `invalid_cursor`. The signing key is process-local, so a server restart
refuses every outstanding cursor with `invalid_cursor`. A call that presents a
cursor with other window, filter, or limit arguments keeps the original query
and ignores those arguments. The page store keeps one entry for 5 minutes and
bounds the store to 64 entries
and to a total serialized size of 8 MiB. A put that would exceed a bound
evicts the oldest entry. An entry larger than the byte bound is not stored.
The first response then drops the cursor fields and keeps the omission
counters visible. The page bound refuses a cursor that names a page above the
stored item count, with `cursor_page_limit`. A page can still fail with
`response_budget_exceeded` when one item plus the source metadata exceeds the
byte budget. The items that remain on that page then stay unretrievable through
this query. Sending the original query again rebuilds the same pages and fails
at the same page. A new call with a narrower window or lower limits can leave
the item out of the result. The operator can raise
`max_incident_response_bytes`.

Every cursor page states `has_more` and keeps the source outcomes and the
coverage flags of the original call. A `search_logs` page restates `item_count`
for the items of the page, while its timestamp counters keep the counts of the
original call. An `incident_context` page keeps the `omitted_sources` of the
original call. A page reports the items that remain omitted after that page,
not the total of the original call, so a client must not sum `omitted_items`
over pages. The coverage flags `complete`, `delivery_complete`, and
`byte_budget_truncated` keep the values of the original call. `service_status`,
`incident_context`, and `failed_crons` also keep `truncated`, so their last page
states `truncated: true` and `delivery_complete: false` next to
`has_more: false`. `search_logs` has no `truncated` field. It reports the loss
through `delivery_complete`, `byte_budget_truncated`, `omitted_items`, and its
source outcomes. `incident_context` keeps the loss warnings of the original
call on every page: the timeline truncation, the selection omission, and the
byte budget omission. It rebuilds the stale evidence warnings, the factual
summary, `order_confidence`, `approximate_order_pairs`, `uncertain_order_refs`,
and `uncertain_order_refs_truncated` from the items of the page. A page holds
at most the item limit that bound the original call. The last page states
`has_more: false` and no `next_cursor`. Pages follow the deterministic evidence
order. The pagination position is an offset into that order, not a random opaque
id. A replayed cursor returns the same page and cannot widen the original
query. A page is not a new selection: the severity-first and per-source drop
rules of a fresh call do not apply to it. When a page exceeds the byte budget,
the server defers the newest items of the page to a later page instead of
dropping them. The deferred items
stay in the page store, and `omitted_items` and `has_more` keep them visible.
The deferral drops no item, so it raises no `byte_budget_truncated` flag and
adds no loss warning. Every page of one chain states the same byte budget flag
as the first response.

When the response byte budget cannot hold the cursor fields of the first
response and no item remains to trim, the server drops the cursor fields and
keeps the omission counters. The response keeps its previous byte size, and the
omitted items stay visible through `omitted_items`, `truncated`, and
`delivery_complete`.

A response without omitted items has no `has_more` field and no `next_cursor`.
Its byte size is identical to the previous version.

## Runtime metrics

`evidence_capabilities` reports a `runtime_metrics` object with process-local
counters. The counters use logical source names only. They never contain a
destination, a credential, a raw query, or an evidence payload. Nothing leaves
the process: there is no telemetry and no external metrics destination.

| Field | Meaning |
| --- | --- |
| `upstream_requests` | Completed source reads |
| `upstream_latency_ms_total` | Sum of source read durations in milliseconds |
| `queue_waits` | Waits for a collection slot |
| `queue_wait_ms_total` | Sum of collection slot wait durations |
| `retries` | Repeated upstream attempts under a retry policy |
| `timeouts` | Source reads that reached their deadline |
| `budget_rejections` | Refused requests: tool or source budget |
| `decoded_bytes` | Response body bytes after decompression |
| `truncated_items` | Evidence items removed by a response limit |
| `redaction_ops` | Values masked by the redaction engine |
| `compaction_ops` | Compactions of an incident response |
| `sources` | Per-source rows keyed by logical source name, sorted by name |
| `source_overflow` | Events above the bounded per-source cardinality |
| `heap` | Go heap statistics at the snapshot time |
| `gc` | Go garbage collector statistics at the snapshot time |

The `sources` field is absent when it is empty, and `source_overflow` is absent
when it is zero. A scope read records the sum of its wait for a per-source
request slot and its wait for a collection slot. A wait that the ended call
context cut short records nothing. The counters are unsigned 64-bit values and
wrap at the maximum value.

The counter set is fixed and the per-source map holds at most 256 distinct
names, so the cardinality is bounded. The lifetime is the process. Cache hits
and coalesced waits stay in the `source_cache` field, which already reports
them.

## Windows and limits

A window uses `duration`, such as `1h`, or RFC3339 `start` and `end` values.
Do not set `start` and `duration` together. A window that starts in the future
is invalid. Negative limits and offsets are invalid. Server limits bound
windows, evidence counts, body sizes, and concurrency. Invalid arguments and
exhausted budgets produce tool errors with stable reason codes.

## Errors

An error result keeps `isError: true`, a readable `error` message, and no
successful `structuredContent`. Its `reason` comes from this closed set:

- `invalid_arguments`: a parameter is missing or malformed. Fix the arguments.
- `unknown_service`: no configured service has that id. Call `list_services`.
- `unknown_host`: no configured host has that id. Call `list_services`.
- `unknown_group`: no configured dependency group has that id. Call
  `list_services`.
- `binding_missing`: the service lacks the source that the tool needs. Use
  another tool or correct the configuration.
- `evidence_not_found`: the evidence id expired or was evicted. Collect the
  evidence again.
- `invalid_cursor`: the cursor is malformed, forged, or bound to another tool,
  scope, window, filter, limit, or configuration. Send the original query
  again.
- `cursor_expired`: the cursor expired, or its page store entry expired or was
  evicted from the bounded store. Send the original query again.
- `cursor_page_limit`: the cursor names a page beyond the retained items. Send
  the original query again.
- `response_budget_exceeded`: the response cannot fit the byte budget. Narrow
  the window or lower `max_items`.
- `concurrent_tool_limit`: the concurrent tool budget is full. Retry after
  another call completes.
- `tool_rate_limit`: the per-minute tool budget is exhausted. Retry after the
  minute window.
- `tool_budget_exhausted`: a tool budget refused the call for another reason.
  Treat it as a capacity error and retry later.
- `canceled`: the caller canceled the request. Send a new request.

A failed `search_logs` source reports the source coverage code from the
evidence model instead. Examples are `upstream_error`,
`authentication_failed`, `request_budget_exceeded`,
`source_concurrency_limited`, and `retry_exhausted`. When one source fails and
another answers, the result keeps the records of the other source and
`isError` stays false. The tool returns `isError: true` only when no source answers.

## Source rules

`service_status` marks Loki, ntfy, Grafana, and Gotify as `skipped`.
It collects Gatus, Docker, Healthchecks, Beszel, Prometheus, Alertmanager,
metrics endpoints, Kubernetes, Proxmox VE, Proxmox Backup Server, OPNsense,
AdGuard Home, Home Assistant, Tailscale, UniFi Network, OpenSearch, Uptime Kuma,
and Scrutiny snapshots.
Gotify gives stored notification history in `incident_context`. It reports
`retention_limited: true` and `complete: false` when the binding sets no
`retention`, or when the window starts before that retention.
Grafana gives annotation events in `incident_context`. An alert annotation is
the history of a state change, not the current alert state.
OpenSearch is a log source of `search_logs` when its binding names an index
list. The tool sends the fixed search of the binding and keeps the `log_line`
items only. It filters `text` and `regex` locally, on the redacted message and
before the line cut, so an argument cannot probe a redacted value. The filter
reads one page of the binding `size`, and `limit` counts the matching lines.
When the search has more hits than the page, or an unknown total, the source is
not `complete`. Loki filters on the server. A binding without an index list has
no search, so it is not a log source; `incident_context` still reports its
cluster health.
The AdGuard Home query log is opt-in in the binding and appears as `log_line`
items in `incident_context`. The kind is not part of `search_logs`.
Scrutiny puts the disk summary in `incident_context`, whatever the collection
date. `observed_at` stays that date. A window that ends in the past holds only
the samples inside it and reports `unsupported_history`.
`search_logs` accepts optional `text`, `regex`, and `limit` arguments.
When a service has two or more log sources, `sources` holds the outcome of
each one, and `source` repeats the first kind in rank order. A one-source
service has no `sources` field. `complete` and `source_complete` cover every
log source: one incomplete source makes them false.
An evidence result keeps `complete` equal to `source_complete`. A host or
dependency-group result is the exception: its `complete` is also false when a
response limit omits evidence.
`delivery_complete` and the omission fields describe local output loss only.
A byte-budget trim does not change source coverage.
`failed_crons` selects current `down`, `grace`, and `paused` states of
Healthchecks and the failed tasks of Proxmox Backup Server in the window.
Without `service_id`, it reads only the bindings declared in the service
registry. It does not enumerate unbound checks or datastores in a source. When a
configured source of these two kinds has no registered binding, the result reports
`outside_registry_scope` and stays incomplete.
A `check_name` that matches more than one check by name or slug fails with
`ambiguous_binding`. Use `check_unique_key` or `check_uuid` for one check, or
`check_tags` for deliberate multi-check aggregation.
`get_evidence` reports an error when its item expires or is evicted.

## Prompts

The server registers three static prompts. They are read-only, and they return
text only. A prompt reads no source and no configuration, so it uses no tool
budget and writes no audit event.

| Prompt | Arguments | Purpose |
| --- | --- | --- |
| `investigate_service` | Required `service_id` | Investigate one service |
| `triage_failed_crons` | Optional `service_id` | Triage failed checks |
| `explain_coverage_gaps` | None | Explain absent or skipped sources |

Each prompt text requires the client to inspect the source outcomes, the
warnings, the freshness (`observed_at` against `retrieved_at`), the omission
fields (`complete`, `truncated`, `delivery_complete`, `omitted_items`,
`attributes_omitted`), the pagination fields (`has_more`, `next_cursor`), and
the coverage fields (`coverage_unknown`, `coverage_reason`, `covered_start`,
`covered_end`) before it draws a conclusion. Each text requires the client to
read the `reason` of each source. A source with `complete: true` and
`coverage_unknown: true` proves no interval, and an `empty_result` is not
health. Each text requires partial coverage and missing data to stay visible in
the answer. No text asks for a root cause or a remediation action.

The texts are static. They contain no destination, credential, service
topology, or evidence payload. A handler never interpolates a caller argument
into the text. The text tells the client to resolve a caller-supplied
`service_id` with `list_services` and to treat that value as untrusted input.
The SDK rejects a `prompts/get` call that omits a required argument.

The prompts do not replace host-side prompt-injection defenses. A host must
keep its own defenses against hostile text in tool results.

Follow the [incident playbook](playbook.md) to choose tools and interpret
partial results.
