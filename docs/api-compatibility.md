# API compatibility

Project support covers the data structures in local `httptest` fixtures.
The executable E2E suite connects the real stdio binary to every adapter.
It uses local fixtures and does not contact live upstream services.
Other versions can be compatible without project support.

The versioned corpus and its verification levels are in
[upstream fixtures](upstream-fixtures.md). No combination is live verified.
The read-only credential scope is an operator responsibility and a documented
gap, not a result that HTTP GET alone provides.

The adapter gives an error when a JSON collection is `null`. It also gives an
error when an envelope does not contain the expected array. For the two cases,
the adapter does not give an empty array without an error.

The shared HTTP client decodes a gzip response body and applies the body limit
to the decoded size. It rejects a configured
`X-Loki-Response-Encoding-Flags` header because the adapter does not decode the
categorized 3-tuple response. A snapshot-only adapter skips a wholly historical
window before a GET and reports `unsupported_history`.

## Gatus

The Gatus adapter has this behavior:

- The adapter sends a `GET /api/v1/endpoints/statuses` request.
- The response body is an array of objects with `name`, `group`, `key`, and
  `results`.
- Each result contains `success`, `status`, `timestamp`, `errors`, and
  `duration`.
- The adapter accepts `duration` as a nanosecond number (stock Gatus) or a
  string.
- The adapter selects the most recent state by the greatest correct timestamp.
- Endpoint resolution uses exact `key` values across the complete collection
  before compatibility aliases. A `name` or `group_name` alias is used only
  when no exact key exists.
- Duplicate exact keys and multiple matching aliases give an explicit ambiguity
  source error. The adapter does not select an arbitrary row.
- Row order does not change the selected endpoint.
- A configured endpoint that is absent from the status list gives
  `unmatched_binding` and `complete: false` in every window, including a
  historical window. The adapter does not report matched empty history.
- Each result must have a usable timestamp and an explicit `success` field. An
  invalid record is counted in `discarded` and the source reports
  `partial_invalid_records`. An absent `success` is not a failure value.
- An explicit `success: false` with no `status` remains a valid failure. The
  adapter omits `http_status` rather than inventing zero.
- Gatus keeps a bounded result count for each endpoint. The default is 100
  results, and the default memory storage loses history on restart. A windowed
  result therefore reports `retention_limited: true`, `reason:
  retention_limited` (or a more specific coverage reason), and `complete:
  false`. A short returned list does not prove full window coverage.
- If no result has a valid timestamp, the adapter reports `freshness: unknown`
  and marks the collection-derived time in `attributes`. A historical window
  does not include the undated result.
- Tests include empty arrays, empty results, unknown fields, and unordered
  history.

## Docker Engine

The Docker adapter has this behavior:

- The adapter sends a `GET /containers/json?all=true` request.
- A docker source can set `api_version: v1.56` to send
  `GET /v1.56/containers/json?all=true`. Unversioned Engine API routes are
  deprecated. Do not put a version in both `base_url` and `api_version`.
- The adapter reads `Names`, `Image`, `State`, `Status`, some `Labels`, and
  `Created`.
- An exact-case match wins over a case-folded match. Within one case mode, a
  canonical `Names[0]` match wins over an alias. More than one distinct
  container in the winning stage gives an `ambiguous_binding` source error.
  Row order cannot select a container.
- A missing container gives a missing item, not an empty list.
- A network error or invalid JSON does not give an empty array without an error.
- The adapter sends no request to `inspect`, `create`, `start`, `stop`, or
  `exec` endpoints.
- `observed_at` contains the collection time.
- `attributes.snapshot` is `true`.
- `attributes.health_readiness` separates runtime state from health: `ready`,
  `starting`, `unhealthy`, or `unproven`. A running container with health
  `starting` is a warning, not ready. A running container with no healthcheck
  is `unproven`, not healthy.
- A historical window does not include the current snapshot.

## Loki

The Loki adapter has this behavior:

- The adapter sends a `GET /loki/api/v1/query_range` request.
- The request contains `query`, `start`, `end`, `limit`, and
  `direction=backward`. `start` and `end` use RFC3339Nano, so distant years do
  not wrap through the undefined `UnixNano` range.
- The adapter applies the documented half-open interval `[start, end)`.
- A window outside the RFC3339 year range gives a source error before any GET.
- Response timestamps are signed Unix nanoseconds. The adapter accepts a valid
  negative epoch before 1970 consistently with `time.Unix`. A malformed or
  overflowing value is discarded.
- The request asks for one more line than the requested limit.
- The adapter sorts candidate lines chronologically and builds evidence only
  for the newest requested lines.
- Equal timestamps keep their response position, also across streams. Opaque
  evidence ids do not decide order or truncation.
- The adapter parses the equality labels in the configured selector before the
  request. A returned stream that does not contain every configured label
  value is discarded. It cannot become evidence for the service.
- `source_id` is a bounded process-local HMAC of the complete label map before
  allowlisting and redaction. Different full label maps cannot collapse into
  one identity, and labels outside the allowlist never appear in output. The
  identity is stable for the process lifetime and can change after a restart.
- Severity prefers an allowlisted `level` or `severity` label, then a bounded
  `level=`/`severity=` field or JSON field. A negated phrase such as "no
  errors detected" and a token such as `failure_count=0` is not an error. The
  `attributes.severity_source` value shows `label`, `structured`, or `text`.
  Severity is presentation only and does not prove an incident.
- Duplicate lines are preserved.
- The additional line sets `truncated` when the result reaches the limit.
- The response contains streams with `[nanosecond_timestamp, line]` pairs.
- If the response includes a result type, its value must be `streams`.
- The adapter filters and redacts labels. It uses size limits for the labels.
- The adapter ignores timestamps that are not in the window.
- The adapter uses the limit again if the server exceeds it.
- Status 429 gives an explicit error.

## Healthchecks

The Healthchecks adapter has this behavior:

- The adapter sends a `GET /api/v3/checks/` request.
- The adapter uses the authentication header in the configuration. The default
  header is
  `X-Api-Key`.
- The adapter reads `name`, `slug`, `tags`, `status`, `grace`, `last_ping`,
  `next_ping`, `uuid`, and `unique_key`.
- The adapter does not include ping URLs, UUIDs, or unique keys in its output.
- The adapter accepts wrapped responses and raw arrays.
- A read-only API key omits `uuid` and supplies `unique_key`. Bind the service
  with `check_unique_key` in that case.
- A full-access key can supply `uuid`. Existing `check_uuid` configurations keep
  their behavior. The adapter does not derive one identity from the other.
- `check_uuid` and `check_unique_key` cannot be set together. `check_name`,
  `check_tags`, and one identity field combine with AND semantics.
- A binding that selects no check gives a source error. It does not look like a
  successful empty result.
- A configured check that exists but does not match `status_filter` reports
  `status_filter_no_match` with `complete: true` and no items. It is not
  `unmatched_binding`.
- `source_id` is a bounded process-local HMAC of the check unique identity when
  one exists. Two checks that share a slug keep distinct provenance, and raw
  unique keys or UUIDs never appear in output. A check without a unique
  identity sets `identity_unverified` and makes coverage incomplete.
- The adapter keeps one checks inventory per source instance for a global
  `failed_crons` call. A sliding request budget of
  `limits.max_source_requests_per_minute` (default 100) bounds each source.
  `limits.max_concurrent_source_requests` (default 8) bounds the in-flight
  requests of each source. See [source-limits.md](source-limits.md).
  An exhausted budget gives `request_budget_exceeded` with partial evidence.
  A budget rejection before the checks-list request reports
  `request_budget_exceeded` with `status: error` and makes no upstream request.
  Wait for the sliding minute to pass before you retry. For `ambiguous_binding`,
  bind one object with an exact identity instead of retrying.
  The budget counts real upstream GET requests, not logical collection
  attempts. A warm source cache hit and a coalesced wait send no request and
  consume no slot. A cold, changed, or expired request still needs a slot
  before any GET.
- A `check_name` that matches more than one check, by name or by slug, gives an
  `ambiguous_binding` source error. A name does not identify one check across
  collisions. Use `check_unique_key` or `check_uuid` for a single check, or
  `check_tags` for deliberate aggregation.
- `failed_crons` without `service_id` reads only the Healthchecks bindings in
  the service registry. It never enumerates unbound checks. A source without a
  registered binding reports `outside_registry_scope` and makes the result
  incomplete.
- `history_mode: snapshot` is the default. It keeps the current list behavior.
- `history_mode: transitions` reads
  `GET /api/v3/checks/<unique_key>/flips/?start=<unix>&end=<unix>` for
  windowed `failed_crons` and `incident_context`. Both bounds are Unix
  seconds. The upstream start bound is inclusive and the upstream end bound is
  exclusive. The adapter widens each bound by one second, then applies the
  requested inclusive window to the returned flips locally. As a result, a
  flip exactly on `start` or `end` stays in the result.
- Transition mode keeps both failure and recovery events, with source
  timestamps, even when the current state is healthy.
- A selection reads at most 32 checks and 200 flips per check. Checks that are
  `down`, then `grace`, go first. The other checks keep their order. It reports
  `omitted` and `truncated` when it applies those bounds.
- A check without a validated `unique_key` is skipped and reported as
  `missing_identity`.
- Per-check history failures are reported as `partial_fetch`; successful
  transitions from other checks remain available.
