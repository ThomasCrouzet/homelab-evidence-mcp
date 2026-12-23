# Upstream compatibility matrix

This page records what the project verifies for each adapter. It separates test
replays from live execution. The review date is 2026-11-05 for Gatus, Docker,
Loki, Healthchecks, Beszel, and ntfy, and 2026-12-22 for all other adapters.

## Verification levels

- **Live verified**: the check ran against a disposable real service.
- **Documented replay**: a versioned fixture follows the identified upstream
  release or official API document. Tests replay it offline with synthetic
  values.
- **Synthetic coverage**: an adapter contract case that is not an upstream
  example.
- **Unverified**: no live check. The `Evidence:` line names the offline proof.

The current corpus has no live-verified combination. Every adapter has at least
one documented replay. The fixture files and provenance are under
`internal/adapters/upstream/testdata/`. A live claim needs a sanitized record;
see [verification records](verification-records.md).

## Matrix

Each row states the compatibility level, the upstream version, and the
evidence. `Compatibility: live-verified` is valid only with a complete
verification record for the current release. Every other row states
`Compatibility: unverified`. `Evidence:` names the fixture, or the identifier
of the record. The version is the release that the fixture follows, or the
release that the live check used.

- **Gatus**:
  Compatibility: unverified
  Upstream version: Gatus v5.38.0
  Evidence: documented replay of
  `internal/adapters/upstream/testdata/gatus/statuses-v5.38.0.json`
  Access path: `GET /api/v1/endpoints/statuses` with an optional token
  Gap: no live token-scope check
- **Docker Engine**:
  Compatibility: unverified
  Upstream version: API v1.56 (docker-v29.9.3)
  Evidence: documented replay of
  `internal/adapters/upstream/testdata/docker/containers-v1.56.json`
  Access path: `GET /containers/json?all=true` through a socket proxy
  Gap: the corpus does not prove that the proxy denies other methods
- **Loki**:
  Compatibility: unverified
  Upstream version: Loki v3.7.9
  Evidence: documented replay of
  `internal/adapters/upstream/testdata/loki/query-range-v3.7.9.json`
  Access path: `GET /loki/api/v1/query_range` with an optional token
  Gap: no live tenant or token-scope check
- **Healthchecks**:
  Compatibility: unverified
  Upstream version: Healthchecks v5.0.3 (Management API v3)
  Evidence: documented replay of
  `internal/adapters/upstream/testdata/healthchecks/checks-v3-readonly.json`
  Access path: `GET /api/v3/checks/` with a read-only API key
  Gap: the fixture decodes `unique_key`, but it does not prove that the key is
  read-only at the server
- **Beszel**:
  Compatibility: unverified
  Upstream version: Beszel v0.21.1 (PocketBase records API)
  Evidence: documented replay of the two pages under
  `internal/adapters/upstream/testdata/beszel/`, with synthetic coverage of
  the paginated `systems` and `data` envelopes
  Access path: `GET /api/collections/systems/records` or a compatible systems
  route
  Gap: no live PocketBase access-rule check. Upstream documentation does not
  publish the `systems` or `data` pagination wrappers
- **Prometheus**:
  Compatibility: unverified
  Upstream version: Prometheus v3.17.0
  Evidence: documented replay of the six responses under
  `internal/adapters/upstream/testdata/prometheus/`
  Access path: `GET /api/v1/query`, `GET /api/v1/query_range`,
  `GET /api/v1/rules`, and `GET /api/v1/alerts` with an optional credential
  Gap: no live Prometheus or token-scope check. No scrape target is queried.
- **ntfy**:
  Compatibility: unverified
  Upstream version: ntfy v2.37.2
  Evidence: documented replay of
  `internal/adapters/upstream/testdata/ntfy/replay-v2.37.2.ndjson`
  Access path: `GET /{topic}/json?poll=1&since=<unix>`
  Gap: no live topic ACL or token-scope check
