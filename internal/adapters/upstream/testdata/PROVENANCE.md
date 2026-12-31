# Upstream fixture provenance

These fixtures are test source. Every fixture but one holds synthetic values.
One fixture, `metrics/node/node-metrics-v1.13.1.txt`, is a captured payload:
the bytes of one `GET /metrics` answer of a disposable prom/node-exporter
v1.13.1 container. No test contacts a live upstream service. The capture ran
once, outside the tests, and every replay reads the committed file.
The review date is 2026-11-05 for Gatus, Docker, Loki, Healthchecks, Beszel, and
ntfy, 2026-12-22 for all other adapters, 2026-12-29 for the metrics profile
fixtures, and 2026-12-31 for the captured node_exporter fixture. The `# HELP`
lines of the metrics profile fixtures are paraphrases of the upstream
description strings, not byte-for-byte copies. The captured fixture keeps its
`# HELP` lines byte for byte.

Verification levels:

- `documented-replay`: the structure follows the identified upstream release or
  official API document. The values are synthetic. The bytes were not captured
  from a live instance.
- `captured-replay`: the bytes were captured from one answer of a live instance
  of the identified release. No line was edited. Complete families were removed
  only when the entry names them. No host name, address, serial, device, or
  mount name of the capture host remains in the file.
- `synthetic-contract`: an adapter edge case that is not an upstream example.

## Files

- `gatus/statuses-v5.38.0.json`: Gatus v5.38.0 statuses API.
  Level: documented-replay. Covers success, failure, numeric duration, and
  empty results.
- `gatus/statuses-empty.json`: Gatus v5.38.0.
  Level: synthetic-contract. Covers an empty endpoint array.
- `docker/containers-v1.56.json`: Docker Engine API v1.56.
  Level: documented-replay. Covers a running healthy container, labels, and
  unused fields.
- `docker/containers-empty.json`: Docker Engine API v1.56.
  Level: synthetic-contract. Covers an empty container array.
- `loki/query-range-v3.7.9.json`: Grafana Loki v3.7.9 query range API.
  Level: documented-replay. Covers one stream, two timestamps, and an error
  line.
- `loki/query-range-invalid-timestamp.json`: Grafana Loki v3.7.9.
  Level: synthetic-contract. Covers an invalid timestamp that is discarded.
- `healthchecks/checks-v3-readonly.json`: Healthchecks v5.0.3 Management API v3.
  Level: documented-replay. Covers a read-only key with `unique_key` and no
  `uuid`.
- `healthchecks/checks-v3-array.json`: Healthchecks v5.0.3 Management API v3.
  Level: documented-replay. Covers a bare array with a full-access `uuid`.
- `healthchecks/checks-v3-empty.json`: Healthchecks v5.0.3 Management API v3.
  Level: synthetic-contract. Covers an empty checks array.
- `beszel/systems-page-1-v0.21.1.json`: Beszel v0.21.1 PocketBase collection.
  Level: documented-replay. Covers page 1 of 2 with current metrics.
- `beszel/systems-page-2-v0.21.1.json`: Beszel v0.21.1.
  Level: documented-replay. Covers page 2 of 2 with an offline system and zero
  metrics.
- `beszel/systems-empty.json`: Beszel v0.21.1.
  Level: synthetic-contract. Covers a complete empty collection.
- `ntfy/replay-v2.37.2.ndjson`: ntfy v2.37.2 replay poll API.
  Level: documented-replay. Covers message and keepalive lines with the default
  priority.
- `ntfy/replay-array-v2.37.2.json`: ntfy v2.37.2.
  Level: documented-replay. Covers the JSON array form with high priority.
- `prometheus/query-vector-v3.17.0.json`: Prometheus v3.17.0 HTTP API.
  Level: documented-replay. Covers an instant vector with one sample.
- `prometheus/query-range-matrix-v3.17.0.json`: Prometheus v3.17.0 HTTP API.
  Level: documented-replay. Covers a range matrix with two series and two
  samples each.
- `prometheus/rules-v3.17.0.json`: Prometheus v3.17.0 HTTP API.
  Level: documented-replay. Covers a healthy rule group.
- `prometheus/alerts-v3.17.0.json`: Prometheus v3.17.0 HTTP API.
  Level: documented-replay. Covers one firing alert with an active time.
- `prometheus/query-scalar-v3.17.0.json`: Prometheus v3.17.0 HTTP API.
  Level: documented-replay. Covers a scalar result.
- `prometheus/query-empty-v3.17.0.json`: Prometheus v3.17.0 HTTP API.
  Level: documented-replay. Covers an empty instant vector.
- `alertmanager/alerts-v0.35.1.json`: Alertmanager v0.35.1 API v2 alerts
  route. Level: synthetic-contract. Covers an active alert, a silenced alert, and
  a record whose `endsAt` has passed. The record shape follows the OpenAPI
  document. The server does not send a zero or a passed `endsAt`.
