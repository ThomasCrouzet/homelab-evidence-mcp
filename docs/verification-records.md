# Verification records

This page defines how the project records a verification result. It separates
three levels. A weaker level never stands for a stronger one.

## Levels

- **Build verification**: the release workflow built the target and the
  candidate executed on a native runner for that target.
- **Fixture verification**: offline replay tests or the native smoke suite
  passed. The input is a local fixture with synthetic values.
- **Live verification**: a read ran against a real service, and a sanitized
  record on this page documents it.

Fixture verification says nothing about a deployed upstream version. A fixture
result covers one adapter code path and one documented response shape. A
fixture result is never presented as live verification.

## Declared level

The `Compatibility:` line of each adapter in
[upstream fixtures](upstream-fixtures.md) declares its level. The platform matrix
in [platform validation](platforms.md) declares the level of each target.

A test in `internal/docscheck` reads both pages. It fails when an adapter or a
target claims live verification and this page has no record for it. A live claim
of an adapter names the tested release, for example
`Compatibility: live-verified on v0.4.0`. Its record must name the same adapter
and the same release, and must have every line of the format below. The test
cannot confirm that the read happened. A maintainer confirms it in review.

## Record format

A record is a level-two section with an identifier of the form `VR-0001`. It has
these lines:

```text
## VR-0000

Release: v0.4.0
Source: docker
Upstream version: 1.56
Date: 2026-12-23
Method: GET /containers/json?all=true
Endpoints: /containers/json?all=true
Credential scope: read-only proxy rule, no configuration access
Evidence: redacted transcript, stored outside the repository
Result: pass, container list parsed, freshness equal to the source time
```

These rules apply to a record:

- The release is the release of this project that the check ran. It must be a
  tag of the repository, and it must not be newer than `Metadata release` in
  `platforms.md`.
- The `Compatibility:` line of the adapter row must name the same release.
- A record is a dated fact about its release. It stays valid after a new release,
  and it never supports a claim about another release. Do not change the release
  of a record. Add a record when a check runs with another release.
- The source must equal the adapter directory name in `internal/adapters`.
- The upstream version is the release of the service that the check used. The
  `Upstream version:` line of the adapter row must have the same version.
- The method must be `GET` with the read path. It must not contain a
  credential.
- The endpoints line names the path or paths that the read called.
- The credential scope states what the token could do. It never holds the
  token value.
- The evidence names a sanitized artifact outside the repository. Do not
  commit a transcript.
- The result starts with `pass`, `fail`, or `partial`. Only a record that starts
  with `pass` supports a live claim.

The `Evidence:` line of the adapter row must name the record identifier.

The `internal/docscheck` test refuses a record with a missing line. It also
refuses a line of this page with a private address, a loopback name, a local
hostname, or a value that looks like a credential. The patterns cannot find
every leak, so a reviewer must read each record.

Do not create a record from a fixture. Do not create a record from a replay.
Do not create a record for a source that the server cannot read with HTTP GET.

A version string that `--doctor` reports comes from one opt-in read. It is not
a verification record. Only a sanitized record on this page can support a live
claim about an adapter.

## Records

The records below are live checks of release v0.4.0. Each check ran a
disposable service on a loopback binding, and each read returned the real
values of its service. Each service held synthetic data and generated
credentials, with one exception. The metrics check VR-0011 read the real
counters of the host through a disposable node_exporter, and its record states
that exception. Each record names its sanitized transcript, which stays
outside the repository. A record supports the live claim of the adapter row
that names it, and only for the release that the record names.

A maintainer ran the published release binary against a disposable service
for each check. The maintainer added each sanitized record by hand in a pull
request. The opt-in live lane in [upstream fixtures](upstream-fixtures.md) is
a diagnostic. `--validate` and `--doctor` alone never produce a record.

No record exists for the tailscale adapter. The check needs a tailnet
account, which is a personal account that the campaign cannot create. The
written reason is in the [upstream fixtures](upstream-fixtures.md) matrix.
The unifi adapter holds live record VR-0021 below, the opnsense adapter holds
live record VR-0020 below, the proxmoxbackup adapter holds live record
VR-0018 below, and the proxmox adapter holds live record VR-0019 below.