- **Alertmanager**:
  Compatibility: unverified
  Upstream version: Alertmanager v0.35.1 (API v2)
  Evidence: documented replay of the four files under
  `internal/adapters/upstream/testdata/alertmanager/`, with synthetic coverage
  of a silenced alert, a record whose `endsAt` has passed, and two malformed
  records
  Access path: `GET /api/v2/status`, `GET /api/v2/alerts`, `GET /api/v2/silences`
  Gap: no live check. The API does not return a resolved alert, so no replay can
  watch a recovery
- **Metrics**:
  Compatibility: unverified
  Upstream version: Prometheus text format 0.0.4 and OpenMetrics v1.0.0
  Evidence: documented replay of
  `internal/adapters/upstream/testdata/metrics/openmetrics-v1.0.0-counter-unit.txt`,
  with synthetic coverage of a Prometheus text 0.0.4 scrape in the same directory
  Access path: `GET /metrics` on one fixed URL for each source, with an optional
  token
  Gap: no live exporter check and no token-scope check
- **Kubernetes**:
  Compatibility: unverified
  Upstream version: Kubernetes v1.36.8 (core v1)
  Evidence: documented replay of the pod and event lists under
  `internal/adapters/upstream/testdata/kubernetes/`, with synthetic coverage of
  an absent deleted pod, a series count, and hostile text
  Access path: `GET /api/v1/namespaces/{namespace}/pods` and
  `GET /api/v1/namespaces/{namespace}/events` for each allowlisted namespace
  Gap: no live RBAC scope check. A deleted pod is absent from a list and the
  corpus does not prove its deletion
- **Proxmox**:
  Compatibility: unverified
  Upstream version: Proxmox VE 9.x (API viewer)
  Evidence: documented replay of the four files under
  `internal/adapters/upstream/testdata/proxmox/`
  Access path: `GET /cluster/resources`, `GET /nodes/{node}/status`,
  `GET /nodes/{node}/storage`, and `GET /nodes/{node}/tasks`
  Gap: no live node, token ACL, or task retention check. The API document does
  not state its own exact version string. The source read at 2026-12-22 shows
  that `since` and `until` compare `starttime` only (`PVE/API2/Tasks.pm`, lines
  196-197), and that a running task has no `endtime` (same file, line 233).
- **ProxmoxBackup**:
  Compatibility: unverified
  Upstream version: Proxmox Backup Server 4.2.15-1
  Evidence: documented replay of the eight route and task fixture files under
  `internal/adapters/upstream/testdata/proxmox-backup/`, with synthetic coverage
  of an empty task list and a stale backup task
  Access path: `GET /status/datastore-usage`, `GET /admin/datastore`, and
  `GET /nodes/{node}/tasks` with `pbs_api_token`
  Gap: no live check. `GET /version` is documented but the adapter does not call
  it. The token needs the `Audit` role on `/system/tasks` to see tasks of other
  users. The adapter never calls `stop_task`. The source read at 2026-12-22 shows
  that `since` filters on `starttime` and stops on a task that ended before it
  (`src/api2/node/tasks.rs`, lines 550-572), and that a running task has no
  state, so it has no end time.
- **OPNsense**:
  Compatibility: unverified
  Upstream version: OPNsense 26.7.11
  Evidence: documented replay of the six files under
  `internal/adapters/upstream/testdata/opnsense/`, with synthetic coverage of a
  failed route, an absent object, and a window that ends in the past
  Access path: `GET /api/core/firmware/status`,
  `GET /api/routes/gateway/status`,
  `GET /api/interfaces/overview/interfacesInfo`, and
  `GET /api/core/service/search` with basic authentication
  Gap: no live check. The adapter never calls `/api/core/system/status`, a log
  route, or a route that needs `POST`. The firmware state is as fresh as the
  last `firmware check`
- **AdGuardHome**:
  Compatibility: unverified
  Upstream version: AdGuard Home v1.0.3
  Evidence: documented replay of the files under
  `internal/adapters/upstream/testdata/adguard-home/` (status, statistics,
  and query-log pages), with synthetic coverage of an invalid query-log record
  Access path: `GET /control/status` and `GET /control/stats`, with an
  optional `GET /control/querylog` read on the fixed binding filter
  Gap: no live check. The web user database has no roles, so a credential
  that reads can also change the configuration. Versions `0.107.x` and
  `0.108.0-b.x` were not read and are not claimed