- `alertmanager/silences-v0.35.1.json`: Alertmanager v0.35.1 API v2
  silences route. Level: documented-replay. Covers an active and an expired
  silence with matchers.
- `alertmanager/status-v0.35.1.json`: Alertmanager v0.35.1 API v2 status
  route. Level: documented-replay. Covers the cluster state and a running
  configuration that the adapter must not keep.
- `alertmanager/alerts-malformed-v0.35.1.json`: Alertmanager v0.35.1 API v2
  alerts route. Level: synthetic-contract. Covers one valid record, one
  record with a wrong label type, and one record without a fingerprint.
- `metrics/prometheus-text-v0.0.4-synthetic.txt`: Prometheus text exposition
  format 0.0.4, as the Prometheus document states it.
  Level: synthetic-contract. Covers a counter, a gauge, a histogram with three
  buckets and `+Inf`, a summary with two quantiles, build information, and a
  label set. No sample has a timestamp, because a scrape carries no event time.
- `metrics/zfs/zfs-pools-healthy-v0.1.2.txt`: katbyte/zfs-exporter v0.1.2
  `GET /metrics` page, as the readings document of that release tag describes
  it. Level: documented-replay. Covers an online pool, a finished scrub
  without errors, the capacity readings, and the vdev state. The values are
  synthetic. The disk identity and build information lines stay outside the
  profile allowlist.
- `metrics/zfs/zfs-pools-degraded-v0.1.2.txt`: same exporter and tag. Level:
  documented-replay. Covers a degraded pool and vdev, checksum errors, and
  data errors.
- `metrics/zfs/zfs-pools-offline-v0.1.2.txt`: same exporter and tag. Level:
  documented-replay. Covers an offline pool with `zfs_up` 0 and no scrub
  readings, because the pool never scrubbed.
- `metrics/zfs/zfs-pools-scrubbing-v0.1.2.txt`: same exporter and tag. Level:
  documented-replay. Covers a running scrub with its progress readings and no
  end reading.
- `metrics/zfs/zfs-pools-malformed-v0.1.2.txt`: the page shape of the same
  exporter. Level: synthetic-contract. Covers four sample lines that break the
  text format grammar next to three valid lines.
- `metrics/nut/nut-ups-normal-v3.3.0.txt`: DRuggeri/nut_exporter v3.3.0
  telemetry page, as the README and the collector source of that release tag
  describe it. Level: documented-replay. Covers an online, charging UPS with
  the default status flags and the battery, runtime, and load readings. The
  values are synthetic. The device information and input voltage lines stay
  outside the profile allowlist. The page assumes a `--nut.vars_enable` list
  that names `battery.charge`, `battery.charge.low`, `battery.runtime`,
  `battery.runtime.low`, `ups.load`, and `ups.status`, because the default
  list of the exporter omits `battery.charge.low`, `battery.runtime`, and
  `battery.runtime.low`.
- `metrics/nut/nut-ups-low-battery-v3.3.0.txt`: same exporter and tag. Level:
  documented-replay. Covers an on-battery UPS with the low battery flag set.
- `metrics/nut/nut-ups-unavailable-v3.3.0.txt`: the answer of the same
  exporter when the NUT server is unreachable. Level: synthetic-contract.
  The test serves the body with HTTP 500, as the exporter handler answers on
  a collection failure. The error text is synthetic.
- `metrics/nut/nut-ups-malformed-v3.3.0.txt`: the page shape of the same
  exporter. Level: synthetic-contract. Covers four sample lines that break
  the text format grammar next to two valid lines.
- `metrics/node/node-metrics-v1.13.1.txt`: prom/node-exporter v1.13.1
  `GET /metrics` answer, captured on 2026-12-31 from a disposable container of
  the development Docker daemon. Product: Prometheus node_exporter. Version:
  1.13.1, verified with `node_exporter --version` inside the container. Image:
  `prom/node-exporter:v1.13.1` pinned by the manifest digest
  `sha256:7296504d4ada44b7d7ab4431e27e9f9900d8488f8d55842f4b12ae2704e16dfe`
  (linux/amd64 image `sha256:f99f6e8dcad00fb95ff9fe81ceb1e6442fd9b4180f177da02e8437c845d570eb`).
  Command: `docker run -d --publish 127.0.0.1:19100:9100 <image>
  --collector.disable-defaults --collector.cpu --collector.loadavg`, then one
  `GET http://127.0.0.1:19100/metrics`. The container mounted no host path and
  used no host network and no host PID. Level: captured-replay. Families
  removed: none. No line was edited; the file holds the answer bytes as they
  came. The disabled default collectors keep every host name, address, serial,
  device, and mount name out of the page, and each kept line was read against
  the names, addresses, devices, and mounts of the capture host. The kernel
  values of the host (cpu seconds, load averages) stay in the file; they name
  no host identity. Size: 18611 bytes. SHA-256:
  `3c139381aa430aeaf7e0398aff955c129ebc28fdb7319f9519a78a269eeda056`.
