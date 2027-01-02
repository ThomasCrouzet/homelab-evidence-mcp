# Uptime Kuma

Read the monitor heartbeats of one public Uptime Kuma status page.

These tools read this source: `service_status` and `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  uptime-kuma:
    kind: uptime_kuma
    base_url: http://uptime-kuma.example.internal:3001
    # The public status page needs no credential. A reverse proxy may protect
    # it with HTTP basic or a static header; use the matching auth block.
    # auth:
    #   scheme: header
    #   header: X-Proxy-Key
    #   token_env: UPTIME_KUMA_PROXY_KEY

services:
  - id: example
    display_name: Example
    sources:
      uptime_kuma:
        source: uptime-kuma
        slug: public-status
        monitors: [api, "2"]
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

The public status page is the default read mode and needs no credential. When a
reverse proxy protects the status page, configure HTTP basic or a static header
in the proxy; this project reads with a `basic` or `header` auth scheme and the
adapter adds no Uptime Kuma login. The adapter sends only the two public
status-page GET routes and calls no Socket.IO stream, no `/metrics` route, and
no write route.

## Behavior

The Uptime Kuma adapter reads endpoint check state from one public status page.
The live record VR-0008 checked release v0.4.0 against a real instance. Field
names follow Uptime Kuma 2.5.13. The adapter has this behavior:

- The source `base_url` is the Uptime Kuma origin. For each read the adapter
  sends two `GET` requests: `/api/status-page/{slug}` first, then
  `/api/status-page/heartbeat/{slug}`. It sends no Socket.IO stream, no
  `/metrics` route, no badge, and no write request. A status page route returns
  404 for an unknown slug; the adapter treats a non-200 status of the first
  route as an error and never reads an incident text field. When only the
  heartbeat route fails, the read is partial, and `service_status` gives each
  matched monitor an item with `state: unknown` and `route_failed: true`. An
  authentication failure is always an error.
- The `slug` key is a safe lowercase page slug. The `monitors` list names
  published monitor ids or monitor names. The adapter matches every configured
  entry against the complete `publicGroupList` before it bounds the items. A
  named monitor that is absent gives an explicit missing item with
  `attributes.found: false`, severity `unknown`, and `freshness: missing`; the
  read reports `complete: false` with `unmatched_binding`. A named monitor with
  an empty heartbeat list gives an item with `state: no_heartbeat`, severity
  `unknown`, and reports `empty_result` with complete coverage. A missing
  heartbeat never reports `down`. A name that two monitors have gives an item
  with `state: ambiguous` and a partial read. Configure the monitor id then.
  These explicit items are in `service_status` only. `incident_context` reports
  the same loss in the source status, without an item.
- The public status page is the default read mode and needs no credential. A
  deployment may put the page behind a reverse proxy with HTTP basic
  authentication or a static header. Configure the matching `basic` or
  `header` auth scheme on the source. The credential is not a Uptime Kuma login
  and the adapter never uses `/login` or Socket.IO.
- Status numbers map from the tag: `0` is `down` with severity `error`, `1` is
  `up` with severity `info`, `2` is `pending` with severity `warning`, and `3`
  is `maintenance` with severity `info`. Another number is `unknown`. The
  adapter keeps `source_status`, and `ping_ms` when the ping is a number. It
  drops every URL, monitor name that the binding does not name, group, tag, and
  incident field. The public `msg` field is always empty at the tag and never
  enters an item. The `source_id` is a keyed opaque identifier of the upstream
  monitor id.
- The public heartbeat `time` is naive UTC text with the format
  `YYYY-MM-DD HH:mm:ss.SSS`. A MariaDB database gives no milliseconds. The
  adapter parses both in UTC and reports `source_time_known: true` and
  `source_zone_known: true`. A record with an invalid status or time is
  discarded and counted. An invalid ping does not discard its record. A snapshot
  selects the latest valid heartbeat. A window reports the heartbeats inside
  it, marks `attributes.change` on a state change, and sets the window bounds.
- The server keeps at most 100 heartbeats for each monitor in the heartbeat
  query and gives no total. When the oldest returned heartbeat of a monitor is
  later than the window start, the read reports `retention_limited: true` and
  `complete: false`. The adapter bounds the items of one read by the local
  budget, counts discarded records, and makes the read incomplete on a failed
  heartbeat route, a missing monitor, a discarded record, or a bound. Both
  responses hold configuration and monitor data, so each read sends no source
  cache header.
