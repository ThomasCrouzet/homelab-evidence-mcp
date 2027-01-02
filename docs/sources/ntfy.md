# ntfy

Read the notifications that an ntfy server keeps for one configured topic.

One tool reads this source: `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  ntfy:
    kind: ntfy
    base_url: https://ntfy.example.internal
    # Add a token only when the ntfy topic needs authorization.
    # auth:
    #   scheme: bearer
    #   token_env: NTFY_TOKEN

services:
  - id: example
    display_name: Example
    sources:
      ntfy:
        source: ntfy
        topic: proxy-alerts
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Use a token that can read the configured topic.

## Behavior

The ntfy adapter reads stored notifications for one topic. The live record
VR-0006 checked release v0.4.0 against a real server. The adapter has this
behavior:

- The adapter sends a `GET /{topic}/json?poll=1&since=<unix>` request.
- The adapter stores the message body with a size limit in
  `attributes.message`. The summary contains a shorter view.
- The adapter reads the topic only from the configuration.
- The adapter accepts NDJSON and JSON arrays.
- A JSON array must end with its closing bracket and no trailing JSON value or
  bytes. A missing bracket, trailing data, or a trailing comma keeps validated
  earlier messages, counts the malformed tail, and sets `local_truncated: true`.
- The adapter reads `id`, `time`, `event`, `topic`, `message`, `title`,
  `priority`, and `tags`.
- A message record requires `id`, `event`, and `topic`. The source `topic` must
  equal the configured topic exactly. A cross-topic message, a missing event,
  a missing id, or a malformed row is discarded and counted. It cannot receive
  this service's identity.
- Control events such as `open`, `keepalive`, `poll_request`, `message_clear`,
  and `message_delete` are skipped. They are not evidence and are not
  discarded records.
- A missing, zero, negative, or out-of-range `time` is not usable evidence. The
  adapter counts it in `unknown_time_records` and does not place the message in
  a timeline. It never uses collection time as a substitute source time.
- A repeated `topic` and `id` inside one replay is collapsed. An identical
  repeat counts as a duplicate. A conflicting repeat counts as discarded.
- Same-second messages keep the source receipt order. The order does not depend
  on the random upstream `id`.
- An omitted priority uses the ntfy default of `3`. Priorities `1`, `2`, and `3`
  map to `info`, `4` maps to `error`, and `5` maps to `critical`. These values
  are presentation severity only and do not prove an incident.
- An explicit priority outside `1` through `5` maps to `unknown` and sets
  `attributes.priority_valid` to `false`.
- The replay endpoint is a short-lived cache, not an archive. Every ntfy source
  reports `retention_limited: true` and `complete: false`, including an empty
  replay. A successful empty replay cannot prove that no notification existed.
- When a valid replay is larger than `limits.max_body_bytes`, the adapter keeps
  complete records before the cutoff, sets `local_truncated: true`, and reports
  the partial result. It does not discard the whole response.
- `X-Messages-Truncated: 1` marks the source and grouped result as incomplete,
  even when the local item limit is not reached. The signal survives a source
  cache hit. Other response headers are not retained.
- The adapter sorts messages before it uses the limit.
- Local item truncation remains visible with or without the upstream signal.