- `proxmox-backup/datastore-usage-4.2.15-1.json`: Proxmox Backup Server
  4.2.15-1 `GET /status/datastore-usage`. Level: documented-replay. Covers the
  configured datastore, a second datastore under `s3`, and an estimate.
- `proxmox-backup/datastore-admin-4.2.15-1.json`: Proxmox Backup Server
  4.2.15-1 `GET /admin/datastore`. Level: documented-replay. Covers a free-text
  comment that must stay out of evidence and a maintenance property string.
- `proxmox-backup/tasks-success-4.2.15-1.json`: Proxmox Backup Server
  4.2.15-1 `GET /nodes/{node}/tasks`. Level: documented-replay. Covers a
  finished backup task with status `OK`. The fields of each task fixture follow
  `into_task_list_item` in `src/api2/node/tasks.rs`. The status text follows the
  `TaskState` display in `proxmox-rest-server/src/worker_task.rs`. Both files
  were read on the master branch on 2026-12-22, not at the release tag.
- `proxmox-backup/tasks-failed-4.2.15-1.json`: Proxmox Backup Server
  4.2.15-1 `GET /nodes/{node}/tasks`. Level: documented-replay. Covers a
  finished backup task. Its status is the raw error message without a prefix.
- `proxmox-backup/tasks-warnings-4.2.15-1.json`: Proxmox Backup Server
  4.2.15-1 `GET /nodes/{node}/tasks`. Level: documented-replay. Covers a
  finished prune job with status `WARNINGS: 2`.
- `proxmox-backup/tasks-running-4.2.15-1.json`: Proxmox Backup Server
  4.2.15-1 `GET /nodes/{node}/tasks`. Level: documented-replay. Covers a
  running backup task without the `endtime` and `status` fields.
- `proxmox-backup/tasks-empty-4.2.15-1.json`: Proxmox Backup Server
  4.2.15-1 `GET /nodes/{node}/tasks`. Level: synthetic-contract. Covers an
  empty task history inside the window.
- `proxmox-backup/tasks-stale-4.2.15-1.json`: Proxmox Backup Server
  4.2.15-1 `GET /nodes/{node}/tasks`. Level: synthetic-contract. Covers a
  successful backup task that is older than the default task span.

- `metrics/openmetrics-v1.0.0-counter-unit.txt`: OpenMetrics v1.0.0 test vector
  `tests/testdata/parsers/counter_unit/metrics.txt`, byte for byte from the
  release tag, licence Apache License 2.0.
  Level: documented-replay. Covers `# UNIT`, the `_total` and `_created`
  suffix, and the `# EOF` marker.
- `kubernetes/pods-v1.36.8.json`: Kubernetes v1.36.8 core v1 PodList.
  Level: documented-replay. Covers running, pending, failed, restarting, and
  terminating pods. The deleted pod `media-worker-2` is absent from this list,
  because a list cannot show a deleted object.
- `kubernetes/events-v1.36.8.json`: Kubernetes v1.36.8 core v1 EventList.
  Level: documented-replay. Covers Normal and Warning events, a series count,
  and a `Killing` event for the deleted pod `media-worker-2` that is absent from
  the pod list.
- `proxmox/cluster-resources-9.x.json`: Proxmox VE 9.x `/cluster/resources`
  route. Level: documented-replay. Covers an online, an offline, and an unknown
  node, a running, a stopped, and an unknown guest, an available, a shared, and
  an unknown storage, and one pool record.
- `proxmox/node-status-9.x.json`: Proxmox VE 9.x `/nodes/{node}/status` route.
  Level: documented-replay. Covers the load average array, which holds strings,
  and the uptime. The fixture omits `pveversion`.
- `proxmox/node-storage-9.x.json`: Proxmox VE 9.x `/nodes/{node}/storage` route.
  Level: documented-replay. Covers an active local directory storage and an
  inactive shared NFS storage.
- `proxmox/task-list-9.x.json`: Proxmox VE 9.x `/nodes/{node}/tasks` route.
  Level: documented-replay. Covers a finished OK task, a finished failed task
  with free status text, and an active task with status `RUNNING` and without an
  end time. The status texts follow `PVE/API2/Tasks.pm` and `PVE/UPID.pm` on the
  master branch, read on 2026-12-22.
- `opnsense/firmware-status-26.7.11.json`: OPNsense 26.7.11
  `/api/core/firmware/status` response with `status: none` and a non-null
  `product_check`. Level: documented-replay. Field names follow
  `src/opnsense/mvc/app/controllers/OPNsense/Core/Api/FirmwareController.php`
  lines 109 to 125 and 320 to 328 at tag 26.7.11, and the product keys follow
  `src/opnsense/scripts/firmware/product.php` lines 32 to 56. The selected
  fields are `status`, `product.product_version`, and
  `product.product_check`. The mirror, licence, and message text are dropped.