## VR-0001

Release: v0.4.0
Source: gatus
Upstream version: 5.38.0
Date: 2026-12-31
Method: GET /api/v1/endpoints/statuses
Endpoints: /api/v1/endpoints/statuses
Credential scope: none for the public status route. With security.basic the
  read needs the full basic auth credential, because Gatus has no read-only
  scope.
Evidence: sanitized transcript VR-0001-gatus.txt, stored outside the
  repository
Result: pass, one endpoint item matched the raw status response field by
  field. With security.basic enabled, a wrong basic auth credential returned
  authentication_failed. A stopped service returned upstream_error.

## VR-0002

Release: v0.4.0
Source: loki
Upstream version: 3.7.9
Date: 2026-12-31
Method: GET /loki/api/v1/query_range
Endpoints: /loki/api/v1/query_range
Credential scope: a generated token that a GET-only proxy accepts on the
  query route only. The Loki server itself has no authentication.
Evidence: sanitized transcript VR-0002-loki.txt, stored outside the
  repository
Result: pass, three log line items matched the raw query response with exact
  source timestamps. A wrong token returned authentication_failed. A stopped
  service returned upstream_error.

## VR-0003

Release: v0.4.0
Source: healthchecks
Upstream version: 5.0.3
Date: 2026-12-31
Method: GET /api/v3/checks/
Endpoints: /api/v3/checks/
Credential scope: a read-only project API key on the X-Api-Key header. The
  server refuses a write with this key and omits uuid and ping_url from the
  read response.
Evidence: sanitized transcript VR-0003-healthchecks.txt, stored outside the
  repository
Result: pass, two check items matched the raw response, and the read-only
  key was refused on a write route. A wrong key returned
  authentication_failed. A stopped service returned upstream_error.

## VR-0004

Release: v0.4.0
Source: beszel
Upstream version: 0.21.1
Date: 2026-12-31
Method: GET /api/collections/systems/records
Endpoints: /api/collections/systems/records
Credential scope: a record token of a readonly-role user who is a member of
  the one system. The member rule limits the list to that system, and the
  role blocks writes.
Evidence: sanitized transcript VR-0004-beszel.txt, stored outside the
  repository
Result: pass, one system item matched the raw record field by field. A wrong
  token returned HTTP 200 with an empty list, which the adapter reported as
  unmatched_binding with complete false. A stopped service returned
  upstream_error.

## VR-0005

Release: v0.4.0
Source: prometheus
Upstream version: 3.17.0
Date: 2026-12-31
Method: GET /api/v1/query
Endpoints: /api/v1/query, /api/v1/query_range, /api/v1/rules, /api/v1/alerts
Credential scope: a basic auth user behind a GET-only proxy that permits only
  the four adapter routes. Prometheus has no roles, so the proxy rule is the
  narrowest scope.
Evidence: sanitized transcript VR-0005-prometheus.txt, stored outside the
  repository
Result: pass, three items matched the raw query and alerts responses. The
  check compared the rules read by presence and produced no item, because the
  health of the rule was ok. A wrong credential returned
  authentication_failed. A stopped service returned upstream_error.

## VR-0006

Release: v0.4.0
Source: ntfy
Upstream version: 2.37.2
Date: 2026-12-31
Method: GET /{topic}/json?poll=1&since={unix}
Endpoints: /{topic}/json?poll=1&since={unix}
Credential scope: an access token of a user with read-only permission on the
  one configured topic. The token inherits the ACL of its user.
Evidence: sanitized transcript VR-0006-ntfy.txt, stored outside the
  repository
Result: pass, three notification items matched the raw poll response, and the
  source reported retention_limited with complete false. A wrong token
  returned authentication_failed. A stopped service returned upstream_error.

## VR-0007