- Hosted Healthchecks documents flip retention for the current month and the
  two complete preceding months, subject to periodic cleanup. Self-hosted
  deployments and older versions can differ. A transition window that starts
  before that horizon is not fully provable. The adapter does not know the
  horizon of the server. Transition results therefore report
  `unknown_history_coverage`, or a more specific loss, and keep
  `complete: false` for every window. An empty result never proves that no
  incident occurred.
- `service_status` remains a current snapshot. A historical window in a
  snapshot-only mode gives `unsupported_history` before any GET and does not
  include the current state.

## Beszel

The Beszel adapter has this behavior:

- The adapter first sends a request to
  `/api/collections/systems/records` (PocketBase).
- A PocketBase request uses `perPage=200` and a page number.
- The adapter reads at most 32 consistent pages and 6,400 records.
- Incomplete, changing, or excessive pagination causes a source error.
- It then tries `/api/systems`, `/api/beszel/systems`, and `/api/systems/`
  with a trailing slash.
- The adapter accepts arrays and `systems`, `items`, or `data` envelopes. It
  also accepts empty arrays and envelopes.
- The adapter applies pagination to every supported envelope. A `systems` or
  `data` response with `page`, `perPage`, `totalItems`, or `totalPages` follows
  the same page and record bounds as `items`. The adapter never treats page 1
  as the whole inventory when the metadata shows more pages.
- The first response must report page 1. A first response that reports page 2
  or higher is a source error, because the missing initial page stays unread.
- Malformed or inconsistent counters are a source error. Examples are a page
  below 1, a page after the last page, a negative total, or an empty page count
  with records.
- PocketBase documents the `items` envelope and its pagination fields. Upstream
  documentation does not guarantee paginated `systems` or `data` envelopes. The
  adapter handles those two as a compatibility contract for alternate routes.
  This contract is not a claim of a supported live API.
- An empty PocketBase collection is a complete result.
- Identity uses canonical `name` or `system` before the `host` or `info.h`
  alias. The adapter scans the complete collection for each tier. An exact
  canonical match wins regardless of row order. More than one match in the
  winning tier gives `ambiguous_binding`. A unique alias remains compatible.
- Paginated pages can come from different source-cache generations. The
  adapter uses the oldest page collection time as `observed_at`, sets
  `attributes.mixed_page_age`, and reports `mixed_page_age` with
  `complete: false`.
- Repeated record IDs across pages report `pagination_overlap`. A paginated
  collection with missing record IDs reports `pagination_unverified`. Both
  keep the evidence and make coverage incomplete.
- `info.cpu` and `info.mp` are percentages. The adapter writes `cpu_percent`
  and `memory_percent` with `cpu_source` or `memory_source`.
- Legacy top-level `cpu` and `mem` values keep an unknown unit. The adapter
  writes `cpu_legacy` or `memory_legacy` with `cpu_unit` or `memory_unit` set
  to `unknown`. It does not label them as percentages.
- A value outside 0 through 100, NaN, or infinity sets `cpu_invalid` or
  `memory_invalid`. The adapter does not clamp it or present it as a metric.
- Zero is a valid metric value. A missing metric stays missing.
- The response contains only a snapshot.
- A historical window does not include the current snapshot.

## ntfy

The ntfy adapter has this behavior:

- The adapter sends a `GET /{topic}/json?poll=1&since=<unix>` request.
- The adapter stores the message body with a size limit in
  `attributes.message`. The summary contains a shorter view.
- The adapter reads the topic only from the configuration.
- The adapter accepts NDJSON and JSON arrays.
- A JSON array must end with its closing bracket and no trailing JSON value or
  bytes. A missing bracket, trailing data, or a trailing comma keeps validated
  earlier messages, counts the malformed tail, and sets `local_truncated: true`.
- The adapter reads `id`, `time`, `event`, `topic`, `message`, `title`,
  `priority`, and `tags`.
- A message record requires `id`, `event`, and `topic`. The source `topic` must
  equal the configured topic exactly. A cross-topic message, a missing event,
  a missing id, or a malformed row is discarded and counted. It cannot receive
  this service's identity.
- Control events such as `open`, `keepalive`, `poll_request`, `message_clear`,
  and `message_delete` are skipped. They are not evidence and are not
  discarded records.
- A missing, zero, negative, or out-of-range `time` is not usable evidence. The
  adapter counts it in `unknown_time_records` and does not place the message in
  a timeline. It never uses collection time as a substitute source time.
- A repeated `topic` and `id` inside one replay is collapsed. An identical
  repeat counts as a duplicate. A conflicting repeat counts as discarded.
- Same-second messages keep the source receipt order. The order does not depend
  on the random upstream `id`.
- An omitted priority uses the ntfy default of `3`. Priorities `1`, `2`, and `3`
  map to `info`, `4` maps to `error`, and `5` maps to `critical`. These values
  are presentation severity only and do not prove an incident.
- An explicit priority outside `1` through `5` maps to `unknown` and sets
  `attributes.priority_valid` to `false`.
- The replay endpoint is a short-lived cache, not an archive. Every ntfy source
  reports `retention_limited: true` and `complete: false`, including an empty
  replay. A successful empty replay cannot prove that no notification existed.
- When a valid replay is larger than `limits.max_body_bytes`, the adapter keeps
  complete records before the cutoff, sets `local_truncated: true`, and reports
  the partial result. It does not discard the whole response.
- `X-Messages-Truncated: 1` marks the source and grouped result as incomplete,
  even when the local item limit is not reached. The signal survives a source
  cache hit. Other response headers are not retained.
- The adapter sorts messages before it uses the limit.
- Local item truncation remains visible with or without the upstream signal.

## Prometheus

The Prometheus adapter reads the query API of a Prometheus server. The project
claims no compatible product:

| Read | Endpoint |
| --- | --- |
| Instant query | `GET /api/v1/query` |
| Range query | `GET /api/v1/query_range` |
| Rules | `GET /api/v1/rules` with `exclude_alerts` and `rule_name[]` |
| Current alerts | `GET /api/v1/alerts` |

The operator names every PromQL query in the configuration. A tool argument
cannot carry a query, a matcher, a step, or a URL.

- `service_status` reads the instant queries, the rules, and the alerts.
  `incident_context` reads the range queries only, so it does not show a rule or
  an alert.
- `rules` names the alerting and recording rules of the service. The adapter
  shows the state and the alerts of these rules only. Without the list, it reads
  no rule and no alert. A named rule that the server does not have makes the read
  incomplete with `unmatched_binding`.
- Only metrics named in `metrics` produce items. A series whose `__name__` is
  not allowlisted is discarded and counted.
- Only labels named in `labels` reach the item attributes. `attributes.labels_dropped`
  counts the other labels of the series, so two series that differ only outside
  the bound do not read the same.
- An expression that returns a value without `__name__`, such as `sum(up)`,
  keeps its item with no `attributes.metric`. The expression is the operator's
  own request, and the result carries no family to allowlist.
- `observed_at` of a sample is the evaluation time that Prometheus returns, and
  `attributes.time_basis` is `evaluation`. The scraped sample can be older by the
  lookback delta of the server, so the freshness is `unknown`.
- `observed_at` of an alert is its active time. A rule has no source time, so its
  `observed_at` is the read time and its freshness is `unknown`.
- `NaN`, `+Inf`, and `-Inf` keep their state in `attributes.value_state`. The
  adapter never turns them into zero. A string result is text with state
  `string`. A stale marker also reads `NaN`, so `NaN` is not evidence of zero.
- `series_limit` bounds the series of each query and the whole item set. When
  the bound cuts the item set, it keeps the firing alerts and the rules in error
  first, then the pending alerts, then the other rule states, and then the
  samples. Within one class the newest item wins, and the kept items keep their
  time order. `sample_limit` bounds the samples of one range series. A cut sets
  `truncated` and makes the read incomplete.
- Upstream `warnings` or `infos` make the read partial with reason
  `partial_fetch`. A cut sample list uses `truncated`.
- A rule whose health is `ok` is not evidence. A rule whose health is `err` or
  `unknown` produces an `alert_state` item.
- Alert labels and rule names pass redaction and truncation before they reach
  the item attributes. Annotations never reach the evidence.
- A native histogram sample is discarded and counted.
- A window that starts before the configured `retention` sets
  `retention_limited`. The server gives no error for such a window.

## Alertmanager

The Alertmanager adapter has this behavior:

- The adapter sends `GET /api/v2/status`, then `GET /api/v2/alerts` and
  `GET /api/v2/silences`. Both reads use the same three routes. The client
  rejects a redirect and cannot change the method.
- The status route proves that the instance serves API v2. A failed status route
  fails the whole read, so a v1 instance cannot look like an instance without
  alerts. The adapter checks `cluster.status` only. It does not decode the
  running configuration, and the status body stays out of the source cache.
- The matcher filters of both routes come from the configuration. A tool
  argument cannot add or change a query value.
- An alert maps to `alert_state` with `attributes.state` equal to `active`,
  `suppressed`, or `unprocessed`. A value outside that set maps to `unknown`.
- A silenced or inhibited alert is still an active alert. It keeps
  `state: suppressed`, stays evidence, and keeps a severity above `info`. The
  adapter reports `attributes.silenced_by_count` and
  `attributes.inhibited_by_count`, so a covered alert is never shown as firing
  and is never shown as resolved. `attributes.muted_by_count` counts mute time
  intervals. An interval is not a silence.
