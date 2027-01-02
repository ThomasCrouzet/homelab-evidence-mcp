# Loki

Read the log lines that match one fixed Loki selector for each service.

These tools read this source: `search_logs` and `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  loki:
    kind: loki
    base_url: https://loki.example.internal
    # Get an optional Bearer token from the environment. Do not get it from YAML.
    # token_env: LOKI_TOKEN
    # token_header: Authorization
    # Or use one declarative auth block. Every secret needs an environment or
    # an owner-only file reference. Do not also set token_env, token_file, or
    # token_header. See docs/authentication.md for the schemes and the
    # read-only scope.
    # auth:
    #   scheme: basic
    #   username: loki-reader
    #   password_file: /run/secrets/loki_reader_password

services:
  - id: example
    display_name: Example
    sources:
      loki:
        source: loki
        selector: '{container="caddy"}'
        # Set the retention that the operator states for the server.
        # Without it, a windowed read reports unknown_history_coverage.
        # retention: 24h
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Use a token with query permission only.

## Behavior

The Loki adapter reads log entries in a time window. The live record VR-0002
checked release v0.4.0 against a real server. The adapter has this behavior:

- The adapter sends a `GET /loki/api/v1/query_range` request.
- The request contains `query`, `start`, `end`, `limit`, and
  `direction=backward`. `start` and `end` use RFC3339Nano, so distant years do
  not wrap through the undefined `UnixNano` range.
- The adapter applies the documented half-open interval `[start, end)`.
- A window outside the RFC3339 year range gives a source error before any GET.
- Response timestamps are signed Unix nanoseconds. The adapter accepts a valid
  negative epoch before 1970 consistently with `time.Unix`. A malformed or
  overflowing value is discarded.
- The request asks for one more line than the requested limit.
- The adapter sorts candidate lines chronologically and builds evidence only
  for the newest requested lines.
- Equal timestamps keep their response position, also across streams. Opaque
  evidence ids do not decide order or truncation.
- The adapter parses the equality labels in the configured selector before the
  request. A returned stream that does not contain every configured label
  value is discarded. It cannot become evidence for the service.
- `source_id` is a bounded process-local HMAC of the complete label map before
  allowlisting and redaction. Different full label maps cannot collapse into
  one identity, and labels outside the allowlist never appear in output. The
  identity is stable for the process lifetime and can change after a restart.
- Severity prefers an allowlisted `level` or `severity` label, then a bounded
  `level=`/`severity=` field or JSON field. A negated phrase such as "no
  errors detected" and a token such as `failure_count=0` is not an error. The
  `attributes.severity_source` value shows `label`, `structured`, or `text`.
  Severity is presentation only and does not prove an incident.
- Duplicate lines are preserved.
- The additional line sets `truncated` when the result reaches the limit.
- The response contains streams with `[nanosecond_timestamp, line]` pairs.
- If the response includes a result type, its value must be `streams`.
- The adapter filters and redacts labels. It uses size limits for the labels.
- The adapter ignores timestamps that are not in the window.
- The adapter uses the limit again if the server exceeds it.
- Status 429 gives an explicit error.
- Loki does not document its retention. Without a binding `retention`, every
  windowed read reports `unknown_history_coverage` and `complete: false`.
  With a `retention` of 1h through 8760h, a window that starts before the
  collection time of the read minus `retention` reports `retention_limited: true`
  and `complete: false`. A source cache hit keeps the verdict of the original
  collection. A window inside the stated retention can report `complete: true`.
  The operator states this value, because the adapter cannot read a retention
  from the server. A more specific loss, such as a truncation or a discarded
  record, replaces the reason.

## Upstream version

The doctor command can read the build information of the server. Set
`version_route: /loki/api/v1/status/buildinfo` on the source to opt in. Loki
serves this GET route, and the JSON body holds a top-level `version` string.
See [the doctor command](../doctor.md) for the version check.
