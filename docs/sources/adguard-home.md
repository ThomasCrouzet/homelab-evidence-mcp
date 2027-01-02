# AdGuard Home

Read the DNS protection state and the statistics of AdGuard Home, with an
optional bounded query log.

These tools read this source: `service_status` and `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  adguard-home:
    kind: adguard_home
    base_url: http://adguard.example.internal:3000
    # AdGuard Home has no roles. A web user that reads can change the
    # configuration. Use a read-only proxy or accept that risk.
    # auth:
    #   scheme: basic
    #   username: evidence-reader
    #   password_file: /run/secrets/adguard_password

services:
  - id: example
    display_name: Example
    sources:
      adguard_home:
        source: adguard-home
        # The query log is off by default. When enabled it is bounded to two
        # pages and always reports retention_limited. The filter is fixed here.
        query_log: false
        query_log_limit: 100
        query_log_window: 24h
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

The web user database has no roles. A credential that reads the API can also
change the configuration. Accept that risk or put a read-only reverse proxy in
front that permits `GET` on `/control/status`, `/control/stats`, and
`/control/querylog` only. An instance with no web user answers without a
credential and still has that exposure.

## Behavior

The AdGuard Home adapter reads DNS state, statistics, and an optional query log
from AdGuard Home v1.0.3. The live record VR-0012 checked the status and
statistics reads of release v0.4.0 against a real server. No live query-log read
ran. The adapter has this behavior:

- `service_status` sends `GET /control/status` and `GET /control/stats`. It
  gives one `resource_state` item with the collection time.
- The item contains the DNS state, the protection state, and counters. It never
  contains a domain, a client, or an upstream name from the statistics.
- A DNS server that does not run has severity `error`. Protection that is
  paused or disabled has severity `warning`. A status without one of these two
  fields has severity `unknown` and makes the read partial. An empty or null
  answer of a route is a failed route, not a status without fields.
- The query log is off by default, because it is a browsing history. With
  `query_log: true`, `incident_context` sends `GET /control/querylog` for two
  pages at most. The binding fixes the page size and the reason filter.
- A query-log item contains the DNS status, the filtering reason, and keyed
  identifiers of the domain and the client. The key changes at each start of
  the server. The domain, the client address, and the answer stay out.
- Each query-log read sets `retention_limited: true` and stays incomplete. A
  window above `query_log_window` also reports `truncated`.
- With the query log off, a current window gives the snapshot. A past window
  reports `unsupported_history` and sends no request.
- The credential can also change the configuration, because AdGuard Home has no
  read-only role. The adapter sends `GET` only. A reverse proxy that permits
  only the three `GET` routes gives a narrower limit.
- The response bodies stay out of the source response cache.
- `search_logs` does not use this kind.
