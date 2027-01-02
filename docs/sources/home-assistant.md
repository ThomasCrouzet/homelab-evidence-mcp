# Home Assistant

Read the state of allowlisted Home Assistant entities, with optional bounded
history and logbook reads.

These tools read this source: `service_status` and `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  home-assistant:
    kind: home_assistant
    base_url: http://homeassistant.example.internal:8123
    # Create a dedicated non-admin user with a read-only group and a
    # long-lived access token for it. The adapter reads state, history and
    # logbook only.
    auth:
      scheme: bearer
      token_env: HOME_ASSISTANT_TOKEN

services:
  - id: example
    display_name: Example
    sources:
      home_assistant:
        source: home-assistant
        # Each read uses GET /api/states/{entity_id} for these ids only.
        # Do not select person, device_tracker or zone entities.
        entities: [sensor.reverse_proxy_cpu_temperature]
        history: true
        logbook: false
        history_retention: 24h
        max_window: 6h
        logbook_limit: 100
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Create a dedicated non-admin user and a long-lived access token for that user.
In Home Assistant 2026.12, a user with no group cannot read entity states, so
give the user a group that grants entity read, such as system-read-only. User
creation and login run through WebSocket commands and the /auth/login_flow
authorization-code flow; the OAuth password grant no longer exists. Home
Assistant applies the read permission of the user to state and history reads.
The logbook route has no such check. The adapter reads state, history and
logbook only and never calls a service. The live record VR-0014 used a
non-admin user with the system-read-only group and a long-lived token.

## Behavior

The Home Assistant adapter reads entity state, bounded history and bounded
logbook entries from Home Assistant Core 2026.12.3. The live record VR-0014
checked the entity state read of release v0.4.0 against a real server. No live
history or logbook read ran. The adapter has this behavior:

- The source `base_url` is the Home Assistant base URL without `/api`. The
  adapter sends `GET /api/states/{entity_id}` for each allowlisted entity. It
  never sends `GET /api/states`, a write route, or a service call.
- The binding gives an entity allowlist of one to 64 entity ids. It refuses
  `person`, `device_tracker` and `zone` entities because their state is a
  location. An entity of another domain can also have a location as its state.
  Do not select such an entity. No tool argument can change the entity list or
  path.
- An entity state row reports only the entity id, the state string, and the
  attributes `unit_of_measurement` and `device_class`. The adapter redacts and
  bounds all text. Other attributes and metadata never enter the evidence.
- A `404` for one entity gives an explicit `resource_state` item with
  `found: false` and `freshness: missing`. It does not hide the other entities
  and makes the read partial. If every configured entity is absent, the read
  fails with `unmatched_binding`.
- Home Assistant answers HTTP 401 with a bad token, and also for an entity that
  the user cannot read. The adapter tells the two apart with `GET /api/`, a
  route that needs a valid token and no entity permission. A probe of
  `GET /api/` that answers HTTP 200 proves the token valid: the entity is
  denied, and it gets an explicit `resource_state` item with `denied: true`,
  `found: false` and `freshness: missing`. A probe that answers HTTP 401 means
  that the token is revoked, and the read fails with `authentication_failed`.
- Each HTTP 401 answer counts as a failed login for the address of the client.
  Home Assistant counts it in `components/http/ban.py:165-182`, and it bans the
  address in `components/http/ban.py:182` when the count reaches the configured
  threshold. A 401 of a denied entity goes through the same count: the ban
  middleware catches every `HTTPUnauthorized` of a request at
  `components/http/ban.py:88-94`. Counting is off when `ip_ban_enabled` is
  false, because the threshold is then below one
  (`components/http/ban.py:170`). One read therefore accepts at most two HTTP
  401 answers and stops. The entities after that bound stay unread, the read is
  partial, and the source status counts them in `omitted`. Only a local bound
  counts as omitted: the 401 bound, the stop after a failed token probe, the
  local rate limit and the byte limit. A source route that fails, with HTTP 500
  or another code, does not add to `omitted`. The read then reports
  `partial_fetch`, or the route error when it has no item.
- A history or logbook answer that is not the documented shape is a failed
  route. The read reports `partial_fetch` with other items, or the route error
  without an item. An HTML page, an empty body, or JSON of another shape never
  reads as an empty history. A real empty array keeps its meaning. A damaged
  element next to a good one is a discarded record, and the good rows stay.
- A token probe that fails for another reason than 401 proves nothing about the
  token. The read keeps its items, stops the requests that can answer 401, and
  reports a partial read. Without an item, the read fails with the probe error.
- One history group above the byte limit is split in two and read again, down to
  one entity. Only the entity that is too large stays without history, and the
  read is partial. The worst case is 15 history requests for one group of eight
  entities, so a full binding of 64 entities sends at most 120 history requests
  and 64 logbook requests when every group splits.
- `service_status` sends one `GET /api/states/{entity_id}` request for each
  allowlisted entity. A full binding of 64 entities sends 64 requests.
- One history request carries at most 8 entities in `filter_entity_id`, so a
  full binding of 64 entities with history and logbook on sends 8 history
  requests and 64 logbook requests, 72 in total. The default source limit is
  100 requests each minute, so the read fits it when no history group is above
  the byte limit. Groups that split need more requests: a full binding stops at
  the limit when more than 28 extra history requests are necessary. The read is
  then partial, or it fails when no entity gave a result. Use a shorter window,
  fewer entities, or a higher `max_requests_per_minute` for this source.
- The response bodies stay out of the source response cache.
- `unavailable` and `unknown` are plain state strings. They give severity
  `error` and `unknown` with the normal item shape.
- With history and logbook off, `incident_context` gives the entity state for a
  current window. A past window reports `unsupported_history` and sends no
  request.
- History and logbook reads are opt-in on the binding. `incident_context` sends
  `GET /api/history/period/{start}` with `filter_entity_id`, `end_time`,
  `no_attributes`, `skip_initial_state`, `minimal_response` and
  `significant_changes_only=0`, in one request for up to eight entities. The
  body has one list for each entity that has a row, and the entity id of the
  first list row names it, so the adapter attributes each list to that entity
  and never to a position. Home Assistant drops an entity that has no row or
  that the user cannot see, so a list that is absent leaves the coverage of that
  entity unknown. The state at the window start is not a change, so the evidence
  does not contain it. The adapter uses `GET /api/logbook/{start}` with `entity`
  and `end_time`, in one request for each entity. It sends an explicit time
  offset in each path and query value.
- The adapter clamps a window to `max_window` and reports `truncated`. It
  reports `retention_limited` when the window starts before `history_retention`.
- An empty history or logbook array does not prove that nothing changed. The
  recorder removes old records, and the history route omits an entity that the
  user cannot read. The read reports
  `unknown_history_coverage` and stays incomplete.
- A logbook entry reports only its time, its domain and the configured entity.
  It never reports the text, name, message, state or entity id of the entry.
  The logbook limit bounds the entries of one entity.
- `search_logs` does not use this kind.
