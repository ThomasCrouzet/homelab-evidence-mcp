# Evidence model

A timeline uses observation order and keeps contradictory evidence. A source
failure does not hide the results of other sources. An empty result does not
prove health.

![Eight source categories feed a service registry and one redacted evidence timeline.](diagrams/evidence-flow.svg)

## Item fields

Each evidence item has these fields:

- `id` is an opaque, process-local identifier.
- `service_id` is the canonical service identifier.
- `source` is `gatus`, `docker`, `loki`, `healthchecks`, `beszel`, `ntfy`,
  `prometheus`, `alertmanager`, `metrics`, `kubernetes`, `proxmox`,
  `proxmox_backup`, `opnsense`, `adguard_home`, `home_assistant`, `tailscale`,
  `unifi`, `opensearch`, `uptime_kuma`, `scrutiny`, `grafana`, or `gotify`.
- `source_id` is the source-specific identity.
- `kind` is `endpoint_check`, `container_state`, `log_line`, `cron_check`,
  `metric_sample`, `notification`, `alert_state`, `event`, or `resource_state`.
- `observed_at` is the observation time at the source.
- `retrieved_at` is the time when the server made the response.
- `window_start` and `window_end` give the requested window when applicable.
- `summary` is a short readable fact.
- `severity` is `info`, `warning`, `error`, `critical`, or `unknown`.
- `attributes` contains permitted fields with a defined structure. Each source
  kind declares its permitted keys, value shapes, and provenance in a
  versioned attribute schema. The server enforces the schema at collection,
  before the cache. See [attribute schemas](attribute-schemas.md).
- `truncated` shows that the server truncated the item.
- `redactions_applied` gives the number of redacted text regions.
  Overlapping or adjacent rule matches form one region.
- `attributes_omitted` counts the attribute keys that the structured
  allowlist omitted. It is absent when the count is zero. The count never
  names an omitted key or value.
- `untrusted` is `true` for evidence whose text and attributes come from an
  upstream source. The marker is structural; it does not depend on keyword
  detection. It does not guarantee that every MCP host ignores hostile text.
- `freshness` is `live`, `recent`, `stale`, `cached`, `missing`, or `unknown`.
  For a `get_evidence` result, `freshness` is `cached` and `source_freshness`
  keeps the original source value.
- `source_freshness` is the source-derived freshness at collection. It does
  not change when the evidence cache serves the item.
- `cache_read_at` is the time of a `get_evidence` cache read. It does not
  replace the source collection time in `retrieved_at`.
- `observed_at_quality` is `exact`, `low_confidence`, `collection_derived`, or
  `missing`. It states how the item obtained `observed_at`.
- `observed_at_future` marks a source time ahead of the server clock.
  `clock_skew_seconds` gives that lead in whole seconds, rounded down.
- `time_uncertainty_seconds` bounds `observed_at` in whole seconds. It stays
  absent for an `exact` time and for a time without a bound.

## Freshness profiles

The `live`, `recent`, and `stale` categories use age thresholds. The
configuration selects a named profile globally with `limits.freshness_profile`
and per source with `freshness_profile`. The accepted profiles are:

| Profile | Live up to | Recent up to | Use for |
| --- | --- | --- | --- |
| `fast` | 30s | 2m | A log stream or a live endpoint check |
| `normal` | 2m | 15m | The default. Keeps the original thresholds |
| `slow` | 15m | 1h | A firmware state or a daily backup report |

The `normal` profile keeps the thresholds of the first release. An existing
configuration without a `freshness_profile` key keeps its current effective
values.

Each profile also sets a future tolerance for the freshness category: `fast`
uses 30s, `normal` uses 2m, and `slow` uses 5m. This tolerance is separate
from the fixed 5-second `FutureTolerance` that sets `observed_at_future` and
`clock_skew_seconds`. Under the `slow` profile, an item 3 minutes ahead of
the read clock reports `freshness: live` with `observed_at_future: true`.

A snapshot source and a historical source can set different profiles side by
side:

```yaml
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    freshness_profile: fast
    cache_ttl: 30s
  loki:
    kind: loki
    base_url: https://loki.example.internal
    freshness_profile: slow
    cache_ttl: 5m
```