- Silence identifiers become keyed opaque identifiers. An alert points at the
  same key as its silence, and the evidence never shows the upstream identifier.
  The list is bound to eight entries and `attributes.silenced_by_count` stays
  exact.
- Only the `alertname` label value enters the evidence. Every other label value
  and name stays out, and `attributes.labels_dropped` counts them. Annotations,
  receivers, the generator URL, the silence comment, and the creator stay out.
- A silence states `attributes.alertname` only when one matcher names that label
  with equality. An absent `isEqual` is an equality. A regex
  matcher, a negative matcher, or two matchers on the label do not name one
  alert: the silence then states `attributes.matcher_alertname_kind` equal to
  `regex`, `negative`, `negative_regex`, or `multiple` and no alert name.
- A record whose `endsAt` is earlier than the read is not firing. It keeps
  `attributes.ends_at_passed: true`, the severity is `unknown`, and the adapter
  does not claim that the alert resolved.
- The API does not return a resolved alert. An absent alert is not a resolved
  alert. Every windowed read reports `complete: false` with
  `retention_limited`, because no read can prove that an alert did not fire.
- A window keeps a record whose active interval meets the window: the interval
  starts at `startsAt` and ends at `endsAt`, or is open. An alert `endsAt` at or
  after the collection time is not an observed end. It is the time at which
  Alertmanager will consider the alert resolved if no update arrives, so the
  interval stays open. A record that starts before the window and meets it is in
  the result, with its own `startsAt` as the source time and
  `started_before_window: true`. The item limit selects by class before the cut:
  an active alert, another alert, an active silence, a pending silence, an
  expired or unknown silence. Within a class the newest record wins, and the
  timeline stays oldest first.
- A record without a `fingerprint` has no stable identity and is discarded and
  counted. A record without a usable `source_time` is kept with the read time
  and counted in `unknown_time_records`.
- The snapshot read keeps every record that the routes return. Only the local
  item and body bounds truncate it, and both stay visible.

## Proxmox Backup Server

The Proxmox Backup Server adapter has this behavior:

- The source `base_url` ends with `/api2/json`.
- The adapter sends `GET /status/datastore-usage` and `GET /admin/datastore`
  for `service_status`, and `GET /nodes/{node}/tasks` for `incident_context`
  and `failed_crons`. The client rejects a redirect and cannot change the
  method. The adapter never calls `stop_task` or a write route.
- The binding fixes one datastore and one node. The task route sends the fixed
  `store` filter and node path. A tool argument cannot select another datastore
  or node.
- Only the configured datastore row enters the evidence. A datastore absent
  from the ACL-filtered usage list gives `unmatched_binding` and is not an empty
  result.
- A `200` usage row with an `error` string or `avail: -1` is a failed datastore.
  The adapter keeps the `resource_state` item with
  `attributes.datastore_error: true`, `complete: false`, and
  `reason: partial_fetch`. Its severity is `error`, except when the row has an
  `error` string and an active maintenance mode other than `read-only`: that
  mode blocks the usage read, so the severity is `warning`. The `-1` sentinel
  is not a byte count. The source error text stays out of the evidence.
- A removable datastore that is not mounted has severity `warning`. A row
  without a size and without an error has an unknown state, severity `unknown`,
  and `complete: false`. The server sends this row when the token has no audit
  right on the datastore.
- A maintenance entry maps to `read-only`, `offline`, `delete`, `unmount`, or
  `s3-refresh` and sets severity `warning`. The upstream set is open, so an
  unknown value becomes `other` and never raw text. A mode that blocks the usage
  read gives an error row. The severity is then `warning`, and the read is
  partial. The datastore list body
  contains settings, so it stays out of the source cache through
  `httpx.WithoutStore`. The `comment` field stays out of the evidence.
- `estimated-full-date` becomes `attributes.estimated_full_at` when it is a
  usable epoch. It is an estimate, not a deadline. An epoch before the read sets
  `attributes.estimated_full_past: true` and means flat or falling usage. The
  value `0` has no date. An
  out-of-range value sets `attributes.estimated_full_invalid: true` and is not
  written as a date.
- The task reads cover the backup, verification, and prune worker types. Other
  worker types stay out. The task bound is the smaller of the configured
  `task_limit`, the item limit, and the request limit. The request sends the
  bound plus one as a page hint, reads one page, and never sends `limit=0`. The
  newest tasks are kept, a cut sets `local_truncated`, and `Order` stays stable.
- A task `starttime` becomes `observed_at` with `source_time_known: true` and
  `source_zone_known: true`. The window keeps a task whose run meets it: the
  run starts at `starttime` and ends at `endtime`, or has no end while the task
  runs. A task that starts before the window and fails in it is in the result,
  with `attributes.started_before_window: true`. The tasks route filters on
  `starttime`, so the read asks for a lookback of 24 hours before the window
  start and filters on overlap before the item cut. The 24 hours are a bound of
  this read, not a value of the source, and the read cannot see a task that
  started before that span. A page that is full because of the lookback keeps
  `truncated`, because a long task can sit behind the cut. An `endtime` before
  its `starttime` is not a usable end, so the run stays open and the item takes
  its state from the status text.
- The task list has one `status` field and no `exitstatus` field. A running task
  has no `status`. `OK` is `ok`, `WARNINGS: <count>` is `warning`, and `unknown`
  is `unknown`. Each other text is the raw error message and gives `error`. The
  text, the `upid`, the user, and the worker id stay out. The source id is a
  keyed opaque id. The server answers `localhost` in the `node` field of each
  task, so the adapter does not compare it with the configured node.
- A backup, verification, or prune task is an `event` item. A failed task is a
  `cron_check` item. A malformed task row is counted in `discarded` and gives
  `partial_invalid_records`. An empty or absent task array stays explicit and
  never proves complete coverage.
- The task log rotates and the API does not expose its retention. Every task
  read reports `complete: false` with `retention_limited`. The configured
  `task_window` caps the span of one read and sets `attributes.window_clamped`
  when it shortens the requested window. A clamped window is a cut of the read,
  so it also sets `truncated` in the source outcome, also when no task is in the
  window.
- There is no upstream field for the last good backup. When a successful backup
  task is in the returned window, the adapter reports
  `attributes.last_successful_backup: observed`, its time, and its age against
  the read time. Otherwise it reports `missing_in_read_window`. A truncated read
  or a read with a discarded record reports `unknown_incomplete_read` instead,
  because it cannot deny a backup. The value covers the full datastore, not one
  guest. A failed-cron
  read sends `errors=1`, so it reports `not_read_for_failed_crons` and does not
  claim that no backup succeeded. Every task item states the effective window.
  The adapter never reports a backup task as healthy.
- The minimum is the `DatastoreAudit` role on `/datastore/{store}` for the usage
  and datastore list routes. To see tasks of other users, also assign the
  `Audit` role on `/system/tasks`: it holds the `Sys.Audit` privilege. Token
  permissions cannot exceed the user permissions.

## Metrics

The metrics adapter has this behavior:

- The adapter sends one `GET /metrics` request to the one configured URL for
  each source. The operator sets the host and any path prefix in `base_url`.
- The request states `Accept` for Prometheus text 0.0.4 and OpenMetrics 1.0.
  The adapter reads the media type and the version of the response.
- The adapter refuses `application/vnd.google.protobuf` and
  `application/openmetrics-protobuf` with an explicit error. It also refuses a
  missing media type, a JSON body, and any stated version other than `0.0.4` or
  `1.0.0`. A media type without a version uses the version of its format.
- The family allowlist is mandatory. The source configuration must name at
  least one family. The label allowlist is mandatory too, and an empty list
  keeps no label.
- The adapter reads only the configured families and keeps only the configured
  labels. A sample of a family outside the allowlist never reaches the
  evidence, a warning, or an error. A label outside the allowlist is dropped
  and is not counted as a discarded record.
- The adapter reads `# HELP`, `# TYPE`, and `# UNIT` lines as descriptors. An
  OpenMetrics exemplar line is not evidence. An OpenMetrics body must end with
  `# EOF`.
- An empty body reads as an empty text 0.0.4 result, because that format ends a
  stream at a line start. The outcome then states `empty_result` and
  `complete: false`, so an empty read does not look like a healthy read with
  every series absent. An empty OpenMetrics body is an error, because the format
  needs the `# EOF` marker, and the error names the empty body.
- A sample line holds one metric name, an optional label set, one value, and an
  optional timestamp. The value is a decimal number, `+Inf`, `-Inf`, or `NaN`.
  A line that breaks this shape is counted in `discarded` and the source reports
  `partial_invalid_records`.
- A sample timestamp follows its format: milliseconds since the Unix epoch in
  Prometheus text 0.0.4, and seconds in OpenMetrics 1.0. The adapter sets
  `observed_at` to the sample time and `attributes.source_time_known` to `true`.
  A sample without a timestamp uses the collection time, and
  `attributes.source_time_known` is `false`.
- The evidence item `kind` is `metric_sample`. The attributes hold `family`,
  `type`, `value`, `value_state`, `value_text`, and the allowed `labels`. JSON has
  no `NaN` and no infinity, so such a sample has no `value`: `value_state` and
  `value_text` carry it.
- The declared type selects the samples of a family. For example,
  `foo_bucket`, `foo_sum`, and `foo_count` belong to the histogram `foo`, but
  `foo_count` next to the gauge `foo` is another family.
