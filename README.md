<!-- README standard: filmcraft-inspired/v4; profile: backend -->
<!-- markdownlint-configure-file
{"MD033":{"allowed_elements":["h1","p","b","a"]}}
-->

<h1 align="center">homelab-evidence-mcp</h1>

<p align="center"><b>Read-only homelab incident evidence through MCP.</b></p>

<p align="center">
  <a href="#get-started">Get started</a> ·
  <a href="#mcp-tools">Tools</a> ·
  <a href="#mcp-integration">Connect a client</a> ·
  <a href="#documentation">Docs</a>
</p>

<!-- readme:section positioning -->
## Why homelab-evidence-mcp?

For homelab operators investigating an incident, this Go binary collects
evidence from Gatus, Docker Engine, Loki, Healthchecks, Beszel, ntfy,
Prometheus, Alertmanager, metrics endpoints, Kubernetes, Proxmox VE,
Proxmox Backup Server, OPNsense, AdGuard Home, Home Assistant, Tailscale,
UniFi Network, OpenSearch, Uptime Kuma, Scrutiny, Grafana, and Gotify.
A configured `service_id` connects each service's identities across sources.
The MCP client receives one redacted timeline with timestamps, source states,
and collection limits.

The server presents facts without identifying a root cause.
It uses stdio and sends only HTTP `GET` requests to configured destinations.
It has no tools to restart containers, change hosts, or acknowledge alerts.

**Accounts:** No product account is required.
Configured sources may require credentials; Healthchecks requires a read-only
API key. Your MCP client has its own account requirements.

**Telemetry:** The server has no telemetry or crash reporting.
It writes operational logs and audit events to stderr, with an optional local
audit file. The MCP client's telemetry follows that client's policy.

**Data:** Caches hold API responses and evidence in process memory.
Source requests send credentials and query parameters to configured APIs.
Redacted results go to the MCP client, which may send them to its model provider.
The optional audit file persists operation metadata locally.

![Eight source categories feed a service registry and one redacted evidence timeline.](docs/diagrams/evidence-flow.svg)

<!-- readme:section capabilities -->
## Source adapters

Configure only the sources and service bindings you need.
All routes below use `GET`.

| Source | Read path | Evidence |
| --- | --- | --- |
| Gatus | `/api/v1/endpoints/statuses` | Endpoint checks |
| Docker Engine | `/containers/json?all=true` | Container snapshot |
| Loki | `/loki/api/v1/query_range` | Log lines |
| Healthchecks | `/api/v3/checks/`, optional flips | States or transitions |
| Beszel | `/api/collections/systems/records` | Host snapshot |
| ntfy | `/{topic}/json?poll=1&since=<unix>` | Notifications |
| Prometheus | `/api/v1/query` and others | Metric samples, alerts |
| Alertmanager | `/api/v2/alerts` and `/api/v2/silences` | Alert and silence |
| Metrics | `/metrics` | Numeric samples |
| Kubernetes | `/api/v1/namespaces/{ns}/pods` | Pod state, events |
| Proxmox | `/cluster/resources` and `/nodes/{node}/tasks` | State, tasks |
| Proxmox Backup | `/status/datastore-usage` | Datastore state and tasks |
| OPNsense | `/api/core/firmware/status` | Firmware and object state |
| AdGuard Home | `/control/status` and `/control/stats` | DNS state, query log |
| Home Assistant | `/api/states/{entity_id}` | State, history, logbook |
| Tailscale | `/tailnet/{tailnet}/devices` | Device control state |
| UniFi Network | `/v1/sites/{siteId}/devices` | Device state, client count |
| OpenSearch | `/_cluster/health` | Cluster health, fixed search |
| Uptime Kuma | `/api/status-page/{slug}` and heartbeat | Endpoint checks |
| Scrutiny | `/api/summary` and `/api/health` | Disk health snapshot |
| Grafana | `/api/annotations` | Annotation events, alert state history |
| Gotify | `/application/{id}/message` | Stored notifications |

