# Configuration

`--config` selects one YAML file loaded at startup.
The parser rejects unknown keys and multiple YAML documents. An error gives the
position and the permitted keys. It does not print the unknown key or an invalid
name, because the text can be a misplaced secret.
Tokens come from the environment or files; `.env` files are not loaded.
Set only one of `token_env`, `token_file`, and `auth` per source.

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
Use `headers` for non-secret static headers and `token_header` for authentication.
The default `Authorization` header adds `Bearer` unless the token already
starts with `Bearer` or `Basic`.
A static `headers` name that equals the effective authentication header in any
letter case is rejected.
The server canonicalizes header names in each outbound request.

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
