# Alertmanager

Read the active alerts and the silences that match fixed Alertmanager filters.

These tools read this source: `service_status` and `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  alertmanager:
    kind: alertmanager
    base_url: https://alertmanager.example.internal
    # The matcher filters are on the service binding. Add credentials only when
    # the deployment protects the v2 routes.
    # auth:
    #   scheme: basic
    #   username: am-reader
    #   password_file: /run/secrets/alertmanager_reader_password

services:
  - id: example
    display_name: Example
    sources:
      alertmanager:
        source: alertmanager
        alert_filter: ['alertname=~"Proxy.+"']
        silence_filter: ['alertname=~"Proxy.+"']
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Use a basic authentication user. Alertmanager has no roles, so this user can
also create a silence. The narrowest scope is a proxy rule that permits `GET`
on the three routes of the adapter.

## Behavior

The Alertmanager adapter reads alerts and silences. The live record VR-0007
checked release v0.4.0 against a real server. The adapter has this behavior:

- The adapter sends `GET /api/v2/status`, then `GET /api/v2/alerts` and
  `GET /api/v2/silences`. Both reads use the same three routes. The client
  rejects a redirect and cannot change the method.
- The status route proves that the instance serves API v2. A failed status route
  fails the whole read, so a v1 instance cannot look like an instance without
  alerts. The adapter checks `cluster.status` only. It does not decode the
  running configuration, and the status body stays out of the source cache.
- The matcher filters of both routes come from the configuration. A tool
  argument cannot add or change a query value.
- An alert maps to `alert_state` with `attributes.state` equal to `active`,
  `suppressed`, or `unprocessed`. A value outside that set maps to `unknown`.
- A silenced or inhibited alert is still an active alert. It keeps
  `state: suppressed`, stays evidence, and keeps a severity above `info`. The
  adapter reports `attributes.silenced_by_count` and
  `attributes.inhibited_by_count`, so a covered alert is never shown as firing
  and is never shown as resolved. `attributes.muted_by_count` counts mute time
  intervals. An interval is not a silence.
- Silence identifiers become keyed opaque identifiers. An alert points at the
  same key as its silence, and the evidence never shows the upstream identifier.
  The list is bound to eight entries and `attributes.silenced_by_count` stays
  exact.
- Only the `alertname` label value enters the evidence. Every other label value
  and name stays out, and `attributes.labels_dropped` counts them. Annotations,
  receivers, the generator URL, the silence comment, and the creator stay out.
- A silence states `attributes.alertname` only when one matcher names that label
  with equality. An absent `isEqual` is an equality. A regex
  matcher, a negative matcher, or two matchers on the label do not name one
  alert: the silence then states `attributes.matcher_alertname_kind` equal to
  `regex`, `negative`, `negative_regex`, or `multiple` and no alert name.
- A record whose `endsAt` is earlier than the read is not firing. It keeps
  `attributes.ends_at_passed: true`, the severity is `unknown`, and the adapter
  does not claim that the alert resolved.
- The API does not return a resolved alert. An absent alert is not a resolved
  alert. Every windowed read reports `complete: false` with
  `retention_limited`, because no read can prove that an alert did not fire.
- A window keeps a record whose active interval meets the window: the interval
  starts at `startsAt` and ends at `endsAt`, or is open. An alert `endsAt` at or
  after the collection time is not an observed end. It is the time at which
  Alertmanager will consider the alert resolved if no update arrives, so the
  interval stays open. A record that starts before the window and meets it is in
  the result, with its own `startsAt` as the source time and
  `started_before_window: true`. The item limit selects by class before the cut:
  an active alert, another alert, an active silence, a pending silence, an
  expired or unknown silence. Within a class the newest record wins, and the
  timeline stays oldest first.
- A record without a `fingerprint` has no stable identity and is discarded and
  counted. A record without a usable `source_time` is kept with the read time
  and counted in `unknown_time_records`.
- The snapshot read keeps every record that the routes return. Only the local
  item and body bounds truncate it, and both stay visible.