- `opnsense/firmware-status-no-check-26.7.11.json`: OPNsense 26.7.11
  `/api/core/firmware/status` response with `status: none` and
  `product_check: null`. Level: documented-replay. This is the first meaning of
  `none`: no version check has run
  (`FirmwareController.php` lines 115 to 120).
- `opnsense/firmware-status-update-26.7.11.json`: OPNsense 26.7.11
  `/api/core/firmware/status` response with `status: update`,
  `status_reboot: "1"`, and the pass-through fields of
  `/tmp/pkg_upgrade.json`. Level: documented-replay. Field names follow
  `FirmwareController.php` lines 122 to 320 and the package arrays in lines
  131 to 205. The adapter reads only `status`, `status_reboot`,
  `needs_reboot`, `product.product_version`, and `product.product_check`.
- `opnsense/gateway-status-26.7.11.json`: OPNsense 26.7.11
  `/api/routes/gateway/status` response with `status: ok` and two gateway
  records. Level: documented-replay. The envelope follows
  `src/opnsense/mvc/app/controllers/OPNsense/Routes/Api/GatewayController.php`
  lines 40 to 52. The record fields `name`, `status`, `loss`, `delay`, and
  `stddev` follow `src/opnsense/scripts/routes/gateway_status.php` lines 38 to
  79. The units and the `~` unknown value follow
  `src/etc/inc/plugins.inc.d/dpinger.inc` lines 331 to 333 and 372 to 376.
  Address, monitor, and translated text are dropped.
- `opnsense/interfaces-info-26.7.11.json`: OPNsense 26.7.11
  `/api/interfaces/overview/interfacesInfo` response with an up interface and a
  not-up interface. Level: documented-replay. The recordset envelope follows
  `src/opnsense/mvc/app/controllers/OPNsense/Base/ApiControllerBase.php` lines
  185 to 189 and the route follows
  `src/opnsense/mvc/app/controllers/OPNsense/Interfaces/Api/OverviewController.php`
  lines 246 to 253. The fields `identifier`, `status`, and `enabled` follow
  lines 164 to 183. Device, description, address, MAC, link type, and routes
  are dropped.
- `opnsense/service-search-26.7.11.json`: OPNsense 26.7.11
  `/api/core/service/search` response with a running and a not-running service.
  Level: documented-replay. The record fields `id`, `locked`, `running`,
  `description`, and `name` follow
  `src/opnsense/mvc/app/controllers/OPNsense/Core/Api/ServiceController.php`
  lines 44 to 62. The recordset envelope follows `ApiControllerBase.php` lines
  185 to 189. The adapter reads only `id`, `running`, and `locked`.
- `adguard-home/status-v1.0.3.json`: AdGuard Home v1.0.3 `GET /control/status`
  route. Level: documented-replay. Field names and types follow
  `internal/home/control.go:100-119` at tag `v1.0.3`, read on 2026-12-22.
  `start_time` is a number of milliseconds with a decimal part, as
  `JSONTime.MarshalJSON` in `internal/aghhttp/json.go` writes it. The values are
  synthetic.
- `adguard-home/stats-v1.0.3.json`: AdGuard Home v1.0.3 `GET /control/stats`
  route. Level: documented-replay. Field names, types, and units follow
  `internal/stats/http.go:33-55` at tag `v1.0.3`, read on 2026-12-22. The values
  are synthetic.
- `adguard-home/status-not-running-v1.0.3.json` and
  `adguard-home/stats-empty-v1.0.3.json`: AdGuard Home v1.0.3 coverage for a
  stopped DNS server with protection off and for an empty statistics window.
  Level: synthetic coverage of the same documented fields. The values are
  synthetic.
- `adguard-home/querylog-page1-v1.0.3.json` and
  `adguard-home/querylog-page2-v1.0.3.json`: AdGuard Home v1.0.3
  `GET /control/querylog` pages. Level: documented-replay. Field names and
  types follow `internal/querylog/json.go:15-67` at tag `v1.0.3`, read on
  2026-12-22. The dropped fields (answers, upstream, ECS, rules, client and
  service names) appear only to prove that the adapter does not report them.
  Every hostname and address is an example value in the `invalid` domain or
  the documentation ranges.

- `homeassistant/state-available-2026.12.3.json`: Home Assistant Core
  2026.12.3 `GET /api/states/{entity_id}`. Level: documented-replay. Fields
  follow `State.as_dict` in `homeassistant/core.py`; the `last_reported`,
  `last_updated`, `context` and free-form attributes are present. The sensor
  state and attribute values are synthetic.
- `homeassistant/state-unavailable-2026.12.3.json`: Home Assistant Core
  2026.12.3 `GET /api/states/{entity_id}` with the plain state string
  `unavailable`. Level: documented-replay.
- `homeassistant/state-unknown-2026.12.3.json`: Home Assistant Core 2026.12.3
  `GET /api/states/{entity_id}` with the plain state string `unknown`.
  Level: documented-replay.
- `homeassistant/entity-not-found-2026.12.3.json`: Home Assistant Core
  2026.12.3 HTTP 404 body of the entity state view, from
  `components/api/__init__.py`. Level: documented-replay.
