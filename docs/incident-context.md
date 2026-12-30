# Compact incident context

`incident_context` reads one service per call. A configuration with hosts or
dependency groups adds two more [scopes](#scopes). The default selection keeps
the newest items. `compact: true` reserves representation for each contributing
source. Both modes enforce a response byte budget.

## Compatibility

- The default is `compact: false`. Existing clients see the same global
  newest-item selection and `max_items` limit.
- `max_incident_response_bytes` is the response byte budget for compact and
  default incident mode. Both trim evidence items to the budget and report
  `byte_size`, `byte_budget`, `byte_budget_truncated`, and `omitted_items`.
  The other evidence tools use the same budget.
- A compact client must read the new omission fields before it claims complete
  coverage.
- When item selection or the byte budget omits retained items, a `service_id`
  response states `has_more: true` and carries a `next_cursor`. Pass the cursor
  as the `cursor` argument to read the next page without an upstream request.
  Send the same `service_id` with the cursor, or omit it: the cursor names the
  scope of the original call. See
  [cursor pagination](tools.md#cursor-pagination).
- A `host_id` or `group_id` call does not paginate. It refuses a `cursor`
  argument with `invalid_arguments` before any upstream request. Its omitted
  items stay visible through `omitted_items` and the member rows.

## Scopes

A configuration with a host or a dependency group lets `incident_context` accept
exactly one scope per call:

- `service_id` reads one service. This scope keeps its previous behavior.
- `host_id` reads every configured member service of a host.
- `group_id` reads every configured member service of a dependency group.

A call with no scope, or with more than one scope, returns
`invalid_arguments`. An unknown host or group returns `unknown_host` or
`unknown_group`.

A configuration without hosts and groups does not have these arguments. Its tool
list, input schemas, output schemas, and results have no scope field.

## Configuration

`hosts` and `dependency_groups` are optional top-level records:

- Each record has an `id`, an optional `display_name`, and a fixed `members`
  list.
- Each member must name a configured service. Each member must appear once. A
  repeated member is a validation error, because a silent removal would hide an
  operator mistake.
- An `id` is unique across services, hosts, and groups.
- A dependency group also has a `dependency`. The value is a configured service
  id or a plain label. The server reports the shared dependency as
  configuration. It never states that the dependency caused a failure. It does
  not read the dependency, unless the dependency is also a member.

An empty member list is valid configuration. The response has the reason
`empty_scope` and states that there is nothing to read. `complete` and
`source_complete` are false. `delivery_complete` is true, because the server
omitted no retrieved item.

## Member and item limits

`limits.max_scope_members` bounds one call. The default is 16 and the maximum is
64. A call above the limit reads the first members in configuration order and
reports the rest in `scope.omitted_members`. Such a response is never complete.

The server reads the members concurrently. One call runs at most
`limits.max_concurrent_sources` source reads at the same time, with the default
of 8. One call runs at most `max_concurrent_requests` reads of one source. The
request limits of each source also apply. `total_timeout` bounds the whole call.
A read that does not finish in time reports `timeout` for its member only.

One source read serves every member that shares the same binding. Each member
receives its own evidence items with its own identifiers. The outcome of the
first member keeps the cache state of the read. The other members report
`cache_state: coalesced`.

The item and byte budgets apply to the whole call:

1. The server takes one item of each member in turn, newest first. A member gets
   the share that the other members do not use. Compact mode first takes the
   newest item of each source of a member.
2. While the result exceeds the byte budget, the server drops an item of the
   member with the most items. It keeps the last item of a source while the
   member has another choice.
3. If no item is left, the server drops full source outcomes from `sources`.
   Complete outcomes go first, and failures go last. The member rows keep a
   reference to each outcome. `scope.omitted_source_outcomes` gives the count.
4. If the member rows alone cannot fit, the call returns
   `response_budget_exceeded`.

`omitted_items` of a member row counts its loss. A warning names each member that
lost all its items.

## Scope block

A host or group call carries a `scope` block:

- `kind`: `host` or `dependency_group`.
- `id`, `display_name`: the configured identity.
- `configured_members`: every configured member id.
- `member_limit`: the limit that applied.
- `omitted_members`: the members that the limit left unread.
- `members`: one row for each configured member, in configuration order.
- `omitted_source_outcomes`: the full outcomes that the byte budget omitted. It
  is absent when the server omitted none.
- `dependency`: the configured dependency of a group. It is absent for a host.
- `note`: a statement that the membership is configuration.

A member row holds these fields:

- `service_id`, `display_name`: the configured identity.
- `outcome`, `reason`: the result of the read.
- `item_count`: the returned items.
- `omitted_items`: the retrieved items that a response limit omitted.
- `complete`: true when every bound source reported complete coverage and the
  response holds every retrieved item of the member.
- `sources`: a compact reference to each source outcome, with `kind`, `status`,
  `reason`, and the retrieved `item_count`. The top-level `sources` list holds
  the full outcome with the same `service_id` and `kind`. The full outcome also
  carries the coverage fields. See
  [coverage intervals](evidence-model.md#coverage-intervals).
- `absent_sources`: the source kinds without a binding. The top-level `sources`
  list does not repeat them.

The member `outcome` describes the read. It does not describe the health of the
service:

- `ok`: every bound source reported complete coverage, and the response holds
  the evidence of the member.
- `no_evidence`: every bound source reported complete coverage, and no source
  gave an item. This does not prove that no event occurred.
- `partial`: a source reported incomplete coverage, or a response limit omitted
  an item.
- `failed`: every bound source failed.
- `no_bound_sources`: the service has no binding.
- `unresolved`: the registry has no service with the id. The reason is
  `unresolved_member`.
- `omitted`: the member limit left the member unread. The reason is
  `member_limit`.

For a scope, `source_complete` states that every member was read with complete
coverage. `complete` also requires that no response limit omitted evidence. The
top-level `reason` is `empty_scope`, `unresolved_member`, `member_limit`, or
`no_bound_sources` when one of them applies to the call.

`list_services` lists every configured host and dependency group with its
members. `evidence_capabilities` lists their identifiers and the member limit.

## Selection

Compact mode uses these steps:

1. Keep one newest item from every source that contributed evidence.
2. Fill the remaining `max_items` slots with the newest evidence across sources.
3. If `max_items` is smaller than the number of contributing sources, keep the
   newest per-source items and report the rest.
4. While the serialized result exceeds the byte budget, drop the oldest item
   from a source that still has another selected item. Keep the last selected
   item of each source until no other choice remains.

These steps select the first response of a call. A cursor page is not a new
selection: it delivers the next prefix of the omitted items in the deterministic
evidence order. See [cursor pagination](tools.md#cursor-pagination).

The selection is deterministic. Equal timestamps use the documented
[timeline order](evidence-model.md#timeline-order).

The server does not group repeated evidence. Grouping can hide a difference
between observations. Repeated records stay separate until the item or byte
budget omits them. `omitted_items` and `omitted_sources` report the loss.

## Byte accounting

`byte_size` counts both representations that the MCP result carries:

- The pretty-printed JSON text block.
- The compact structured content.
- A fixed envelope allowance for MCP metadata.

The documented allowance is 512 bytes. `byte_size` describes the final payloads,
so it includes the decimal digits of `byte_size` itself. The server computes a
fixed point: the emitted value equals the measured size of the emitted payloads
plus the allowance. A budget decision uses that same final value, so a digit
growth cannot hide bytes.

Each drop pass frees about half of the excess bytes. The number of
serialization passes grows with the logarithm of the excess, not with the item
count. Each pass also serializes every dropped item to measure the freed
bytes. The total serialization work therefore grows with the number of omitted
items. The server measures the whole payload again after each pass, because
the summary and the warnings change with every omission.

The same rule applies to `service_status`, `search_logs`, `failed_crons`, and
`get_evidence`. A tool reports an explicit error when the source metadata alone
cannot fit the budget.

This is a serialized payload budget, not exact process memory. The minimum
accepted value is 8192 bytes. The default is 262144 bytes. The maximum is
4194304 bytes. A smaller value is rejected at configuration load because it
cannot hold the envelope for the source outcomes. Each configured source kind
adds one outcome, so a configuration with many kinds can need more than the
minimum.

## Fields

- `compact`: the selection mode used.
- `byte_budget`: the configured limit.
- `byte_size`: the accounted result size.
- `selection_truncated`: `max_items` or the per-source reservation omitted items.
  A cursor page keeps the value of the original call.
- `byte_budget_truncated`: the byte budget omitted items. A cursor page keeps
  the value of the original call. A page trim defers items to a later page, so
  it raises no flag and adds no loss warning.
- `omitted_items`: total selected losses. A cursor page states the items that
  remain omitted after that page.
- `omitted_sources`: contributing source kinds with no selected item. A cursor
  page keeps the value of the original call.
- `truncated`: source or timeline truncation, including selection and byte loss.

`warnings` and source outcomes still describe source limits, discarded records,
incomplete coverage, and the coverage state of each source. A cursor page keeps
the loss warnings of the original call and rebuilds the stale evidence warnings
from its own items.

## References

Selected items are stored in the process-local evidence cache and can be read
with `get_evidence`. The cache has a TTL and entry and byte limits. An expired
or evicted reference returns an explicit `not found or expired` error. Increase
`limits.evidence_cache_ttl`, `limits.evidence_cache_max`, or
`limits.evidence_cache_max_bytes` when a workflow reads many references after a
large compact response.