- **HomeAssistant**:
  Compatibility: unverified
  Upstream version: Home Assistant Core 2026.12.3
  Evidence: documented replay of the state, unavailable, unknown, 404, history
  and logbook fixtures under `internal/adapters/upstream/testdata/homeassistant/`
  Access path: `GET /api/states/{entity_id}` for each allowlisted entity,
  `GET /api/` to check the token, and opt-in `GET /api/history/period/{start}`
  (up to eight entities in `filter_entity_id`) and `GET /api/logbook/{start}`
  Gap: no live check. The adapter never calls `GET /api/states`, a write route,
  or a service call. The binding refuses `person`, `device_tracker` and `zone`
  entities because their state is a location. History and logbook need the
  recorder. Logbook entries report only time, domain and configured entity.
  Failed login count: `components/http/ban.py:165-182` counts each HTTP 401
  answer of the client address, `components/http/ban.py:88-94` counts a 401 of
  a denied entity through the same path, and `components/http/ban.py:170` stops
  the count when the ban threshold is below one, which is how the HTTP setup
  passes `ip_ban_enabled: false` (`components/http/__init__.py:248-256`). The
  address is banned at `components/http/ban.py:182` when the count reaches the
  configured `login_attempts_threshold`. The adapter sends at most two 401
  answers for one read.
- **OpenSearch**:
  Compatibility: unverified
  Upstream version: OpenSearch 3.10.1
  Evidence: documented replay of the root, cluster health, search, partial
  shard, empty and malformed fixtures under
  `internal/adapters/upstream/testdata/opensearch/`
  Access path: `GET /`, `GET /_cluster/health?level=cluster`, and an optional
  fixed `GET /{indices}/_search`
  Gap: no live cluster check. The kind serves `service_status`,
  `incident_context`, and `search_logs` with an index binding. The adapter sends
  no POST request, no request body, no scroll, and no `source` parameter. It
  refuses a server that does not prove the product of the binding on `GET /`.
  The proven Elasticsearch range is 8.15.0 to 9.6.0. Another release keeps its
  read and is reported as partial
- **Tailscale**:
  Compatibility: unverified
  Upstream version: tailscale.com/client/tailscale/v2 v2.13.0 (devices list)
  Evidence: documented replay of
  `internal/adapters/upstream/testdata/tailscale/devices-client-v2.13.0.json`
  Access path: `GET /api/v2/tailnet/{tailnet}/devices` with `bearer` and scope
  `devices:core:read`
  Gap: no live tailnet check. The API has no version marker in the response.
  Headscale and older `fields` variants are not verified. The adapter reads no
  local API and calls no write route.
- **UniFi**:
  Compatibility: unverified
  Upstream version: UniFi Network 11.1.61
  Evidence: documented replay of the seven files under
  `internal/adapters/upstream/testdata/unifi/`, with synthetic coverage of
  invalid records, failed routes, and an absent site or device
  Access path: `GET /v1/info`, `GET /v1/sites`, `GET /v1/sites/{siteId}/devices`,
  `GET /v1/sites/{siteId}/devices/{deviceId}/statistics/latest`, and
  `GET /v1/sites/{siteId}/clients?limit=0&offset=0` on a local console, with
  `X-API-KEY` authentication
  Gap: no live console check. The API key has full controller authority and no
  read-only role. The adapter reads no client record and no cloud connector
  host. The first Network release that exposed `/proxy/network/integration` is
  not verified
- **UptimeKuma**:
  Compatibility: unverified
  Upstream version: Uptime Kuma 2.5.13 (public status page)
  Evidence: documented replay of
  `internal/adapters/upstream/testdata/uptimekuma/status-page-2.5.13.json` and
  `internal/adapters/upstream/testdata/uptimekuma/heartbeat-2.5.13.json`
  Access path: `GET /api/status-page/{slug}` and
  `GET /api/status-page/heartbeat/{slug}` with public access or a proxy
  `basic` or `header` credential
  Gap: no live check. The adapter reads no Socket.IO stream, no `/metrics`
  route, no badge, and no write route. The server keeps at most 100
  heartbeats for each monitor and gives no total.