The server applies the effective thresholds of each source after collection.
The adapters compute freshness with the `normal` profile. The server
recomputes the time-based categories with the effective thresholds of the
source. An adapter that cannot date an event sets `unknown` or `missing`
directly. The server keeps these categories, because they state that the
source time cannot date the event. The one exception is the future tolerance
check. The server recomputes an `unknown` category only when the `normal`
profile also gives `unknown` for the item. That case comes from the future
tolerance check, so a wider profile tolerance can reclassify the item. An
`unknown` category that the `normal` profile would call `live`, `recent`, or
`stale` is deliberate, and it stays `unknown` under every profile.

A source cache hit keeps the initial `observed_at`. The server recomputes the
time-based categories against `retrieved_at`, so a cache hit never marks an old
observation as `live`. Only `get_evidence` sets `freshness` to `cached`.
`source_freshness` keeps the source-derived category.

`evidence_capabilities` reports the effective global thresholds in `limits` as
`freshness_profile`, `freshness_live_max_age`, `freshness_recent_max_age`, and
`freshness_future_tolerance`. Each entry of `adapters_active` reports the
effective `freshness_profile`, `freshness_live_max_age`,
`freshness_recent_max_age`, `freshness_future_tolerance`, and `cache_ttl` of
the source. Each duration renders as a Go duration string, so a 2-minute
bound reads `2m0s`.

## Timeline order

Items sort by `observed_at`, then source family, then service identity, then a
stable source position, then source identity. The random opaque `id` decides only
when all these values are equal. When a limit keeps the newest items, the same rules
decide the boundary. ntfy same-second messages keep the source receipt order.

`service_status` and `failed_crons` report states. When the item limit or the
byte budget cuts their items, the server keeps the worst severity first
(`critical`, `error`, `warning`, `unknown`, then `info`), and the newest item
within one severity. `incident_context` is a timeline and keeps the newest items.

Snapshot sources have no event time, and the server reads them at the same
time. Adjacent `collection_derived` items less than one second apart sort by
source family and service, not by `observed_at`. Thus, two runs give the same
order. This order is not evidence that one state came first.

Before emission, the server cleans and redacts source identifiers, summaries,
and text attributes. It uses size limits for these values. Before the cache,
the server also applies the attribute schema of each source kind and evidence
kind. Unknown keys and wrong shapes are omitted and counted in
`attributes_omitted`. See [attribute schemas](attribute-schemas.md).
Numeric fields and closed vocabularies keep their structure. The server
derives the Loki `source_id` from a bounded process-local HMAC of the
complete stream label map.
Allowlisted labels stay in readable attributes. ntfy keeps the message body
with a size limit in
`attributes.message`.

## Meaning of `observed_at`

The sources set `observed_at` as follows:

- **Gatus**: `observed_at` contains the result timestamp. If no result has a
  valid timestamp, `observed_at` contains the snapshot collection time,
  `attributes.source_time_known` is `false`,
  `attributes.collection_time_derived` is `true`, and `freshness` is `unknown`.
  A collection time does not prove that an undated event is recent. Historical
  windows do not include undated results.
  A result without a usable timestamp or a `success` field counts in
  `discarded`, and the snapshot reports `partial_invalid_records` with
  `complete: false`; the latest valid result stays in the response. See
  [Gatus snapshot coverage](gatus-snapshot-coverage.md).
- **Loki**: `observed_at` contains the nanosecond line timestamp. The read
  reports `unknown_history_coverage` and `complete: false` when the binding
  sets no `retention`, because Loki does not document its retention. With a
  `retention`, a window that starts before `now - retention` reports
  `retention_limited: true` and `complete: false`. A window inside the
  stated retention can report `complete: true`.
- **Healthchecks**: `observed_at` contains the current-state collection time in
  snapshot mode. In transition mode it contains the source transition time.
  The `last_ping` value stays in an attribute.
- **Docker**: `observed_at` contains the collection time. The Docker list API
  does not give the last state change.
- **Beszel**: `observed_at` contains the snapshot collection time.
- **ntfy**: `observed_at` contains the message `time`. A message without a
  usable source time is not evidence: the adapter counts it in
  `unknown_time_records` and does not put it in a timeline. Collection time is
  never a substitute source time.
  The ntfy replay endpoint is a short-lived cache. Every evidence read reports
  `retention_limited: true` and `complete: false`. The doctor clears the flag
  for a healthy binding.