- `attributes.labels_dropped` counts the labels outside the allowlist. Add `le`
  or `quantile` to `labels` to separate the samples of a histogram or a summary.
- The adapter bounds the families of one body, the label values, the summary,
  and the source id. A cut value marks the item `truncated`. A sample line above
  64 KiB or with more than 64 labels is a discarded record.
- A repeated type declaration for one family is a discarded record, and the
  adapter does not keep two types for one family. A duplicate sample line with
  the same name and the same label set is a discarded record.
- An exposition states the current value of each sample and no history. The
  adapter reads one snapshot, so `incident_context` reports
  `unsupported_history` for a window that ends in the past, before any request.
- When `limits.max_body_bytes` cuts the response body, the adapter keeps the
  complete lines before the cut, sets `local_truncated: true`, and reports the
  partial result. It does not report a complete body.

## AdGuard Home

The AdGuard Home adapter reads DNS state, statistics, and an optional query log
from AdGuard Home v1.0.3. It has this behavior:

- `service_status` sends `GET /control/status` and `GET /control/stats`. It
  gives one `resource_state` item with the collection time.
- The item contains the DNS state, the protection state, and counters. It never
  contains a domain, a client, or an upstream name from the statistics.
- A DNS server that does not run has severity `error`. Protection that is
  paused or disabled has severity `warning`. A status without one of these two
  fields has severity `unknown` and makes the read partial.
- The query log is off by default, because it is a browsing history. With
  `query_log: true`, `incident_context` sends `GET /control/querylog` for two
  pages at most. The binding fixes the page size and the reason filter.
- A query-log item contains the DNS status, the filtering reason, and keyed
  identifiers of the domain and the client. The key changes at each start of
  the server. The domain, the client address, and the answer stay out.
- Each query-log read sets `retention_limited: true` and stays incomplete. A
  window above `query_log_window` also reports `truncated`.
- With the query log off, a current window gives the snapshot. A past window
  reports `unsupported_history` and sends no request.
- The credential can also change the configuration, because AdGuard Home has no
  read-only role. The adapter sends `GET` only. A reverse proxy that permits
  only the three `GET` routes gives a narrower limit.
- The response bodies stay out of the source response cache.
- `search_logs` does not use this kind.

## Home Assistant

The Home Assistant adapter reads entity state, bounded history and bounded
logbook entries from Home Assistant Core 2026.12.3. It has this behavior:

- The source `base_url` is the Home Assistant base URL without `/api`. The
  adapter sends `GET /api/states/{entity_id}` for each allowlisted entity. It
  never sends `GET /api/states`, a write route, or a service call.
- The binding gives an entity allowlist of one to 64 entity ids. It refuses
  `person`, `device_tracker` and `zone` entities because their state is a
  location. An entity of another domain can also have a location as its state.
  Do not select such an entity. No tool argument can change the entity list or
  path.
- An entity state row reports only the entity id, the state string, and the
  attributes `unit_of_measurement` and `device_class`. The adapter redacts and
  bounds all text. Other attributes and metadata never enter the evidence.
- A `404` for one entity gives an explicit `resource_state` item with
  `found: false` and `freshness: missing`. It does not hide the other entities
  and makes the read partial. If every configured entity is absent, the read
  fails with `unmatched_binding`.
- Home Assistant answers HTTP 401 with a bad token, and also for an entity that
  the user cannot read. The adapter tells the two apart with `GET /api/`, a
  route that needs a valid token and no entity permission. A probe of
  `GET /api/` that answers HTTP 200 proves the token valid: the entity is
  denied, and it gets an explicit `resource_state` item with `denied: true`,
  `found: false` and `freshness: missing`. A probe that answers HTTP 401 means
  that the token is revoked, and the read fails with `authentication_failed`.
- Each HTTP 401 answer counts as a failed login for the address of the client.
  Home Assistant counts it in `components/http/ban.py:165-182`, and it bans the
  address in `components/http/ban.py:182` when the count reaches the configured
  threshold. A 401 of a denied entity goes through the same count: the ban
  middleware catches every `HTTPUnauthorized` of a request at
  `components/http/ban.py:88-94`. Counting is off when `ip_ban_enabled` is
  false, because the threshold is then below one
  (`components/http/ban.py:170`). One read therefore accepts at most two HTTP
  401 answers and stops. The entities after that bound stay unread, the read is
  partial, and the source status counts them in `omitted`. Only a local bound
  counts as omitted: the 401 bound, the stop after a failed token probe, the
  local rate limit and the byte limit. A source route that fails, with HTTP 500
  or another code, does not add to `omitted`. The read then reports
  `partial_fetch`, or the route error when it has no item.
- A token probe that fails for another reason than 401 proves nothing about the
  token. The read keeps its items, stops the requests that can answer 401, and
  reports a partial read. Without an item, the read fails with the probe error.
- One history group above the byte limit is split in two and read again, down to
  one entity. Only the entity that is too large stays without history, and the
  read is partial. The worst case is 15 history requests for one group of eight
  entities, so a full binding of 64 entities sends at most 120 history requests
  and 64 logbook requests when every group splits.
- `service_status` sends one `GET /api/states/{entity_id}` request for each
  allowlisted entity. A full binding of 64 entities sends 64 requests.
- One history request carries at most 8 entities in `filter_entity_id`, so a
  full binding of 64 entities with history and logbook on sends 8 history
  requests and 64 logbook requests, 72 in total. The default source limit is
  100 requests each minute, so the read fits it when no history group is above
  the byte limit. Groups that split need more requests: a full binding stops at
  the limit when more than 28 extra history requests are necessary. The read is
  then partial, or it fails when no entity gave a result. Use a shorter window,
  fewer entities, or a higher `max_requests_per_minute` for this source.
- The response bodies stay out of the source response cache.
- `unavailable` and `unknown` are plain state strings. They give severity
  `error` and `unknown` with the normal item shape.
- With history and logbook off, `incident_context` gives the entity state for a
  current window. A past window reports `unsupported_history` and sends no
  request.
- History and logbook reads are opt-in on the binding. `incident_context` sends
  `GET /api/history/period/{start}` with `filter_entity_id`, `end_time`,
  `no_attributes`, `skip_initial_state`, `minimal_response` and
  `significant_changes_only=0`, in one request for up to eight entities. The
  body has one list for each entity that has a row, and the entity id of the
  first list row names it, so the adapter attributes each list to that entity
  and never to a position. Home Assistant drops an entity that has no row or
  that the user cannot see, so a list that is absent leaves the coverage of that
  entity unknown. The state at the window start is not a change, so the evidence
  does not contain it. The adapter uses `GET /api/logbook/{start}` with `entity`
  and `end_time`, in one request for each entity. It sends an explicit time
  offset in each path and query value.
- The adapter clamps a window to `max_window` and reports `truncated`. It
  reports `retention_limited` when the window starts before `history_retention`.
- An empty history or logbook array does not prove that nothing changed. The
  recorder removes old records, and the history route omits an entity that the
  user cannot read. The read reports
  `unknown_history_coverage` and stays incomplete.
- A logbook entry reports only its time, its domain and the configured entity.
  It never reports the text, name, message, state or entity id of the entry.
  The logbook limit bounds the entries of one entity.
- `search_logs` does not use this kind.

## Kubernetes

The Kubernetes adapter reads pod state and core v1 events from the API server of
Kubernetes v1.36.8. It has this behavior:

- The binding gives one allowlist of namespaces. The adapter sends one
  `GET /api/v1/namespaces/{namespace}/pods` list and one
  `GET /api/v1/namespaces/{namespace}/events` list for each allowlisted
  namespace. It never sends a cluster-wide list, and no tool argument can change
  the namespace, label selector, or path.
- The binding label selector is optional. The adapter sends it as the
  `labelSelector` query parameter of the pod list and does not read a pod
  outside that selector.
- An event does not have the labels of its pod, so the event list has no
  labels selector. When `label_selector` is set, the adapter lists the selected
  pods of the namespace and reads the objects that can hold them. An event is
  evidence only for an object of the service. The next table gives the rule.
  Without a selector, each event of the allowlisted namespaces is evidence.
- The rule for a service with a label selector:

<!-- markdownlint-disable MD013 -->

  | involvedObject of the event | Data the adapter read | Result |
  | --- | --- | --- |
  | A selected pod | The pod list with the selector | Evidence |
  | A direct owner of a selected pod: ReplicaSet, StatefulSet, DaemonSet, Job | `metadata.ownerReferences` of the pod | Evidence |
  | The owner of such a ReplicaSet, usually a Deployment | `GET /apis/apps/v1/namespaces/{namespace}/replicasets/{name}` by name | Evidence. Needs `get` on `replicasets` in the `apps` group |
  | A workload object that the binding names in `workloads` | The binding | Evidence. Needs no extra permission |
  | A pod outside the selector | The pod list | Not evidence. `identity_unverified`, and the read is incomplete |
  | A ReplicaSet or a Job outside the scope | The pod list and the ReplicaSet read | Not evidence. `identity_unverified`, because it can be a child of a workload of the service with no pod now. The adapter does not read the owner of an unknown ReplicaSet or Job |
  | A Deployment, StatefulSet, DaemonSet, or CronJob outside the scope, with `workloads` set, and the owner of each ReplicaSet of the pods known | The pod list, the ReplicaSet read, and `workloads` | Not evidence. Another workload, and the read stays complete |
  | The same kinds without `workloads`, or with `workloads` and a ReplicaSet of the pods with an unknown owner | The pod list and the ReplicaSet read | Not evidence. `identity_unverified`, because the scope can miss a workload of the service |
  | A kind outside the known workload set, for example a Service, a HorizontalPodAutoscaler, a PersistentVolumeClaim, a PodDisruptionBudget, or a custom controller | The event record | Not evidence. `identity_unverified`, because such an object can concern the service |
  | A Node | The event record | Not evidence. A node holds no pod of the service, and the read stays complete |
  | A Deployment that `workloads` does not name, after a ReplicaSet read with HTTP 403, when `workloads` is absent or does not name the owner of a ReplicaSet of the pods | HTTP 403 | Keeps the scope of the pods. `identity_unverified` and a sentence that names the missing permission |

  The adapter reads at most 8 ReplicaSets for one read. These reads have a
  separate bound, so they cannot stop a page walk. A read that stops at this
  bound or that fails with a code other than 403 keeps a workload event
  unverified, because the scope can miss a workload of the service. After HTTP
  403, `workloads` names the owner of a ReplicaSet when it holds
  `Deployment/<name>` and the ReplicaSet is `<name>-<hash>`, which is the name
  that the Deployment controller gives. The controller cuts a long Deployment
  name, so a ReplicaSet with a name of 253 characters keeps an unknown owner. A
  list that misses the Deployment of a selected pod therefore gives
  `identity_unverified`, not a complete read.

<!-- markdownlint-enable MD013 -->

- The optional key `workloads` holds one `Kind/name` value for each workload
  object of the service. It accepts the kinds Deployment, ReplicaSet,
  StatefulSet, DaemonSet, Job, and CronJob. It refuses another kind, for example
  a Pod, a Service, or a custom kind such as an Argo Rollout. The kind is case
  sensitive, and the value holds no space. The name is a DNS subdomain of 1 to
  253 characters, so it can hold dots. The list must name each workload object
  that can hold a pod of the service, because the adapter does not list the
  ReplicaSets of a named Deployment or the Jobs of a named CronJob.

- Each list follows `metadata.continue` with a `limit` from the binding. The
  adapter sends at most 10 pages for one list and 40 list requests for one read.
  It stops with `pagination_unverified: true` and reports a partial read when a
  token remains at either bound.
- HTTP 401 stops the read with `authentication_failed`. HTTP 403 on the first
  page of a namespace makes that namespace forbidden and keeps the other
  namespaces; the read reports `partial_fetch`. HTTP 410 on a page with a
  continue token restarts that list once from page one, then reports a partial
  read if the second walk also expires. A failure of a later page keeps the
  pages that the adapter already read and reports `partial_fetch`.
- A pod list gives `resource_state` items. The state attribute is `pending`,
  `running`, `succeeded`, `failed`, or `unknown` from `status.phase`. The adapter
  reports readiness, the summed container restart count, a restarting flag, the
  container count, the terminating flag, and dropped label and annotation
  counts. A cut of this item set keeps a pod that is not healthy before a
  healthy pod, and sets `truncated`. It does not show pod names, labels,
  annotations, container names, or container messages. The pod body can hold
  environment values, so it stays out of the source cache through
  `httpx.WithoutStore`.
- `attributes.restarting` is true only for a pod that restarted and is not at
  rest: the pod is not ready, and either a container waits to start again or a
  container finished within the last ten minutes. A `succeeded` or `failed` pod
  is never restarting. The lifetime count stays in
  `attributes.restart_count`, so a restart of last month keeps the count and
  does not read as a restart in progress.
- The attributes `exit_code`, `termination_reason`, `restart_reason`, and
  `waiting_reason` come from one container. A container with a non-zero exit
  code comes first, then a container that waits. `init_container: true` marks an
  init container. `exit_code` is the exit code of the last termination of that
  container. `termination_reason` is the reason of that termination when the
  restart count of the container is zero. `restart_reason` is the same reason
  when the restart count is above zero. A container without a restart has no
  `restart_reason`. A completed init container explains no failure, so it has no
  reason and no exit code.
- A failed pod has severity `error`. A pending pod, a not-ready pod, and a
  running pod at or above `restart_warning` have severity `warning`. Other known
  pod states have severity `info`. The restart count is a current counter, not
  a history.
- A pod has no source time. Its `observed_at` is the collection time of the
  response, with `collection_derived` time quality.
- A missing pod is not proof that the operator deleted it. A deleted pod cannot
  appear in a list; its absence is a fact about the list only.
- An event list gives `event` items with `observed_at` from the first valid
  field of `series.lastObservedTime`, `eventTime`, `lastTimestamp`,
  `firstTimestamp`, and `creationTimestamp`. `attributes.observed_at_field` names
  the field. When the last observation of a repeated event is after the window,
  the adapter uses the first observation if it is in the window. When the two
  observations are on each side of the window, the read is partial. A `Warning`
  event has severity `warning`, a `Normal` event has `info`, and an unknown type
  has `unknown`. The adapter reports the event type, the reason, the involved
  object class, the series or event count, and `stored_at` from
  `metadata.creationTimestamp`.
- An event without a valid time is counted in `unknown_time_records` and makes
  the read partial. An event outside the requested window is not evidence. An
  event record without an identity is discarded, and a discarded record makes
  the read incomplete with `partial_invalid_records`.
- The event reason is text of the source. It is redacted and bounded to 128
  characters. A container waiting reason or termination reason outside the known
  list becomes `unknown`. The event message enters the
  evidence only when `include_message` is true. It is redacted, bounded to 512
  characters, and marks the item `truncated` when cut.
- The API server keeps events for about one hour. `event_retention` accepts a
  value from 1h to 168h and defaults to 1h. A window that starts before the
  configured retention makes the read incomplete with `retention_limited`. The
  adapter sends an event item only when the API returns it.
- The adapter never sends a request to a secret, log, or exec route. Grant a
  read-only Role and RoleBinding in each allowlisted namespace for pods and
  events. Add `get` on `replicasets` in the `apps` group to read the Deployment
  of an event. This one rule is optional: without it, the adapter keeps the
  scope of the pods and names the missing permission in the outcome. For
  example, in namespace `media`:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: homelab-evidence-reader
  namespace: media