Release: v0.4.0
Source: alertmanager
Upstream version: 0.35.1
Date: 2026-12-31
Method: GET /api/v2/status
Endpoints: /api/v2/status, /api/v2/alerts, /api/v2/silences
Credential scope: a basic auth user behind a GET-only proxy that permits only
  the three adapter routes. Alertmanager has no roles, so the proxy rule is
  the narrowest scope.
Evidence: sanitized transcript VR-0007-alertmanager.txt, stored outside the
  repository
Result: pass, two alert items and one silence item matched the raw responses.
  A wrong credential returned authentication_failed. A stopped service
  returned upstream_error.

## VR-0008

Release: v0.4.0
Source: uptimekuma
Upstream version: 2.5.13
Date: 2026-12-31
Method: GET /api/status-page/{slug}
Endpoints: /api/status-page/{slug}, /api/status-page/heartbeat/{slug}
Credential scope: none for the public status page. The documented proxy
  option was also tested with a correct and a wrong credential.
Evidence: sanitized transcript VR-0008-uptimekuma.txt, stored outside the
  repository
Result: pass, two monitor items matched the raw status page and heartbeat
  responses. A wrong proxy credential returned authentication_failed. A
  stopped service returned upstream_error.

## VR-0009

Release: v0.4.0
Source: scrutiny
Upstream version: 0.11.0
Date: 2026-12-31
Method: GET /api/summary
Endpoints: /api/summary, /api/health
Credential scope: none. The server has no authentication, so the check bound
  it to a loopback interface. The documented proxy option was also tested
  with a correct and a wrong credential.
Evidence: sanitized transcript VR-0009-scrutiny.txt, stored outside the
  repository
Result: pass, two disk items matched the raw summary response. A wrong proxy
  credential returned authentication_failed. A stopped service returned
  upstream_error.

## VR-0010

Release: v0.4.0
Source: gotify
Upstream version: 3.2.0
Date: 2026-12-31
Method: GET /application/{id}/message
Endpoints: /application/{id}/message
Credential scope: a client token of a dedicated non-admin user on the
  X-Gotify-Key header. Gotify has no token scopes, so a client token can also
  delete messages. The check used no proxy. The narrowest scope is a reverse
  proxy rule that permits `GET` on `/application/{id}/message` only, as
  `docs/sources/gotify.md` states.
Evidence: sanitized transcript VR-0010-gotify.txt, stored outside the
  repository
Result: pass, three notification items matched the raw message list, and the
  source reported retention_limited with complete false. A wrong token
  returned authentication_failed. A stopped service returned upstream_error.

## VR-0011

Release: v0.4.0
Source: metrics
Upstream version: 1.13.1
Date: 2026-12-31
Method: GET /metrics
Endpoints: /metrics
Credential scope: a bearer token on a GET-only proxy that permits the
  /metrics route only. The exporter instance served no authentication, so the
  proxy rule is the narrowest scope. The proxy returned 401 for a wrong or
  missing token and 405 for a non-GET method.
Evidence: sanitized transcript VR-0011-metrics-rerun.txt, stored outside the
  repository
Result: pass, 41 samples of the allowlisted families matched the raw
  exposition. Family names, label sets, and types matched exactly. Counter
  values increased between the raw capture and the read, as counters do. A
  family outside the allowlist never entered evidence. A wrong token returned
  authentication_failed. A stopped service returned upstream_error.

## VR-0012

Release: v0.4.0
Source: adguardhome
Upstream version: 1.0.3
Date: 2026-12-31
Method: GET /control/status
Endpoints: /control/status, /control/stats
Credential scope: a web user on a read-only proxy that permits GET on
  /control/status, /control/stats, and /control/querylog only. AdGuard Home
  has no roles, so a web credential that reads can also change the
  configuration. The proxy rule is the narrowest scope. The proxy returned
  401 for a wrong credential, 403 for a denied path, and 405 for a non-GET
  method.
Evidence: sanitized transcript VR-0012-adguardhome.txt, stored outside the
  repository