- **Prometheus**: `observed_at` contains the evaluation time of a query result,
  or the alert active time. The scraped sample can be older than the evaluation
  time, so its freshness is `unknown`. The server keeps this `unknown` when the
  evaluation time leads the read time, because the lead does not date the
  scraped sample. A rule has no source time, so `observed_at` contains the
  collection time and the freshness is `unknown`.
- **Kubernetes**: `observed_at` contains the collection time of a pod and the last
  observation of an event.
- **Proxmox VE**: `observed_at` contains the collection time of a node, a guest,
  or a storage, and the start time of a task.
- **Proxmox Backup Server**: `observed_at` contains the collection time of a
  datastore and the start time of a task.
- **OPNsense**: `observed_at` contains the collection time of each state. The
  firmware state can be older, because it comes from the last stored check.
- **AdGuard Home**: `observed_at` contains the collection time of the DNS state,
  and the request time of a query-log record. Every query-log read reports
  `retention_limited: true` and `complete: false`.
- **Home Assistant**: `observed_at` contains the collection time of an entity
  state, the time of a state change, or the time of a logbook entry.
- **Tailscale**: `observed_at` contains the collection time of the device list.
  `attributes.last_seen` contains the time that the control API reports.
- **UniFi Network**: `observed_at` contains the collection time of the device
  list, because the device state is current. `attributes.last_heartbeat` contains
  the last heartbeat time when `statistics/latest` gives it. A missing device or
  site item uses the read time. The connected client count uses the collection
  time.
- **OpenSearch**: `observed_at` contains the collection time of the cluster
  health, and the value of the configured time field of a search record. A record
  without a valid time is not evidence.
- **Uptime Kuma**: `observed_at` contains the naive UTC heartbeat time from the
  public route, with `source_time_known: true` and `source_zone_known: true`.
  A monitor with no usable heartbeat uses the collection time and
  `source_time_known: false`; it stays `unknown` and never reports `down`.
  The `msg` field is empty on the public route and never enters an item. A
  window reports only heartbeats inside the window and sets `attributes.change`
  on a state change. When the oldest returned heartbeat is later than the
  window start, the read reports `retention_limited` and `complete: false`.
- **Scrutiny**: `observed_at` contains the collector date of the sample when
  the summary holds one. An item without a valid collector date contains the
  collection time and reports `source_time_known: false`.
- **Grafana**: `observed_at` contains the start time of the annotation, and
  `attributes.time_end` its end time. An alert annotation is the history of a
  state change. It does not give the current alert state.
- **Gotify**: `observed_at` contains the message `date` that the server stored.
  A message with an invalid date is not evidence: the adapter counts it in
  `unknown_time_records` and does not put it in a timeline. Collection time is
  never a substitute source time. The read reports `retention_limited: true` and
  `complete: false` when the binding sets no `retention`, or when the window
  starts before that retention. A more specific loss replaces the reason.

When the source response cache supplies a current snapshot, `observed_at`
keeps its initial time, and `retrieved_at` contains the time of the current
read. `retrieved_at` is the time when the server got and decoded the source
response, not the time the request started. Thus, a slow
response cannot report `retrieved_at` before `observed_at`. A later
`get_evidence` call keeps the original `retrieved_at`, sets `freshness` to
`cached`, and records the current read in `cache_read_at`. The original source
age stays in `source_freshness`.
The server assigns one collection time after it reads a successful response
body. The direct response and every cache hit use that same time. A refresh
after the TTL assigns a new collection time.

`incident_context` includes a current snapshot only when its collection time is
in the requested window. This rule applies to the current state from Docker,
Healthchecks, Beszel, metrics endpoints, OPNsense, AdGuard Home, Home Assistant,
Tailscale, UniFi Network, and OpenSearch cluster health. The check accepts a
collection time up to 30 seconds after the window end, because a request takes
time. Therefore, a historical window does not present the current state as
historical data.
The same rule applies when Gatus reports a missing endpoint. A missing Gatus
endpoint reports `unmatched_binding` in every window. It never reports a
matched empty history.

Gatus keeps a bounded result count for each endpoint. A windowed Gatus source
reports `retention_limited: true` and `complete: false`, because the adapter
cannot prove that the source retained the complete window. The API also cannot
prove a restart gap in the default memory storage.

## Timestamp quality

Each item states how it obtained `observed_at`. The field is
`observed_at_quality`:

- `exact` means the source supplied the event time. Loki gives the line time.
  Gatus gives the result time. ntfy gives the message time. Healthchecks gives
  the transition time in transition mode. The value describes the origin of the
  time. It does not prove that the source clock is correct.
- `low_confidence` means the source supplied a time that bounds the event only
  loosely. A Gatus result time without a zone has this quality. The server reads
  it as UTC, sets `attributes.source_zone_known` to `false`, and reports a
  `time_uncertainty_seconds` of 14 hours.
- `collection_derived` means `observed_at` is the server read time. Docker,
  Beszel, and a Healthchecks snapshot use it. A Gatus item also uses it when the
  endpoint is absent, has no results, or has no usable result time. A
  Healthchecks `last_ping` does not bound the state change, because a check can
  keep one state through many pings.
- `missing` means the item has no usable time. The server does not put such an
  item in a timeline. A ntfy message without a usable time counts in
  `unknown_time_records` and stays out of the timeline.

The server never replaces a missing source time with the collection time
without `observed_at_quality: collection_derived`. Collection time stays in
`retrieved_at` as well.

A source clock can run ahead of the server clock. Two fields report it:

- `observed_at_future` is true when `observed_at` is more than 5 seconds after
  `retrieved_at`. Five seconds is `FutureTolerance`.
- `clock_skew_seconds` gives that lead in whole seconds, rounded down. It stays
  absent when the time has no zone, because the zone can cause the lead.

