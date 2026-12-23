# Transport-blocked sources

The server reads evidence with HTTP `GET` only. Each destination is fixed at
startup, and no tool argument can supply a URL, query, selector, or path. This
page records the popular products that cannot meet that contract.

A product on this page has no adapter. The server does not contact it. A
transport exception needs an explicit project decision and a separate security
review. Silence is not an exception.

## The contract

These rules decide whether a product fits:

1. The read is `GET`.
2. The destination and its query are fixed in the configuration.
3. No credential appears in a URL, in a tool result, or in a log.
4. `internal/httpx` builds every request. It refuses a redirect and ignores
   proxy environment variables.

`internal/httpx/client.go` builds a `GET` request and no other method. The test
`internal/httpx/no_mutation_test.go` fails when adapter source names another
method, builds its own HTTP client or request, opens a socket, or names a
WebSocket package. The test searches source text, so a reviewer must still
examine each new adapter and each new dependency.

## Pi-hole v6

Affected versions: Pi-hole v6 and later. Version 6 moved the API into the
`pihole-FTL` binary. The older `admin/api.php` API is also blocked, for a
different reason.

### Blocking behaviour

- Authentication is a session flow. The client sends `POST /api/auth` with a
  password, or an application password, and optional TOTP value.
- A successful login returns a session identifier (`sid`) and a validity in
  seconds. The published example shows `validity: 300`.
- The client sends the `sid` in the request URI, in the payload, in the
  `X-FTL-SID` header, or in the `sid` cookie. Cookie mode also needs the
  `X-FTL-CSRF` header.
- Each successful request extends the session. An idle session expires, and
  the client logs in again.
- The API limits the login rate and the number of concurrent sessions.
- Logout is `DELETE /api/auth`.

Sources:
[Pi-hole API authentication](https://docs.pi-hole.net/api/auth/) and
[Pi-hole v6 announcement](https://pi-hole.net/blog/2025/02/18/introducing-pi-hole-v6/).

### Why the contract refuses it

- `POST` is outside the contract. A login also creates a session on the
  product, and the server must not change a product that it reads.
- A session identifier expires. It cannot come from a value that is fixed at
  startup.
- A `sid` in the request URI is a credential in a query string. The
  configuration refuses a query in `base_url`.
- The older API puts a token in the query, for example
  `admin/api.php?status&auth=<TOKEN>`. The configuration refuses that shape
  too. See the
  [Pi-hole authentication notice](https://pi-hole.net/blog/2022/11/17/upcoming-changes-authentication-for-more-api-endpoints-required/).

### What the server can collect

- Nothing. No adapter reads Pi-hole.
- Pi-hole skips authentication when the web interface has no password. A `GET`
  then answers without a `sid`. That configuration removes access control from
  the management interface. The project does not accept it as a workaround.

### Exporter alternative

Run an exporter next to Pi-hole. The exporter owns the Pi-hole credential and
publishes Prometheus text at one fixed destination. The `metrics` adapter reads
that text with one `GET`, so the destination is a valid `base_url` of a
`metrics` source:

```yaml
sources:
  pihole-exporter:
    kind: metrics
    base_url: http://pihole-exporter.example.internal:9617
services:
  - id: dns
    display_name: DNS
    sources:
      metrics:
        source: pihole-exporter
        families: [pihole_queries_total]
        labels: [status]
```

The adapter adds the fixed path `/metrics` and states `Accept` for Prometheus
text 0.0.4 and OpenMetrics 1.0. Both allowlists are mandatory. See
[API compatibility](api-compatibility.md#metrics).

Use these rules for the exporter:

- Give the exporter an application password, not the web password. The cited
  page describes no read-only scope for it, so treat it as a full credential.
  Keep it in the exporter only.
- Bind the exporter to the monitoring network only.
- Keep the exporter outside this repository. This project does not audit it.
- Read the exposition format in the
  [Prometheus exposition formats](https://prometheus.io/docs/instrumenting/exposition_formats/).

## TrueNAS 26 and 27

Affected versions: TrueNAS 26 and later. The TrueNAS 26 page covers the beta
releases and states that TrueNAS 26 is renamed TrueNAS 27. The TrueNAS 27 page
covers 27-RC.1 and later. The REST API was deprecated in TrueNAS 25.04 and is
removed in this release.

### Blocking behaviour

- The current API is versioned JSON-RPC 2.0 over WebSocket.
- API keys are user-linked. They allow password-equivalent access to the
  middleware, and they are not subject to the 2FA setting of the user.
- TrueNAS revokes a user-linked API key that a client sends over plain HTTP.

Sources:
[TrueNAS 26 API reference](https://www.truenas.com/docs/scale/26/api/) and
[TrueNAS 27 API reference](https://www.truenas.com/docs/scale/27/api/).

### Why the contract refuses it

- The server has no WebSocket transport. `internal/httpx` sends one `GET` and
  reads one response body.
- A JSON-RPC request names its method in the message, not in the URL. A fixed
  URL therefore does not limit the connection to read operations.
- A WebSocket handshake is an upgrade request. The server does not send an
  `Upgrade` header, and the contract has no exception for one.

### What the server can collect

- Nothing. No adapter reads TrueNAS.
- The removed REST API is not a fallback. TrueNAS 26 and later do not serve it.

### Exporter alternative

TrueNAS gathers its metrics with Netdata. The official pages describe two paths:

- A Reporting Exporter pushes metrics to another service. `GRAPHITE` is the only
  type today. This server receives no push and has no Graphite adapter, so this
  path needs a separate service that offers a `GET` read. See
  [Configuring reports](https://www.truenas.com/docs/scale/27/reporting/configreports/).
- The Netdata application can be installed on TrueNAS, as the same page states.
  Netdata serves Prometheus text at
  `/api/v1/allmetrics?format=prometheus`. See
  [Netdata with Prometheus](https://learn.netdata.cloud/docs/exporting-metrics/prometheus).
  The TrueNAS page does not state that the application exposes this path. Confirm
  it on your system.

Use these rules for either path:

- Prefer a path that holds no TrueNAS API key. If an exporter needs a key,
  create a service account with only the necessary access rights, and link the
  key to it. Do not use an administrator account.
- Put the exporter or the Netdata endpoint on the monitoring network only.
- Keep the exporter outside this repository.
- The Netdata path needs a fixed query string. The current configuration
  refuses a query in `base_url`, so the server cannot read this path today.

## Review that an exception needs

A transport exception is a project decision, not a code change in one adapter.
A proposal needs all of these items:

1. A written decision that names the product, the version, the transport, and
   the reason that no `GET` path exists.
2. A security review of the authentication model. The review states how the
   credential is stored, how it expires, and how the server refreshes it
   without a write to a service that it monitors.
3. A fixed destination for each request. No tool argument may select a URL, a
   method, a selector, or a body.
4. A redaction rule for every session identifier. The identifier must not
   reach a tool result, a log, or the audit file.
5. A local test server that records the method and the destination, with a
   test that fails on an unexpected method. A skipped test is not proof.
6. An entry on this page with the versions and the limits of the exception.

Until a decision exists, the answer is no. Do not add `POST`, `DELETE`,
WebSocket, session login, or a query credential to an adapter.

## Limits of this page

The `metrics` adapter reads these examples when the exporter serves the fixed
path `/metrics` without a query. Its fixtures are in
`internal/adapters/upstream/testdata/metrics`. An exposition shape that differs
from those fixtures needs a fixture and an entry on this page.
