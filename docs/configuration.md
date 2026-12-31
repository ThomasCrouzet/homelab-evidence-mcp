# Configuration

`--config` selects one YAML file loaded at startup.
The parser rejects unknown keys and multiple YAML documents. An error gives the
position and the permitted keys. It does not print the unknown key or an invalid
name, because the text can be a misplaced secret.
Tokens come from the environment or files; `.env` files are not loaded.
Set only one of `token_env`, `token_file`, and `auth` per source.
`--validate` rejects an invalid configuration. `--lint` warns about risky but
valid choices. `--migrate` explains the current schema form of a file. All
three commands work offline.

## Settings and defaults

- **Registry:** `version` must be `1`. `sources` requires at least one entry.
  Each source requires `kind` and `base_url`, without defaults.
  `services` defaults to an empty registry.
- **Credentials:** Healthchecks requires `token_env`, `token_file`, or `auth`.
  Other sources use them when authentication is needed. Neither has a default.
  `token_header` defaults to `X-Api-Key` for Healthchecks and `Authorization`
  for other sources.
- **Time windows:** `limits.default_window` defaults to `1h`.
  `limits.max_incident_window` defaults to `24h`;
  `limits.max_cron_window` defaults to `168h`.
- **Volume:** `limits.max_log_lines` defaults to `100`;
  `limits.max_evidence_items` defaults to `200`.
  `limits.max_incident_response_bytes` defaults to 256 KiB and is the response
  byte budget for every evidence tool; the minimum is 8 KiB and the maximum is
  4 MiB.
