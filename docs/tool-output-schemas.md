# Tool output schemas

Every MCP tool publishes an `outputSchema`. A successful `tools/call` returns
`structuredContent` that validates against that schema. A text content block
carries the same facts in pretty-printed JSON.

## Schema rules

- Collections are arrays. `items`, `sources`, `services`, `adapters_active`,
  and similar lists are `[]` when empty, never `null`.
- `observed_at` and window fields are RFC3339 timestamps with timezone.
- `observed_at_quality` is `exact`, `low_confidence`, `collection_derived`, or
  `missing`. `observed_at_future`, `clock_skew_seconds`, and
  `time_uncertainty_seconds` are optional. See
  [timestamp quality](evidence-model.md#timestamp-quality).
- `order_confidence` is `exact` or `approximate` on `incident_context` and
  `service_status`. `approximate_order_pairs` is optional. `uncertain_order_refs`
  is optional. Its entries hold `earlier` and `later` positions in `items`, in
  the deterministic sort order. `uncertain_order_refs_truncated` is optional. See
  [order across sources](evidence-model.md#order-across-sources).
- A source outcome reports optional `timestamp_quality`, the counters
  `exact_timestamps`, `low_confidence_timestamps`,
  `collection_derived_timestamps`, and `missing_timestamps`, plus
  `clock_offset_seconds` and `clock_offset_resolution_seconds`.
- A source outcome reports optional `covered_start`, `covered_end`,
  `coverage_unknown`, and `coverage_reason`. They state the proven coverage
  interval of the source. `coverage_reason` is `source_failed`,
  `unsupported_history`, `retention_limited`, `unknown_history_coverage`,
  `truncated`, `missing_timestamps`, `empty_result`, `source_partial`, or
  `distinct_instants`. See
  [coverage intervals](evidence-model.md#coverage-intervals).
- `severity` is `info`, `warning`, `error`, `critical`, or `unknown`.
- `freshness` is `live`, `recent`, `stale`, `unknown`, `cached`, or `missing`.
- `source` and source outcome `kind` are `gatus`, `docker`, `loki`,
  `healthchecks`, `beszel`, `ntfy`, `prometheus`, `alertmanager`, `metrics`,
  `kubernetes`, `proxmox`, `proxmox_backup`, `opnsense`, `adguard_home`,
  `home_assistant`, `tailscale`, `unifi`, `opensearch`, `uptime_kuma`,
  `scrutiny`, `grafana`, or `gotify`.
- Evidence `kind` is `endpoint_check`, `container_state`, `log_line`,
  `cron_check`, `metric_sample`, `notification`, `alert_state`, `event`, or
  `resource_state`.
- `attributes` holds only the keys that the attribute schema of the source
  kind and evidence kind declares. `attributes_omitted` counts the omitted
  keys and is absent when the count is zero. See
  [attribute schemas](attribute-schemas.md).
- Source `status` is `ok`, `error`, `skipped`, `timeout`, `absent`, or
  `canceled`.
- Source `reason` is a coverage code. See the
  [evidence model](evidence-model.md#outcome-and-coverage).
- `complete` is required on every evidence result. It keeps the same value as
  `source_complete`. A host or dependency-group result is the exception: there,
  `complete` is also false after a local loss. `delivery_complete` reports local
  output loss instead. `truncated` combines `upstream_truncated` and
  `local_truncated`.
- `byte_size` and `byte_budget` are required on every result that has a
  response budget. `byte_size` measures the final text and structured payloads,
  so it includes the digits of `byte_size` itself, plus a documented 512-byte
  MCP envelope allowance. A result does not exceed its budget.
- `has_more` and `next_cursor` are optional on `service_status`,
  `incident_context`, `search_logs`, and `failed_crons`. They are present when
  item selection or the byte budget omitted retained items. `has_more` is a
  boolean and `next_cursor` is a signed base64 string that the client must not
  parse or change. Every cursor page states `has_more`, including the last page
  with false. A response without omitted items omits both fields. See
  [cursor pagination](tools.md#cursor-pagination).
- `journal` is optional on `service_status`. The snapshot call carries it when
  `limits.journal_max_entries` enables the transition journal and the section
  holds an entry or an eviction count of the service. A response omits an
  empty section. A cursor page omits it. It states `started_at`, the coverage
  start of the entries, and the `note` that states the interpretation rules.
  The retained `entries` of the service, `omitted_entries` for the entries
  that the response byte budget trimmed, and `evicted_entries` for the
  entries that the journal bounds evicted since `started_at` are optional:
  the section omits each one while it is empty or zero. When the byte budget
  trims every entry and the section floor still exceeds the budget, the
  response drops the whole section. A dropped section reports no
  `omitted_entries` and no `evicted_entries` count. An entry reports its
  redaction count in `redactions_applied` and its summary truncation in
  `truncated`, like an evidence item. The `source_id` of an entry is the
  display identity of the observation that opened it. See
  [transition journal](evidence-model.md#transition-journal).
- `service_id` is optional and identifies a per-binding source outcome.
- `item_count` of a source outcome counts the items that the source collected
  on `service_status`, `failed_crons`, and `incident_context`, and the items of
  the source in the response on `search_logs`. A cursor page of the first three
  tools keeps the count of the original call. A cursor page of `search_logs`
  states the count of the items of the page, and its timestamp counters keep
  the counts of the original call.
- `discarded` counts unusable source records. `cache_state` is `hit`, `miss`,
  `mixed`, `coalesced`, or `disabled`; `cache_age_seconds` is optional.
- Compact `incident_context` adds `compact`, `byte_budget`, `byte_size`,
  `selection_truncated`, `byte_budget_truncated`, `omitted_items`, and
  `omitted_sources`. See [compact incident context](incident-context.md).
- Fields without `omitempty` are required. Optional fields can be absent.
- `evidence_capabilities` reports `source_cache.bytes` as the aggregate cached
  source response body bytes and `source_cache.max_bytes` as the effective
  shared cap. `limits.source_cache_max_bytes` repeats that cap.
- A host or dependency-group `incident_context` call adds `scope`. The block
  states `configured_members`, `member_limit`, `omitted_members`, one row for
  each member, and the configured `dependency` of a group. The membership and
  the dependency are configuration, not observations. See
  [scopes](incident-context.md#scopes).
- `list_services` adds `hosts` and `dependency_groups` when the configuration
  declares a scope. `evidence_capabilities` adds their identifiers and
  `scope_limits.max_scope_members`. The schemas declare these fields and `scope`
  only for such a configuration.
- Scope member `outcome` is `ok`, `no_evidence`, `partial`, `failed`,
  `no_bound_sources`, `unresolved`, or `omitted`. A scope result adds the reasons
  `empty_scope`, `member_limit`, and `unresolved_member`.

`attributes` stays an open object. Each adapter documents its allowlisted keys.
Numeric fields keep their JSON number type. Text fields are size-limited and
redacted before emission.

## Error results

A failed tool call sets `isError: true` and returns a text error envelope. It
does not return `structuredContent`, so a client cannot treat an error as a
successful typed result. The envelope keeps a readable `error` message and a
stable `reason` from this closed set:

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
  scope, window, filter, limit, or configuration. A server restart also reports
  this reason, because the signing key is process-local. Send the original
  query again.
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
[evidence model](evidence-model.md#outcome-and-coverage) instead.

A multi-source collection failure is different: the call succeeds and the
result has `complete: false` with per-source `status` and `reason`. A mixed
failure keeps the evidence from successful sources. An all-source failure has
no `ok` source. `search_logs` follows the same rule: one failed log source
keeps the records of the other, with its status and reason in `sources`, and
only a call where no log source answers uses `isError: true`. A one-source
service has no `sources` field and keeps its present output.

## Empty results

An empty list is a valid successful result when the source response is valid.
It is different from an unmatched binding, unsupported history, timeout, or
source error. Later source outcomes carry those reasons. Do not infer health
from an empty list.

## Compatibility policy

- Additive fields are backward compatible within a minor release.
- Removing or renaming a field, changing a field type, or removing an enum value
  is a breaking change and needs a major release.
- Adding an enum value is a minor release change. Clients must tolerate unknown
  values unless they opt into a fixed vocabulary.
- The public schema contract has its own version, independent of the server
  version. `evidence_capabilities` reports it as `schema_version`. The
  versioned bundle at `schemas/v2/` publishes every tool input and output
  schema and the configuration schema. The attribute schemas keep their own
  version. See [attribute schemas](attribute-schemas.md) and
  [API compatibility](api-compatibility.md#schema-bundle).
- A deprecated field names its schema file, its removal version, and a
  migration note in the bundle manifest and on
  [API compatibility](api-compatibility.md#deprecation-policy).
- Text and structured content stay equivalent. A client can use either.

## Migration note

Before this contract, an empty `items` list could appear as `null` after a
failed or empty source response. Current responses always use `[]`. Clients that
tested `items == null` must test `items.length == 0` instead.

## Coverage

The stdio regression reads `tools/list`, resolves every advertised schema, calls
all seven tools, and validates the observed wire result. It also checks that the
text and structured payloads match. Two further stdio tests validate wire
results against the published files of the schema bundle and check that the
advertised schemas are the published files. One test runs a configuration
without scopes and reads `tools/base`. The other runs a configuration with a
host. It reads `tools/scoped` and falls back to `tools/base` for each tool
that holds no scoped file.