- `homeassistant/history-minimal-2026.12.3.json`: Home Assistant Core 2026.12.3
  `GET /api/history/period/{start}` with `skip_initial_state`,
  `minimal_response` and `no_attributes`. Level: documented-replay. The first
  inner row follows the 5-key `LazyState.as_dict` shape in
  `components/recorder/models/state.py`. Reduced rows carry `state` and
  `last_changed`, as `_sorted_significant_states_json` returns them in
  `components/recorder/history/__init__.py`.
- `homeassistant/history-empty-2026.12.3.json`: Home Assistant Core 2026.12.3
  history response with no state rows. Level: synthetic-contract.
- `homeassistant/logbook-2026.12.3.json`: Home Assistant Core 2026.12.3
  `GET /api/logbook/{start}` entry. Level: synthetic-contract. Covers `when`,
  `state`, `entity_id`, `name` and `message`; the adapter reads only `when`.
- Multi-entity reads follow `HistoryPeriodView.get` in
  `components/history/__init__.py:71-90` at tag 2026.12.3: `filter_entity_id`
  is split on a comma, `filter_entity_ids_by_permission` removes an entity that
  the user cannot read, and an empty list answers `200 []`. `entity_ids` in
  `components/logbook/rest_api.py:68-75` accepts a comma separated list of
  entity ids. `_entity_states_to_dict` in
  `components/recorder/history/__init__.py:943-959` keeps the requested order and
  drops an entity without rows, so the adapter attributes each inner array by
  the `entity_id` of its first `LazyState` row. `APIStatusView` at
  `components/api/__init__.py:97-106` answers `GET /api/` for any valid token,
  and `APIEntityStateView.get` at `components/api/__init__.py:240-252` raises
  `Unauthorized` for an entity without `POLICY_READ`, which the HTTP layer
  answers with 401.
- `tailscale/devices-client-v2.13.0.json`: Tailscale control API
  `GET /api/v2/tailnet/{tailnet}/devices` with the default fields. Level:
  documented-replay. The API gives no version, so the file name has the version
  of the client that the field names come from. Covers an online device with
  absent `lastSeen`, an offline device with an old `lastSeen`, a connected
  device with an old `lastSeen` and past `expires`, a device with missing
  `connectedToControl` and empty `expires`, and an external device. Names,
  addresses, user, tags, and keys use synthetic example values. The device
  schema follows `tailscale/tailscale-client-go-v2` tag v2.13.0 `devices.go`,
  read on 2026-12-22. That file says that `lastSeen` is nil on a connected
  device. The request example on <https://tailscale.com/api> shows a time, so
  the fixture has both forms.
- `grafana/annotations-v13.4.0.json`: Grafana v13.4.0
  `GET /api/annotations` bare array. Level: documented-replay. Field names follow
  `pkg/services/annotations/models.go` lines 120 to 145 (`ItemDTO`) and the
  handler `pkg/api/annotations.go` lines 38 to 86. Covers a deploy annotation
  with dashboard, panel, user, login, e-mail, avatar and data, two alert state
  changes with `newState` and `prevState` from
  `pkg/services/ngalert/state/state.go` lines 299 to 305 and 748 to 754, and a
  region annotation whose `time` is before the read window and whose `timeEnd`
  is inside it. The time filter follows
  `pkg/services/annotations/annotationsimpl/xorm_store.go` lines 395 to 396 and
  the order follows lines 445 to 447. Values are synthetic. The names, e-mail
  and avatar URL use `example.invalid`.
- `grafana/annotations-empty.json`: Grafana v13.4.0
  `GET /api/annotations`. Level: synthetic-contract. Covers an empty annotation
  array, which the adapter reads with no item and no error.
- `grafana/annotations-malformed.json`: Grafana v13.4.0
  `GET /api/annotations`. Level: synthetic-contract. Covers an object where the
  annotation list must be an array, which the adapter refuses.

- `unifi/info-11.1.61.json`: UniFi Network integration API 11.1.61
  `GET /v1/info`. Level: documented-replay. Covers `applicationVersion`.
- `unifi/sites-11.1.61.json`: UniFi Network 11.1.61 `GET /v1/sites`.
  Level: documented-replay. Covers one site page with a synthetic site id and
  example names.
- `unifi/devices-page1-11.1.61.json`: UniFi Network 11.1.61
  `GET /v1/sites/{siteId}/devices` page 1. Level: documented-replay. Covers an
  `OFFLINE` switch and a page count of 2.
- `unifi/devices-page2-11.1.61.json`: UniFi Network 11.1.61
  `GET /v1/sites/{siteId}/devices` page 2. Level: documented-replay. Covers an
  `ONLINE` access point with a synthetic firmware version.
- `unifi/devices-states-11.1.61.json`: UniFi Network 11.1.61
  `GET /v1/sites/{siteId}/devices`. Level: synthetic-contract. Covers every
  documented `state` enum value and one unknown value. All names, addresses,
  and ids are synthetic.
