# Gatus

Read the endpoint checks of Gatus: the result, the HTTP status, and the errors
of each configured endpoint.

These tools read this source: `service_status` and `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    # Optional per-source CA bundle. It replaces the global tls.ca_file for
    # this source only. TLS hostname verification stays active.
    # ca_file: /etc/homelab-evidence/gatus-ca.pem
    # The client keeps path prefixes.
    # For example, use https://proxy.example/gatus.
    # Optional per-source address policy. Every dial must resolve inside one
    # of these networks. This is opt-in and keeps TLS verification active.
    # allowed_cidrs: ["192.0.2.0/24", "2001:db8::/32"]
    # Optional per-source limit overrides. A value of 0 inherits the global limit.
    # max_requests_per_minute: 60
    # max_concurrent_requests: 2
    # Optional retries for transient GET failures. Retries are disabled without
    # this block. Every attempt counts toward the source limits.
    # retry:
    #   max_attempts: 3
    #   base_delay: 200ms
    #   max_delay: 1500ms
    #   total_timeout: 2s
    # Use optional static headers without secrets.
    # headers:
    #   X-Scope-OrgID: lab

services:
  - id: example
    display_name: Example
    sources:
      gatus:
        source: gatus
        endpoint_key: infra_proxy
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

The status route is read-only. If the deployment uses a token, give it read
access only.

## Behavior

The Gatus adapter reads endpoint statuses. The live record VR-0001 checked
release v0.4.0 against a real server. The adapter has this behavior:

- The adapter sends a `GET /api/v1/endpoints/statuses` request.
- The response body is an array of objects with `name`, `group`, `key`, and
  `results`.
- Each result contains `success`, `status`, `timestamp`, `errors`, and
  `duration`.
- The adapter accepts `duration` as a nanosecond number (stock Gatus) or a
  string.
- The adapter selects the most recent state by the greatest correct timestamp.
- Endpoint resolution uses exact `key` values across the complete collection
  before compatibility aliases. A `name` or `group_name` alias is used only
  when no exact key exists.
- Duplicate exact keys and multiple matching aliases give an explicit ambiguity
  source error. The adapter does not select an arbitrary row.
- Row order does not change the selected endpoint.
- A configured endpoint that is absent from the status list gives
  `unmatched_binding` and `complete: false` in every window, including a
  historical window. The adapter does not report matched empty history.
- Each result must have a usable timestamp and an explicit `success` field. An
  invalid record is counted in `discarded` and the source reports
  `partial_invalid_records`. An absent `success` is not a failure value.
- An explicit `success: false` with no `status` remains a valid failure. The
  adapter omits `http_status` rather than inventing zero.
- Gatus keeps a bounded result count for each endpoint. The default is 100
  results, and the default memory storage loses history on restart. A windowed
  result therefore reports `retention_limited: true`, `reason:
  retention_limited` (or a more specific coverage reason), and `complete:
  false`. A short returned list does not prove full window coverage.
- If no result has a valid timestamp, the adapter reports `freshness: unknown`
  and marks the collection-derived time in `attributes`. A historical window
  does not include the undated result.
- Tests include empty arrays, empty results, unknown fields, and unordered
  history.
