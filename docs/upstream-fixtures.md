# Upstream compatibility matrix

This page records what the project verifies for each adapter. It separates test
replays from live execution. The fixture review date is 2026-11-05 for Gatus,
Docker, Loki, Healthchecks, Beszel, and ntfy, 2026-12-22 for all other
adapters, 2026-12-29 for the metrics profile fixtures, and 2026-12-31 for the
captured node_exporter fixture. The live checks of
release v0.4.0 ran on 2026-12-31. A live-verified row names the tested release
and its record, and the record states the check date.

## Verification levels

- **Live verified**: the named release of this project read a disposable real
  service. The level is a dated fact about that release. It says nothing about a
  later release.
- **Documented replay**: a versioned fixture follows the identified upstream
  release or official API document. Tests replay it offline with synthetic
  values.
- **Synthetic coverage**: an adapter contract case that is not an upstream
  example.
- **Unverified**: no live check. The `Evidence:` line names the offline proof.

21 adapters have a live-verified row for release v0.4.0, and every
adapter has at least one documented replay. The UniFi check ran on a console
with no device, so it proves the routes and not the device mapping. The fixture
files and provenance are under
`internal/adapters/upstream/testdata/`. A live claim needs a sanitized record;
see [verification records](verification-records.md). A version string that the
doctor reports does not change the compatibility level of an adapter row. Only
a sanitized verification record supports a live claim.

## Matrix

Each row states the compatibility level, the upstream version, and the
evidence. A live-verified row states the release of this project that the check
ran, for example `Compatibility: live-verified on v0.4.0`. It is valid only with
a complete verification record for the same release. A new release does not
change the row. Every other row states `Compatibility: unverified`. `Evidence:`
names the fixture, or the identifier of the record. `Upstream version:` is the
version that the fixture follows, or the version of the service that the live
check read.

- **Gatus**:
  Compatibility: live-verified on v0.4.0
  Upstream version: Gatus v5.38.0
  Evidence: live record VR-0001; the documented replay of
  `internal/adapters/upstream/testdata/gatus/statuses-v5.38.0.json` stays as
  offline proof
  Access path: `GET /api/v1/endpoints/statuses` with an optional token
  Gap: the live check read the public status route and proved the item
  mapping, a wrong credential, and a stopped service. With security.basic the
  route needs the full basic auth credential, because Gatus has no read-only
  scope. No per-endpoint token scope exists to check
- **Docker Engine**:
  Compatibility: live-verified on v0.4.0
  Upstream version: API v1.57 (docker-v29.10.2)
  Evidence: live record VR-0015; the documented replay of
  `internal/adapters/upstream/testdata/docker/containers-v1.56.json`
  stays as offline proof
  Access path: `GET /containers/json?all=true` through a socket proxy
  Gap: the live check read the container list through a read-only socket proxy
  that permits GET on /containers/json only and blocks every other route and
  method. The proxy returned 403 for a POST and for a non-allowlisted GET
  route. A basic auth proxy in front returned 401 for a wrong credential. The
  read proved one container item, a wrong credential, and a stopped service.
  The versioned fixture stays at API v1.56; the live check ran API v1.57
- **Loki**:
  Compatibility: live-verified on v0.4.0
  Upstream version: Loki v3.7.9
  Evidence: live record VR-0002; the documented replay of
  `internal/adapters/upstream/testdata/loki/query-range-v3.7.9.json` stays as
  offline proof
  Access path: `GET /loki/api/v1/query_range` with an optional token
  Gap: the live check read the query route through a GET-only proxy and proved
  three log lines with exact source timestamps, a wrong token, and a stopped
  service. The v0.4.0 binding has no retention key, because that key was added
  after v0.4.0. No live tenant check ran
- **Healthchecks**:
  Compatibility: live-verified on v0.4.0
  Upstream version: Healthchecks v5.0.3 (Management API v3)
  Evidence: live record VR-0003; the documented replay of
  `internal/adapters/upstream/testdata/healthchecks/checks-v3-readonly.json`
  stays as offline proof
  Access path: `GET /api/v3/checks/` with a read-only API key
  Gap: the live check proved that the read-only key reads without uuid and
  ping_url, that the server refuses a write with it, and that a wrong key and
  a stopped service fail. observed_at stays the snapshot collection time, and
  the adapter calls no ping route