- `unifi/stats-11.1.61.json`: UniFi Network 11.1.61
  `GET /v1/sites/{siteId}/devices/{deviceId}/statistics/latest`.
  Level: documented-replay. Structure follows the 11.1.61 schema for the
  latest statistics of a device; the values are synthetic.
- `unifi/clients-11.1.61.json`: UniFi Network 11.1.61
  `GET /v1/sites/{siteId}/clients?limit=0&offset=0`. Level: documented-replay.
  Covers a zero-record page with a non-zero `totalCount`.
- `opensearch/elasticsearch-root-8.15.0.json`: Elasticsearch 8.15.0 `GET /`
  response. Level: documented-replay. Source: tag `v8.15.0`,
  `modules/rest-root/src/main/java/org/elasticsearch/rest/root/MainResponse.java`
  lines 63-80 (fields and tagline). The version values are synthetic.
- `opensearch/elasticsearch-root-9.6.0.json`: Elasticsearch 9.6.0 `GET /`
  response. Level: documented-replay. Source: tag `v9.6.0`, same file, lines
  63-81. The version values are synthetic.
- `opensearch/elasticsearch-health-8.15.0.json`: Elasticsearch 8.15.0
  `GET /_cluster/health?level=cluster` response. Level: documented-replay.
  Source: tag `v8.15.0`,
  `server/src/main/java/org/elasticsearch/action/admin/cluster/health/ClusterHealthResponse.java`
  lines 244-260. 9.6.0 writes the same fields plus
  `unassigned_primary_shards` (tag `v9.6.0`, same file).
- `opensearch/elasticsearch-search-8.15.0.json`: Elasticsearch 8.15.0
  `GET /{indices}/_search` response. Level: documented-replay. Source: tag
  `v8.15.0`, `server/src/main/java/org/elasticsearch/action/search/SearchResponse.java`
  lines 430-443, and `server/src/main/java/org/elasticsearch/search/SearchHits.java`
  lines 292-296 for the total hits object. 9.6.0 writes the same shapes (tag
  `v9.6.0`, `SearchHits.java` lines 292-297).
- `opensearch/root-3.10.1.json`: OpenSearch 3.10.1 `GET /` response. Level:
  documented-replay. Fields follow `MainResponse.java` lines 119 to 129 and
  `Build.java` (`distribution`). Names are synthetic under `example.internal`.
- `opensearch/health-green-3.10.1.json`,
  `opensearch/health-yellow-3.10.1.json`,
  `opensearch/health-red-3.10.1.json`: OpenSearch 3.10.1
  `GET /_cluster/health?level=cluster` responses. Level: documented-replay.
  Field names and order follow `ClusterHealthResponse.java` lines 474 to 491:
  `status`, `timed_out`, node counts, shard counts, and
  `active_shards_percent_as_number`. The three states are the upstream
  `ClusterHealthStatus` words.
- `opensearch/search-hits-3.10.1.json`: OpenSearch 3.10.1
  `GET /{index}/_search` response with two hits. Level: documented-replay.
  Fields follow `SearchResponse.java` lines 90 to 92, 351 to 353, 595 to 638,
  `SearchHits.java` lines 229 to 238, and `SearchHit.java`. The index name,
  document ids, and message text are synthetic. The `_source` fields
  `@timestamp`, `message`, `level`, and `service` are example log fields.
- `opensearch/search-partial-shard-3.10.1.json`: OpenSearch 3.10.1 search
  response with `_shards.failed` 1 and one hit. Level: documented-replay.
  The `_shards` fields follow `SearchResponse.java` lines 595 to 638. The
  failure `reason` is synthetic and the adapter does not copy it.
- `opensearch/search-empty-3.10.1.json`: OpenSearch 3.10.1 search response with
  `hits.total.value` 0 and an empty `hits.hits` array. Level:
  documented-replay. The upstream `SearchResponse` writes `total` and `hits`.
- `opensearch/search-malformed-3.10.1.json`: OpenSearch 3.10.1 search response
  with `hits.total.value` of the wrong JSON type. Level: synthetic-contract.
  The test server uses it to check that the adapter refuses a malformed value.
- `uptimekuma/status-page-2.5.13.json`: Uptime Kuma 2.5.13
  `GET /api/status-page/{slug}`. Level: documented-replay. Covers published
  monitors with ids 1 to 5, `sendUrl: false`, `sendUrl: true` with a URL and
  tags, incident text, and a maintenance list. Field names follow
  `server/routers/status-page-router.js`, `server/model/status_page.js`,
  `server/model/group.js`, and `server/model/monitor.js` at tag 2.5.13.
