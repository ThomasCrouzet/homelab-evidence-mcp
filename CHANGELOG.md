# Changelog

This file records project changes. Its format uses
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and
[Semantic Versioning](https://semver.org/).

## [Unreleased]

### Added

- Add a release SBOM and a reproducible build gate. The verify job of the
  release workflow runs `scripts/check-reproducible-build.sh`, which rebuilds
  the five targets with a fresh build cache and fails when any byte differs
  from the shipped build. `go run ./cmd/sbom` writes an SPDX 2.3 document,
  `sbom.spdx.json`, that names the exact source revision, the five release
  binaries with their targets, the two license files, and every Go module of
  the build, read from the build information inside the binaries. The document
  holds no content hash, because the signing job changes the macOS bytes after
  it is generated. The checksum job adds the document to the final set, so
  `SHA256SUMS` covers it. The generator refuses a dist directory with a missing
  or extra file, a binary whose embedded target disagrees with its file name,
  binaries that disagree on their module list or toolchain, and a build stamped
  from a dirty tree or from another revision. It copies no local path, no
  credential, and no build server identity into the document. The release
  verification page explains how to verify the SBOM, the checksums, and the
  attestations together.
- Add an explicit public schema version and a versioned schema bundle.
  `evidence_capabilities` reports the public schema version as
  `schema_version`, independent of the project version. `make schema-bundle`
  writes the configuration schema and every tool input and output schema to
  `schemas/v2/`, with a manifest that records the schema version, the
  SHA-256 hash of each file, and the deprecation list. The file
  `released.sha256` records the digest of each schema file. The generator
  writes it only in a version directory that holds no other file, refuses a
  non-empty directory without it, and never rewrites it. A test refuses a
  change of a recorded file under an unchanged schema version, and a second
  test pins the digest of `released.sha256` itself. A test in
  `internal/schemabundle` fails when the committed bundle differs from the
  code. Stdio tests validate the wire responses of a base
  session and of a host session against the published bundle files and
  check that the advertised schemas are the published files. The
  documentation checks in `internal/docscheck` validate the manifest, the
  deprecation policy pages, and the bundle directory that the release pages
  name. Each page of the documentation site carries a preview banner that
  states it can describe unreleased behavior, and a blank line separates
  the banner from the page body.
- Correct the schema bundle and its documentation. The release pages
  state that each release tag carries the bundle only from the next release,
  because the earlier tags predate it. The deprecation check requires the
  field and its removal version on one line, so a policy example alone does
  not satisfy it. A test ties each deprecation entry to a `deprecated: true`
  marker of the published schemas and refuses a marker without an entry. The
  schema bundle generator finds the repository root from the working
  directory, so a run under `GOFLAGS=-trimpath` works. The schema files keep
  sorted keys through a canonical serialization, so a library upgrade that
  reorders keys leaves the bundle unchanged. The preview banner of the
  release status page carries no link to itself.
- Add secret-canary and trust-marker regression tests. The canary tests
  inject synthetic values through each authentication scheme, each adapter,
  the mTLS key material, the transition journal, and the prompt arguments,
  then search the text content, the structured content, the audit records,
  and the log output of at least one tool call for each value, and the prompt
  messages for the prompt argument. The trust-marker tests check that
  `untrusted` and `redactions_applied` survive the evidence cache read, the
  cache eviction boundary, the compaction, the response byte budget trim, and
  the cursor pages, in the struct and in the wire text the host reads, and
  that a replayed cursor returns the same redacted page. A documentation rule
  refuses a claim of guaranteed prompt-injection prevention in the pages and
  in the prompt messages. The rule joins the wrapped lines of a paragraph
  before it splits the sentences. It decides each sentence alone. It allows
  an explicit negative form only when the form attaches to the claim word
  that the claim pattern matched.
- Add offline memory load tests and document `GOMEMLIMIT`. `make test-load`
  runs load tests with local fixtures and synthetic data. The scenarios cover
  many source instances, a host scope at the configured member limit, and a
  response at the maximum byte budget. The suite covers the
  source-cache-enabled and the source-cache-disabled path. The tests assert
  deterministic correctness and no memory threshold, so CI keeps no flaky
  memory gate. Set `HEM_LOAD_REPORT_DIR` to an external
  directory to write one JSON report per scenario. The command refuses a report
  directory inside the repository before it creates anything. The report
  records the Go version, the platform, the configuration, and the fixture
  shape. It records the source revision, the tracked diff and working tree
  identity hashes, and the race build flag. It records the soft memory limit
  in force as `gomemlimit_bytes` and the GC parallelism as `gomaxprocs`. It
  records the journal bounds as `journal_max_entries` and `journal_max_bytes`.
  It records the peak heap, the peak RSS, the GC activity, and the peak
  goroutine count. The field `rss_source` records `none`, `failed`, or the RSS
  read method name. The peak fields cover the whole test process during the
  scenario window. The report also records the baseline values from before the
  window: heap alloc, heap sys, RSS, and goroutine count. The fields
  `heap_alloc_delta_bytes`, `heap_sys_delta_bytes`, `rss_delta_bytes`, and
  `goroutines_delta` subtract the baseline from the peak. A delta is
  attributable to the scenario. The goroutine fields exclude the sampler
  goroutine itself. The GC fields name their
  basis: `num_gc_delta` and `gc_pause_total_delta_ms` count one scenario, and
  `gc_cpu_fraction_since_start` counts since the process start. The outcome
  records the reading count as `readings` and reports `no_readings` when a
  bundle has no reading, because an empty list must not look healthy. The field
  `result` takes `pass`, `fail`, or `no_readings`. It
  records `selection_truncated` and `delivery_complete` from the bundle, so
  the report names the limit that omitted items. The load tests run in
  `make test`, `make test-quick`, `make coverage`, `make test-load`, and CI.
  The report stays outside the repository and holds no raw evidence. The
  operations page states that `GOMEMLIMIT` is a Go runtime target, not a hard
  RSS ceiling, and explains how to set and interpret it. It names the
  `runtime_metrics` field of `evidence_capabilities` as the source of the heap
  and GC numbers. See `docs/operations.md` and `docs/development.md`.
- Add an optional in-memory transition journal for snapshot sources.
  `limits.journal_max_entries` enables it; the default `0` disables it.
  `limits.journal_max_bytes` bounds its serialized entries and defaults to 1
  MiB when enabled. The journal records observed state changes of items that
  an adapter marks as a current snapshot, such as a Docker container state or
  a Beszel system status. An observed absence of a snapshot object, reported
  with `found: false`, is its own recorded state. Each entry states
  `first_observed_at` and `last_observed_at`. A repeated state extends one
  entry. An observed change closes the old entry at its last real observation
  and opens a new one. The journal keys one object on the binding that the
  read covers, not on the display name of the item, so an observed absence
  closes the open entry of that binding. The `source_id` of an entry stays
  the display identity of the observation that opened it, and an observation
  whose display identity is empty still records an entry. The journal infers
  no transition for a period that the process did not observe, and an
  observation that reports a time before `started_at` records nothing. A
  source cache hit, a coalesced wait, a mixed cached read, and a canceled or
  failed read record no transition. Two services can bind one source. A
  second concurrent read of that source waits for the in-flight response, so
  its cache state is mixed and only one of the two reads records.
  `service_status` carries a `journal` section with `started_at`, the coverage
  start of the entries, the retained entries of the service,
  `omitted_entries` for the entries that the response byte budget trimmed, and
  `evicted_entries` for the entries that the journal bounds evicted. A
  response omits the section while it holds no entry and no eviction count of
  the service. The section reads its start time, the entries, and the
  eviction count under one lock. The budget trims the oldest journal entries
  before it trims items, also when the cursor fields of a truncated response
  join the measured payload, and it keeps the largest suffix of entries that
  fits the budget. When the entry list is empty and the section floor still
  exceeds the budget, the response drops the whole section, so a journal trim
  omits no retrieved item and leaves `delivery_complete`, `truncated`, and
  `byte_budget_truncated` unchanged. Each entry reports its redaction count
  in `redactions_applied` and the summary truncation of the journal pass in
  `truncated`. The journal starts empty at process start, evicts the entry
  with the earliest `first_observed_at` first when its bounds fill, and
  disappears on exit. It is not persistent history and it does not identify a
  cause. A restart clears it and moves `started_at`. `evidence_capabilities`
  reports the journal stats and the `journal_max_entries` limit, and the
  `journal_max_bytes` limit only while the journal is enabled, so every
  reported limit value round-trips into a configuration. Its features list
  names `transition_journal` while the journal is enabled.
- Add signed cursors for truncated evidence results. `service_status`,
  `incident_context`, `search_logs`, and `failed_crons` state `has_more: true`
  and carry a `next_cursor` when item selection or the byte budget omits
  retained items. Pass the cursor as the `cursor` argument of the same tool to
  read the next page. A cursor reads no upstream source: it returns a slice of
  the omitted items from a process-local page store. Each cursor binds to the
  tool, scope, window, filters, limits, and configuration revision with a
  process-local HMAC. A forged or expired cursor fails with `invalid_cursor`
  or `cursor_expired` before any upstream request. A cursor presented with
  other window, filter, or limit arguments keeps the original query and ignores
  them. The page store keeps one entry for 5 minutes and bounds the store to 64
  entries. The page bound derives from the retained item count. A page fails
  with `response_budget_exceeded` when one item plus the source metadata
  exceeds the byte budget. Every cursor page states `has_more` and keeps the
  source outcomes and the coverage flags of the original call, including
  `omitted_sources` and `byte_budget_truncated`. A page trim defers items to a
  later page and drops nothing, so it raises no `byte_budget_truncated` flag
  and adds no loss warning. An empty `cursor` argument counts as no cursor, and
  the call runs the original query again. A page reports
  the items that remain omitted after that page, and the first page counts
  every omitted item. An `incident_context` page keeps the loss warnings of
  the original call and rebuilds its stale evidence warnings from the items of
  the page. Pages follow the deterministic evidence order. Every page
  measures its own payload against the byte budget, so no page exceeds
  `byte_budget`. In a configuration with hosts or groups, a `service_id` call of
  `incident_context` paginates, and a host or group call refuses a `cursor`
  argument with `invalid_arguments`. A response without omitted items omits both
  fields and keeps its previous byte size. See `docs/tools.md`.
- Add the opt-in `version_route` source setting. `--doctor` sends a GET
  request to that fixed path for each source that sets it, and reports the
  parsed upstream version in the human and JSON output as
  `upstream_version`. The source retry policy applies, so one run sends up to
  `retry.max_attempts` requests. The request uses the same locked client,
  registered destination, and credential headers as the adapter reads of the
  source, and the existing source limits and the per-source timeout bound it.
  The read bypasses the source cache. A source without the setting sends no
  version request. The check is additional information: it does not change
  the source status, the report completeness, or the exit code. Errors use
  the source outcome vocabulary and stay redacted. A reported version string
  is not a live verification; only a sanitized verification record supports a
  live claim. See `docs/doctor.md`.
- Expose process-local runtime metrics in `evidence_capabilities` under
  `runtime_metrics`. The counters cover upstream latency, queue wait, retries,
  timeouts, budget rejections, decoded bytes, truncated items, redaction work,
  compaction work, and Go heap and GC statistics. They use logical source names
  only, have bounded cardinality, and never leave the process. No telemetry or
  external metrics destination is added. See `docs/tools.md`.
- Make `limits.max_concurrent_sources` configurable within 1 through 64. The
  default of 8 keeps the historical behavior. The value bounds the collection
  goroutines of one tool call or doctor run. See `docs/source-limits.md`.
- Add non-blocking limit recommendations to `--doctor`. Each recommendation
  names its measured input from the runtime metrics. The doctor measures the
  wait of each service from the run start to its pickup by a worker. The
  queue-wait recommendation fires when the average measured wait reaches 50 ms
  and the service count exceeds `limits.max_concurrent_sources`. The
  recommendations never change the configuration and never affect the exit
  code. See `docs/doctor.md`.
- Add freshness profiles and per-source cache TTL overrides. The
  configuration accepts `limits.freshness_profile` with the values `fast`,
  `normal`, and `slow`, and a per-source `freshness_profile` override. The
  `normal` profile keeps the original thresholds of 2 and 15 minutes, so an
  existing configuration keeps its effective values. The server recomputes
  the time-based categories with the effective thresholds of each source
  against `retrieved_at`, so a cache hit never marks an old observation as
  `live`. The recomputation covers an `unknown` category only when the
  `normal` profile also gives `unknown` for the item, which is the future
  tolerance case, so a wider profile tolerance applies. Any other `unknown`
  or `missing` category stays as the adapter set it under every profile. A
  source can also set `cache_ttl` from `0s` through `5m` to override
  `limits.source_cache_ttl` for that source only. The global value is a
  default, not a cap. An absent value inherits the global TTL. A present
  `freshness_profile` or `cache_ttl` that is empty, null, or not a string is
  rejected. `evidence_capabilities` reports the effective global thresholds
  and the effective per-source profile, numeric thresholds, and cache TTL.
  See `docs/evidence-model.md` and `docs/source-limits.md`.
- Add the offline `--lint` and `--migrate` commands. `--lint` warns about
  valid but risky configuration choices with stable codes: a broad CIDR, an
  unsuitable cache TTL, an unbound source, a duplicate destination, a stated
  retention below the largest incident window, and a retry budget above the
  per-source timeout. The cache TTL warning covers the global
  `limits.source_cache_ttl` and an explicit per-source `cache_ttl` above 1m.
  The retention warning covers the loki, prometheus,
  kubernetes, gotify, and home_assistant bindings. For home_assistant the
  bound is the smaller of the binding `max_window` and
  `limits.max_incident_window`. It exits `0` without warnings, `1` with
  warnings or on an output fault, and `2` on an error. `--json` gives a
  machine-readable report. `--migrate` explains the current schema form of a
  configuration file and keeps every `_env` and `_file` reference unresolved.
  The dry-run mode changes no file and prints a no-changes line when the
  migration edits no value. The migration re-emits the document, so it
  renormalizes blank lines, the document marker, and flow mapping spacing.
  With `--output` it writes the migrated document with the rules of `--init`.
  `--migrate` refuses `--json`, an existing file without `--force`, a
  `--force` without an `--output`, an explicitly empty `--output`, and a
  control character in the output path. Both commands send no upstream request
  and resolve no credential. See `docs/configuration.md`.
- Add `make test-adapter KIND=<kind>` for a fast per-adapter test run. The
  command runs the package tests of one adapter, its conformance cases, and
  the stdio tests that configure a source of the kind. The executable E2E
  runner accepts `HEM_E2E_KIND` to select one kind. An unknown kind exits 2
  before any build, with the list of valid kinds. The command does not
  replace `make test`.
- Add a NUT UPS evidence profile for the `metrics` adapter. The profile
  documents one fixed `GET /metrics` exporter pattern and a starting family
  and label allowlist for battery, runtime, load, and UPS status samples.
  Synthetic fixtures cover a normal, a low-battery, an unavailable, and a
  malformed page. See `docs/sources/metrics.md`.
- Add a ZFS storage evidence profile for the `metrics` adapter. The profile
  documents one fixed `GET /metrics` exporter pattern and a starting family
  and label allowlist for pool health, capacity, scrub state, and vdev error
  samples. Synthetic fixtures cover a healthy, a degraded, an offline, and a
  scrubbing pool, and a malformed page. See `docs/sources/metrics.md`.
- Add three static investigation prompts: `investigate_service`,
  `triage_failed_crons`, and `explain_coverage_gaps`. A client that supports
  prompts can discover them with `prompts/list` and call them with
  `prompts/get` over stdio. A client without prompt support keeps the existing
  tool behavior. Each prompt returns static text that requires the client to
  inspect source outcomes, their reasons, warnings, freshness, omission
  fields, and coverage fields before a conclusion, and to keep partial
  coverage and missing data visible. A source with `complete: true` and
  `coverage_unknown: true` proves no interval, and an `empty_result` is not
  health. The texts contain no destination, credential, service topology, or
  evidence payload, and they never interpolate a caller argument. The prompts
  do not replace host-side prompt-injection defenses. See `docs/tools.md` and
  `docs/mcp-hosts.md`.
- Enforce a versioned attribute schema for each source kind and evidence kind.
  The server omits undocumented attribute keys and wrong value shapes at
  collection, before the evidence cache, and counts the omissions in the new
  `attributes_omitted` item field. The count never names a key or a value. A
  source kind or evidence kind without a schema fails closed. Cache reads and
  compaction keep the same decisions. See `docs/attribute-schemas.md`.
- Add a documentation site with search, built from `docs/`.
- Add `covered_start`, `covered_end`, `coverage_unknown`, and `coverage_reason`
  to source outcomes. They state the part of the requested window that each
  source proves it observed. A partial or empty read reports unknown coverage
  and never proves health. See `docs/evidence-model.md`.
- Add an optional `retention` field to the Loki binding. It states the
  operator-known retention span of the Loki server. See `docs/sources/loki.md`.
- Add optional per-source `client_cert_file` and `client_key_file` keys for
  mTLS. The binary refuses a symbolic link and an unsafe key file permission at
  startup, and it keeps the pair on a dedicated client of that source. TLS
  server verification stays active. See `docs/authentication.md`.
- Add an incident scenario gallery to the offline demo. The `-scenario` flag
  selects one of five local scenarios: a full disk, a failed backup, a DNS
  outage, clock skew, and a hostile log line. `-scenario list` shows the
  names. Each scenario runs without credentials or network access. A test
  compares the output of each scenario with a golden file and checks the
  printed fields against the tool schemas. See `docs/scenario-gallery.md`.
- Expose bounded references to the uncertain cross-source order comparisons in
  `uncertain_order_refs`. Each entry names the positions of two items in the
  `items` array whose relative order is uncertain. The positions follow the
  deterministic sort order, not the random opaque item identifiers. The list
  names every uncertain comparison in timeline order and holds at most 32
  entries. `uncertain_order_refs_truncated` marks a longer list. The display
  order is not a causal order. See `docs/evidence-model.md`.
- Add the decision record for issue #292. It evaluates a per-source circuit
  breaker with runtime metrics from local fixtures, and it decides not to
  implement one now. The existing rate, concurrency, timeout, retry, and
  cache bounds already limit the measured cost of a failing source. See
  `docs/circuit-breaker-decision.md` and `docs/source-limits.md`.
- Add live verification records for ten adapters against release v0.4.0, for
  issue #262. Each record on `docs/verification-records.md` names the release,
  the adapter source, the upstream version, the read method and endpoints, the
  credential scope, and the sanitized transcript that stays outside the
  repository. The checks ran the checksum-verified published v0.4.0 binary
  against disposable services with synthetic data and generated credentials on
  a loopback binding. Each record compares the evidence items with the raw
  upstream response, and the checks covered a wrong credential and a stopped
  service for gatus, loki, healthchecks, beszel, prometheus, ntfy,
  alertmanager, uptimekuma, scrutiny, and gotify. Nine of the ten checks used
  the documented minimum credential scope of their source page. The gotify
  check used the client token alone, without the documented reverse proxy
  rule, and its record states the scope that ran. No adapter defect was
  found. One upstream behavior is now documented: a wrong Beszel token answers
  HTTP 200 with an empty list, because PocketBase resolves an unsatisfied list
  rule as a filter, so the adapter reports `unmatched_binding` with
  `complete: false`. The
  compatibility rows of the ten adapters in `docs/upstream-fixtures.md` now
  claim `live-verified` and name their record, and the offline replays stay as
  proof. The `internal/docscheck` tests follow the new rows: the
  unsupported-claim cases move to a row that stays unverified, and the
  release-order walk updates the records page with the release.
- Add live verification records for seven more adapters against release
  v0.4.0, for issues #262, #239, #245, and #251. The records VR-0011 through
  VR-0017 on `docs/verification-records.md` cover metrics (node_exporter
  v1.13.1), adguardhome (AdGuard Home v1.0.3), grafana (Grafana v13.4.0),
  homeassistant (Home Assistant Core 2026.12.3), docker (Docker Engine
  29.10.2, API v1.57), kubernetes (k3s v1.36.8+k3s1), and opensearch
  (OpenSearch 3.10.1). Each check ran the checksum-verified published v0.4.0
  binary against a disposable service with generated credentials on a
  loopback binding. The services ran on the host or in one disposable Lima
  VM. The services held synthetic data, and each check read the real values
  of its service. The metrics check read the real counters of the host
  through a disposable node_exporter. Each record compares the evidence items
  with the raw upstream response, and each check covered a wrong credential
  and a stopped service. Six of the seven checks used the documented
  credential scope of their source page. The kubernetes scope is the Role
  example of its source page, which adds the optional `get` on `replicasets`
  to the `list` on `pods` and `events`. The grafana check used a wider scope
  than the documented minimum, and its record states the scope that ran. No
  adapter defect was found. The
  Tailscale row keeps its written reason: the check needs a tailnet account,
  which is a personal account that the campaign cannot create. The
  compatibility rows of the seven adapters in `docs/upstream-fixtures.md` now
  claim `live-verified` and name their record. The `internal/docscheck`
  unsupported-claim cases now use the Proxmox row, which stays unverified.
  The grafana fixtures now cover the empty result and the malformed payload,
  and the replay test of the grafana package reads them.
- Add the schema bundle and documentation links to the release notes, with a
  publish gate. The verify job of the release workflow appends two links to
  the release notes. The links name the immutable schema bundle and the
  documentation at the release tag. The job writes the links to a file that
  travels with the notes. The publish job reads the body of the draft
  release. It refuses to publish when the body does not name both links. The
  job also refuses a tag that holds no schema bundle directory. The release
  checklist keeps a confirmation step for the maintainer.

### Changed

- Correct the canary tests and the prompt-claim rule after a review. The mTLS
  test requires the bearer token in its fixture, and the rejecting
  configuration carries the same token. The canary case of a tool applies the
  change of every read that the tool drives. A new test expires a real cursor
  and searches the error outputs for the canaries and the cursor value. The
  prompt test searches the prompt descriptions. The prompt-claim rule refuses
  more claim forms, and a bare negative word excuses a claim only when it
  attaches to the claim word. The rule scans the hand-written site page.
- Correct the prompt-claim rule and the regression tests after a second
  review. The rule joins the wrapped lines of a paragraph before it splits
  the sentences. A claim that a line break hides stays visible, and a wrapped
  disclaimer stays valid. A negative form excuses a claim only when it
  attaches to the claim word that the claim pattern matched. Only an article,
  an auxiliary, or an adverb can sit between them. The new claim forms are a
  protection that names hardening, a leading no with a modal verb, and a
  claim of no effect. The compaction test requires one keeper per byte budget
  above its floor. The journal test compares the entry counts of two reads of
  one state. The canary file header states what the positive controls prove.
  SECURITY.md names the service id as the field that the audit record holds.
- Shorten the README. Move its details to the tool reference, the configuration
  reference, and the installation, operations, and development pages.
- Give each source its own page with a configuration example, the narrowest
  access, and the limits. A test loads each example.
- Correct the README, the security policy, and the guides against the code of
  version 0.4.0.
- Clamp the proven `covered_end` of a windowed read to the latest read time of
  the matched records. A requested end in the future cannot become a proven
  coverage end.
- A windowed Loki read of a binding without `retention` now reports
  `complete: false` with `unknown_history_coverage`. A window that starts
  before the stated retention reports `retention_limited`. This changes the
  wire result of every existing Loki deployment.
- Reduce hot-path allocations in the redaction engine. The secret-key checks
  fold case without an allocation. `SanitizeControl` returns clean text
  without a copy. On an Apple M4 with go1.26.12, `make bench` measures the
  change against a recorded baseline. The baseline is revision d080834, the
  parent commit of the optimization. Both sides run the same benchmark file.
  Allocations per operation fall on every benchmark, and bytes per operation
  fall with them. The long UTF-8 input falls from 1656 to about 424
  allocations, and from about 275 KB to 189 KB. The 64 exact rules fall from
  1906 to 7 allocations, and from about 246 KB to 149 KB. Many regular
  expressions fall from 2293 to about 347 allocations, and from about 268 KB
  to 170 KB. Overlapping matches fall from 3223 to about 1622 allocations,
  and from about 343 KB to 268 KB. The ordinary input falls from 1973 to
  about 801 allocations, and from about 295 KB to 211 KB. The dense input
  falls from 2231 to about 2228 allocations, and from about 377 KB to 327 KB.
  The short field falls from 7 to 6 allocations, and from 1017 B to 550 B.
  The short clean field falls from 5 to 4 allocations, and from 681 B to
  601 B. The Loki line falls from 66 to 20 allocations, and from about 8.5 KB
  to 5.4 KB. The timing columns vary under load, so this entry records the
  allocation columns only.
- Add the redaction benchmarks to `make bench`. They cover long UTF-8 input,
  many exact rules, many regular expressions, overlapping matches, and short
  fields.
- Add benchmarks for the byte-budget trimming of `incident_context` to
  `make bench`. They cover the compact and the default selection, service and
  host scopes, small byte budgets, and the cache-hit and cache-miss reads of
  the source cache. The trim benchmarks run 1000 items against a 16384-byte
  response budget. Each runs three rows: log lines of 200 bytes, of the
  default 2048 bytes of `limits.max_log_line_bytes`, and of its maximum of
  16384 bytes. On an Apple M4 with go1.26.12, `make bench` records one
  compact call at about 43 ms, 108 ms, and 772 ms for the three rows. The
  slowest default row takes about 615 ms. The compact calls allocate about
  26 MB, 109 MB, and 846 MB per row. The slowest row stays near one second
  per call, below the default total timeout of 10 s. The configuration bounds
  the item count at 1000 and the line size at 16384 bytes, so the trimming
  code stays unchanged. The fixed-point byte accounting and the selection
  rules keep their exact behavior.
- Add tests for the digit growth of `byte_size`, for equal timestamps in the
  compact selection, and for the omitted source report of a trimmed response.
- State the missing live record on the Proxmox VE, Proxmox Backup Server,
  OPNsense, and UniFi Network source pages. Each page names the upstream
  version and the access that a sanitized live record needs. No read has run
  against a real appliance, and the pages make no live claim. The record
  format stays in `docs/verification-records.md`.

### Fixed

- Correct the schema bundle documentation and the bundle command. The
  deprecation policy pages state that a deprecation entry needs a new public
  schema version, because its required `deprecated: true` marker changes a
  recorded schema file, and the recorded digests never move. The tool output
  schema page states that the bundle publishes every tool input and output
  schema and the configuration schema, and that the attribute schemas keep
  their own version. The attribute schema page names the attribute schema
  version explicitly. `make schema-bundle` stops with the version-bump
  message before any write when a recorded schema file changed, so it never
  writes a version directory that disagrees with `released.sha256`. A test
  compares the generated bundle with the recorded digests, and documentation
  checks refuse the replaced claim forms and require the corrected
  statements.
- Do not read an unreadable Home Assistant history or logbook answer as an
  empty history. An HTML page, an empty body, or JSON of another shape is now a
  failed route. A real empty array keeps its meaning.
- Do not name an item from a null answer of the AdGuard Home status and
  statistics routes or of the OPNsense firmware route. A null or empty answer is
  now a failed route.
- Count the evidence items that a response limit removes in `truncated_items`
  for `incident_context`, in the service call and in the host or group scope
  call. The counter now matches the `omitted_items` of the same response. This
  holds in compact mode and for the items that the `max_items` selection
  removes, not only for the byte budget. A compaction that fails the response
  budget records no compaction work.
- Skip the queue wait of a scope read that the ended call context cut short.
  The counter measures the waits that the concurrency bound causes, not the
  aborted ones.
- Correct the limit recommendations of `--doctor`. The timeout recommendation
  names every limit that can end a read, because the counter counts each
  cause. The queue-wait target clamps at 64, the largest accepted
  `max_concurrent_sources` value. The new `raise_tool_budget` recommendation
  covers tool call budget refusals, which the per-source rows did not cover.
- Correct the documentation of the runtime metrics. `decoded_bytes` counts
  response body bytes after decompression. The heap and GC statistics are not
  the process RSS. `docs/source-limits.md` states that a wait behind a source
  in-flight ceiling runs inside the HTTP client and stays outside the queue
  wait counter. `README.md` names the runtime metrics of
  `evidence_capabilities`, and `docs/configuration-example.md` documents
  `limits.max_concurrent_sources`.
- Correct the NUT UPS evidence profile. The setup paragraph now names
  `--nut.vars_enable`, because the default list of nut_exporter v3.3.0 omits
  `battery.charge.low`, `battery.runtime`, and `battery.runtime.low`, so the
  default setup never exports three of the six documented families. The page
  states that a family the exporter does not export stays absent with no
  warning. Both profile examples now use `http://`, because neither exporter
  serves TLS by default. The fixtures carry the complete pool and vdev state
  sets that the ZFS exporter writes, and the input voltage family uses the
  name `network_ups_tools_input_voltage` that the NUT exporter writes. The
  profile allowlists move to `internal/adapters/metrics/profiles.go` as the
  single source of truth. New tests compare the documented allowlists with
  the profile allowlists, check that each documented family occurs in a
  fixture, and replay both profiles through the stdio executable.
- Count a Home Assistant entity in `omitted` when its logbook response is above
  the byte limit. The read was already partial, but the count did not show the
  entity.
- State unknown coverage for a windowed read that serves a current snapshot.
  The read does not enumerate the requested window, so a source date on its
  records proves no part of it. Only a collection-derived instant proves.
- Give the cause of a partial read priority over `missing_timestamps` in
  `coverage_reason`, as `docs/evidence-model.md` states.
- Report `coverage_unknown` with `empty_result` for a complete read that names
  an empty result, even when a placeholder item carries a collection-derived
  time. The placeholder states the absence of records, not an observed instant.
- Drop a full source outcome when the byte budget cannot hold the source
  metadata of a service response, as the scope path already does. The response
  fails closed only when even the empty bundle exceeds the budget.
- Add the duration pattern to the `retention` field of the Loki binding in
  `config.schema.json`. Its description states the 1h through 8760h range,
  which the binary enforces.
- Evaluate the Loki retention verdict at the collection time of the read. A
  source cache hit keeps the verdict of the original collection, so two
  identical calls report the same coverage facts.
- Evaluate the Prometheus and Kubernetes retention verdict at the collection
  time of the read, as the Loki read already does. A source cache hit keeps
  the verdict of the original collection for these kinds too.
- Count a source with unknown coverage as incomplete in the aggregate
  factual summary, so an empty result never looks healthy in the summary text.
- Give `retention_limited` priority over `missing_timestamps` for a snapshot
  window read whose records carry no usable time, as `docs/evidence-model.md`
  states.
- Name the dropped source outcomes in the byte budget warning when the trim
  drops no item.
- Show the full permitted keys list of a configuration block in a startup
  error. The operator-facing message cut the list at 300 runes, which hid keys
  such as `auth`.
- Correct the OPNsense `check_run` attribute rule. The adapter emits a
  boolean that the server derives from the check date of the response. The
  schema declared a string, so the allowlist omitted the key on each firmware
  item and counted a false omission. The rule and its table now declare a
  derived boolean. The conformance suite refuses a normal read whose item
  omits an attribute.
- Name the coverage fields and the `reason` field in the three investigation
  prompt texts. A source with `complete: true` and `coverage_unknown: true`
  proves no interval, and an `empty_result` is not health. The prompt tests
  and the interop check now require the coverage phrases, so an omission
  fails a test.
- Tighten the duration pattern of the Loki `retention` field in
  `config.schema.json`. The pattern now refuses a leading minus sign and a
  bare zero, which the binary already refuses. A pattern cannot bound the sum
  of the duration components, so the description keeps the 1h through 8760h
  range, and a parity test documents the remaining gaps between the schema
  and the binary.
- Clarify the coverage documentation. `docs/evidence-model.md` names
  `incident_context` as the tool that drops a source outcome under the byte
  budget, and states that the aggregate summary counts a `distinct_instants`
  source as incomplete. The development guides state that the conformance
  rule keeps the declared executable test of each kind in a fast per-adapter
  run.
- Allowlist two synthetic fixture values in the secret scan config. The scan
  reads the added lines of every commit in its range. The values that earlier
  commits added to two test files stay visible to it, so a later commit cannot
  clear them. The new `.gitleaks.toml` extends the default config. Each
  allowlist names one value, only in its own test file, and only for the
  generic-api-key rule. Every other value, file, and rule keeps the full
  default scan.
- Count every omitted retained line in the `omitted_items` counter of
  `search_logs`. The fair share of two log sources omitted lines that the
  counter did not count, so a first response could state `omitted_items: 0`
  next to `has_more: true` while the page store held the omitted lines. The
  counter now starts from the collected lines, and the byte loop and the
  cursor fixpoint keep it equal to the stored omission set. A cursor test
  with two log sources drains every omitted line.
- State the page trim policy of cursor pagination. A page delivers the next
  prefix of the omitted items in the deterministic evidence order, and a page
  trim defers the newest items of that prefix to a later page instead of
  dropping them. A page is not a new selection, so the severity-first and
  per-source drop rules of a fresh call do not apply to it. `docs/tools.md`,
  `docs/incident-context.md`, and the page handlers state the policy, and a
  test pins the deferral of the newest item.
- List the cursor error reasons in `docs/tool-output-schemas.md`. The closed
  set there omitted `invalid_cursor`, `cursor_expired`, and
  `cursor_page_limit`, which `docs/tools.md` already listed and the server
  emits. The reason test now checks the cursor reasons against the documented
  set.
- Correct the recovery advice for a page that fails with
  `response_budget_exceeded`. The items that remain on that page stay
  unretrievable through the query, and a repeated original query rebuilds the
  same pages and fails at the same page. `docs/tools.md` now states this and
  names a narrower window, lower limits, and `max_incident_response_bytes` as
  the recovery.
- Name the tools that carry `truncated` on a cursor page. `search_logs` has no
  `truncated` field, so the last-page sentence in `docs/tools.md` now names
  `service_status`, `incident_context`, and `failed_crons`, and states that
  `search_logs` reports the loss through `delivery_complete`,
  `byte_budget_truncated`, `omitted_items`, and its source outcomes.
- Describe the returned items in the zero-severity sentence of the
  `factual_summary`. The sentence claimed that the collected set has no
  error-severity items, but it counts only the items of one response, and
  every cursor page repeated the claim. The sentence now describes the
  returned items.
- Apply `total_timeout` to cursor pages. The page branch of the four
  paginated tools returned before the timeout of the call, so a page could
  run outside the bound that `docs/incident-context.md` states for the whole
  call. The timeout now starts before the cursor branch, and a test refuses a
  page under a zero total timeout.
- Drive capacity eviction of the page store through a tool call in a test. A
  cursor whose entry was evicted by later calls fails with `cursor_expired`
  without an upstream request, and a newer cursor still serves its page.
- Serve a cursor page when the call omits the scope id. The cursor
  descriptions told the client that the other arguments are ignored, and the
  input schemas of `failed_crons` and of a scoped `incident_context` require no
  field, but the page handlers rebuilt the scope from the caller argument and
  refused a cursor-only call with `invalid_cursor` or with the host or group
  message. The verified payload now names the scope when the caller omits it,
  and a caller scope that differs from the signed scope stays refused. The
  audit event of the page names the service of the payload. The host or group
  refusal applies only when `host_id` or `group_id` is set, so a call without a
  cursor and without a scope keeps the scope selection error. The five cursor
  descriptions, the three prompt texts, `docs/tools.md`, and
  `docs/incident-context.md` state the scope rule. Tests cover a cursor-only
  `failed_crons` page and a cursor-only `incident_context` page in a scoped
  configuration.
- Bound the page store by bytes. The store bounded its entries to 64 and their
  lifetime to 5 minutes, but each entry held the omitted items of one call
  without a byte bound, so 64 truncated calls could reserve far more memory
  than the evidence cache budget. The store now measures the serialized size of
  each entry, bounds its total to 8 MiB, and evicts the oldest entry like the
  entry count. An entry larger than the bound is not stored: the first response
  drops the cursor fields and keeps the omission counters, like the byte budget
  fallback. Tests cover the eviction and the refusal through a tool call.
- Refuse an oversized cursor before it is decoded. The store scanned and
  decoded the whole argument before the HMAC check, so an oversized argument
  cost two large allocations. A cursor above 1024 characters now fails with
  `invalid_cursor` before any allocation. A test verifies that the longest
  legitimate cursor stays below the bound and that an oversized argument reads
  no upstream source.
- Report `invalid_cursor` for a cursor whose signed store identifier is empty.
  The validation mapped a missing store entry to `cursor_expired`, although no
  call path signs an empty identifier. The empty identifier now fails as
  invalid, and a test signs one through the store.
- Paginate the global scope of `failed_crons` in a test. Every page call in the
  cursor tests repeated `service_id`, and no test drained the global chain. A
  test now drains the global scope through cursor-only calls and refuses a
  `service_id` presented with a global cursor.
- State the two counter bases of a `search_logs` page. A page restates
  `item_count` for the items of the page, while its timestamp counters keep the
  counts of the original call, and no document stated both bases for a page.
  `docs/tools.md`, `docs/tool-output-schemas.md`, and `docs/evidence-model.md`
  now state them, and a test pins the bases.
- Name the cursor fields in the tool descriptions. Only the input field text
  named the cursor, so a client that read the tool list saw no hint of
  pagination. The descriptions of the four paginated tools now tell the client
  to pass `next_cursor` as the cursor argument when `has_more` is true, and a
  test checks the mention.
- Correct the Uptime Kuma coverage statement in `docs/upstream-fixtures.md`.
  The row said that every source reports `retention_limited`, but the adapter
  sets the flag only in a window read, when the oldest returned heartbeat is
  later than the window start. A snapshot read reports the latest heartbeat
  and sets no retention flag. The row now states the window condition. The
  Tailscale row now gives the written reason that issue #262 accepts: the
  check needs a tailnet account, which is a personal account. Each source page
  of the ten live-verified adapters now names its verification record.
- Correct the Gotify retention statement in `docs/upstream-fixtures.md` and
  the live record statement in `IMPROVEMENTS.md`. The Gotify row said that
  every source reports `retention_limited: true`. The adapter sets the flag
  only when the binding states no `retention` or when the window starts before
  `now - retention`. `TestWindowRetentionRule` holds that behavior, and the
  row now states the condition, as `docs/sources/gotify.md` already does.
  `IMPROVEMENTS.md` said that no live-verified combination is recorded. Ten
  adapters have a complete record for release v0.4.0 on
  `docs/verification-records.md`, and the page now states that count.
- Correct the Gotify credential scope statement in `docs/upstream-fixtures.md`
  and in record VR-0010 of `docs/verification-records.md`. Both passages said
  that the non-admin user is the narrowest scope. Gotify has no token scopes,
  so a client token can also delete messages. `docs/sources/gotify.md` states
  that the narrowest scope is a reverse proxy rule that permits `GET` on
  `/application/{id}/message` only. The live check used the client token alone
  and no proxy. Both passages now state the proxy rule and the credential that
  the check used.
- Correct the live record basis in `docs/verification-records.md` and
  `docs/upstream-fixtures.md`. The records page said that the opt-in live lane
  can produce the material for a record. The fixtures page made a run of that
  lane a precondition of a live claim. The lane builds the binary of the
  working tree and runs only `--validate` and `--doctor --json`, so it produces
  no evidence item. The records page now states the procedure that produced the
  ten records. A maintainer ran the published release binary against a
  disposable service and added each sanitized record by hand. The fixtures page
  now states that a live claim needs a complete record on the records page, and
  keeps the lane as a diagnostic.
- Correct the ntfy coverage statement in `docs/upstream-fixtures.md` and
  `docs/evidence-model.md`. Both pages said that every source reports
  `retention_limited`. The evidence reads do, but the doctor clears the flag
  for a healthy binding, as `docs/doctor.md` states. Both pages now scope the
  claim to the evidence reads and name the doctor exception.
- Correct the result lines of records VR-0001, VR-0005, VR-0006, and VR-0010
  in `docs/verification-records.md`. VR-0005 assigned an item to the rules
  route. A rule whose health is ok produces no item, and the check compared
  that read by presence. VR-0001 did not name the `security.basic`
  configuration of its wrong-credential check. VR-0006 and VR-0010 reported
  pass for the only evidence read of each source, and that read reported
  `retention_limited` with `complete` false. Each result line now states what
  its transcript records.
- Correct the verification limit statement in `docs/authentication.md`. The
  page implied that a record proves each vendor scheme it names. VR-0001
  exercised basic auth only with a wrong password, and VR-0002, VR-0004, and
  VR-0006 name no scheme. The page now states that a record proves only the
  scheme and the scope that it names.
- Correct the live-coverage statements after a review. The live records of
  this branch added seven matrix rows. They made the count of live-verified
  adapters on `docs/api-compatibility.md` stale. The count was correct when
  the page stated it. `docs/platforms.md` stated that no adapter holds
  live verification. Both pages now state the rule and name no count. A new
  `internal/docscheck` rule refuses a coverage claim that the matrix count
  contradicts, and a test keeps each source page equal to the level of its
  matrix row. The source pages of metrics, docker, kubernetes, adguardhome,
  and homeassistant now state their live record. The grafana and opensearch
  rows now state the level of their offline proof. The records page names the
  appliance adapters that have no record, and states that each check read the
  real values of its disposable service. The kubernetes access sentence now
  agrees with its Role example.
- Re-run the grafana and homeassistant live checks after a review and
  correct their records. VR-0014 now states the documented minimum scope
  that ran: a long-lived token of a dedicated non-admin user with the
  system-read-only group. In Home Assistant 2026.12.3 a user with no group
  cannot read entity states, and the OAuth password grant no longer exists.
  VR-0013 states why the minimum fixed role was not tested. The OSS edition
  of Grafana v13.4.0 exposes no mechanism that assigns a fixed or custom
  role to a service account, and fine-grained assignment needs Grafana
  Enterprise or Cloud. The re-run used the published v0.4.0 binary against
  disposable services on a loopback binding and compared each evidence item
  with the raw response. The Access sections of the grafana and
  home-assistant pages and the example configuration state the observed
  permission model.
- Correct the page-level guard of the live claims rule. The pattern now
  reads a bare live-verified statement and skips a match that a negation
  word precedes in the same sentence. A false live claim on the page of an
  unverified row now fails the source page test, and the mutant tests prove
  both directions.
- Correct the live-coverage rule and the page-level guard after a review.
  The coverage rule now refuses a count claim that puts the live-verified
  word before the word "adapters", such as "22 live-verified adapters", and
  a universal claim that every adapter holds live verification when the
  matrix has an unverified row. The page-level guard now reads the noun form
  "live verification", and the negation rule keeps "No live verification
  exists" out. The platforms page now states that an adapter record names no
  target, so it fills no target cell. The Added entry of this section now
  states the correct count of checks that used the documented credential
  scope.
- Correct the live-record count statement after a review. The verification
  limits of `docs/authentication.md` stated a count of live records that the
  records page had already passed. The page now states the rule and names no
  count. The coverage rule of `internal/docscheck` now refuses a count claim
  of live records that the record sections contradict. The mutant tests prove
  both directions.
- Complete the live records and their offline proof after a review. The
  records page states the exception of the metrics check in its own sentence.
  Record VR-0014 now names the group assignment command of its user recipe
  and states the inconclusive service route probe that its transcript records.
  The replay test of the homeassistant adapter reads the documented not-found
  fixture, and a new test replays the committed OpenMetrics counter unit
  vector. The two synthetic grafana fixtures carry no version in their file
  names, as the provenance file and the matrix row state.
- Correct the compatibility claim of `README.md` and the missing-record
  wording after a review. The README said that compatibility comes from
  versioned fixtures and not from live servers, but seventeen matrix rows are
  live-verified. It now states the fixture proof of every adapter and the
  live-verified rows. The four appliance pages and their matrix rows said
  that no record is possible. That wording closed the record criterion of
  issues #241, #242, #243, and #247. They now state that no record exists yet
  and that the record stays open in its issue. Record VR-0011 names its rerun
  transcript. VR-0016 states the loopback binding of its check. VR-0014
  states the inconclusive service route probe again, as its transcript
  records. The coverage rule of `internal/docscheck` now refuses a sentence
  that denies a live source. It also refuses a sentence that states that no
  record is possible on availability grounds. The unverified-adapter test
  requires one sentence that names the adapter and states its missing record.
  The mutant tests prove both directions.
- Correct the claims about the documentation at a release tag. The pages
  state that the bundle and the documentation at a tag match that source
  revision, not that release. The tag keeps the previous release in its
  release fields until its run exists.
- Refuse a schema bundle whose configurations advertise different tools. The
  generator stops when the base and the scoped configuration advertise
  different tool names, so a tool that only one configuration advertises
  cannot leave the bundle without a message.
- Name the versioned path in the bundle copy of the configuration schema.
  The copy carries the `$id` of its own directory instead of the `$id` of the
  mutable repository-root file. The public schema version is now 2, and the
  bundle directory is `schemas/v2/`. The v1 directory of this branch was
  never published, so it is replaced.
- Name the schema file in a deprecation entry. The marker check keys a
  deprecated marker by its schema file and its property name, so two files
  can deprecate properties with the same name. It refuses one file that marks
  two properties with the same name, because an entry cannot name them apart.
- Remove the SBOM file in the clean target. `make clean` removes
  `dist/sbom.spdx.json` with the other release files, so a leftover file
  cannot make the reproducible build check stop on a file set difference. A
  test reads the clean target and checks every file of the release set.
- Compare every entry in the reproducible build check. The script compares
  two empty directories as equal, and it lists every entry below the top
  directory, so a subdirectory on either side is compared. The self-test
  covers the empty and the nested cases.
- Compare the binary list of the SBOM generator with the Makefile. A test
  reads the TARGETS list of the Makefile. It refuses a target that the
  generator does not name, and a binary that the Makefile does not build.
- Correct the SBOM generator and its verification page. The generator stops
  on a release file that names no SPDX identifier. A test ties the release
  file list to the identifier list, and a test proves the refusal. The module
  check states the comparison after replacement. `go version -m` prints the
  original path of a replaced module on the `dep` line and the replacement on
  the `=>` line. The SBOM names the replacement.
- Correct the schema documentation and pin the schema version form. The
  compatibility page holds a Deprecated fields section that states that no
  field is deprecated today. The tool output page states that the scoped test
  falls back to the base files for the tools that hold no scoped file. A test
  pins the one-line form of `const SchemaVersion` that the release notes step
  reads with sed.
- Record the deferral of the release-versioned documentation site. The
  landing path still serves the default-branch pages, because the tooling of
  `main` refuses the `docs/` tree of the latest release `v0.4.0`. The scheme
  of `site/README.md` stays the plan. It becomes buildable from the first
  release tag that carries the site tooling with its own documentation.

## [0.4.0] - 2026-12-23

This release adds sixteen read-only source kinds, host and dependency-group
scopes, starting configurations, and one `auth` block for each source. It also
corrects responses that could omit a failure and redacts more secret forms. A
configuration of version 0.3.0 stays valid. Before the upgrade, read the request
limits in `Changed`: they now apply to each source.

### Added

- Add `--init <template> --output <path>` and `--list-templates`. They write a
  validated starting configuration for a container, metrics, or Proxmox stack,
  with no network request. An existing file stays unchanged without `--force`,
  and an interrupted write leaves no partial file at the output path on a file
  system with hard links. On Windows, the new file gives access to the current
  user only. See `docs/configuration-templates.md`.
- Refuse a credential that is a template placeholder: `REPLACE_ME`,
  `REPLACE-ME`, or the name of a template credential variable, with or without
  angle brackets. The error does not print the value.
- Add an optional `auth` block for each source with the `bearer`, `basic`,
  `header`, `pve_api_token`, and `pbs_api_token` schemes. Each secret comes from
  an environment variable or an owner-only file. The older token fields keep
  their behavior. See `docs/authentication.md`.
- Add request rate and in-flight limits for each source in the shared HTTP
  client. The new keys are `limits.max_concurrent_source_requests` (default 8),
  `sources.<name>.max_requests_per_minute`, and
  `sources.<name>.max_concurrent_requests`. See `docs/source-limits.md`.
- Add an opt-in `retry` block for each source, with bounded attempts, backoff,
  jitter, `Retry-After`, and total time. Retries are disabled by default.
- Add the source reasons `source_concurrency_limited` and `retry_exhausted`, and
  the `max_concurrent_source_requests` field of `evidence_capabilities`.
- Add `observed_at_quality`, `observed_at_future`, `clock_skew_seconds`, and
  `time_uncertainty_seconds` to evidence items. Only a time that the source
  supplied can report `exact`.
- Add `timestamp_quality`, timestamp counters, and a lower bound of the clock
  offset to source outcomes.
- Add `order_confidence` and `approximate_order_pairs` to `incident_context` and
  `service_status`. A gap below 5 seconds between two sources reports
  `approximate`.
- Add `--redact-test`, an offline check of the redaction rules against sanitized
  cases. It fails when a part of a listed value stays visible, and it prints rule
  positions, not matched values.
- Add `docs/adding-an-adapter.md`, the guide to add a source kind through one
  descriptor.
- Add optional `hosts` and `dependency_groups` configuration records with fixed
  member services. With a configured host or group, `incident_context` accepts
  exactly one of `service_id`, `host_id`, or `group_id`. Without them, the tool
  list, the schemas, and the results do not change.
- Add a `scope` block to a host or group response, with one row for each
  configured member: outcome, returned and omitted items, and a reference to each
  source outcome. The membership and the shared dependency are configuration, not
  observations. See `docs/incident-context.md`.
- Add `limits.max_scope_members` (default 16, range 1 through 64).
- List the hosts and the dependency groups in `list_services`, and their
  identifiers and the member limit in `evidence_capabilities`, when the
  configuration has them.
- Add the scope reasons `empty_scope`, `member_limit`, and `unresolved_member`,
  and the error reasons `unknown_host` and `unknown_group`.
- Add `docs/quickstart.md`, which goes from a safe configuration to an incident
  timeline, with a terminal recording and a troubleshooting section. A test runs
  each command of the page.
- Add a conformance suite for adapters, an example adapter, and a review checklist
  to `docs/adding-an-adapter.md`. The suite also reads each kind through a host
  scope and a dependency-group scope. Each row of the compatibility matrix states
  its level, upstream version, and evidence.
- Add the read-only `prometheus` adapter for named instant and range queries, and
  for the state and the alerts of the rules that the binding names. Annotations
  stay out of the evidence.
- Add the read-only `alertmanager` adapter for alerts and silences. The API does
  not return a resolved alert, so a missing alert is not proof of a recovery. A
  window includes an alert or a silence that started before it and was still
  active in it.
- Add the read-only `metrics` adapter for one Prometheus text 0.0.4 or OpenMetrics
  1.0 endpoint. It gives a snapshot only and reports `unsupported_history` for a
  past window.
- Add the evidence kind `alert_state`. `list_services`, `service_status`, and
  `incident_context` name a new source kind only when the configuration has a
  source of that kind. `evidence_capabilities` and the tool schemas list each kind
  of the binary.
- Add the read-only `kubernetes` adapter for the pod state and the core v1 events
  of the configured namespaces. A label selector selects the pods, and the events
  of these pods, of their owners, and of the Deployment of a ReplicaSet. The
  Deployment needs the optional `get` permission on `replicasets`, or the optional
  binding key `workloads`.
- Add the read-only `proxmox` adapter for the state of Proxmox VE nodes, and for
  the state and the tasks of the guests and storages that the binding names. A
  window includes a task that started at most 24 hours before it and ran in it.
- Add the read-only `proxmox_backup` adapter for the state of one Proxmox Backup
  Server datastore and its bounded task history. `failed_crons` also gives the
  failed tasks that ran in the window, with the same bound of 24 hours before it.
- Add the evidence kinds `event` and `resource_state`.
- Add the read-only `opnsense` adapter for the firmware state, and for the state
  of the gateways, interfaces, and services that the binding names.
- Add the read-only `adguard_home` adapter for the DNS protection state and the
  statistics. The bounded query log is off by default, and its domains and
  clients are keyed identifiers.
- Add the read-only `home_assistant` adapter for the state of the entities that
  the binding names. Bounded history and logbook reads are off by default. An
  entity that the user cannot read is an item with `denied: true`, and the other
  entities stay in the result. The binding refuses `person`, `device_tracker`,
  and `zone` entities.
- Add the read-only `tailscale` adapter for the control connection and the key
  expiry of the devices that the binding names. This state is not proof that a
  device is reachable.
- Add the read-only `unifi` adapter for the state of the UniFi Network devices that
  the binding names. The client count is off by default.
- Add the read-only `opensearch` adapter for the cluster health, and for one fixed
  search that the binding defines. The optional key `product: elasticsearch`
  selects Elasticsearch 8.15.0 through 9.6.0 with basic authentication. The
  optional key `severity_field` names the field that holds the severity.
- Read an OpenSearch or Elasticsearch binding with an index list in `search_logs`.
  The `text` and `regex` arguments filter one bounded page locally, after the
  redaction.
- Read all log sources of a service in `search_logs`. With two or more log
  sources, the new `sources` field gives the outcome of each one, and a failed
  source does not hide the lines of the others.
- Add the read-only `uptime_kuma` adapter for the monitors of one public status
  page and their recent heartbeats.
- Add the read-only `scrutiny` adapter for the health of the disks that the binding
  names, in `service_status` and `incident_context`. A disk without a recent
  sample is not healthy. A window that ends in the past reports
  `unsupported_history`.
- Add the read-only `grafana` adapter for annotation events and the history of
  alert state changes. It does not give the current alert state.
- Add the read-only `gotify` adapter for the stored messages of one application.
  Titles and messages are off by default.
- Document why this GET-only server cannot read Pi-hole v6 or TrueNAS 26 and
  later. See `docs/transport-blocked-sources.md`.
- Add Caddy examples in `docs/examples/` that permit only the `GET` routes of the
  AdGuard Home, UniFi Network, Scrutiny, and OPNsense adapters. A test compares
  each route list with the requests of the adapter. See `docs/authentication.md`.

### Changed

- Apply `limits.max_source_requests_per_minute` (default 100) to every source
  kind, not only to Healthchecks. Increase `max_requests_per_minute` for a source
  that needs more requests.
- Replace the limit of eight concurrent source collections for the complete
  server with limits for each source. A saturated source no longer delays other
  sources.
- Name the `auth` block in the configuration errors for a missing Healthchecks
  token and for a `base_url` with userinfo or a query.
- Report a token that the server cannot read at startup as `source NAME auth:`
  with the cause. The redaction hid a part of the earlier message.
- Mark a Gatus result time without a zone with `source_zone_known: false`.
- Separate build, fixture, and live verification in the platform matrix. The
  tests fail when these pages stay behind a tagged release.
- Change the configuration errors for an unknown key, a duplicate key, an invalid
  source name, and an unusual header name. They give the line and the permitted
  values, and they do not repeat the text.
- Change `go run ./demo`: it builds the real binary and calls it over stdio with
  four local fixtures. It no longer shows Beszel, ntfy, `search_logs`, or a failed
  source.
- Count the redactions of a Docker or Beszel state and of a Docker name for each
  place that shows the text. `redactions_applied` can thus be higher than before.
- Trim a large response to the byte budget in few passes. The retained items do
  not change.
- List one feature word for each source kind in `evidence_capabilities.features`.
  Each word is the name of the kind.
- Use MCP Go SDK 1.9.1, `jsonschema-go` 0.4.4, and `golang.org/x/sys` 0.51.0.
- Run the Dependabot auto-merge workflow on `pull_request`. GitHub blocks
  `pull_request_target` on public repositories, so each earlier run failed at
  startup. A 0.x minor update and a pre-release update now need a manual merge.
  The workflow examines each dependency of a grouped update. One refused
  dependency keeps the full group manual.

### Fixed

- Accept a long tenant name with word segments in the `X-Scope-OrgID` header. The
  configuration check refused it as a literal secret.
- Keep a failure when a limit cuts `service_status` or `failed_crons`. The item
  limit and the byte budget kept the newest items, so a response could omit the
  only failed check and keep healthy checks. The worst severity now goes first,
  then the newest item.
- Count the items that the item limit cuts in `omitted_items` of `service_status`
  and `failed_crons`. The field counted only the byte budget.
- Read the history of a failed Healthchecks check before the history of a healthy
  one when a binding selects more checks than the history limit.
- Report `request_budget_exceeded`, not `upstream_error`, when the request limit
  refuses each Healthchecks history request.
- Count the lines that `search_logs` gives, not the lines before the byte budget,
  in `source.item_count`.
- Keep one order for concurrent snapshot items. Snapshot reads less than one
  second apart sort by source and service, so two runs give the same order.
  `order_confidence` does not change.
- Keep one order for Healthchecks checks with equal times after a server restart.
- Give the time of the current read in `retrieved_at` when the source response
  cache supplies the response. `observed_at` keeps the collection time.
- Report a healthy Loki binding with more than one available line as complete in
  `--doctor`. The diagnostic read of one line reported `truncated` before.
- Keep the fractional seconds of `last_ping` and `next_ping` for Healthchecks.
  `observed_at` does not change.
- Keep the fractional seconds of `effective_start` and `effective_end` in
  `search_logs` and `failed_crons`, and of `retrieved_at` in `service_status`.

### Security

- Redact a secret JSON field inside an escaped JSON string, at one to three
  escape levels, and an array or a number under a secret key.
- Redact a key that ends with a secret word, such as `db_password`,
  `clientSecret`, or `X-Api-Key`, and a passphrase.
- Redact the credential of the `Authorization` schemes that `SECURITY.md` lists,
  such as `Digest`, `AWS4-HMAC-SHA256`, `Token`, `ApiKey`, `OAuth`, `SharedKey`,
  and `Hawk`, and the signature of a signed URL.
- Refuse a token from `token_env` or `token_file` that contains a control
  character other than a horizontal tab. The error does not show the value.
- Redact each `auth` secret, its joined and base64 forms, and their URL-escaped
  and JSON-escaped forms.
- Remove scalar values and anchor names from YAML parse errors, because a
  misplaced secret can be one of them.
- Redact a Docker, Healthchecks, or Beszel state or name before the change to lower
  case. A credential with an upper-case letter reached the evidence in lower case.
- Remove unknown keys, invalid source names, unusual header names, and anchors
  from configuration errors, because the text can be a misplaced secret.
- Require Go 1.26.12 or later. It corrects GO-2026-7049, GO-2026-7051, and
  GO-2026-7052 in the standard library `net/http` packages.

## [0.3.0] - 2026-11-30

This is the first release with Apple-signed and notarized macOS binaries. The
release workflow now signs both macOS targets, notarizes them, and writes
`SHA256SUMS` over the signed set.

### Added

- Sign the two macOS release binaries with a Developer ID certificate, add the
  hardened runtime, and notarize them before publication. The release workflow
  runs the signing in a dedicated macOS job that holds the Apple secrets and no
  repository code.
- Add a `workflow_dispatch` trigger with a `dry_run` input. A manual run
  validates, signs, notarizes, and checksums the macOS binaries, and never
  publishes.
- Add a repository test that rejects a `secrets.` reference in a workflow shell
  line or in a job-level `env`.

### Changed

- The `verify` job no longer writes `SHA256SUMS`. A separate job writes it over
  the signed set, so the published checksums match the published bytes.
- The macOS native smoke legs run the signed binaries.

### Fixed

- Give every `gh release` command an explicit repository, so the publish job
  can create and update a release without a repository checkout.

### Security

- Require Go 1.26.11 or later so the standard library includes the
  GO-2026-6859 fix.

## [0.2.1] - 2026-11-09

This is the first published release after 0.1.3. It contains the version 0.2.0
feature set, listed in the
[0.2.0 section](https://github.com/ThomasCrouzet/homelab-evidence-mcp/blob/main/CHANGELOG.md#020---2026-11-09),
with one release-gate correction below. The 0.2.0 tag has no GitHub release.

### Fixed

- Align the native release smoke check with the documented `--validate` exit
  code `2`, so the release gate can execute the candidate binary.

## [0.2.0] - 2026-11-09

### Added

- Add deterministic fuzz targets and hostile JSON seeds for every adapter
  decoder, plus repeatable evidence, compact-envelope, and ntfy decode
  benchmarks (`make fuzz`, `make bench`).
- Add an opt-in live upstream lane (`make test-live`) that records revision,
  environment, and doctor result outside the repository.
- Add a serialized-payload byte budget to the evidence cache, with counters in
  `evidence_capabilities`. The default is 8 MiB and the maximum is 64 MiB.
- Add a versioned upstream fixture corpus with provenance, offline replay tests,
  auth-failure checks, and a compatibility matrix that distinguishes replay from
  live verification.
- Publish typed output schemas for all seven tools, keep empty collections as
  arrays, and document the compatibility policy.
- Add source coverage fields (`reason`, `complete`, truncation split,
  `discarded`, cache state and age) to every evidence result.
- Return an MCP error for a failed single-source log search, including a stable
  reason code. Valid empty searches remain successful.
- Add `--doctor` for bounded read-only source diagnostics with human and JSON
  output, stable exit codes, and binding validation.

### Changed

- Publish releases through a verified draft, add build-provenance attestations,
  and document immutable-release verification without claiming the current
  mutable release is protected.
- Keep one authoritative version in `internal/version/version.txt`, embed it for
  `go install`, and use the same Makefile build path in CI and release.
- Pin external GitHub Actions by commit, split release validation from
  publication, and verify transferred release checksums before publishing.

### Fixed

- Distinguish a Healthchecks `status_filter` mismatch from an unmatched check
  binding with `status_filter_no_match`.
- Give tag-aggregated Healthchecks checks a bounded per-check provenance token,
  and mark a check without a stable unique identity as unverified.
- Reuse one Healthchecks inventory per source for global `failed_crons`, bound
  the worker count, and add a per-source sliding request budget.
- Redact a configured service display name in `list_services` and
  `service_status` before MCP emission.
- Reject the unsupported Loki categorized-encoding header, decode gzip response
  bodies with a decoded-size limit, and skip a snapshot GET for a wholly
  historical window with `unsupported_history`.
- Replace raw YAML substring bans with parser-aware validation, so comments and
  quoted literals are allowed while unsupported tags still fail.
- Add a schema/runtime parity test for the shipped example and unknown keys.
- Extend the tracked-file privacy check to RFC1918, IPv6 ULA, private DNS, and
  the existing Tailscale patterns, with safe documentation ranges excluded.
- Make the release matrix recipe use POSIX `sh` without `pipefail`.
- Document the latest release versus `main`, the feature availability table,
  the development build path, and Healthchecks flip retention.
- Add an optional `service_id` to a per-binding source outcome, and use the
  binding and service identity as stable sort tie-breakers before opaque ids.
- Keep a concurrent-tool slot until its handler exits, including a canceled
  handler, so `max_concurrent_tools` bounds active callbacks.
- Enforce `max_tool_calls_per_minute` over a sliding minute instead of a fixed
  window that allows a boundary burst.
- Treat a Docker healthcheck `starting` state as a warning, add
  `health_readiness`, and keep runtime state separate from readiness.
- Keep valid negative Unix-nanosecond Loki timestamps and discard only
  malformed or overflowing values.
- Require a closing bracket and no trailing data for an ntfy JSON array, and
  report a malformed tail as local truncation with discarded records.
- Validate every returned Loki stream against the configured equality labels
  and discard a mismatched stream with an incomplete source outcome.
- Derive a bounded process-local Loki stream identity from the complete label
  map, so distinct streams cannot collide after label allowlisting.
- Prefer a Loki `level`/`severity` label and structured level field over
  keyword guesses, and do not report negated or zero-count phrases as errors.
- Keep the persistent audit file independent of a failed stderr writer, roll
  back a partial append, repair an incomplete final JSONL record, and take an
  exclusive Unix sidecar lock against a second process.
- Sanitize configuration and startup failures before stderr or doctor JSON,
  including token and CA file paths.
- Return exit code `2` for doctor and validate configuration or prerequisite
  failures, and emit one sanitized JSON error under `--doctor --json`.
- Resolve a Beszel system by canonical `name`/`system` across the complete
  inventory before host aliases, and report `ambiguous_binding` for a tie.
- Follow paginated Beszel alternate routes, use the oldest page collection
  time, and report mixed page age, overlapping pages, or unverified record
  identities as incomplete coverage.
- Emit explicit Beszel `cpu_percent` and `memory_percent` values, keep legacy
  values unit-unknown, and mark out-of-range samples invalid.
- Reject method, URL, representation, and conditional override headers in
  static headers and `token_header`, while keeping benign tenant headers.
- Honor upstream `Cache-Control: no-store`, `no-cache`, `max-age`, and
  `Pragma: no-cache` in the source response cache.
- Rebuild the incident `factual_summary` and item warnings from the retained
  items after compact selection, while source coverage warnings stay visible.
- Enforce the compact byte budget after the summary rebuild. A metadata-only
  overflow returns an explicit tool error instead of an oversized success.
- Add `source_complete`, `delivery_complete`, and separate selection and byte
  omission fields. Top-level `truncated` now includes source truncation.
- Select a Docker container by canonical name and exact case before aliases or
  case folding, and reject more than one matching container with
  `ambiguous_binding`.
- Add an optional Docker `api_version` source setting for explicit versioned
  Engine API read routes, with a configuration error for a duplicate version
  in `base_url`.
- Sample `retrieved_at` after the source response is decoded in all adapters,
  so a slow request cannot report retrieval before collection.
- Keep the source freshness in `source_freshness` and the cache read time in
  `cache_read_at` when `get_evidence` serves an item from memory.
- Store and return defensive copies of cached evidence attributes so caller
  mutation cannot change retained evidence or byte accounting.
- Reject conflicting `start` and `duration`, future-start windows, and
  negative limits or offsets with a stable `invalid_arguments` tool error.
- Encode Loki query bounds as RFC3339Nano, apply the half-open `[start, end)`
  window, and reject years outside the RFC3339 range before any GET.
- Check caller cancellation before local-only tool work and before the tool
  budget, and never report a canceled source callback as a successful result.
- Validate ntfy message `id`, `event`, and `topic`, reject cross-topic rows,
  collapse duplicate ids, and count invalid or undated records without losing
  valid notifications.
- Never use ntfy collection time for a message with a missing or unusable
  `time`. Such a message is not evidence and is counted in
  `unknown_time_records`.
- Report every ntfy replay as retention-limited and incomplete, including an
  empty replay, and keep complete records from an oversized body with
  `local_truncated: true`.
- Make equal-timestamp ordering use a stable source position before source
  identity and the opaque item id. ntfy same-second messages keep receipt order.
- Send Healthchecks `flips` time filters as Unix seconds, widen the exclusive
  upstream bounds, and keep the requested inclusive window locally.
- Reject an ambiguous Healthchecks `check_name` that matches more than one
  check by name or slug, and keep tag aggregation for deliberate multi-check
  bindings.
- Keep validated Healthchecks transitions when a later check returns 401 or
  403, and report query, failure, unauthorized, and missing-identity counts.
- Scope `failed_crons` without `service_id` to registered bindings and report
  `outside_registry_scope` for a configured source with no registered binding.
- Report a missing Gatus endpoint as `unmatched_binding` in every window, and
  stop an absent endpoint from looking like matched empty history.
- Count Gatus records with an invalid timestamp or no `success` field as
  `discarded`, and keep explicit failures without a status.
- Mark windowed Gatus results as retention-limited and incomplete because the
  upstream result count is bounded and memory storage loses history on restart.
- Redact complete `Cookie` and `Set-Cookie` header values instead of the first
  cookie pair only.
- Check the caller context before a source cache read or network request, and
  report a canceled source outcome instead of a successful cached collection.
- Support Healthchecks `unique_key` bindings with read-only API keys, and
  report an unmatched binding as a source error instead of an empty success.
- Resolve exact Gatus endpoint keys before compatibility aliases and report an
  ambiguous selection instead of choosing the first row.
- Treat an omitted ntfy priority as the default `3` and map explicit
  out-of-range priorities to `unknown`.
- Mark Gatus evidence with no valid source timestamp as `freshness: unknown`
  instead of presenting the collection time as a recent observation.
- Reopen the audit file after a recoverable rotation failure instead of leaving
  the writer closed until restart.
- Keep one snapshot collection time across the direct response and cache hits
  for the same upstream response.
- Reject a static header that collides with the effective authentication header
  in any letter case, and canonicalize outbound header names.
- Preserve the ntfy `X-Messages-Truncated` signal on source cache hits without
  retaining other response headers.
- Make Loki equal-timestamp order and truncation depend on stable source
  position instead of opaque evidence identifiers.

## [0.1.3] - 2026-10-23

### Fixed

- Get the newest Loki lines before the server applies its result limit.
- Use an additional Loki line to identify truncated results.
- Read multiple Beszel PocketBase pages with page and record limits.
- Read current Beszel CPU and memory fields, including zero values.
- Keep current missing Gatus endpoints out of historical timelines.
- Redact ntfy topics, configured tokens, and MCP error audit fields.
- Remove raw caller identifiers from unknown-service errors.
- Redact complete JSON credentials that contain escaped quotes.
- Apply redaction rules to the original text to prevent recursive output growth.
- Keep complete JSONL audit records together during rotation.
- Give a bounded diagnostic when an audit write fails.
- Refuse audit records that exceed the file size limit.

### Changed

- Require Go 1.26.10 and update compatible Go dependencies.
- Use MCP Go SDK 1.8.0 and current Go lint and vulnerability tools.
- Align the configuration schema with parser defaults.
- Use the same Markdown and private-address checks before CI and release builds.
- Require equal tag, source, Makefile, and changelog versions before publication.
- Use changelog entries as release notes.
- Automate routine dependency updates behind required CI checks.
- Keep test reports outside the repository and GitHub artifacts.

### Added

- Executable stdio checks for all seven MCP tools and six source adapters.
- Executable checks for cancellation, partial results, redaction, and adapter regressions.
- Repeatable E2E logs with source, fixture, environment, and binary identities.
- E2E checks of the release binary before publication.

## [0.1.2] - 2026-09-06

### Fixed

- Use Gitleaks action 3.0.0 with Node.js 24 in CI and release checks.
- Remove the Node.js 20 deprecation warning from these checks.

## [0.1.1] - 2026-09-06

### Changed

- Use consistent English in documentation, comments, and error messages.
- Add repository writing rules.
- Add Markdown checks to the Makefile and CI.
- Require golangci-lint for the local Go lint check.

## [0.1.0] - 2026-07-26

### Added

Version 0.1.0 added these features:

- A stdio MCP server with seven read-only tools.
- A canonical service registry in YAML that connects six source families.
- Gatus, Docker Engine, Loki, Healthchecks, Beszel, and ntfy adapters.
- A `GET`-only HTTP client that does not accept redirects.
- Destinations that cannot change after startup.
- An optional source response cache.
- Authentication through `token_env`, `token_file`, and `token_header`.
- A timeline with deterministic correlation and source error results.
- Built-in redaction and optional local rules.
- A temporary evidence cache for `get_evidence`.
- Concurrency, throughput, and cardinality budgets.
- The CLI options `--version`, `--validate`, `--config`, and `--log-level`.
- An optional JSONL audit file with rotation.
- A configuration JSON schema and integration examples.
- Contract tests, race detection, short fuzzing, and an end-to-end demo.
- CI and automatic dependency tracking.
- Multi-architecture binaries for `darwin/amd64`,
  `linux/{amd64,arm64}`, `darwin/arm64`, and `windows/amd64`.

### Security

Version 0.1.0 added these security and compatibility features:

- YAML validation does not accept unknown keys or multi-document files.
- Configuration cardinality limits control all global collections.
- On Unix, group and other accounts cannot access configuration and token
  files.
- Capabilities, errors, and audit events contain no secrets.
- The server redacts invalid YAML values in decode errors.
- Redaction occurs before the server truncates hostile text.
- Redaction removes the full value of Bearer and Basic credentials.
- The server uses redaction and limits for all source text attributes and
  identifiers.
- Process-local HMAC fingerprints replace secrets in cache keys.
- The source response cache has limits of 128 entries and 32 MiB.
- The evidence cache has a limit of 1,000 entries. Text has a limit of 16 KiB.
- Fan-out has a limit of eight concurrent source requests.
- The client uses result limits again.
- Historical windows do not include Docker, Healthchecks, or Beszel snapshots.
- The server does not accept absolute paths, directory traversal, fragments,
  or query strings.
- The server does not accept symbolic links for configuration, token, CA, and
  audit files.
- `tls.ca_file` adds a CA bundle to the system CAs.
- No CLI option deactivates TLS verification.
- Audit events for MCP tool calls with errors contain no secrets.
- On Unix, group and other accounts cannot access configuration and token
  files.
- On Windows, the operator must set a user-only ACL. The binary does not
  examine Windows ACLs.
- The server does not accept a symbolic link for an audit file. It sets mode
  `0600` when it opens an audit file.
- Timeline and log limits keep the most recent items.
- Gatus accepts numeric `duration` values from the Gatus API.
- Beszel collects from PocketBase `/api/collections/systems/records`.
- `evidence_cache_max: 0` deactivates the evidence cache.
