# Gotify

Read the messages that Gotify keeps for one application.

One tool reads this source: `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  gotify:
    kind: gotify
    base_url: https://gotify.example.internal
    # Use a dedicated client token. Gotify has no scopes, so a client token
    # can also delete messages. Do not use an application token.
    auth:
      scheme: header
      header: X-Gotify-Key
      token_env: GOTIFY_CLIENT_TOKEN

services:
  - id: example
    display_name: Example
    sources:
      gotify:
        source: gotify
        application_id: 7
        include_title: true
        include_message: false
        # Set the retention that the operator states for the server.
        # retention: 24h
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Create a dedicated non-admin user and a client token for that user. Gotify has
no token scopes, so a client token can also delete messages. Do not use an
application token: it can send messages but cannot read them. The narrowest
scope is a reverse proxy rule that permits `GET` on `/application/{id}/message`
only.

## Behavior

The Gotify adapter reads stored notifications for one configured application.
The live record VR-0010 checked release v0.4.0 against a real server. The field
names follow the Gotify server source at tag `v3.2.0`. Every read uses `httpx.WithoutStore`,
because a message body holds notification text. The adapter has this behavior:

- The adapter sends only `GET /application/{id}/message` with the `limit` and
  `since` query parameters. The configuration supplies the application id. The
  adapter never calls `GET /application`, because the response body of that
  route holds application tokens. It sends no write request and never follows
  the `next` URL of a response.
- The auth scheme is `header` with `X-Gotify-Key` or `bearer`. Use a dedicated
  client token. Gotify has no token scopes, so a client token can also delete
  messages. An application token can only send messages and does not read.
- HTTP 404 for the configured application is an explicit source outcome with
  reason `unmatched_binding`. The server gives the same answer for an absent
  application and for an application of another user. HTTP 401 and 403 give `authentication_failed`.
  Another status gives `upstream_error`. A failure after the first page keeps
  the validated records and reports `partial_fetch`.
- The adapter requests `limit=200` on every page and reads at most five pages.
  It takes the cursor only from an integer `paging.since` value and builds the
  next request itself. An empty page with a cursor, a cursor that does not go
  down, or a cursor that does not name the last valid message id of the page
  gives `pagination_unverified`. A page body without a usable `paging` object
  gives `partial_fetch`. The page budget gives `truncated` and
  `complete: false`. A repeated message id across or within pages gives
  `pagination_overlap`.
- The server orders the records by id descending (`ORDER BY messages.id
  desc`), so a clock change can put an older date after a newer id. The walk
  stops when the oldest date of a page is before the window start. That stop
  gives `unknown_history_coverage` and `complete: false`, because one early
  date does not prove that no later message exists. The adapter drops records
  outside the window. A `since` value that is not lower than the previous
  cursor, or a record id that is not lower than the cursor, is not trusted.
- The evidence kind is `notification`. `observed_at` contains the message
  `date` that the server stored, and `retrieved_at` contains the read time. A
  record with a missing id, a different `appid`, a missing message, or an
  invalid date is discarded and counted. A missing or invalid date also
  counts in `unknown_time_records`; collection time is never a substitute.
  A discarded record gives `partial_invalid_records`.
- The adapter always drops `extras`. No tool argument can select the
  application or a route. The title and the message body stay out of the
  evidence unless the binding sets `include_title: true` or
  `include_message: true`. Text that reaches the evidence goes through
  control-character removal, redaction, instruction-like text neutralization,
  and a byte bound of `limits.max_log_line_bytes`. A cut gives
  `truncated: true` on the item.
- The priority is an integer without an upstream bound. The adapter maps 3 and
  lower to `info`, 4 to 8 to `warning`, and 9 and higher to `error`. A missing
  priority gives severity `unknown` and `attributes.priority_valid: false`, and
  no `priority` attribute. The sender selects the priority. The summary states
  the priority, or the title and the body when the binding opts in.
- A message proves that the server stored it. It does not prove delivery or
  display on a client. Messages can be deleted from the server, so an empty
  window does not prove that no notification existed. Without a binding
  `retention`, every window reports `retention_limited: true` and
  `complete: false`. With a `retention`, only a window that starts before
  `now - retention` does. A window inside the retention can report
  `complete: true`. The operator states this value, because the adapter cannot
  read a retention from the server. A more specific loss replaces the reason.
- The server has no health route with a stable coverage meaning for this
  adapter, so Gotify provides `incident_context` only. It is not part of
  `search_logs`, and `service_status` reports it as `skipped`.