- `uptimekuma/heartbeat-2.5.13.json`: Uptime Kuma 2.5.13
  `GET /api/status-page/heartbeat/{slug}`. Level: documented-replay. Covers
  status numbers 0, 1, 2, and 3, an empty list, a `msg` field that is always
  empty, a null ping, an integer ping, and a `uptimeList`. The time text is
  `YYYY-MM-DD HH:mm:ss.SSS` in UTC from `R.isoDateTimeMillis(dayjs.utc())` in
  `server/model/monitor.js` and `server/routers/api-router.js`, with
  `server/jobs/clear-old-data.js` for retention. The values are synthetic.
- `scrutiny/summary-v0.11.0.json`: Scrutiny v0.11.0 `GET /api/summary`
  response. Level: documented-replay. The wrapper follows
  `webapp/backend/pkg/web/handler/get_devices_summary.go:22-29`; the map value
  follows `DeviceSummary` and `SmartSummary` in
  `webapp/backend/pkg/models/device_summary.go:18-29`. The `device` object
  follows `models/device.go:17-55` and the status values follow
  `pkg/constants.go:33-38` and `pkg/constants.go:76`. The route follows
  `webapp/backend/pkg/web/server.go:49`. The fixture has a passing disk and a
  failed disk with full device metadata. The values are synthetic.
- `scrutiny/health-ok-v0.11.0.json`: Scrutiny v0.11.0 `GET /api/health`
  success body. Level: documented-replay. The body follows
  `webapp/backend/pkg/web/handler/health_check.go:26-28`; the route follows
  `webapp/backend/pkg/web/server.go:45`.
- `scrutiny/health-fail-v0.11.0.json`: Scrutiny v0.11.0 `GET /api/health`
  failure body. Level: documented-replay. The body follows
  `webapp/backend/pkg/web/handler/health_check.go:19`, where the `error` field
  holds raw driver text. The adapter never reports that field.
- `scrutiny/summary-states-v0.11.0.json`: Scrutiny v0.11.0 summary states.
  Level: synthetic-contract. Covers status bits 1, 2, 3, unknown bit 4, the
  passed override bit 8, a stale collector date, a disk without `smart`, a
  zero collector date with zero measurements, an archived disk, and a future
  collector date. Field names and types follow the same files.
- `scrutiny/summary-missing-v0.11.0.json`: Scrutiny v0.11.0 summary with a
  different disk only. Level: synthetic-contract. Covers a configured disk
  that the summary does not contain.

- `gotify/messages-page-1-v3.2.0.json`: Gotify server v3.2.0
  `GET /application/{id}/message?limit=200` first page. Level: documented-replay.
  The shape follows `api/message.go` lines 100 to 114 (`buildWithPaging` and the
  `Paging` object with `size`, `limit`, `since`, `next`), lines 176 to 199
  (`GetMessagesWithApplication`), and lines 429 to 443 (`toExternalMessage`).
  The record fields follow `model/message.go` lines 29 to 65 (`id`, `appid`,
  `message`, `title`, `priority`, `date`, `extras`). The `next` value is the
  path and query that `buildWithPaging` builds. The messages are ordered by id
  descending, as `database/message.go` lines 65 to 76 (`Order("messages.id
  desc")`) does. The file has two messages for application 7 and one `extras`
  object that the adapter must drop.
- `gotify/messages-page-2-v3.2.0.json`: Gotify server v3.2.0
  `GET /application/{id}/message?limit=200&since=2` last page. Level:
  documented-replay. `model/paging.go` line 27 gives `since` 0 and the
  `buildWithPaging` code (lines 100 to 114) omits `next` on the last page. The
  file holds the `older-page-marker` message for pagination tests.
- `gotify/messages-empty-v3.2.0.json`: Gotify server v3.2.0 empty
  `PagedMessages` body. Level: synthetic-contract. `paging.size` is 0 and
  `paging.since` is 0, per `buildWithPaging` and `model/paging.go`.
- `gotify/messages-malformed-v3.2.0.json`: Gotify server v3.2.0 record shape
  from `model/message.go` lines 29 to 65. Level: synthetic-contract. It holds
  one valid record, one record with a string `id` (the server writes an unsigned
  integer), and one record without `message`.
- `gotify/messages-hostile-v3.2.0.json`: Gotify server v3.2.0 record shape
  from `model/message.go` lines 29 to 65. Level: synthetic-contract. It holds
  markup, a control sequence, and a NUL character in the title and message.
  The server stores message text as given (`gorm:"type:text"`), so these bytes
  can reach the adapter.
- `gotify/error-application-404-v3.2.0.json`: Gotify server v3.2.0 404 body for
  a missing application. Level: documented-replay. `api/message.go` line 191
  aborts with `errors.New("application does not exist")`, and `model/error.go`
  lines 16 to 19 give the required fields `error`, `errorCode`, and
  `errorDescription`. The adapter does not parse an error body, so the
  `errorDescription` value is a placeholder.

## Upstream references

- Scrutiny: <https://github.com/analogj/scrutiny/releases/tag/v0.11.0> and the
  route table in `webapp/backend/pkg/web/server.go`, the handlers in
  `webapp/backend/pkg/web/handler/`, the models in
  `webapp/backend/pkg/models/`, and the status constants in
  `webapp/backend/pkg/constants.go` at that tag