- **Beszel**:
  Compatibility: live-verified on v0.4.0
  Upstream version: Beszel v0.21.1 (PocketBase records API)
  Evidence: live record VR-0004; the documented replay of the two pages under
  `internal/adapters/upstream/testdata/beszel/`, with synthetic coverage of
  the paginated `systems` and `data` envelopes, stays as offline proof
  Access path: `GET /api/collections/systems/records` or a compatible systems
  route
  Gap: the live check proved the readonly member token read and the item
  mapping. A wrong token returns HTTP 200 with an empty list, because
  PocketBase resolves an unsatisfied list rule as a filter, so the adapter
  reports unmatched_binding with complete false. Upstream documentation does
  not publish the `systems` or `data` pagination wrappers, and no live
  pagination check ran
- **Prometheus**:
  Compatibility: live-verified on v0.4.0
  Upstream version: Prometheus v3.17.0
  Evidence: live record VR-0005; the documented replay of the six responses
  under `internal/adapters/upstream/testdata/prometheus/` stays as offline
  proof
  Access path: `GET /api/v1/query`, `GET /api/v1/query_range`,
  `GET /api/v1/rules`, and `GET /api/v1/alerts` with an optional credential
  Gap: the live check read all four routes behind a GET-only proxy and proved
  the item mapping, a wrong credential, and a stopped service. No scrape
  target is queried, and no TLS check ran
- **ntfy**:
  Compatibility: live-verified on v0.4.0
  Upstream version: ntfy v2.37.2
  Evidence: live record VR-0006; the documented replay of
  `internal/adapters/upstream/testdata/ntfy/replay-v2.37.2.ndjson` stays as
  offline proof
  Access path: `GET /{topic}/json?poll=1&since=<unix>`
  Gap: the live check proved the read-only topic ACL token read, three
  notification items, a wrong token, and a stopped service. Every evidence
  read reports `retention_limited`, because the replay endpoint is a
  short-lived cache. The doctor clears the flag for a healthy binding.
  No live retention boundary check ran
- **Alertmanager**:
  Compatibility: live-verified on v0.4.0
  Upstream version: Alertmanager v0.35.1 (API v2)
  Evidence: live record VR-0007; the documented replay of the four files under
  `internal/adapters/upstream/testdata/alertmanager/`, with synthetic coverage
  of a silenced alert, a record whose `endsAt` has passed, and two malformed
  records, stays as offline proof
  Access path: `GET /api/v2/status`, `GET /api/v2/alerts`, `GET /api/v2/silences`
  Gap: the live check proved the three reads, a silenced alert with its
  silence, a wrong credential, and a stopped service. The silence filter needs
  an equality matcher, because a regex filter answers an empty list. The API
  does not return a resolved alert, so no live read can watch a recovery
- **Metrics**:
  Compatibility: live-verified on v0.4.0
  Upstream version: text 0.0.4, OpenMetrics 1.0.0 (node_exporter 1.13.1)
  Evidence: live record VR-0011; the documented replays under
  `internal/adapters/upstream/testdata/metrics/` stay as offline proof:
  `openmetrics-v1.0.0-counter-unit.txt`, the ZFS storage profile fixtures
  under `metrics/zfs/` (katbyte/zfs-exporter v0.1.2), and the NUT UPS profile
  fixtures under `metrics/nut/` (DRuggeri/nut_exporter v3.3.0). Synthetic
  coverage adds a Prometheus text 0.0.4 scrape in the same directory. A
  captured replay adds `metrics/node/node-metrics-v1.13.1.txt`, the bytes of
  one `GET /metrics` answer of a disposable prom/node-exporter v1.13.1
  container
  Access path: `GET /metrics` on one fixed URL for each source, with an optional
  token
  Gap: the live check read node_exporter v1.13.1 through a GET-only bearer proxy
  and proved 41 allowlisted samples, a wrong token, and a stopped service.
  Counter values increased between the raw capture and the read, as counters do.
  The exporter instance served no authentication, so the proxy rule is the
  narrowest scope. No live OpenMetrics 1.0 read ran; the live exporter served
  Prometheus text 0.0.4