- **Scrutiny**:
  Compatibility: unverified
  Upstream version: Scrutiny v0.11.0
  Evidence: documented replay of the summary and health fixtures under
  `internal/adapters/upstream/testdata/scrutiny/`, with synthetic coverage of
  passed, failed, unknown, stale, missing, archived, override, and future dates
  Access path: `GET /api/summary` and `GET /api/health` with no authentication
  Gap: no live check. The server has no authentication, so bind it to loopback
  or an authenticating read-only proxy. The adapter reads no history route,
  device detail route, or write route. The summary wrapper has no error object
  in the handler, and a failed health route holds raw driver text that the
  adapter never reports.
- **Grafana**:
  Compatibility: unverified
  Upstream version: Grafana v13.4.0 (annotations list)
  Evidence: documented replay of
  `internal/adapters/upstream/testdata/grafana/annotations-v13.4.0.json`
  Access path: `GET /api/annotations` with `bearer` and the `annotations:read`
  permission
  Gap: no live check. The `/apis` annotation path and the `/api/health` body at
  v13.4.0 are unverified. An empty array can also mean a denied dashboard scope,
  because Grafana filters annotations by dashboard permission; an empty array is
  reported as `empty_result` with `complete: false`. Alert annotations report
  the history of a state change, never the current alert state. Only
  `incident_context` is served. The adapter calls no write route.
- **Gotify**:
  Compatibility: unverified
  Upstream version: gotify/server v3.2.0 (message history)
  Evidence: documented replay of the paged, empty, and not-found fixtures under
  `internal/adapters/upstream/testdata/gotify/`, with synthetic coverage of
  malformed and hostile records
  Access path: `GET /application/{id}/message` with `limit` and `since` for one
  configured application id, with at most five pages of 200 messages
  Gap: no live check. The API has no version marker in the message response.
  The adapter never calls `GET /application`. A client token can delete
  messages because Gotify has no token scopes. The server retention value is
  not readable, so every source reports `retention_limited: true`.

## Read-only scopes

An HTTP `GET` alone does not make a credential read-only. The operator must set
the upstream scope:

- Healthchecks: create a read-only API key. Bind the check with `check_unique_key`
  when the response omits `uuid`.
- Docker: use a socket proxy that permits only the required `GET` path. The
  server refuses redirects and cannot change the method. The proxy is outside
  this repository and its policy is not tested here.
- Loki: use a token with query permission only.
- Beszel: use a token with read access to the systems collection.
- ntfy: use a token that can read the configured topic.
- Prometheus: use a basic authentication user. Prometheus has no roles, so this
  user can read every series, rule, and alert. A bearer token needs a reverse
  proxy. The narrowest scope is a proxy rule that permits `GET` on the four
  routes of the adapter.
- Metrics: use a token that can read the metrics route of the exporter.
- Gatus: the status route is read-only. If the deployment uses a token, give it
  read access only.
- Alertmanager: use a basic authentication user. Alertmanager has no roles, so
  this user can also create a silence. The narrowest scope is a proxy rule that
  permits `GET` on the three routes of the adapter.
- Home Assistant: create a dedicated non-admin user and a long-lived access
  token for that user. Home Assistant applies the read permission of the user to
  state and history reads. The logbook route has no such check. The adapter
  reads state, history and logbook only and never calls a service.
- Kubernetes: use a ServiceAccount with a Role and RoleBinding in each
  allowlisted namespace. Grant `list` on `pods` and `events` only. Do not grant
  `pods/log`, `pods/exec`, `secrets`, or a cluster-wide list. See the Role and
  RoleBinding example in [api-compatibility.md](api-compatibility.md).