- Gatus: <https://github.com/TwiN/gatus/releases/tag/v5.38.0>
- Docker Engine API: <https://github.com/moby/moby/blob/docker-v29.9.3/api/swagger.yaml>
- Grafana Loki: <https://github.com/grafana/loki/releases/tag/v3.7.9>
- Healthchecks: <https://github.com/healthchecks/healthchecks/releases/tag/v5.0.3>
  and <https://healthchecks.io/docs/api/>
- Beszel: <https://github.com/henrygd/beszel/releases/tag/v0.21.1>
- ntfy: <https://github.com/binwiederhier/ntfy/releases/tag/v2.37.2> and
  <https://docs.ntfy.sh/subscribe/api/>
- Prometheus: <https://github.com/prometheus/prometheus/blob/v3.17.0/docs/querying/api.md>
  and <https://github.com/prometheus/prometheus/releases/tag/v3.17.0>
- Alertmanager: <https://github.com/prometheus/alertmanager/releases/tag/v0.35.1>
  and <https://github.com/prometheus/alertmanager/blob/v0.35.1/api/v2/openapi.yaml>
- Prometheus text format:
  <https://prometheus.io/docs/instrumenting/exposition_formats/>
- OpenMetrics 1.0.0: <https://github.com/prometheus/OpenMetrics/tree/v1.0.0> and
  <https://raw.githubusercontent.com/prometheus/OpenMetrics/v1.0.0/tests/testdata/parsers/counter_unit/metrics.txt>
- Kubernetes: <https://github.com/kubernetes/kubernetes/releases/tag/v1.36.8>
  and the core v1 PodList and EventList API documents
- Proxmox VE: <https://pve.proxmox.com/wiki/Proxmox_VE_API> and
  <https://pve.proxmox.com/pve-docs/api-viewer/apidoc.js>
- OPNsense: <https://github.com/opnsense/core/tree/26.7.11> and
  <https://docs.opnsense.org/development/how-tos/api.html>
- AdGuard Home: <https://github.com/AdguardTeam/AdGuardHome/releases/tag/v1.0.3>
  and <https://github.com/AdguardTeam/AdGuardHome/blob/v1.0.3/openapi/openapi.yaml>
- Home Assistant Core:
  <https://github.com/home-assistant/core/releases/tag/2026.12.3> and the REST
  API views in `homeassistant/components/api/__init__.py`,
  `homeassistant/components/history/__init__.py`,
  `homeassistant/components/recorder/history/__init__.py` and
  `homeassistant/components/logbook/rest_api.py` at that tag
- Tailscale: <https://tailscale.com/api> and
  <https://github.com/tailscale/tailscale-client-go-v2/releases/tag/v2.13.0>
  (`devices.go` device schema)
- UniFi Network: <https://developer.ui.com/network/v11.1.61/openapi.json>
  (official integration API 11.1.61, local console server only), with
  <https://developer.ui.com/network/v11.1.61/gettingstarted> and
  <https://developer.ui.com/network/v11.1.61/error-handling>
- OpenSearch: <https://github.com/opensearch-project/OpenSearch/releases/tag/3.10.1>
  and the server sources at that tag: `ClusterHealthResponse.java`,
  `RestClusterHealthAction.java`, `SearchResponse.java`, `RestSearchAction.java`,
  `MainResponse.java`, `RestMainAction.java`, `SearchHits.java`, and
  `SearchHit.java`
- Uptime Kuma: <https://github.com/louislam/uptime-kuma/tree/2.5.13> and the
  public status-page routes in `server/routers/status-page-router.js`,
  `server/model/status_page.js`, `server/model/heartbeat.js`,
  `server/model/monitor.js`, `server/model/group.js`, and
  `server/jobs/clear-old-data.js` at that tag. The time format follows
  `redbean-node` 0.3.3 `isoDateTimeMillis` as resolved by the tag lock file.
- Grafana: <https://github.com/grafana/grafana/tree/v13.4.0> and
  `pkg/api/api.go`, `pkg/api/annotations.go`, `pkg/services/annotations/models.go`,
  `pkg/services/annotations/annotationsimpl/xorm_store.go`,
  `pkg/services/ngalert/state/state.go` at tag v13.4.0
- Gotify: <https://github.com/gotify/server/releases/tag/v3.2.0> and the Go
  sources under `api/`, `model/`, `database/`, `router/` and `auth/` at that
  tag

## Review

Every fixture but the captured one uses example hostnames and synthetic
identifiers. The captured fixture holds real counter values of a disposable
container, and its entry states the capture and the sanitization. The corpus has
no tokens, ping URLs, private addresses, personal data, or instructions to an
agent. Do not add a captured response without a new review and a
`captured-replay` entry that names the image digest and the removed families.

The replay tests in `replay_test.go` load these files and run them through the
adapters. Normal CI stays offline and deterministic.