- **Kubernetes**:
  Compatibility: live-verified on v0.4.0
  Upstream version: k3s v1.36.8+k3s1 (Kubernetes v1.36.8)
  Evidence: live record VR-0016; the documented replay of the pod and event
  lists under `internal/adapters/upstream/testdata/kubernetes/` stays as
  offline proof. Synthetic coverage adds an absent deleted pod, a series
  count, and hostile text
  Access path: `GET /api/v1/namespaces/{namespace}/pods` and
  `GET /api/v1/namespaces/{namespace}/events` for each allowlisted namespace
  Gap: the live check ran k3s v1.36.8+k3s1 with a ServiceAccount limited by a
  Role and RoleBinding to one namespace. Two requests outside the adapter read
  proved the boundary, and the server refused both with HTTP 403: a pod list
  outside the allowlisted namespace (the kube-system namespace) and a secret
  list in the allowlisted namespace. The read proved two selected pods, a
  wrong token, and a stopped service. A deleted pod is absent from a list and
  the corpus does not prove its deletion. No live event read ran
- **Proxmox**:
  Compatibility: live-verified on v0.4.0
  Upstream version: Proxmox VE 9.3.1 (API viewer)
  Evidence: live record VR-0019; the documented replay of the four files under
  `internal/adapters/upstream/testdata/proxmox/` stays as offline proof
  Access path: `GET /cluster/resources`, `GET /nodes/{node}/status`,
  `GET /nodes/{node}/storage`, and `GET /nodes/{node}/tasks`
  Gap: the live check ran pve-manager 9.3.1 from the official 9.3-1 ISO in a
  disposable virtual machine with one synthetic guest. It proved the node,
  guest, and storage state items, four task events with their exact source
  times, a wrong credential, and a stopped service. The server delays its 401
  answer by about 3 seconds, so a wrong credential reports timeout with the
  default 3 second source timeout and authentication_failed with a longer
  one. The product API access log lists every request as a GET. The API
  document does not state its own exact version string. The source read at
  2026-12-22 shows that `since` and `until` compare `starttime` only
  (`PVE/API2/Tasks.pm`, lines 196-197), and that a running task has no `endtime`
  (same file, line 233).
- **ProxmoxBackup**:
  Compatibility: live-verified on v0.4.0
  Upstream version: Proxmox Backup Server 4.2.0-1
  Evidence: live record VR-0018; the documented replay of the eight route and
  task fixture files under
  `internal/adapters/upstream/testdata/proxmox-backup/`, with synthetic coverage
  of an empty task list and a stale backup task, stays as offline proof
  Access path: `GET /status/datastore-usage`, `GET /admin/datastore`, and
  `GET /nodes/{node}/tasks` with `pbs_api_token`
  Gap: the live check ran 4.2.0-1, the version the official 4.2-1 ISO
  installs, in a disposable virtual machine; the fixture corpus stays at
  4.2.15-1, because the disposable machine cannot reach the Proxmox package
  repositories. It proved the datastore state item, one backup task event
  with its exact source time, a wrong credential, and a stopped service. The
  server delays its 401 answer by about 3 seconds, so a wrong credential
  reports timeout with the default 3 second source timeout and
  authentication_failed with a longer one. The product API access log lists
  every request of the binary as a GET. No live verify or prune task ran.
  `GET /version` is documented but
  the adapter does not call it. The token needs the `Audit` role on
  `/system/tasks` to see tasks of other users. The adapter never calls
  `stop_task`. The source read at 2026-12-22 shows that `since` filters on
  `starttime` and stops on a task that ended before it
  (`src/api2/node/tasks.rs`, lines 550-572), and that a running task has no
  state, so it has no end time.
- **OPNsense**:
  Compatibility: live-verified on v0.4.0
  Upstream version: OPNsense 26.7
  Evidence: live record VR-0020; the documented replay of the six files under
  `internal/adapters/upstream/testdata/opnsense/`, with synthetic coverage of a
  failed route, an absent object, and a window that ends in the past, stays as
  offline proof
  Access path: `GET /api/core/firmware/status`,
  `GET /api/routes/gateway/status`,
  `GET /api/interfaces/overview/interfacesInfo`, and
  `GET /api/core/service/search` with basic authentication
  Gap: the live check ran the official 26.7 serial image as a live session in
  a disposable virtual machine over HTTPS with a lab CA, with a dedicated
  user holding only the four read privileges and a product-generated API key.
  It proved the firmware item (version 26.7, state no_check, because no
  firmware check has run), one gateway item, two interface items, and three
  service items against the raw responses, a wrong credential
  (authentication_failed with HTTP 401), and a stopped web GUI (timeout,
  because the loopback forward holds the TCP connection). The product access
  log lists every request of the binary as a GET. The fixture corpus stays at
  26.7.11. No firmware check ran, so the update and error state mappings stay
  unproven live. The adapter never calls
  `/api/core/system/status`, a log route, or a route that needs `POST`. The
  firmware state is as fresh as the last `firmware check`
