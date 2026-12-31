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
target claims live verification and this page has no record for it. An adapter
record must name the adapter and the current metadata release, and must have
every line of the format below. The test cannot confirm that the read happened.
A maintainer confirms it in review.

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

- The release must equal `Metadata release` in `platforms.md`. A record for an
  old release cannot support a current claim.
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

The records below are live checks of release v0.4.0. Each check ran against a
disposable service with synthetic data on a loopback binding. Each record
names its sanitized transcript, which stays outside the repository. A record
supports the live claim of the adapter row that names it, and only for the
release that the record names.

A maintainer ran the published release binary against a disposable service
for each check. The maintainer added each sanitized record by hand in a pull
request. The opt-in live lane in [upstream fixtures](upstream-fixtures.md) is
a diagnostic. `--validate` and `--doctor` alone never produce a record.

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