This fixed 5-second tolerance is separate from the profile future tolerance
that bounds the freshness category. See
[Freshness profiles](evidence-model.md#freshness-profiles).

The server keeps the reported time as it is. It does not correct a future time
and it does not move the record to the server clock.

## Clock offset

An item time can only show a clock that runs ahead. Each source outcome adds a
measured lower bound:

- `clock_offset_seconds` is the largest lead of an `exact` item time over the
  read time. It stays absent when no such item is future-dated.
- `clock_offset_resolution_seconds` is 1. The server rounds the lead down to
  whole seconds, so the value does not exceed the measured lead.

The indicator uses only data that the server already receives. It needs no
extra request. Limits:

- The indicator is a lower bound only when the clock of the source wrote the
  time. A Loki client supplies the line time, so a Loki lead can belong to that
  client.
- The indicator cannot see a source clock that runs behind the server clock. A
  behind clock produces an older event time, which looks like age.
- A slow response lowers the measured lead, because `retrieved_at` follows the
  response.
- A source cache hit also lowers it. The body keeps its item times, but
  `retrieved_at` is the later cache read. The lead decreases by the cache age,
  and the mark disappears at 5 seconds or less.
- A windowed tool drops a dated record after the end of the window. The default
  end is the request time. Thus, `incident_context`, `search_logs`, and
  `failed_crons` can omit the records that show the lead. An absent
  `clock_offset_seconds` does not prove that the clocks agree.
- A source without an `exact` item reports no offset. Docker and Beszel report
  no offset for this reason.

## Order across sources

A multi-source timeline adds four fields:

- `order_confidence` is `exact` or `approximate` for the cross-source order.
- `approximate_order_pairs` counts the returned items whose order relative to an
  earlier item of another source is uncertain. Each item counts once, although
  it can be uncertain relative to several earlier items.
- `uncertain_order_refs` lists bounded references to the comparisons that remain
  uncertain. Each entry has `earlier` and `later` fields. They are positions in
  the `items` array of the same response, not random opaque identifiers. The
  entry states that the order of the item at `later` relative to the item at
  `earlier` is uncertain. The list names every uncertain comparison, ordered by
  the later position and then the earlier position. One item can take part in
  several comparisons, so the list can hold more entries than
  `approximate_order_pairs`. The list holds at most 32 entries.
- `uncertain_order_refs_truncated` is true when more comparisons remain
  uncertain than the list holds. The list then names the first 32 comparisons
  in timeline order.

The order of two items from different sources is uncertain in these cases:

1. One item has a collection-derived, missing, or future-dated time.
2. The time gap is less than the sum of both time uncertainties plus 5 seconds.
   Five seconds is `FutureTolerance`. Two `exact` times less than 5 seconds apart
   are in this case, because the server does not mark a lead up to that value.

All four fields describe the returned items. The server computes them again
after a selection limit or the byte budget omits items, so they do not describe
the order of an omitted item. The source outcome counters keep the omitted items.

A host or dependency-group timeline can hold several reads of one source kind.
The server then compares the items of different reads. Two `exact` times from
one Gatus, Healthchecks, or ntfy instance have a certain order, because one clock
dated them. Two Loki reads can have different clocks, because a client dates its
lines.

The marker changes no item order. The deterministic tie break stays: time,
source family, service identity, stable source position, source identity, then
id. Thus, an equal-time pair keeps a stable order and reports `approximate`.

Use `approximate` as a warning. A reader must not present the order as a causal
sequence. A response with `order_confidence: exact` proves only that the times
are far enough apart for the reported uncertainty. It does not prove that the
device clocks agree. A clock that runs behind stays unmarked. A larger lead also
stays unmarked when the item is older than that lead. Thus, items that are 5
seconds or more apart can still have the wrong order.

The display order is not a causal order. Consider a response with three items:

```json
{
  "order_confidence": "approximate",
  "approximate_order_pairs": 2,
  "uncertain_order_refs": [
    {"earlier": 0, "later": 1},
    {"earlier": 0, "later": 2}
  ],
  "items": [
    {"source": "docker", "observed_at_quality": "collection_derived"},
    {"source": "loki", "observed_at_quality": "exact"},
    {"source": "gatus", "observed_at_quality": "exact"}
  ]
}
```

The Docker item has a collection-derived time, so its position relative to the
Loki and Gatus items is uncertain. The references identify both comparisons.
The Loki and Gatus items share no clock, but their times are far enough apart
for a certain mutual order. The display shows Docker first, then Loki, then
Gatus. This order does not state that the Docker state changed before the Loki
line or the Gatus result. It states only the order of the reported times.

## Multi-source envelope

A grouped response contains:

- The requested and effective windows
- Items sorted by date, source, stable source position, identity, and
  identifier
- `order_confidence`, `approximate_order_pairs`, `uncertain_order_refs`, and
  `uncertain_order_refs_truncated` for the cross-source order
- The state and truncation of each source: `ok`, `error`, `timeout`,
  `canceled`, `skipped`, or `absent`
- `source_complete` reports whether every queried source answered with
  complete coverage. A service with no bound source reports
  `reason: no_bound_sources` and `complete: false`; it does not claim a
  successful investigation. `complete` keeps the same value for older clients.
  Every evidence tool keeps `complete` aligned with `source_complete`,
  including `search_logs`. The exception is a host or dependency-group scope:
  its `complete` is also false when a response limit omitted evidence.
- `delivery_complete` reports whether the response includes every retrieved
  item. It is false when item selection or the response byte budget omitted a
  retrieved item. A local delivery trim does not change `source_complete`,
  because the source coverage stayed complete.
- `selection_truncated`, `byte_budget_truncated`, and `omitted_items` separate
  an item limit from the response byte limit. `truncated` is true when either
  applies, or when any source reports truncation.
- The truncation indicator and warnings. Warnings describe retained evidence
  and source coverage, not omitted item details.
- A factual summary without causal claims. Item counts describe returned
  evidence, not total upstream records.
- `byte_size` and `byte_budget` for the serialized result. Every tool with a
  byte budget reports them. `byte_size` measures the final text and structured
  payloads, so it includes its own decimal digits, plus the documented 512-byte
  MCP envelope allowance. A result does not exceed its budget. When the source
  metadata alone is too large, the tool returns an explicit error.
- `has_more` and `next_cursor` for cursor pagination. When item selection or
  the byte budget omits retained items, `has_more` is true and `next_cursor`
  continues the pagination. A response without omitted items omits both fields
  and keeps its previous byte size. Every cursor page states `has_more`,
  including the last page with false. See [cursor pagination](tools.md#cursor-pagination).

A canceled request is not a successful collection, even when a warm source
cache could answer it. The server checks the caller context before a cache read
and before it starts network work. Cancellation releases the tool and source
slots.

## Outcome and coverage

Execution status and evidence coverage are separate:

- `status` is `ok`, `error`, `timeout`, `canceled`, `skipped`, or `absent`.
- `reason` is a stable coverage code:
  `empty_result`, `no_binding`, `unmatched_binding`, `unsupported_history`,
  `partial_invalid_records`, `truncated`, `timeout`, `canceled`,
  `authentication_failed`, `upstream_error`, `not_queried_by_tool`,
  `unknown_history_coverage`, `partial_fetch`, `missing_identity`,
  `omitted_checks`, `ambiguous_binding`, `outside_registry_scope`,
  `retention_limited`, `status_filter_no_match`, `identity_unverified`,
  `request_budget_exceeded`, `source_concurrency_limited`, `retry_exhausted`,
  `no_bound_sources`, `mixed_page_age`, `pagination_overlap`,
  `pagination_unverified`, `invalid_binding`, or `invalid_window`. See
  [source limits](source-limits.md#reasons) for the
  request limit and retry codes.
- `service_id` identifies the service binding when the outcome belongs to one
  binding. A global source-only outcome omits it.
- `complete` is true only when the source answered the requested coverage.
- `truncated` combines `upstream_truncated` and `local_truncated`.
- `discarded` counts unusable source records, such as a Loki line with an
  invalid timestamp. For a Gatus status snapshot, `discarded` counts every
  result on the selected endpoint with an unusable timestamp or an absent
  `success` field. An empty selected endpoint reports `empty_result` with an
  unknown state.
- `cache_state` is `hit`, `miss`, `mixed`, `coalesced`, or `disabled`.
  `coalesced` means that the outcome shares the request of another read.
  `cache_age_seconds` gives the age of the oldest cached snapshot used. These
  fields do not change `observed_at`.
- `timestamp_quality` gives the weakest timestamp quality of the items that the
  outcome collected, before a selection limit or the byte budget omits items.
  The counters `exact_timestamps`, `low_confidence_timestamps`,
  `collection_derived_timestamps`, and `missing_timestamps` state how many items
  had each quality. A cursor page keeps these counters of the original call.
  `clock_offset_seconds` and `clock_offset_resolution_seconds` report the
  measured clock lead. See
  [Timestamp quality](evidence-model.md#timestamp-quality).
- `covered_start`, `covered_end`, `coverage_unknown`, and `coverage_reason`
  state the proven coverage interval of the source. See
  [Coverage intervals](evidence-model.md#coverage-intervals).

A multi-source result sets `complete` for the whole result. An `ok` source with
`complete: false` means the source answered only part of the request. A
snapshot-only source in a past window reports `unsupported_history`. An empty
valid response reports `empty_result`, not an error.

A mixed-source failure keeps the successful evidence and sets
`complete: false`. An all-source failure also stays a successful MCP call, with
`complete: false` and no `ok` source. `search_logs` uses MCP `isError: true`
with a text envelope that contains `reason` only when no log source answers.
One failed log source keeps the records of the other sources, with its status
and reason in `sources`. A valid empty log search stays successful.

`absent` and `skipped` sources are outside request coverage. `absent` means the
service has no binding. The first six kinds always report it. A later kind
reports it only when the configuration has a source of that kind. `skipped`
means the tool does not query that source.

## Coverage intervals

Each source outcome can state the part of the requested window that the source
proves it observed. Four optional fields carry this coverage:

- `covered_start` and `covered_end` bound the proven interval. They stay absent
  when the source cannot prove an interval.
- `coverage_unknown` is true when the source cannot prove an interval of the
  requested window.
- `coverage_reason` gives a stable code for unknown coverage:
  `source_failed`, `unsupported_history`, `retention_limited`,
  `unknown_history_coverage`, `truncated`, `missing_timestamps`,
  `empty_result`, `source_partial`, or `distinct_instants`.

The requested window stays separate from the proven coverage.
`incident_context` publishes the window as `requested_start` and
`requested_end`. `search_logs` and `failed_crons` publish it as
`effective_start` and `effective_end`. `service_status` queries no window, so
its coverage fields describe the proven instants of the current snapshot, not
a part of a requested window. One proven instant gives a covered interval of
that instant. Distinct proven instants give `coverage_unknown` with
`distinct_instants`, because no record proves the interval between them. The
factual summary of `incident_context` counts each source with unknown coverage
as incomplete. An ordinary snapshot with several items can therefore raise the
count of sources with incomplete coverage. The count states proven intervals,
not read failures. The outcome fields hold only what the source proves.

The server sets the coverage with these rules:

1. A complete windowed read that enumerates the requested window proves it
   whole, when at least one of its records carries a source date.
   `covered_start` equals the requested start. `covered_end` equals the
   requested end, clamped to the latest read time of the matched records,
   because the source cannot prove it observed time that had not elapsed at
   the read. The interval includes
   the empty parts of the proven range. A read enumerates the window when the
   source answers for that window, such as a log query with a start and an
   end. When the requested window lies entirely after the read time, no
   interval is proven.
2. A complete windowed read that serves a current snapshot proves only its
   collection-derived instants, never the whole window. Such a read does not
   enumerate the window. A source date on its records states when the source
   collected that state. It proves no part of the window. Equal
   collection-derived instants prove one interval, so `covered_start` equals
   `covered_end`. Distinct collection-derived instants prove no interval. When
   at least one record exists and no record carries a collection-derived
   time, the read reports `coverage_unknown: true` with `retention_limited`,
   because a snapshot keeps one sample per series.
3. Any other complete read proves only the instants of its records. An exact,
   a low-confidence, or a collection-derived time proves one instant. Equal
   instants prove one interval, so `covered_start` equals `covered_end`.
4. A complete read with distinct proven instants proves each instant, not the
   interval between them. It reports `coverage_unknown: true` with
   `distinct_instants`.
5. A partial read reports `coverage_unknown: true` with its cause, with or
   without proven records. It proves no interval between its records, because
   a rotation or a page cut can drop a record anywhere, including between two
   returned records. A partial read is incomplete, retention-limited, or
   truncated.
6. A read without a proven instant reports `coverage_unknown: true` with its
   cause. An empty result never proves health or coverage.
7. A failed read reports `source_failed`. A snapshot-only source in a past
   window reports `unsupported_history`. A source without a binding or a query
   reports no coverage fields, because it stays outside request coverage.

The cause codes follow the outcome state, in this order. `retention_limited`,
`unknown_history_coverage`, and `truncated` apply when the outcome states them,
by reason or by flag. The `reason` field wins over the flags. A read whose
`reason` names one of these causes reports that cause. A flag applies only
when the `reason` names no cause. `retention_limited` also applies to a
snapshot window read whose records carry no collection-derived time.
`missing_timestamps` applies when records exist, none carries a usable time,
and the read is neither partial nor a snapshot window read. `empty_result`
applies when no record exists and the reason is empty, `empty_result`, or
`status_filter_no_match`.
`source_partial` applies to any other incomplete read, and to a complete read
whose requested window lies entirely after the read time, because no part of
that window was observed. The outcome `reason` field names the specific cause
of an incomplete read, such as `request_budget_exceeded`, `partial_fetch`,
`retry_exhausted`, `authentication_failed`, `missing_identity`,
`omitted_checks`, `partial_invalid_records`, `unmatched_binding`, or
`identity_unverified`.

A source cache hit keeps the `observed_at` of the original collection. The
`retrieved_at` of each item moves to the cache read time, so the proven
`covered_end` of a windowed read can move forward to that read, by up to the
cache TTL. The cache never clears `coverage_unknown` and never changes
`coverage_reason`. The retention verdict of a Loki, Prometheus, or Kubernetes
read is evaluated at the collection time of the read, so a cache hit keeps the
verdict of the original collection. The interval describes the collected read,
before a selection limit or the byte budget omits items. `search_logs` with
several log sources shares one line limit between them and annotates after the
share, so a source that
loses lines to the share reports `coverage_unknown` with `truncated`.

The coverage fields do not change `complete`. A complete empty read keeps
`complete: true` and reports `coverage_unknown` with `empty_result`: the source
answered the whole request, but no record proves an interval. Every source
keeps its own outcome in `sources`. The byte budget of an `incident_context`
response can drop a full outcome when the items are gone. It drops a complete
outcome first and a failed one last. `service_status`, `search_logs`, and
`failed_crons` drop no outcome. They report `response_budget_exceeded` when
the source metadata alone exceeds the budget. A scope response counts each
drop in `scope.omitted_source_outcomes`. An `incident_context` response states
the trim with `byte_budget_truncated`. A source with unknown coverage stays
visible next to the proven intervals of the other sources, unless the byte
budget drops its outcome.

The fields are optional. Older clients that ignore unknown JSON fields keep
their behavior. The text block and the structured content of one result carry
the same coverage facts.

Each outcome adds about 60 to 130 bytes for the coverage fields, depending on
which of them are present. A proven interval costs the most, because
`covered_start` and `covered_end` carry two timestamps. An outcome with
unknown coverage costs less, because it carries `coverage_unknown` and
`coverage_reason` instead. Raise `limits.max_incident_response_bytes` when a
response with many sources approaches its budget.

## Transition journal

The optional transition journal records observed state changes of snapshot
sources during one server process. `limits.journal_max_entries` enables it.
The default value `0` disables it. The journal section appears on
`service_status` only. `incident_context` answers a window question across
sources, and the journal holds no windowed history, so a windowed call
carries no journal section.

Use these rules for the journal:

1. The journal is process-local memory. It starts empty when the process
   starts and disappears on exit. It is not persistent history.
2. `started_at` in the `journal` section of `service_status` is the journal
   start time. It is also the coverage start of the entries. A restart clears
   the journal and moves `started_at` to the new process start. The section
   appears only while it holds an entry or an eviction count of the service.
   A response omits an empty section, because its fixed text costs budget
   that the byte budget cannot trim.
3. The journal records items that the adapter marks as a current
   snapshot, such as a Docker container state or a Beszel system status.
   It also records an observed absence of a snapshot object as its own
   state. The adapter reports the absence with `found: false` and no
   snapshot marker. The journal covers the Docker and Beszel kinds only.
   Every other kind fails closed and records no entry.
4. An entry records one observed state of one object with
   `first_observed_at` and `last_observed_at`. A repeated observation of the
   same state extends `last_observed_at`. An observed change closes the old
   entry at its last real observation and opens a new entry. The journal keys
   one object on the binding that the read covers, not on the display name of
   the item. A present item can carry the observed object name, and an
   absence item can carry the configured selector. Both belong to the same
   binding, so an observed absence closes the open entry of that binding. The
   `source_id` of an entry stays the display identity of the observation that
   opened it.
5. The journal infers no transition for a period that the process did not
   observe. A closed entry keeps its last real observation time. A window
   before `started_at` is unknown. An observation that reports a time before
   `started_at` records nothing, because the journal claims no coverage
   before its start. An entry can span a window in which a read failed,
   timed out, or was skipped. The entry keeps its observation times,
   and the journal records no state for that window. The outcome of that read
   reports the failure.
6. A source cache hit, a coalesced wait, or a mixed cached read records no
   transition. A canceled or failed read records no transition. Only a read
   that missed the source cache records a transition. The source cache
   belongs to the source, not to the service. Two services can bind one
   source. A second concurrent read of that source waits for the in-flight
   response, so its cache state is mixed. It records no transition. Only one
   of the two reads records, and the journal of the other service stays
   empty for that read.
7. The state of an entry is its severity and its stable state attributes.
   Volatile values, such as a running duration or a metric percentage, do not
   create transitions.
8. The journal bounds its entries with `limits.journal_max_entries` and
   `limits.journal_max_bytes`. It evicts the oldest entries first. The oldest
   entry is the one with the earliest `first_observed_at`, so the eviction
   order matches the order of the entries in the response. The `journal`
   section counts these evictions in `evicted_entries`, so a short entry list
   does not look like a quiet service. The response byte budget trims the
   oldest journal entries before it trims items, and counts them in
   `omitted_entries`. The trim keeps the largest suffix of entries that fits
   the budget. This order also holds when the cursor fields of a truncated
   response join the measured payload. When the entry list is empty and the
   section floor (`started_at`, the counters, and the note) still exceeds the
   budget, the response drops the whole section. The section floor cannot be
   trimmed entry by entry, and the journal gives way before any retrieved
   item. A journal trim omits no retrieved item. It leaves
   `delivery_complete`, `truncated`, and `byte_budget_truncated` unchanged.
   A dropped section reports no `omitted_entries` count and no
   `evicted_entries` count. That response cannot show the evictions of the
   service.
9. Journal entries keep the redaction, the size bounds, and the `untrusted`
   marker of the evidence they derive from. An entry reports its redaction
   count in `redactions_applied`, like an evidence item. An entry whose
   summary the journal pass cut at its size bound reports `truncated`. The
   marker covers that cut only, not an adapter cut of another item field.
10. The journal does not identify a cause. Severity stays presentation, not
    diagnosis.

## Honesty rules

Use these interpretation rules:

1. Missing data stays missing.
2. Failure of one source does not hide the others.
3. Contradictions stay in the response.
4. Severity is for presentation, not diagnosis.
5. The response gives each limit that the server used.