- **AdGuardHome**:
  Compatibility: live-verified on v0.4.0
  Upstream version: AdGuard Home v1.0.3
  Evidence: live record VR-0012; the documented replay of the files under
  `internal/adapters/upstream/testdata/adguard-home/` stays as offline proof.
  The files cover the status, statistics, and query-log pages, with synthetic
  coverage of an invalid query-log record
  Access path: `GET /control/status` and `GET /control/stats`, with an
  optional `GET /control/querylog` read on the fixed binding filter
  Gap: the live check read the status and statistics routes through a
  read-only proxy that permits GET on the three control routes only. The proxy
  returned 401 for a wrong credential, 403 for a denied path, and 405 for a
  non-GET method. The web user database has no roles, so a credential that
  reads can also change the configuration; the proxy rule is the narrowest
  scope. Versions `0.107.x` and `0.108.0-b.x` were not read and are not
  claimed. No live query-log read ran
- **HomeAssistant**:
  Compatibility: live-verified on v0.4.0
  Upstream version: Home Assistant Core 2026.12.3
  Evidence: live record VR-0014; the documented replay of the fixtures under
  `internal/adapters/upstream/testdata/homeassistant/` stays as offline
  proof. The files cover the state, unavailable, unknown, 404, history, and
  logbook responses
  Access path: `GET /api/states/{entity_id}` for each allowlisted entity,
  `GET /api/` to check the token, and opt-in `GET /api/history/period/{start}`
  (up to eight entities in `filter_entity_id`) and `GET /api/logbook/{start}`
  Gap: the live check read three entity states with a long-lived access token
  of a dedicated non-admin user holding the system-read-only group, the
  documented minimum scope, and proved the item mapping, a wrong token, and a
  stopped service. In 2026.12.3 a user with no group cannot read entity
  states, so a read-only group is the minimum scope that reads. The same
  token was refused with HTTP 401 on a state write route and on admin routes.
  The adapter never calls `GET /api/states`, a write route, or a service
  call. The binding
  refuses `person`, `device_tracker` and `zone` entities because their state
  is a location. History and logbook need the recorder; no live history or
  logbook read ran. Logbook entries report only time, domain and configured
  entity. Failed login count: `components/http/ban.py:165-182` counts each
  HTTP 401
  answer of the client address, `components/http/ban.py:88-94` counts a 401 of
  a denied entity through the same path, and `components/http/ban.py:170` stops
  the count when the ban threshold is below one, which is how the HTTP setup
  passes `ip_ban_enabled: false` (`components/http/__init__.py:248-256`). The
  address is banned at `components/http/ban.py:182` when the count reaches the
  configured `login_attempts_threshold`. The adapter sends at most two 401
  answers for one read.
- **OpenSearch**:
  Compatibility: live-verified on v0.4.0
  Upstream version: OpenSearch 3.10.1
  Evidence: live record VR-0017; the documented replay of the fixtures under
  `internal/adapters/upstream/testdata/opensearch/`, with synthetic coverage of
  the malformed search response, stays as offline proof. They cover the root,
  cluster health, search, partial shard, empty, and malformed responses
  Access path: `GET /`, `GET /_cluster/health?level=cluster`, and an optional
  fixed `GET /{indices}/_search`
  Gap: the live check read the root, cluster health, and a fixed search with
  an internal user that held cluster_monitor and read on the one bound index
  only. The server refused the user on a search across all indices and on a
  write. The read proved the health item, one log line, a wrong credential,
  and a stopped service. The kind serves `service_status`,
  `incident_context`, and `search_logs` with an index binding. The adapter sends
  no POST request, no request body, no scroll, and no `source` parameter. It
  refuses a server that does not prove the product of the binding on `GET /`.
  The proven Elasticsearch range is 8.15.0 to 9.6.0. Another release keeps its
  read and is reported as partial. No live Elasticsearch read ran