Result: pass, one resource_state item matched the raw status and statistics
  responses. The DNS running state, the protection state, and the counters
  agreed field by field. The item holds no domain, client, or upstream name.
  A wrong credential returned authentication_failed. A stopped service
  returned upstream_error.

## VR-0013

Release: v0.4.0
Source: grafana
Upstream version: 13.4.0
Date: 2026-12-31
Method: GET /api/annotations
Endpoints: /api/annotations
Credential scope: a service account token with the Viewer basic role, the
  read-capable basic role that the API of the OSS edition assigns. The
  effective permissions of the token were read with
  GET /api/access-control/user/permissions: 31 actions, including
  annotations:read on the organization scope and on the bound dashboard.
  The binding named one tag, and the read sent that tag only. The documented
  minimum permission, a token with only the fixed role
  fixed:annotations:reader, was not tested. The OSS edition of v13.4.0
  exposes no mechanism that assigns a fixed or custom role to a service
  account: the role endpoints answer 404, a provisioning file has no
  effect, and the /apis discovery lists no role resource. Fine-grained role
  assignment needs Grafana Enterprise or Cloud, a paid offering. A second
  service account with the basic role None held no annotations:read
  permission, and its read returned authentication_failed with HTTP 403.
Evidence: sanitized transcript VR-0013-grafana-rerun.txt, stored outside the
  repository
Result: pass, four annotation items matched the raw annotation list, two
  organization annotations and two dashboard annotations. The event times
  and the time_end values agreed with the raw response. The evidence kept
  only the configured tag and dropped user, login, e-mail, and avatar
  fields. A wrong token returned authentication_failed. A stopped service
  returned upstream_error.

## VR-0014

Release: v0.4.0
Source: homeassistant
Upstream version: 2026.12.3
Date: 2026-12-31
Method: GET /api/states/{entity_id}
Endpoints: /api/states/{entity_id}, /api/
Credential scope: a long-lived access token of a dedicated non-admin user
  holding the system-read-only group, the documented minimum scope. The user
  is not the owner and not in the system-admin group. In 2026.12.3 a user
  with no group cannot read entity states, so a read-only group is the
  minimum scope that reads. The user was created with the WebSocket commands
  config/auth/create, config/auth_provider/homeassistant/create, and
  config/auth/update, which assigns the group, and the user created the token
  with auth/long_lived_access_token. The adapter sent
  GET /api/states/{entity_id} for each allowlisted entity and the GET /api/
  token probe. The adapter request log holds GET requests only. It called no
  write route, no service call, and no entity list route. The same token was
  refused with HTTP 401 on a state write route and on admin routes. One
  separate probe outside the adapter read sent POST to a service route. That
  probe got HTTP 200 with an empty result and no effect. The same call as the
  admin user also returned HTTP 200 in this version. The probe is
  inconclusive, and the record claims no refusal on that route.
Evidence: sanitized transcript VR-0014-homeassistant-rerun.txt, stored
  outside the repository
Result: pass, three entity items matched the raw state responses captured
  with the same token. The state string, the domain, and the device_class
  agreed field by field. The evidence held no friendly_name, no icon, and no
  attribute outside the documented set. A wrong token returned
  authentication_failed. A stopped service returned upstream_error.

## VR-0015

Release: v0.4.0
Source: docker
Upstream version: 1.57
Date: 2026-12-31
Method: GET /containers/json?all=true
Endpoints: /containers/json?all=true
Credential scope: a read-only socket proxy that permits GET on
  /containers/json only and blocks every other route and method. The proxy
  returned 403 for a POST and for a non-allowlisted GET route. A basic auth
  proxy in front added a credential check that returned 401 for a wrong
  credential.
Evidence: sanitized transcript VR-0015-docker.txt, stored outside the
  repository
Result: pass, one container item matched the raw container list. The name,
  state, status, and image agreed field by field. The evidence held no
  environment value and no mount. A wrong credential returned
  authentication_failed. A stopped service returned upstream_error.

## VR-0016