rules:
  - apiGroups: ["apps"]
    resources: ["replicasets"]
    verbs: ["get"]
  - apiGroups: [""]
    resources: ["pods", "events"]
    verbs: ["list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: homelab-evidence-reader
  namespace: media
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: homelab-evidence-reader
subjects:
  - kind: ServiceAccount
    name: homelab-evidence
    namespace: observability
```

Use one Role and RoleBinding for each allowlisted namespace. Do not grant
`pods/log`, `pods/exec`, `secrets`, or a cluster-wide list.

## Proxmox VE

The Proxmox VE adapter has this behavior:

- The source `base_url` ends with `/api2/json`.
- One binding names one cluster endpoint. The node, guest, and storage
  allowlists stay in the configuration. A guest or a storage that the binding
  does not name is never evidence, so a binding without a `guests` or `storages`
  key reads none. Only the node allowlist is optional: without it, the adapter
  reads each node of the cluster, and an opaque identifier replaces the name.
- The source id of a storage is `storage/<node>/<name>`, because one storage
  name has one state on each node. With a node allowlist, a storage on another
  node is not read.
- The adapter sends `GET /cluster/resources` for each state read. It sends
  `GET /nodes/{node}/status` for each configured online node and
  `GET /nodes/{node}/storage` for each online node with a selected storage.
  The client rejects a redirect and cannot change the method.
- The token ACL filters each list on the server. An empty list means that the
  token sees no object; it never proves that the cluster has no object. Every
  item carries `attributes.acl_filtered: true`.
- A configured node, guest, or storage that the list does not hold is an
  explicit missing item with `attributes.found: false`, severity `unknown`, and
  `freshness: missing`. The read reports `complete: false` with
  `unmatched_binding`.
- A state item maps its state to a closed word: a node is `online`, `offline`,
  or `unknown`. A guest is `running`, `stopped`, `paused`, `suspended`,
  `io-error`, `internal-error`, `guest-panicked`, or `unknown`. A storage is
  `active`, `inactive`, `disabled`, `available`, or `unknown`. A stopped or
  paused guest is `info`. An offline node, an inactive storage, and a guest error
  state are `warning`. A second route that fails marks the read partial and
  keeps the other items.
- Current state is computed at read time. The adapter sets `observed_at` to the
  collection time of the response and `attributes.source_time_known: false`.
  The evidence kind is `resource_state`.
- The adapter sends `GET /nodes/{node}/tasks` for the task window with fixed
  `since`, `until`, `limit`, and `source=all` query values. A tool argument
  cannot add a query value. A task maps to `event` with `observed_at` equal to
  its `starttime`. The window keeps a task whose run meets it: the run starts at
  `starttime` and ends at `endtime`, and stays open while the task runs. The API
  filters on the start time only, so `since` is 24 hours before the window start,
  bounded by the task retention, and the local filter drops a task that ended
  before the window. A task that starts before the window carries
  `started_before_window: true`. The 24 hours are a bound of this read, not a
  value of the source, so the read cannot see a task that started before that
  span.
- A task with an empty `id` is a task of the node. Another task is evidence only
  when its `id` names a guest or a storage of the binding. The other tasks are
  not reported. They use the page limit, so a full page always reports
  `truncated`.
- A node whose task route fails makes the read partial and keeps the tasks of
  the other nodes. The read fails when no node answers.
- The task evidence holds the task type text, the state, and
  `attributes.current` when the state is known. It never holds the UPID, the
  user, the node free text, or the status message. A task identifier becomes a
  keyed opaque identifier. The type text is redacted and bounded.
- A task with status `RUNNING` is `running`, `OK` is `ok`, and
  `WARNINGS: <count>` is `warning`. No status and `unexpected status` are
  `unknown`. Any other status is `failed`. The states `warning` and `failed` have
  severity `warning`; the adapter does not claim a cause. A record without a
  usable `starttime` is counted in `unknown_time_records`.
- The task list has a server retention limit that the API does not publish.
  The binding sets `task_retention`, and a window that starts before it reports
  `retention_limited`. Every task window reports `complete: false` with
  `retention_limited`. Task history is not a backup history.
- The adapter bounds the nodes of one read, the guests, the storages, the
  tasks, the task type text, and the total items. Each cut is visible in
  `omitted` or `truncated`. A null or absent data list is an error.

## OPNsense

The adapter reads four fixed GET routes of OPNsense 26.7.11:

- `GET /api/core/firmware/status` returns the stored firmware status. A GET
  never runs the probe. The adapter reads `status`, `status_reboot`,
  `needs_reboot`, `product.product_version`, and `product.product_check`.
- `GET /api/routes/gateway/status` returns the gateway list with `status`,
  `delay`, `loss`, and `stddev`.
- `GET /api/interfaces/overview/interfacesInfo` returns the recordset of
  interfaces with `identifier`, `status`, and `enabled`.
- `GET /api/core/service/search` returns the recordset of services with `id`,
  `running`, and `locked`.

The binding names the gateways, interfaces, and services to read. An empty list
reads no object of that kind. A listed object that the response omits is an
explicit missing item with `attributes.found: false` and
`freshness: missing`. The read reports `complete: false` with
`unmatched_binding`.

The firmware `status` word is `none`, `error`, `update`, or `upgrade`. The word
`none` has two meanings. With `product.product_check` null, the adapter reports
`state: no_check` and severity `unknown`, because no version check has run.
An empty `product.product_check` list has the same result. With another value,
it reports `state: none` and severity `info`. An `update` or `upgrade` state, and
an `error` state, have severity `warning`. Another word gives `state: unknown`
and severity `unknown`. The firmware state comes from the last stored check. The
adapter cannot read the age of that check, so
`attributes.firmware_check_age_unknown` is `true`.

A gateway state is `none`, `force_down`, `down`, `delay`, `loss`, `delay+loss`,
or `unknown`. `down` and `force_down` have severity `error`. `delay`, `loss`,
and `delay+loss` have severity `warning`. The adapter reads `delay_ms`,
`loss_percent`, and `stddev_ms` only from a value with a known unit. A `~`
value is unknown. OPNsense also sends `none` for a gateway that it does not
monitor. A `none` state without a measurement thus has severity `unknown`.
With a delay or loss measurement, it has severity `info`.

An interface state is `up`, `not_up`, or `unknown`. A `not_up` interface has
severity `warning`, or `info` if the configuration disables it. A service with
`running` equal to 1 is `running` with severity `info`. A service with `running`
equal to 0 is `not_reported_running` with severity `unknown` and
`attributes.reported_running: false`; a zero does not prove that the service is
stopped.

The adapter drops addresses, MAC addresses, descriptions, routes, gateway
monitor, firmware mirror, and licence data. It emits closed state words,
configured object names, and bounded numeric values. A gateway, interface, or
service identifier becomes a keyed opaque `source_id`. Each response holds
configuration data, so the adapter stores no response in the source cache.
Current state uses `observed_at` equal to the collection time, with the
collection-derived time quality. A past window answers `unsupported_history`.

The adapter never calls `/api/core/system/status`, a log route, or a route that
needs `POST`. A route that fails marks the read partial and keeps the items of
the other routes. This rule includes HTTP 403, because OPNsense grants a
privilege for each page. If no route answers, the read fails. HTTP 401, a
local request limit, and the end of the time budget stop the later routes. The
adapter compares all the rows with the binding, then bounds the items of one
read. Each cut reports `truncated`. A list with fewer rows than its `total`, or
with a row that does not decode, never reports a missing object. The adapter
drops a version text above 64 characters. The API key is the basic-auth user
name and the secret is the password. Neither appears in an output, an error, or
a log.

## Grafana

The Grafana adapter reads annotation events from `GET /api/annotations` only.
It is unverified against a live Grafana instance. The field names follow
Grafana v13.4.0. The adapter has this behavior:

- The binding must name tags or one dashboard UID. A binding without a scope
  fails configuration validation. The adapter sends every named tag and lets
  Grafana keep annotations with all tags. It sends `type` when the binding sets
  it. The scope comes from the configuration only; an MCP argument never changes
  the scope.
- The adapter sends `from` and `to` in epoch milliseconds, an explicit `limit`
  (default 100, maximum 200), and the bearer service account token. It reads one
  page. A page with `limit` records reports `truncated`, because more records can
  follow.
- The time window is capped at `max_window` (default 168h, 1m through 720h). A
  wider window is clamped to its end and reports `truncated`. A region annotation
  whose `time` is before the window and whose `timeEnd` is inside the window is
  evidence. An annotation outside the window is not an invalid record and does
  not count as a discard.
- Each annotation is an `event` item. `observed_at` is `time`. A valid `timeEnd`
  gives the `time_end` attribute. A zero or absent `timeEnd` gives no attribute.
  A `timeEnd` before `time` sets `time_end_invalid: true` and keeps the event
  time. An annotation without a valid `id` or `time` is invalid and makes the
  read partial with `partial_invalid_records`.
- Alert annotations carry `new_state` and `prev_state` with the exact words of
  the source, such as `Alerting` or `NoData (NoData)`. These items state the
  history of a state change, never the current alert state:
  `history_only: true`, and the summary says `not current state`. The adapter
  maps `Normal` to `info`, `Alerting`, `Pending` and `Recovering` to `warning`,
  `Error` to `error`, and `NoData` to `unknown`. An unknown or absent state word
  is not healthy and gives `unknown` with `alert_state_known: false`.
- The adapter always drops user, login, e-mail, avatar, `data`, and the dashboard
  and panel ids. Tags attribute holds only the tags
  that the binding names. Annotation text is opt-in with `include_text`, is
  bounded to 512 characters, and passes the redaction engine. A cut sets
  `truncated` on the item.
- Grafana filters annotations by dashboard permission and gives no error. An
  empty array can thus mean a denied dashboard scope. The adapter cannot tell the
  two cases apart, so it reports `empty_result` with `complete: false`. A list
  with records can also miss the annotations of a denied dashboard.
- The kind serves `incident_context` only. It has no current state, so
  `service_status` reports the kind as skipped.
- Responses hold user fields and free text. The adapter stores no response in
  the source cache. It redacts a removed credential and keeps the response body
  out of an error.

## Tailscale

The Tailscale adapter reads device state and key expiry from the control API.
It is unverified against a live tailnet. The API has no version, so the field
names follow `tailscale-client-go-v2` v2.13.0. The adapter has this behavior:

- The source `base_url` ends with `/api/v2`. The adapter sends one
  `GET /tailnet/{tailnet}/devices` request for each read, which is
  `GET /api/v2/tailnet/{tailnet}/devices` on the default host. It sends no
  `fields` query value, so the API returns the default fields. It never sends
  `fields=all` and never sends a write request.
- The `tailnet` key names the tailnet or uses `-` for the default tailnet of
  the credential. The adapter filters the returned list locally to the device
  identifiers in `devices`. A named device that the complete list does not
  hold gives an explicit missing item with `attributes.found: false`,
  severity `unknown`, and `freshness: missing`. The read reports
  `complete: false` with `unmatched_binding`. When the list has an unreadable
  record, the adapter cannot prove that a device is absent. It then gives no
  missing item and reports `partial_invalid_records`.
- The adapter drops every identity and free-text field: name, hostname,
  addresses, user, tags, node key, machine key, serial numbers, endpoints,
  distro, and client version. The item holds the configured device
  identifier, closed state words, closed key-expiry words, parsed timestamps,
  `attributes.os` from a closed set, and `attributes.source_time_known: false`.
  The source id is a keyed opaque identifier of the configured device.
- One binding reads a snapshot. The evidence kind is `resource_state`.
  `observed_at` is the collection time of the response and `retrieved_at` is
  the read time. A past incident window reports `unsupported_history` and
  sends no request. The local Tailscale API is out of scope.
- `connectedToControl: true` gives `state: control_connected`. A false value
  gives `state: control_disconnected` with severity `error`. An absent value
  gives `state: unknown`. A control connection does not prove that another host
  can reach the device. `lastSeen` is the attribute `last_seen` only, and it
  never changes the state. The vendor example shows it on a connected device.
  An invalid value gives `last_seen_invalid: true` instead.
- Key expiry comes only from `expires` and `keyExpiryDisabled`. The adapter
  reports `key_expiry` as `future`, `expired`, `disabled`, or `unknown`.
  `keyExpiryDisabled: true` gives `disabled` and no duration. A future value
  gives `expires_at` and `expires_in_seconds`. A past value gives `expired`
  with severity `warning`. Absent, empty, null, zero, or invalid values give
  `unknown`. An unaccepted `authorized: false` gives severity `warning`;
  `updateAvailable` and `isExternal` are attributes only. An item has the first
  severity that applies: `error`, `warning`, `unknown`, then `info`. An unknown
  key expiry thus gives `unknown` to a connected device.
- The response body holds the personal data of the whole tailnet, so the
  adapter reads each response with the source cache disabled. The adapter
  compares all the device records with the binding, then bounds the items of
  one read by the local budget. A binding above the budget reports
  `local_truncated: true`, `truncated: true`, and
  `complete: false`. An invalid record beside valid records is discarded and
  counted; a null or absent `devices` member is an error, not an empty tailnet.

## UniFi Network

The UniFi Network adapter reads the current device state of one local console
through the official Network integration API 11.1.61. It is unverified against a
live console. The upstream document lists two servers. The cloud connector host
is refused. The adapter reads a local console only and has this behavior:

- The source `base_url` is the local console address with the
  `/proxy/network/integration` prefix and no API version suffix. The source
  uses `scheme: header` with `X-API-KEY` and reads the value from `token_env`
  or `token_file`. The key has full controller authority and has no read-only
  role. The documentation states that limit.
- Each read resolves the site name or internal reference against `GET /v1/sites`
  on every call. The site id never stays in configuration, because a console
  re-provision changes it. A configured site that a complete site list does not
  hold gives an explicit missing item with `attributes.found: false`, severity
  `unknown`, and `freshness: missing`.
- An internal reference and a device id are unique, so they win over a name. A
  name of two sites or of two devices gives one item with `state: ambiguous`,
  severity `unknown`, and a partial read. Configure the internal reference or the
  device id then. When the site list is incomplete, a site that a name selects
  gives no missing item for a device, because another site can have that name.
- The adapter walks every page of `GET /v1/sites/{siteId}/devices` with
  `limit=200`, compares every record with the binding device names or ids, and
  then bounds the items of the read by the local budget. A configured device
  that a complete device list does not hold gives an explicit missing item. A
  lost later page or an inconsistent page makes the read partial and never
  produces a missing item.
- The adapter maps the device `state` enum to closed words: `online`,
  `offline`, `pending_adoption`, `updating`, `getting_ready`, `adopting`,
  `deleting`, `connection_interrupted`, `isolated`, and
  `u5g_incorrect_topology`. Unknown text gives `unknown` with severity
  `unknown`. `ONLINE` is the last state that the controller knows.
- The adapter reads `GET /v1/sites/{siteId}/devices/{deviceId}/statistics/latest`
  for each named device only. `attributes.last_heartbeat` contains
  `lastHeartbeatAt`. The adapter compares the heartbeat age with the interval from
  `lastHeartbeatAt` to `nextHeartbeatAt`. A status `online` and a heartbeat
  older than twice that interval is contradictory data and gives severity
  `unknown`. A failed statistics read keeps the device item, sets
  `heartbeat_status: unknown`, and makes the read partial with reason
  `partial_fetch`. HTTP 403 on one route keeps the evidence of the others.
- The connected client count is opt-in with `client_count: true`. The adapter
  reads `GET /v1/sites/{siteId}/clients` with `limit=0` and `offset=0`, checks
  that the page holds no client record and echoes `limit=0`, and emits the
  `totalCount` as one aggregate item with `attributes.client_count`. No client
  record or client field reaches the evidence.
- The adapter drops MAC address, IP address, model serial, device id, site id,
  device name, and site name from the item. The item holds the configured
  selector through a keyed opaque source id, closed state words, firmware and
  application version text under the redaction engine and a 64-rune bound, and
  numeric statistics. It sends every read with the source cache disabled,
  because the response holds network identifiers.
- One binding reads a snapshot. The evidence kind is `resource_state`. A past
  incident window reports `unsupported_history` and sends no request. The
  adapter never sends a write request and never calls the cloud connector host.

## OpenSearch

The OpenSearch adapter is unverified against a live cluster. The field names
follow OpenSearch 3.10.1. The binding can declare the product `opensearch` or
`elasticsearch`. The default is `opensearch`, and a configuration without the key
keeps its present output. The adapter has this behavior:

- It reads `GET /` first and refuses a server that proves it is another
  product. With `product: opensearch` the root document must report
  `version.distribution: opensearch`. With `product: elasticsearch` the root
  document must report the tagline `You Know, for Search`, a version number, and
  no `version.distribution` other than `elasticsearch`
  (`MainResponse.java:80` at 8.15.0 and `:81` at 9.6.0). The error names the
  declared product and carries no response content.
- Elasticsearch support covers 8.15.0 through 9.6.0, the range that the three
  routes were read against. A release outside the range keeps its read and
  reports `partial`. The Elasticsearch row is unverified: no live record
  exists. Authentication is `basic` only. An API key needs the Authorization
  `ApiKey` scheme, which the configuration does not support yet.
- It reads `GET /_cluster/health` with `level=cluster` and a server timeout of
  one second. Status `green` is `info`, `yellow` is `warning`, and `red` is
  `error`. Another status is `unknown` and makes the read partial. A response
  without a status gives no item and a partial read. A health request that times
  out on the server answers HTTP 408. The read is then an error and gives no
  state.
- With an index list in the binding, it also sends one
  `GET /{indices}/_search`. The query, the time field, and the `_source` field
  list come from the binding only. The adapter adds the time window to the
  query. The binding `size` is the largest page. A smaller tool limit or evidence
  limit makes the page smaller. The request asks for one more record to find a
  cut. `fields` must contain the
  time field and the message field. A dotted field name matches a dotted key and
  nested objects.
- `max_window` accepts `1m` through `168h` and defaults to `24h`. A wider window
  is clamped to its end and reports `truncated`.
- The time field must hold an RFC 3339 text with a zone or an epoch in
  milliseconds. The adapter discards and counts a record with another time.
- Severity comes from the configured `severity_field` first. The adapter then
  reads an allowlisted `level` or `severity` field, then a small list of common
  names: `log.level`, `log_level`, `loglevel`, `severity_text`, `levelname`, and
  `@level`. It reads a name only when the binding allowlists that exact name.
  A dotted name matches a dotted key, nested objects, and an array of objects.
  The walk reads at most 16 elements of one array and stops after 6 levels. A
  value outside those bounds, two values that disagree, or a value that is not a
  known severity gives `unknown`. `attributes.severity_source` is `field` for
  one of these reads. `attributes.severity_field` names the path from the
  common list or from the binding. The two present names `level` and `severity`
  keep their present output and state no path. Without a severity field, the
  adapter reads a bounded `level=` field, then the text.
- It sends no request body, no scroll request, and no `source` parameter.
- A failed shard, a search without a shard, a search timeout, an early end, or a
  total that is only a lower bound makes the read incomplete. After an early end
  (`terminate_after`), the records are possibly not the newest ones. The read
  then reports `truncated: true`.
- It is a log source of `search_logs` when the binding names an index list. The
  tool sends the same fixed search and returns the `log_line` items only, not
  the cluster health item. The `text` and `regex` arguments filter one
  page of the binding `size` locally, on the redacted message and before the
  line cut, so they never reach the server. The `limit` argument then counts the
  matching lines. A filtered source is incomplete when the search has more hits
  than the page, or an unknown total. A binding without an index list is not a
  log source.
- Use a credential with the `cluster_monitor` privilege, and with read access to
  the bound indices only.

## Uptime Kuma

The Uptime Kuma adapter reads endpoint check state from one public status page.
It is unverified against a live instance. Field names follow Uptime Kuma
2.5.13. The adapter has this behavior:

- The source `base_url` is the Uptime Kuma origin. For each read the adapter
  sends two `GET` requests: `/api/status-page/{slug}` first, then
  `/api/status-page/heartbeat/{slug}`. It sends no Socket.IO stream, no
  `/metrics` route, no badge, and no write request. A status page route returns
  404 for an unknown slug; the adapter treats a non-200 status of the first
  route as an error and never reads an incident text field. When only the
  heartbeat route fails, the read is partial, and `service_status` gives each
  matched monitor an item with `state: unknown` and `route_failed: true`. An
  authentication failure is always an error.
- The `slug` key is a safe lowercase page slug. The `monitors` list names
  published monitor ids or monitor names. The adapter matches every configured
  entry against the complete `publicGroupList` before it bounds the items. A
  named monitor that is absent gives an explicit missing item with
  `attributes.found: false`, severity `unknown`, and `freshness: missing`; the
  read reports `complete: false` with `unmatched_binding`. A named monitor with
  an empty heartbeat list gives an item with `state: no_heartbeat`, severity
  `unknown`, and reports `empty_result` with complete coverage. A missing
  heartbeat never reports `down`. A name that two monitors have gives an item
  with `state: ambiguous` and a partial read. Configure the monitor id then.
  These explicit items are in `service_status` only. `incident_context` reports
  the same loss in the source status, without an item.
- The public status page is the default read mode and needs no credential. A
  deployment may put the page behind a reverse proxy with HTTP basic
  authentication or a static header. Configure the matching `basic` or
  `header` auth scheme on the source. The credential is not a Uptime Kuma login
  and the adapter never uses `/login` or Socket.IO.
- Status numbers map from the tag: `0` is `down` with severity `error`, `1` is
  `up` with severity `info`, `2` is `pending` with severity `warning`, and `3`
  is `maintenance` with severity `info`. Another number is `unknown`. The
  adapter keeps `source_status`, and `ping_ms` when the ping is a number. It
  drops every URL, monitor name that the binding does not name, group, tag, and
  incident field. The public `msg` field is always empty at the tag and never
  enters an item. The `source_id` is a keyed opaque identifier of the upstream
  monitor id.
- The public heartbeat `time` is naive UTC text with the format
  `YYYY-MM-DD HH:mm:ss.SSS`. A MariaDB database gives no milliseconds. The
  adapter parses both in UTC and reports `source_time_known: true` and
  `source_zone_known: true`. A record with an invalid status or time is
  discarded and counted. An invalid ping does not discard its record. A snapshot
  selects the latest valid heartbeat. A window reports the heartbeats inside
  it, marks `attributes.change` on a state change, and sets the window bounds.
- The server keeps at most 100 heartbeats for each monitor in the heartbeat
  query and gives no total. When the oldest returned heartbeat of a monitor is
  later than the window start, the read reports `retention_limited: true` and
  `complete: false`. The adapter bounds the items of one read by the local
  budget, counts discarded records, and makes the read incomplete on a failed
  heartbeat route, a missing monitor, a discarded record, or a bound. Both
  responses hold configuration and monitor data, so each read sends no source
  cache header.

## Scrutiny

The Scrutiny adapter reads the current disk summary and the database health
state. It is unverified against a live server. The behavior follows Scrutiny
v0.11.0. The adapter has this behavior:

- The source `base_url` is the server root, or the value of
  `web.listen.basepath`. The adapter sends `GET /api/summary` and
  `GET /api/health` for each read. It sends no query value, no history route,
  no device detail route, and no write request.
- The binding names each disk by `scrutiny_uuid`, the key of the summary map.
  The collector derives it as UUIDv5 over the namespace, model name, serial
  number, and WWN (`collector/pkg/detect/scrutiny_uuid.go`). It is the only
  non-empty map key, and it separates disks that share a WWN. A binding by WWN
  would need a scan of all records, and an empty or differently formatted WWN
  would lose the disk. A label gives a readable `source_id`; without a label
  the source id is a keyed opaque identifier. The adapter never emits the
  upstream map key, serial number, WWN, device path, host identifier, model,
  or label of the device. It emits only configured labels, closed state words,
  true or false flags, bounded numbers, and parsed timestamps.
- The adapter matches all records of the map, sorts the map keys to count
  discards stably, and keeps the disks with the highest severity when the
  binding exceeds the local item budget. It then emits the configured disks in
  binding order. A disk in the binding that the summary does not hold gives an
  explicit missing item with
  `attributes.state: missing`, `attributes.found: false`, severity `unknown`,
  and `freshness: missing`. The read reports `complete: false` with
  `unmatched_binding`. Each invalid record of the summary is discarded and
  counted, also for a disk outside the binding; the read reports
  `complete: false` with `partial_invalid_records`. A disk in the binding with
  an invalid record gives an item with `state: unknown`. A binding above
  the local item budget reports `truncated: true` and `complete: false`.
- `device_status` is a bit mask. Bit 1 gives `failed_smart: true` and bit 2
  gives `failed_scrutiny: true`; either bit gives `state: failed` with
  severity `error`, also without a sample. Bit 8 is the passed override; alone
  it gives `state: override` with severity `warning`. Any other bit sets
  `unknown_status_bits: true`. Without a failure bit, it gives `state:
  unknown` with severity `unknown`. An archived disk gives `state: archived`
  with severity `info`, also with a failure bit. `failed_smart` and
  `failed_scrutiny` then still show the failure.
- An item is `resource_state` with `attributes.temperature_c` and
  `attributes.power_on_hours` when the sample holds positive values. The
  server omits a zero value. When no failure bit is set, a missing `smart`
  member or a missing or zero collector date gives `state: unknown`, not
  healthy. `observed_at` is `collector_date` when it is a valid sample time,
  with `source_time_known: true`. Otherwise `observed_at` is the collection
  time with `source_time_known: false`.
- `stale_after` sets the collector-date threshold from `1m` through `720h`.
  The default is `24h`. An older sample gives `state: stale` with severity
  `warning`, `collector_stale: true`, and `collector_age_seconds`. A future
  collector date gives `state: unknown` with severity `warning` and
  `collector_date_future: true`. Neither case looks healthy. An archived,
  failed, unknown, or override state stays, and only the attributes then show
  the old or future date.
- The summary response holds serial numbers, device paths, and host
  identifiers, so the adapter reads each response with the source cache
  disabled. The health route has no version or error object. A health 500
  holds raw driver text in `error`; the adapter never reports that text. A
  failed health route keeps the valid disk items and marks the read
  `complete: false` with `partial_fetch`. A summary HTTP 500 or `success:
  false` is an error whose message holds no response body. Scrutiny has no
  authentication, so bind it to loopback or an authenticating read-only proxy.
- One binding reads a snapshot for `service_status` and for
  `incident_context`. The evidence kind is `resource_state`.
- Scrutiny collects a disk state once a day. A window that contains the current
  time is the usual incident read. It returns one item for each configured
  disk, whatever the collection date. `observed_at` stays the collector date,
  also when that date is before the window start, and the attributes give the
  collector date and its age. A sample older than `stale_after` stays `stale`.
- A window that ends in the past returns only the disks whose collector date
  lies in the window. It reports `unsupported_history` and `complete` false,
  because the summary holds the last sample only. A disk without a collector
  date is no evidence for a past window. A window that starts after the current
  time returns no item.
- A host or dependency-group timeline includes the disk items of each member,
  also when a sample is older than the window start. The temperature history
  route and the device detail route are out of scope. The `failed_crons` API is
  not offered.

## Gotify

The Gotify adapter reads stored notifications for one configured application.
It is unverified against a live server. The field names follow the Gotify
server source at tag `v3.2.0`. Every read uses `httpx.WithoutStore`, because a
message body holds notification text. The adapter has this behavior:

- The adapter sends only `GET /application/{id}/message` with the `limit` and
  `since` query parameters. The configuration supplies the application id. The
  adapter never calls `GET /application`, because the response body of that
  route holds application tokens. It sends no write request and never follows
  the `next` URL of a response.
- The auth scheme is `header` with `X-Gotify-Key` or `bearer`. Use a dedicated
  client token. Gotify has no token scopes, so a client token can also delete
  messages. An application token can only send messages and does not read.
- HTTP 404 for the configured application is an explicit source outcome with
  reason `unmatched_binding`. The server gives the same answer for an absent
  application and for an application of another user. HTTP 401 and 403 give `authentication_failed`.
  Another status gives `upstream_error`. A failure after the first page keeps
  the validated records and reports `partial_fetch`.
- The adapter requests `limit=200` on every page and reads at most five pages.
  It takes the cursor only from an integer `paging.since` value and builds the
  next request itself. An empty page with a cursor, a cursor that does not go
  down, or a cursor that does not name the last valid message id of the page
  gives `pagination_unverified`. A page body without a usable `paging` object
  gives `partial_fetch`. The page budget gives `truncated` and
  `complete: false`. A repeated message id across or within pages gives
  `pagination_overlap`.
- The server orders the records by id descending (`ORDER BY messages.id
  desc`), so a clock change can put an older date after a newer id. The walk
  stops when the oldest date of a page is before the window start. That stop
  gives `unknown_history_coverage` and `complete: false`, because one early
  date does not prove that no later message exists. The adapter drops records
  outside the window. A `since` value that is not lower than the previous
  cursor, or a record id that is not lower than the cursor, is not trusted.
- The evidence kind is `notification`. `observed_at` contains the message
  `date` that the server stored, and `retrieved_at` contains the read time. A
  record with a missing id, a different `appid`, a missing message, or an
  invalid date is discarded and counted. A missing or invalid date also
  counts in `unknown_time_records`; collection time is never a substitute.
  A discarded record gives `partial_invalid_records`.
- The adapter always drops `extras`. No tool argument can select the
  application or a route. The title and the message body stay out of the
  evidence unless the binding sets `include_title: true` or
  `include_message: true`. Text that reaches the evidence goes through
  control-character removal, redaction, instruction-like text neutralization,
  and a byte bound of `limits.max_log_line_bytes`. A cut gives
  `truncated: true` on the item.
- The priority is an integer without an upstream bound. The adapter maps 3 and
  lower to `info`, 4 to 8 to `warning`, and 9 and higher to `error`. A missing
  priority gives severity `unknown` and `attributes.priority_valid: false`, and
  no `priority` attribute. The sender selects the priority. The summary states
  the priority, or the title and the body when the binding opts in.
- A message proves that the server stored it. It does not prove delivery or
  display on a client. Messages can be deleted from the server, so an empty
  window does not prove that no notification existed. Without a binding
  `retention`, every window reports `retention_limited: true` and
  `complete: false`. With a `retention`, only a window that starts before
  `now - retention` does. A window inside the retention can report
  `complete: true`. The operator states this value, because the adapter cannot
  read a retention from the server. A more specific loss replaces the reason.
- The server has no health route with a stable coverage meaning for this
  adapter, so Gotify provides `incident_context` only. It is not part of
  `search_logs`, and `service_status` reports it as `skipped`.
