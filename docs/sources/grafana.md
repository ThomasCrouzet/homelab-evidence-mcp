# Grafana

Read the annotations and the alert state history of Grafana inside one fixed
scope.

One tool reads this source: `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  grafana:
    kind: grafana
    base_url: http://grafana.example.internal:3000
    # Use a service account token with the annotations:read permission.
    # In the OSS edition of Grafana v13 the API assigns only basic roles,
    # so use the Viewer role. The adapter reads GET /api/annotations only.
    auth:
      scheme: bearer
      token_env: GRAFANA_TOKEN

services:
  - id: example
    display_name: Example
    sources:
      grafana:
        source: grafana
        # Tags and one dashboard UID scope the read. A binding needs a scope.
        tags: ["env:prod"]
        include_text: false
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Use a service account token with the `annotations:read` permission. The adapter
sends only `GET /api/annotations` with an explicit time window, limit, and
binding scope. In Grafana v13, this permission on the organization scope reads
organization annotations, and dashboard annotations follow the dashboard and
folder permissions of the token. A token without permission on a dashboard can
get an empty array for that scope, so an empty result also means a denied
scope. The API of the OSS edition assigns only the basic roles None, Viewer,
Editor, and Admin to a service account. A token with only `annotations:read`
needs Grafana Enterprise or Cloud, which assign fixed and custom roles. The
live record VR-0013 used the Viewer basic role.

## Behavior

The Grafana adapter reads annotation events from `GET /api/annotations` only.
It is live-verified on v0.4.0 against Grafana v13.4.0; see
[verification records](../verification-records.md). The field names follow
Grafana v13.4.0. The adapter has this behavior:

- The binding must name tags or one dashboard UID. A binding without a scope
  fails configuration validation. The adapter sends every named tag and lets
  Grafana keep annotations with all tags. It sends `type` when the binding sets
  it. The scope comes from the configuration only; an MCP argument never changes
  the scope.
- The adapter sends `from` and `to` in epoch milliseconds, an explicit `limit`
  (default 100, maximum 200), and the bearer service account token. It reads one
  page. A page with `limit` records reports `truncated`, because more records can
  follow.
- The time window is capped at `max_window` (default 168h, 1m through 720h). A
  wider window is clamped to its end and reports `truncated`. A region annotation
  whose `time` is before the window and whose `timeEnd` is inside the window is
  evidence. An annotation outside the window is not an invalid record and does
  not count as a discard.
- Each annotation is an `event` item. `observed_at` is `time`. A valid `timeEnd`
  gives the `time_end` attribute. A zero or absent `timeEnd` gives no attribute.
  A `timeEnd` before `time` sets `time_end_invalid: true` and keeps the event
  time. An annotation without a valid `id` or `time` is invalid and makes the
  read partial with `partial_invalid_records`.
- Alert annotations carry `new_state` and `prev_state` with the exact words of
  the source, such as `Alerting` or `NoData (NoData)`. These items state the
  history of a state change, never the current alert state:
  `history_only: true`, and the summary says `not current state`. The adapter
  maps `Normal` to `info`, `Alerting`, `Pending` and `Recovering` to `warning`,
  `Error` to `error`, and `NoData` to `unknown`. An unknown or absent state word
  is not healthy and gives `unknown` with `alert_state_known: false`.
- The adapter always drops user, login, e-mail, avatar, `data`, and the dashboard
  and panel ids. Tags attribute holds only the tags
  that the binding names. Annotation text is opt-in with `include_text`, is
  bounded to 512 characters, and passes the redaction engine. A cut sets
  `truncated` on the item.
- Grafana filters annotations by dashboard permission and gives no error. An
  empty array can thus mean a denied dashboard scope. The adapter cannot tell the
  two cases apart, so it reports `empty_result` with `complete: false`. A list
  with records can also miss the annotations of a denied dashboard.
- The kind serves `incident_context` only. It has no current state, so
  `service_status` reports the kind as skipped.
- Responses hold user fields and free text. The adapter stores no response in
  the source cache. It redacts a removed credential and keeps the response body
  out of an error.