Release: v0.4.0
Source: kubernetes
Upstream version: k3s v1.36.8+k3s1
Date: 2026-12-31
Method: GET /api/v1/namespaces/{namespace}/pods
Endpoints: /api/v1/namespaces/{namespace}/pods
Credential scope: a ServiceAccount token with a Role and RoleBinding in the
  one allowlisted namespace. The Role granted list on pods and events and
  get on replicasets in the apps group. Two requests outside the adapter read
  proved the boundary, and the server refused both with HTTP 403: a pod list
  outside the allowlisted namespace (the kube-system namespace) and a secret
  list in the allowlisted namespace. The k3s API server listened on a
  loopback binding only, inside a disposable virtual machine.
Evidence: sanitized transcript VR-0016-kubernetes.txt, stored outside the
  repository
Result: pass, two pod items matched the raw pod list for the label selector.
  The phase, the readiness, and the restart count agreed field by field. A
  pod outside the selector was not evidence. The evidence held no pod name,
  no label value, and no annotation value. A wrong token returned
  authentication_failed. A stopped service returned upstream_error. No live
  event read ran.

## VR-0017

Release: v0.4.0
Source: opensearch
Upstream version: 3.10.1
Date: 2026-12-31
Method: GET /_cluster/health?level=cluster&timeout=1000ms
Endpoints: /, /_cluster/health?level=cluster&timeout=1000ms, /{indices}/_search
Credential scope: an internal user with the cluster_monitor cluster
  privilege and the read index privilege on the one bound index only. The
  server refused the user with HTTP 403 on a search across all indices and
  on a write request.
Evidence: sanitized transcript VR-0017-opensearch.txt, stored outside the
  repository
Result: pass, one cluster health item and one log line item matched the raw
  responses. The health status and the unassigned shard count agreed field
  by field. The log line text and severity agreed with the raw search hit.
  A wrong credential returned authentication_failed. A stopped service
  returned upstream_error.

## VR-0018

Release: v0.4.0
Source: proxmoxbackup
Upstream version: 4.2.0-1
Date: 2026-12-31
Method: GET /status/datastore-usage
Endpoints: /status/datastore-usage, /admin/datastore, /nodes/{node}/tasks
Credential scope: an API token of a dedicated user holding the DatastoreAudit
  role on the one configured datastore and the Audit role on /system/tasks,
  the minimum the source page names. The server generated the secret, which
  was stored mode 0600 and never printed. Token permissions cannot exceed
  the user permissions.
Evidence: sanitized transcript VR-0018-proxmoxbackup.txt, stored outside the
  repository
Result: pass, one datastore state item and one backup task event matched the
  raw responses field by field. The byte counts, the backend type, and the
  maintenance state agreed with the raw usage and datastore list rows. The
  task event carried the exact source start time, the worker type, and the
  OK state of the raw task row, and reported the last successful backup as
  observed. The failed-cron read sent the errors filter and returned no item,
  because the one task ended OK. Every task read reported retention_limited
  with complete false. A wrong credential returned authentication_failed with
  HTTP 401 after the server authentication delay of about 3 seconds; with the
  default 3 second source timeout the same read reports timeout instead. A
  stopped service returned upstream_error. The product API access log lists
  every request of the binary user agent as a GET, and the product auth log
  records the wrong credential rejection. The check ran the official 4.2-1
  ISO in a disposable virtual machine; the fixture corpus stays at 4.2.15-1.
  No live verify or prune task ran.

## VR-0019

Release: v0.4.0
Source: proxmox
Upstream version: 9.3.1
Date: 2026-12-31
Method: GET /cluster/resources
Endpoints: /cluster/resources, /nodes/{node}/status, /nodes/{node}/storage, /nodes/{node}/tasks
Credential scope: an API token of a dedicated user holding the PVEAuditor
  role on /, the role the source page names, with privilege separation
  disabled so the token inherits the user role. The server generated the
  secret, which was stored mode 0600 and never printed. The API filters
  every list by the token ACL and returns no marker for a hidden row.
Evidence: sanitized transcript VR-0019-proxmox.txt, stored outside the
  repository