Gatus selects the latest status by the greatest valid timestamp. An undated
record or a record without a success field makes the snapshot coverage
incomplete.
Docker requires a read-limited HTTP socket proxy; the Unix socket is unsupported.
Set `api_version` on a docker source to use an explicit versioned route. Do not
also put the version in `base_url`.
Docker evidence excludes `Config.Env` and raw mounts.
Healthchecks evidence excludes ping URLs and UUIDs.
Beszel also supports `/api/systems` and compatible fallback routes.
Loki selectors, ntfy topics, and PromQL expressions come from configuration,
not tool arguments.
Prometheus also reads `/api/v1/query_range`, `/api/v1/rules`, and
`/api/v1/alerts`.
Kubernetes reads pods and core v1 events for each allowlisted namespace and
never sends a cluster-wide list. It reads no secret, log, or exec route.
Proxmox VE also reads `/nodes/{node}/status` and `/nodes/{node}/storage`.
Task history has a retention limit and is not a backup history.
OPNsense reads firmware, gateway, interface, and service state only. It never
calls `/api/core/system/status`, a log route, or a route that needs `POST`.
A past window answers `unsupported_history`.
UniFi Network reads a local console only. It resolves the configured site on each
read and reads the latest statistics of each named device. The connected client
count is opt-in and holds no client record. The API key has full controller
authority. A past window answers `unsupported_history`.
Home Assistant reads one entity state for each allowlisted entity. History and
logbook reads are opt-in and bounded. One history request carries up to eight
entities, and a full binding of 64 entities stays under the default request
limit. A denied entity gets an explicit item, and a revoked token fails the read.
The logbook reports only the time, the domain and the configured entity.
See [tested API contracts](docs/api-compatibility.md) for formats and limits.

### Evidence model

Each item includes its source, opaque `id`, `observed_at`, `retrieved_at`,
severity, freshness, `redactions_applied`, and truncation state.
Timelines use observation order and retain contradictory evidence.
Responses report `ok`, `absent`, `skipped`, `error`, `timeout`, or `canceled`
per source.
A source failure does not hide results from other sources.
An empty result does not prove health.

For source timestamps and snapshot rules, read the
[evidence model](docs/evidence-model.md).

<!-- readme:section interface -->
## MCP tools

All seven tools declare read-only behavior.
Collection tools query their configured sources and cache returned evidence.
Every tool uses call budgets and emits audit events.

| Tool | Input | Result |
| --- | --- | --- |
| `evidence_capabilities` | None | Version, sources, limits, cache statistics |
| `list_services` | Optional `prefix`, `offset`, `limit` | IDs and coverage |
| `service_status` | `service_id` | Status snapshot |
| `incident_context` | One scope id, window, `max_items`, `compact` | Timeline |
| `search_logs` | `service_id`, optional filters and window | Log lines |
| `failed_crons` | Optional `service_id`, window | Current failing checks |
| `get_evidence` | Opaque `id` from a previous result | Temporary cached item |

The scope id of `incident_context` is `service_id`. With configured hosts or
dependency groups, it can be `host_id` or `group_id` instead. Set exactly one.
The other `incident_context` inputs are optional.

A window uses `duration`, such as `1h`, or RFC3339 `start` and `end` values.
Do not set `start` and `duration` together. A window that starts in the future
is invalid. Negative limits and offsets are invalid. Server limits bound
windows, evidence counts, body sizes, and concurrency. Invalid arguments and
exhausted budgets produce tool errors with stable reason codes.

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

Follow the [incident playbook](docs/playbook.md) to choose tools and interpret
partial results.

<a id="quick-start"></a>
<!-- readme:section get-started -->
## Get started

### Local demo

**Requirements:** Git and Go 1.26.12 or later for the source demo and builds.
The demo needs no credentials or live homelab.

```bash
git clone https://github.com/ThomasCrouzet/homelab-evidence-mcp.git
cd homelab-evidence-mcp
go run ./demo
```

The demo serves four local fixtures, builds the binary, and calls it over stdio.
It lists the seven tools and prints service, status, incident, and cron
evidence. The incident shows a redacted credential, a marked hostile
instruction, and incomplete coverage. The demo fails if a source receives an
unexpected request, such as one that is not a `GET`.

The last line of the output is:

```text
demo: ok
```

The [quickstart](docs/quickstart.md) shows the complete output, explains the
incident timeline, and lists common configuration errors.

### Installation

Install the latest published release with Go:

```bash
go install github.com/ThomasCrouzet/homelab-evidence-mcp/cmd/homelab-evidence-mcp@v0.4.0
```

`@latest` resolves to the newest published tag. It does not install `main`.
This README describes the default branch. See
[release status](docs/release-status.md) for the contents of the newest release
and the development build path.

Add the Go binary directory to `PATH`, or use the installed binary's absolute
path. Alternatively, build from the cloned repository:

```bash
make build
./bin/homelab-evidence-mcp --version
```

Prebuilt binaries are available in
[GitHub Releases](https://github.com/ThomasCrouzet/homelab-evidence-mcp/releases).
They target Linux and macOS on amd64/arm64, and Windows on amd64.
See the [platform validation matrix](docs/platforms.md) for the test level of
each target. See [release verification](docs/release-verification.md) for
signing, checksums, draft publication, and attestation steps.
Go is unnecessary when you use a prebuilt binary.

The release workflow signs the two macOS binaries with an Apple Developer ID
certificate and notarizes them with Apple. This signing starts with version
0.3.0; version 0.2.1 and earlier are unsigned. A bare executable cannot hold
a stapled notarization ticket, so Gatekeeper checks the ticket with Apple
online on the first launch. An offline first launch reports that Gatekeeper
cannot verify the binary.

### Configure your sources

1. Generate a starting configuration from a stack template:

   ```bash
   homelab-evidence-mcp --list-templates
   homelab-evidence-mcp --init containers --output /path/config.yaml
   ```

   Set the environment variables and `base_url` values from the next steps.
   See [configuration templates](docs/configuration-templates.md).
2. Alternatively, copy [config.example.yaml](config.example.yaml) outside the
   repository.
   `config.example.yaml` is the complete reference for every section.
3. On Unix, restrict configuration access with `chmod 600 /path/config.yaml`.
4. On Windows, `--init` sets a user-only access control list on the file that
   it writes. Set the same list on a file that you create by hand. The binary
   does not examine the access control list of the configuration file. For a
   `token_file`, it refuses an allow entry for an identity other than the
   current user, SYSTEM, or Administrators.
5. Set source URLs and service bindings for your environment.
6. Supply tokens through `token_env` or an owner-only `token_file`. For another
   scheme, use an `auth` block. See [authentication](docs/authentication.md).
7. For Healthchecks, supply a read-only API key.
8. Validate the configuration:

```bash
homelab-evidence-mcp --config /path/config.yaml --validate
```

Success prints `config ok`.
Validation resolves credentials and checks configuration and destination
settings. It sends no HTTP requests and does not prove source connectivity.

Check source connectivity and bindings:

```bash
homelab-evidence-mcp --config /path/config.yaml --doctor
homelab-evidence-mcp --config /path/config.yaml --doctor --json
```

The doctor command uses fixed adapter paths, per-source deadlines, and the
configured destinations. Exit code `0` means complete, `1` means an incomplete
source or binding, and `2` means a usage or configuration error.
See [doctor command](docs/doctor.md) for output and limits.

### Collect your first evidence

Register the binary with a client using [MCP integration](#mcp-integration).
After connection, inspect its tool list and call `evidence_capabilities` with
empty arguments. Confirm the configured sources and service count.
Call `list_services` to find a configured `service_id`.

For a service named `media`, ask the client:

```text
Call incident_context with service_id "media" and duration "1h".
Show the factual_summary, source states, warnings, and evidence timestamps.
```

Use an ID from your registry if `media` is absent.
The result contains a time-ordered `items` array and per-source `sources`
outcomes. Available data depends on your bindings and source availability.

<!-- readme:section configuration -->
## Configuration

`--config` selects one YAML file loaded at startup.
The parser rejects unknown keys and multiple YAML documents. An error gives the
position and the permitted keys. It does not print the unknown key or an invalid
name, because the text can be a misplaced secret.
Tokens come from the environment or files; `.env` files are not loaded.
Set only one of `token_env`, `token_file`, and `auth` per source.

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
  [docs/incident-context.md](docs/incident-context.md#scopes).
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
  [docs/source-limits.md](docs/source-limits.md).
- **Source retries:** a source `retry` block repeats a transient GET failure.
  Retries are disabled by default. `max_attempts` accepts `2` through `5`.
  Every attempt counts toward the source rate and concurrency limits. See
  [docs/source-limits.md](docs/source-limits.md).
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

Each source defines its API kind and base URL.
Each service maps a canonical ID to source-specific identities.
See the [YAML template](config.example.yaml), [schema](config.schema.json), and
[integration example](docs/configuration-example.md) for all settings.

`base_url` accepts only HTTP or HTTPS, without userinfo, queries, or fragments.
Path prefixes remain intact: `https://proxy.example/gatus` keeps `/gatus`
before each Gatus route.
Use `headers` for non-secret static headers and `token_header` for authentication.
The default `Authorization` header adds `Bearer` unless the token already
starts with `Bearer` or `Basic`.
A static `headers` name that equals the effective authentication header in any
letter case is rejected.
The server canonicalizes header names in each outbound request.

### Security

Destinations stay fixed after startup. Redirects are refused.
The HTTP client ignores `HTTP_PROXY` and `HTTPS_PROXY`.
Tool calls cannot supply URLs, container names, selectors, or topics.
TLS verification remains active; `tls.ca_file` adds trusted CA certificates.

Use owner-only configuration and token files, with mode `0600` on Unix.
Use user-only access control lists on Windows. `--init` sets this list on the
file that it writes, and a file that you create by hand needs the same list.
The server rejects symbolic links for configuration and token files.
Log lines, notification bodies, and upstream identifiers receive redaction and
size limits. Built-in redaction remains active with optional `redact` rules.
Redaction cannot guarantee removal of every sensitive value.
Read [SECURITY.md](SECURITY.md) for the threat model and remaining risks.

<!-- readme:section mcp -->
## MCP integration

The client launches the binary as a child process with `--config` and an
absolute configuration path. The implemented transport is **stdio only**.
The server exposes seven tools; it registers no resources or prompts.
It has no HTTP listener or remote MCP endpoint.

### Claude Desktop

Open **Settings > Developer > Edit Config**, as described in the
[official local-server guide](https://modelcontextprotocol.io/docs/develop/connect-local-servers).
The configuration file is:

- macOS: `~/Library/Application Support/Claude/claude_desktop_config.json`
- Windows: `%APPDATA%\Claude\claude_desktop_config.json`
- Linux: `~/.config/Claude/claude_desktop_config.json`

Merge this entry into `mcpServers`. Replace both paths with absolute paths.
The example assumes tokens use private files or the client process environment.

```json
{
  "mcpServers": {
    "homelab-evidence": {
      "command": "/path/homelab-evidence-mcp",
      "args": ["--config", "/path/config.yaml"]
    }
  }
}
```

If you use `token_env`, ensure the launched process receives those variables.
On Windows, use forward slashes or escaped backslashes in JSON paths.
Include the binary's `.exe` extension.
Save the file and fully restart Claude Desktop.
Inspect the server's tools, then follow
[Collect your first evidence](#collect-your-first-evidence).
The fixture suites use the Go SDK client and a separate Python MCP client. They
do not certify a specific desktop host. See
[client configuration notes](docs/mcp-hosts.md).

<!-- readme:section operations -->
## Operations

The client owns the stdio process. Configuration changes require a new process.
During MCP operation, stdout carries JSON-RPC only.
Logs and audit events go to stderr; `--log-level` defaults to `info`.
An optional `audit.file` adds a rotating JSONL file.
Audit write failures produce a bounded stderr diagnostic while tool calls
continue. Audit storage can be incomplete after a failure.

The server has no database. Both caches are process-local and disappear on exit.
Source cache keys use process-local HMAC fingerprints for authentication,
paths, and query strings.
A source cache hit keeps the initial `observed_at`; `retrieved_at` records the
current collection read. Freshness continues to reflect observation age.
Only `get_evidence` returns `freshness=cached`; it rereads stored evidence
without refreshing the source.

### Development

Run these commands from the repository root:

```bash
make test          # Race tests, then executable stdio E2E tests
make test-e2e      # Real binary against local HTTP fixtures
make test-quick    # Tests without race detection or executable E2E
make test-live     # Opt-in live read-only check with an operator config
make lint-docs     # Markdown checks
make lint-private  # Private address scan
make lint          # gofmt check, go vet, and golangci-lint
make fuzz          # Short fuzz runs for config, redaction, and six adapter decoders
make bench         # Repeatable evidence, compact, and decoder benchmarks
make coverage
make build
```

`make lint-docs` needs Node.js 22 or later and `npx`.
It downloads markdownlint-cli2 on first use.
`make lint` needs golangci-lint 2.15.0 and defaults to Go toolchain 1.26.12.
Tests use local fixtures without live homelab credentials.
The executable E2E suite covers all seven tools and every adapter.
Versioned upstream fixtures and their verification levels are in
[upstream fixtures](docs/upstream-fixtures.md).
It saves logs and revision, working-tree, fixture, environment, and result
metadata outside the repository.
Set `HEM_E2E_ARTIFACT_DIR` to select an external artifact directory.
Set `HEM_E2E_BINARY` to an absolute binary path to test a release build.
`make test-live` requires `HEM_LIVE_INTEGRATION=1`, a private
`HEM_LIVE_CONFIG`, and read-only upstream credentials. It is never part of CI
and writes its report outside the repository.
See [Contributing](CONTRIBUTING.md) for the development and test rules.

<!-- readme:section documentation -->
## Documentation

- [Quickstart](docs/quickstart.md) from a configuration to an incident
  timeline, with a terminal recording
- [Configuration example](docs/configuration-example.md),
  [YAML template](config.example.yaml), and [JSON schema](config.schema.json)
- [MCP clients](docs/mcp-hosts.md) and [incident playbook](docs/playbook.md)
- [Doctor command](docs/doctor.md) for source diagnostics and
  [redaction test command](docs/redaction-test.md) for an offline rule check
- [Evidence model](docs/evidence-model.md),
  [tool output schemas](docs/tool-output-schemas.md), and
  [API compatibility](docs/api-compatibility.md)
- [Verification records](docs/verification-records.md) and the
  [release checklist](docs/release-checklist.md)
- [Transport-blocked sources](docs/transport-blocked-sources.md) for Pi-hole v6
  and TrueNAS
- [Contributing](CONTRIBUTING.md) and [security policy](SECURITY.md)
- [Releases](https://github.com/ThomasCrouzet/homelab-evidence-mcp/releases)
  and [Changelog](CHANGELOG.md)

<!-- readme:section status -->
## Status

**v0.4.0, active development.** Released on 2026-12-23.
The implemented scope includes the source adapters above and seven stdio MCP tools.
API compatibility claims cover local fixture structures, not every deployed
upstream version.

Current limitations:

- **Snapshots:** Docker, Healthchecks, and Beszel provide current state by
  default. Historical windows exclude current snapshots outside their time
  window. Healthchecks `history_mode: transitions` reads dated up/down events,
  but upstream retention is unknown, so coverage remains incomplete.
- **Collection limits:** Responses can be truncated. Inspect source outcomes,
  `truncated`, and warnings before drawing conclusions.
- **Hostile content:** Log and notification text remains untrusted after
  redaction.
- **Clock skew:** It can affect timeline order. See
  [order across sources](docs/evidence-model.md#order-across-sources).

The [roadmap](ROADMAP.md) lists possible directions without release commitments.
Report bugs through
[GitHub Issues](https://github.com/ThomasCrouzet/homelab-evidence-mcp/issues).
Include the version, affected tool, and a redacted reproduction.
Use the [private reporting process](SECURITY.md#vulnerability-reports) for
unpatched vulnerabilities or secret leaks.

<a id="license"></a>
<!-- readme:section license -->
## License and credits

[MIT](LICENSE). Copyright (c) 2026 Thomas Crouzet.
See [third-party notices](THIRD_PARTY_NOTICES.md) for dependency attribution.