- **Tailscale**:
  Compatibility: unverified
  Upstream version: tailscale.com/client/tailscale/v2 v2.13.0 (devices list)
  Evidence: documented replay of
  `internal/adapters/upstream/testdata/tailscale/devices-client-v2.13.0.json`
  Access path: `GET /api/v2/tailnet/{tailnet}/devices` with `bearer` and scope
  `devices:core:read`
  Gap: no live tailnet check. No record is possible because the check needs a
  tailnet account, which is a personal account that the campaign cannot
  create. The API has no version marker in the response. Headscale and older
  `fields` variants are not verified. The adapter reads no local API and calls
  no write route.
- **UniFi**:
  Compatibility: live-verified on v0.4.0
  Upstream version: UniFi Network 10.6.109 (UniFi OS Server 6.0.27)
  Evidence: live record VR-0021; the documented replay of the seven files under
  `internal/adapters/upstream/testdata/unifi/`, with synthetic coverage of
  invalid records, failed routes, and an absent site or device, stays as
  offline proof
  Access path: `GET /v1/info`, `GET /v1/sites`, `GET /v1/sites/{siteId}/devices`,
  `GET /v1/sites/{siteId}/devices/{deviceId}/statistics/latest`, and
  `GET /v1/sites/{siteId}/clients?limit=0&offset=0` on a local console, with
  `X-API-KEY` authentication
  Gap: the live check ran UniFi OS Server 6.0.27 with the Network Application
  10.6.109 in a disposable virtual machine, with a local administrator, an API
  key created in the product, and no Ubiquiti account. It proved the info,
  sites, devices, and clients routes with HTTP GET, the site resolution, the
  explicit missing item for a configured device that the complete empty device
  list does not hold, the client count item equal to `totalCount` 0, a wrong
  key (authentication_failed with HTTP 401), and a stopped service
  (upstream_error). The product access log lists every request of the check as
  a GET. No device was adopted: the devices and clients routes answered with
  empty lists, so no device state was read, and the device mapping, the
  statistics route, a nonzero client count, and pagination stay unproven live.
  The fixture corpus stays at the integration API 11.1.61. The API key has full
  controller authority and no read-only role. The adapter reads no client
  record and no cloud connector host. The first Network release that exposed
  `/proxy/network/integration` is not verified
- **UptimeKuma**:
  Compatibility: live-verified on v0.4.0
  Upstream version: Uptime Kuma 2.5.13 (public status page)
  Evidence: live record VR-0008; the documented replay of
  `internal/adapters/upstream/testdata/uptimekuma/status-page-2.5.13.json` and
  `internal/adapters/upstream/testdata/uptimekuma/heartbeat-2.5.13.json` stays
  as offline proof
  Access path: `GET /api/status-page/{slug}` and
  `GET /api/status-page/heartbeat/{slug}` with public access or a proxy
  `basic` or `header` credential
  Gap: the live check proved two real monitors, one up and one down, with exact
  heartbeat times, a wrong proxy credential, and a stopped service. The adapter
  reads no Socket.IO stream, no `/metrics` route, no badge, and no write route.
  The server keeps at most 100 heartbeats for each monitor and gives no total,
  so a window read reports `retention_limited` when the oldest returned
  heartbeat is later than the window start. A snapshot read reports the latest
  heartbeat and sets no retention flag
- **Scrutiny**:
  Compatibility: live-verified on v0.4.0
  Upstream version: Scrutiny v0.11.0
  Evidence: live record VR-0009; the documented replay of the summary and
  health fixtures under `internal/adapters/upstream/testdata/scrutiny/`, with
  synthetic coverage of passed, failed, unknown, stale, missing, archived,
  override, and future dates, stays as offline proof
  Access path: `GET /api/summary` and `GET /api/health` with no authentication
  Gap: the live check proved two disk items, one healthy and one failed, with
  exact collector timestamps, a wrong proxy credential, and a stopped service.
  The server has no authentication, so bind it to loopback or an
  authenticating read-only proxy. The adapter reads no history route, device
  detail route, or write route. The summary wrapper has no error object in the
  handler, and a failed health route holds raw driver text that the adapter
  never reports