- **Scopes:** `hosts` and `dependency_groups` are optional. Each member must name
  a configured service and must appear once. They add `host_id` and `group_id`
  to `incident_context`. `limits.max_scope_members` defaults
  to `16` and accepts `1` through `64`. See
  [incident-context.md](incident-context.md#scopes).
- **Timeouts:** `limits.per_source_timeout` defaults to `3s`;
  `limits.total_timeout` defaults to `10s`.
- **Source limits:** `limits.max_source_requests_per_minute` accepts `1`
  through `1000`; a missing value and `0` resolve to `100`.
  `limits.max_concurrent_source_requests` accepts `1` through `64`; a missing
  value and `0` resolve to `8`. Both bounds apply to every source kind and to
  one source instance. A source can override either value with
  `max_requests_per_minute` or `max_concurrent_requests`.
  `evidence_capabilities` reports the effective global values. The limits count
  real upstream GET requests only. A warm source cache hit and a coalesced wait
  send no request and consume no slot. See
  [source-limits.md](source-limits.md).
- **Collection concurrency:** `limits.max_concurrent_sources` accepts `1`
  through `64`; a missing value and `0` resolve to `8`. It bounds the collection
  goroutines of one tool call or doctor run. It is not a per-source limit. See
  [source-limits.md](source-limits.md).
- **Source retries:** a source `retry` block repeats a transient GET failure.
  Retries are disabled by default. `max_attempts` accepts `2` through `5`.
  Every attempt counts toward the source rate and concurrency limits. See
  [source-limits.md](source-limits.md).
- **Caches:** `limits.source_cache_ttl` defaults to `15s`; `0` disables the
  source response cache. `limits.source_cache_max_bytes` defaults to 32 MiB.
  Every source response cache in one server process shares this budget. A
  missing value and `0` use the default. Explicit values range from 64 KiB to
  256 MiB. The value counts cached response body bytes. It does not count map
  overhead, active requests, or exact process memory. A server process creates
  one App, so the budget is process-wide in production. Separate Apps do not
  share it. `limits.evidence_cache_ttl` defaults to `5m`.
  `limits.evidence_cache_max` defaults to `256`; `0` disables storage.
  `limits.evidence_cache_max_bytes` defaults to 8 MiB with a 64 MiB maximum.
  It limits the JSON payload of stored evidence, not exact process memory.
  Payload cache budgets are not exact RSS limits. The Go runtime holds heap
  spans, stack memory, and runtime structures outside the counted bytes. The
  `runtime_metrics` field of `evidence_capabilities` reports the Go heap and GC
  statistics. These numbers are not the process RSS. No configuration limit
  bounds the exact process memory. See
  [operations.md](operations.md#memory-and-gomemlimit) for `GOMEMLIMIT`.
- **Transition journal:** `limits.journal_max_entries` defaults to `0`, which
  disables the journal. Values from `1` through `1000` enable an in-memory
  journal of observed state changes for snapshot sources. `limits.journal_max_bytes`
  defaults to 1 MiB when the journal is enabled, with a 64 MiB maximum. A
  `journal_max_bytes` value without `journal_max_entries` keeps the journal
  disabled. The byte budget limits the JSON payload of the retained entries,
  not exact process memory. `evidence_capabilities` reports
  `journal_max_bytes` only while the journal is enabled, so every reported
  limit value round-trips into a configuration.
  The journal starts empty at process start and disappears on exit. See
  [evidence-model.md](evidence-model.md#transition-journal).
- **Freshness profiles:** `limits.freshness_profile` selects the global age
  thresholds for the `live`, `recent`, and `stale` categories. The accepted
  values are `fast` (30s live, 2m recent), `normal` (2m live, 15m recent,
  the default), and `slow` (15m live, 1h recent). The `normal` profile keeps
  the original thresholds, so an existing configuration keeps its effective
  values. A source can override the global profile with its own
  `freshness_profile`. A source can also override the cache TTL with
  `cache_ttl`, from `0s` through `5m`. An absent `cache_ttl` inherits
  `limits.source_cache_ttl`. A value of `0s` disables the source response
  cache for that source. A present `freshness_profile` or `cache_ttl` that is
  empty, null, or not a string is rejected. `evidence_capabilities` reports
  the effective global thresholds and the effective per-source profile,
  thresholds, and cache TTL. See
  [evidence-model.md](evidence-model.md#freshness-profiles).
- **Optional files:** `audit.file` enables audit persistence and defaults to none.
  `tls.ca_file` adds a CA bundle; its default uses only system CAs.

## Sources and services

Each source defines its API kind and base URL.
Each service maps a canonical ID to source-specific identities.
See the [YAML template](../config.example.yaml),
[schema](../config.schema.json), and
[integration example](configuration-example.md) for all settings.

`base_url` accepts only HTTP or HTTPS, without userinfo, queries, or fragments.
Path prefixes remain intact: `https://proxy.example/gatus` keeps `/gatus`
before each Gatus route.
`version_route` is an optional fixed GET path of one source. It opts the source
into the upstream version check of `--doctor`. It is empty by default, so no
version request occurs. The path must be relative. It cannot hold a query
string, a fragment, or a dot segment. See
[doctor.md](doctor.md#upstream-version-check).
Use `headers` for non-secret static headers and `token_header` for authentication.
The default `Authorization` header adds `Bearer` unless the token already
starts with `Bearer` or `Basic`.
A static `headers` name that equals the effective authentication header in any
letter case is rejected.
The server canonicalizes header names in each outbound request.

## Offline lint

`--lint` checks a valid configuration for risky operations choices. It sends no
upstream request and resolves no credential. It reads only the configuration
file. A configuration that `--validate` rejects can still lint clean, because
`--lint` resolves no credential and checks no destination. Run `--validate` as
well before you start a server.

```bash
homelab-evidence-mcp --config /path/config.yaml --lint
homelab-evidence-mcp --config /path/config.yaml --lint --json
```

The command exits `0` when it finds no warning, `1` when it finds one or more
warnings or cannot write the report, and `2` on a usage error or an invalid
configuration. It refuses `--output` and `--force` with exit code `2`. `--json`
gives a `findings` array with `code`, `path`, and `note` fields, and a
`warning_count`. An invalid configuration exits `2` with one sanitized line on
standard error, also with `--json`.

Each warning has a stable code. The report names configuration paths and
identifiers only. It never prints a configured value, a URL, or a credential.

- `broad_cidr` at `sources.<name>.allowed_cidrs[i]`: the entry is the
  unspecified network of one address family. It permits every address of that
  family and rejects every address of the other family, so the dial-time
  restriction stays active. Keep one entry for each family that the
  destination resolves to.
- `long_evidence_cache_ttl` at `limits.evidence_cache_ttl`: the TTL is longer
  than `default_window`, so a repeated call can serve evidence that predates
  the default window.
- `long_source_cache_ttl` at `limits.source_cache_ttl` or
  `sources.<name>.cache_ttl`: the TTL is longer than 1m, so a cache hit can
  serve an upstream response that is more than a minute old. The global check
  covers the sources that inherit the default. The per-source check covers an
  explicit `cache_ttl` override. An inherited TTL gets no second warning.
- `unbound_source` at `sources.<name>`: no service binding references the
  source, so no evidence tool can read it.
- `duplicate_destination` at `sources.<name>`: the source shares its `base_url`
  with an earlier source. The note names the first source.
- `retention_below_max_window` at
  `services.<id>.sources.loki.retention`,
  `services.<id>.sources.prometheus.retention`,
  `services.<id>.sources.kubernetes.event_retention`,
  `services.<id>.sources.gotify.retention`, or
  `services.<id>.sources.home_assistant.history_retention`: the stated
  retention is shorter than the largest window that a read can request, so a
  windowed read can start before the retention and report `retention_limited`.
  For `home_assistant` the largest window is the smaller of the binding
  `max_window` (24h when unstated) and `limits.max_incident_window`, because
  the adapter clamps the read to its own `max_window` first.
- `retry_budget_exceeds_source_timeout` at
  `sources.<name>.retry.total_timeout`: the retry budget is longer than
  `limits.per_source_timeout`, so the per-source timeout ends the read first.

## Dry-run migration

`--migrate` explains the current schema form of a configuration file. It sends
no upstream request and resolves no credential. It keeps every `_env` and
`_file` reference as a reference and never reads the referenced value.

```bash
homelab-evidence-mcp --config c.yaml --migrate
homelab-evidence-mcp --config c.yaml --migrate --output n.yaml
homelab-evidence-mcp --config c.yaml --migrate --output n.yaml --force
```

Without `--output`, the command prints the changes and the migrated document on
standard output. It changes no file. This is the dry-run mode. The document is
echoed as written, so a static `headers` value, an `auth.username`, and a
`client_key_file` path reach the terminal. When the
migration changes no value, the report prints a no-changes line, also when a
note entry explains a kept older form. An explicitly empty `--output` exits
`2`, the same rule as `--lint` and `--init`.

With `--output`, the command writes the migrated document to that path with
mode `0600`. It refuses an existing file unless `--force` is present. A write
fault exits `1` and keeps the old file. An existing file without `--force`
exits `2`. A `--force` without an `--output` exits `2`. A control character in
the `--output` path exits `2`. Success exits `0`. A usage error or an invalid
configuration exits `2`. The command refuses `--json`, `--init`, `--lint`,
`--validate`, `--doctor`, `--list-templates`, `--redact-test`,
`--redact-cases`, and `--redact-rules` with exit code `2`.

The configuration file version is `1`. The migration normalizes three
values to the form that the parser stores, and it explains each difference
with a stable code. It keeps every other value as written, including each
`_env` and `_file` reference, even where the parser trims the value when it
reads it:

- `kind_normalized` (change): the source `kind` gets the lowercase trimmed
  form that the parser uses.
- `base_url_normalized` (change): the `base_url` gets the trimmed form without
  a trailing slash.
- `api_version_normalized` (change): the docker `api_version` gets the trimmed
  `v`-prefixed form that the parser stores.
- `legacy_token_fields` (note): `token_env`, `token_file`, or `token_header`
  is present. The `auth` block is the current form. The migration keeps the
  reference and does not resolve it.

The migrated document parses to the same configuration as the input. Comments
and key order stay in place. The migration re-emits the document through the
YAML emitter, so it renormalizes blank lines, the leading `---` document
marker, and the spacing inside a flow mapping. Diff the output against the
input before you replace a file. Run `--validate` on a written file before you
start a server.

## Security

Destinations stay fixed after startup. Redirects are refused.
The HTTP client ignores `HTTP_PROXY` and `HTTPS_PROXY`.
Tool calls cannot supply URLs, container names, selectors, or topics.
TLS verification remains active; `tls.ca_file` adds trusted CA certificates.
A source `client_cert_file` and `client_key_file` pair presents a client
certificate to that source only. See
[authentication.md](authentication.md#client-certificates-mtls).

Use owner-only configuration and token files, with mode `0600` on Unix.
Use user-only access control lists on Windows. `--init` sets this list on the
file that it writes, and a file that you create by hand needs the same list.
The server rejects symbolic links for configuration and token files.
Log lines, notification bodies, and upstream identifiers receive redaction and
size limits. Built-in redaction remains active with optional `redact` rules.
Redaction cannot guarantee removal of every sensitive value.
Read [SECURITY.md](../SECURITY.md) for the threat model and remaining risks.