- Proxmox VE: use a `PVEAPIToken` with the `PVEAuditor` role on `/`. The API
  filters every list by the token ACL and returns no marker for a hidden row.
  For a narrower scope, assign the role only on `/nodes/{node}`, `/vms/{vmid}`,
  and `/storage/{storage}` of the configured objects.
- Proxmox Backup Server: use an API token with the `DatastoreAudit` role on
  the configured datastore and the `Audit` role on `/system/tasks` for task
  history of other users. Token permissions cannot exceed the user permissions.
  The narrowest scope is a proxy rule that permits `GET` on
  `/status/datastore-usage`, `/admin/datastore`, and `/nodes/{node}/tasks`.
- OPNsense: an API key inherits the privileges of its user. The server cannot
  limit the key to read operations. Use a separate user with only the Web GUI
  privileges that grant read access to the Firmware Status, Interfaces Overview,
  Gateway Status, and Services pages. Do not use the root or an administrator
  user. The narrowest scope is a proxy rule that permits `GET` on
  `/api/core/firmware/status`, `/api/routes/gateway/status`,
  `/api/interfaces/overview/interfacesInfo`, and `/api/core/service/search`.
- AdGuard Home: the web user database has no roles. A credential that reads
  the API can also change the configuration. Accept that risk or put a
  read-only reverse proxy in front that permits `GET` on `/control/status`,
  `/control/stats`, and `/control/querylog` only. An instance with no web user
  answers without a credential and still has that exposure.
- Tailscale: use a bearer credential with the `devices:core:read` scope. The
  adapter sends only `GET /api/v2/tailnet/{tailnet}/devices` with the default
  fields. It calls no write route and no local API.
- UniFi Network: the API key has full controller authority. The console offers
  no read-only role for the integration API. Accept that risk or put a
  read-only reverse proxy in front. The proxy permits `GET` on `/v1/info`,
  `/v1/sites`, `/v1/sites/{siteId}/devices`,
  `/v1/sites/{siteId}/devices/{deviceId}/statistics/latest`, and
  `/v1/sites/{siteId}/clients` only. The adapter reads a local console only
  and refuses the cloud connector host.
- Uptime Kuma: the public status page is the default read mode and needs no
  credential. When a reverse proxy protects the status page, configure HTTP
  basic or a static header in the proxy; this project reads with a `basic` or
  `header` auth scheme and the adapter adds no Uptime Kuma login.
  The adapter sends only the two public status-page GET routes and calls no
  Socket.IO stream, no `/metrics` route, and no write route.
- Grafana: use a service account token with the `annotations:read` permission.
  The adapter sends only `GET /api/annotations` with an explicit time window,
  limit, and binding scope. A token without permission on a dashboard can get an
  empty array for that scope, so an empty result also means a denied scope.
- Gotify: create a dedicated non-admin user and a client token for that user.
  Gotify has no token scopes, so a client token can also delete messages. Do
  not use an application token: it can send messages but cannot read them. The
  narrowest scope is a reverse proxy rule that permits `GET` on
  `/application/{id}/message` only.

The server does not refresh, rotate, or create credentials. Provision and rotate
them outside the server. A restart reads the new value from the `_env` or `_file`
field of the source or of its `auth` block.

## Test execution

Normal CI runs the offline replay tests in `internal/adapters/upstream`. The
tests are deterministic and use local `httptest` servers. No test contacts a
live upstream service.

An opt-in live lane exists for operators with disposable read-only
credentials:

```bash
HEM_LIVE_INTEGRATION=1 \
HEM_LIVE_CONFIG=/path/to/private-config.yaml \
make test-live
```

The lane runs `--validate` and `--doctor --json`, records the revision,
environment, binary version, exit codes and result outside the repository, and
never uploads them. Normal CI does not run it. The matrix must not claim live
verification for a version until this lane has run against that version.

## Adding a fixture

1. Identify the upstream release or official document.
2. Remove tokens, ping URLs, private addresses, personal data, and instructions.
3. Use example hostnames and synthetic identifiers.
4. Record the file, anchor, level, and notes in the provenance table.
5. Add or extend an offline replay test.
6. Keep execution reports outside the repository and do not upload them as
   Actions artifacts.