- **Grafana**:
  Compatibility: live-verified on v0.4.0
  Upstream version: Grafana v13.4.0 (annotations list)
  Evidence: live record VR-0013; the documented replay of
  `internal/adapters/upstream/testdata/grafana/annotations-v13.4.0.json`, with
  synthetic coverage of `annotations-empty.json` and
  `annotations-malformed.json` in the same directory, stays as offline
  proof
  Access path: `GET /api/annotations` with `bearer` and the `annotations:read`
  permission
  Gap: the live check read four annotations with a service account token of
  the Viewer basic role; the binding named one tag. The read proved the item
  mapping, a wrong token, and a stopped service. A second service account
  with the basic role None held no annotations:read permission, and its read
  returned authentication_failed with HTTP 403. The documented minimum
  permission, a token with only the fixed role fixed:annotations:reader, was
  not tested: the OSS edition of v13.4.0 exposes no mechanism that assigns a
  fixed or custom role to a service account, and fine-grained assignment
  needs Grafana Enterprise or Cloud. The evidence kept only the configured
  tag and dropped user, login, e-mail, and avatar fields. The `/apis`
  annotation path and the `/api/health` body at v13.4.0 are unverified. An
  empty array can also mean a denied dashboard scope, because Grafana filters
  annotations by dashboard permission; an empty array is reported as
  `empty_result` with `complete: false`. Alert annotations report the
  history of a state change, never the current alert state. Only
  `incident_context` is served. The adapter calls no write route
- **Gotify**:
  Compatibility: live-verified on v0.4.0
  Upstream version: gotify/server v3.2.0 (message history)
  Evidence: live record VR-0010; the documented replay of the paged, empty,
  and not-found fixtures under `internal/adapters/upstream/testdata/gotify/`,
  with synthetic coverage of malformed and hostile records, stays as offline
  proof
  Access path: `GET /application/{id}/message` with `limit` and `since` for one
  configured application id, with at most five pages of 200 messages
  Gap: the live check proved the client token read of a non-admin user, three
  notification items with exact timestamps, a wrong token, and a stopped
  service. The API has no version marker in the message response. The adapter
  never calls `GET /application`. A client token can delete messages because
  Gotify has no token scopes. The narrowest scope is a reverse proxy rule that
  permits `GET` on `/application/{id}/message` only. The live check used the
  client token alone.
  The server retention value is not readable. Without a binding `retention`,
  every window reports `retention_limited: true`. With a stated `retention`,
  only a window that starts before `now - retention` reports it. No live read
  crossed a page boundary

## Read-only scopes

An HTTP `GET` alone does not make a credential read-only. The operator must set
the upstream scope. The page of each source gives the narrowest access:

- [AdGuard Home](sources/adguard-home.md#access)
- [Alertmanager](sources/alertmanager.md#access)
- [Beszel](sources/beszel.md#access)
- [Docker Engine](sources/docker.md#access)
- [Gatus](sources/gatus.md#access)
- [Gotify](sources/gotify.md#access)
- [Grafana](sources/grafana.md#access)
- [Healthchecks](sources/healthchecks.md#access)
- [Home Assistant](sources/home-assistant.md#access)
- [Kubernetes](sources/kubernetes.md#access)
- [Loki](sources/loki.md#access)
- [Metrics](sources/metrics.md#access)
- [ntfy](sources/ntfy.md#access)
- [OpenSearch](sources/opensearch.md#access)
- [OPNsense](sources/opnsense.md#access)
- [Prometheus](sources/prometheus.md#access)
- [Proxmox Backup Server](sources/proxmox-backup.md#access)
- [Proxmox VE](sources/proxmox.md#access)
- [Scrutiny](sources/scrutiny.md#access)
- [Tailscale](sources/tailscale.md#access)
- [UniFi Network](sources/unifi.md#access)
- [Uptime Kuma](sources/uptime-kuma.md#access)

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
never uploads them. Normal CI does not run it. The lane is a diagnostic. The
matrix must not claim live verification for an upstream version or for a
release of this project until a complete record for both is on the
[verification records](verification-records.md) page.

## Adding a fixture

1. Identify the upstream release or official document.
2. Remove tokens, ping URLs, private addresses, personal data, and instructions.
3. Use example hostnames and synthetic identifiers. A captured payload follows
   the `captured-replay` level of the provenance file instead, and its entry
   names the image digest and the removed families.
4. Record the file, anchor, level, and notes in the provenance table.
5. Add or extend an offline replay test.
6. Keep execution reports outside the repository and do not upload them as
   Actions artifacts.