Result: pass, one node item, one guest item, and two storage items matched
  the raw cluster resource and per-node rows field by field, and four task
  events carried the exact raw start times and the states of the raw status
  values, including one interrupted update task reported as failed with
  severity warning. Every task read reported retention_limited with complete
  false. A wrong credential returned authentication_failed with HTTP 401
  after the server authentication delay of about 3 seconds; with the default
  3 second source timeout the same read reports timeout instead. A stopped
  service returned upstream_error. The product API access log lists every
  request as a GET. The check ran the official 9.3-1 ISO in a disposable
  virtual machine with one synthetic guest.

## VR-0020

Release: v0.4.0
Source: opnsense
Upstream version: 26.7
Date: 2026-12-31
Method: GET /api/core/firmware/status
Endpoints: /api/core/firmware/status, /api/routes/gateway/status,
  /api/interfaces/overview/interfacesInfo, /api/core/service/search
Credential scope: an API key of a dedicated user holding only the four Web
  GUI privileges that cover the four read routes (System: Firmware, System:
  Gateways, Status: Interfaces, Status: Services). The product generated the
  user password and the API key and secret through its own user API; the
  secret was stored mode 0600 and never printed. The server cannot limit the
  key to read operations, so the user privileges are the scope.
Evidence: sanitized transcript VR-0020-opnsense.txt, stored outside the
  repository
Result: pass, seven items matched the raw responses field by field: the
  firmware item (version 26.7, state no_check with severity unknown, because
  no firmware check has run on the tested firewall and product_check is
  null), one gateway item (state none with unknown delay, loss, and stddev,
  because the raw values are ~), two interface items (state up, enabled),
  and three service items (state running). A wrong credential returned
  authentication_failed with HTTP 401 on the first route. A stopped web GUI
  reported timeout, because the loopback forward accepts the TCP connection
  while the guest port is closed; the record claims no upstream_error for
  this product. The product access log lists all 14 requests of the binary
  user agent as GET, and no non-GET request of the binary appears in it. The
  check ran the official 26.7 serial image as a live session in a disposable
  virtual machine over HTTPS with a lab CA; the fixture corpus stays at
  26.7.11. The same key was refused with HTTP 403 on
  /api/core/system/status, and it read /api/core/firmware/info with HTTP 200,
  because the firmware privilege covers the firmware routes. No firmware
  check ran, so the update and error state mappings stay unproven live.

## VR-0021

Release: v0.4.0
Source: unifi
Upstream version: 10.6.109
Date: 2026-12-31
Method: GET /v1/info, GET /v1/sites, GET /v1/sites/{siteId}/devices, and
  GET /v1/sites/{siteId}/clients?limit=0&offset=0
Endpoints: /v1/info, /v1/sites, /v1/sites/{siteId}/devices,
  /v1/sites/{siteId}/clients?limit=0&offset=0
Credential scope: an API key of a local administrator, created in the product
  through its own Users API and sent as the X-API-KEY header. The key has full
  controller authority; the product offers no read-only role for the
  integration API. The product generated the key, which was stored mode 0600 and
  never printed.
Evidence: sanitized transcript VR-0021-unifi.txt, stored outside the
  repository
Result: pass, the info, sites, devices, and clients routes answered with HTTP
  GET on a real console, the configured site resolved against the sites list,
  the complete empty device list produced the explicit missing item for the
  configured device, and the clients item held client_count 0, equal to
  totalCount 0 of the raw answer at limit=0. A wrong key returned
  authentication_failed with HTTP 401. A stopped service returned
  upstream_error. The product access log lists all 12 requests of the check as
  GET. No device was adopted: the devices and clients routes answered with
  empty lists, so no device state was read, and the device mapping, the
  statistics route, a nonzero client count, and pagination stay unproven live.
  The check ran UniFi OS Server 6.0.27 with the Network Application 10.6.109
  in a disposable virtual machine, with a local administrator and no Ubiquiti
  account; the fixture corpus stays at the integration API 11.1.61.
