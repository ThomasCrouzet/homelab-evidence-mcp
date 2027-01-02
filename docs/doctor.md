# Doctor command

`--doctor` runs bounded, read-only source diagnostics without starting an MCP
session. It reuses the locked HTTP client, adapter request paths, per-source
timeouts, and the per-source rate and concurrency limits.

## Syntax

```bash
homelab-evidence-mcp --config /path/config.yaml --doctor
homelab-evidence-mcp --config /path/config.yaml --doctor --json
```

`--validate` stays offline. It resolves credentials, destination rules, and
configuration only. `--doctor` performs the network checks that `--validate`
cannot:

- Source reachability and TLS handshake.
- Authentication and authorization responses.
- Response decoding.
- Configured binding matches.
- Adapter capabilities.

Use `--validate` before every start. Use `--doctor` when setup fails or a
binding looks wrong.
`--lint` and `--migrate` stay offline too. They read the configuration file
and resolve no credential. See [configuration.md](configuration.md).

## Output

The human output gives one line per source and one line per service binding.
A source that sets `version_route` adds one `upstream version:` line.
Each line includes status, reason, and completeness. A source line adds the
capabilities. A binding line adds the item count. Each recommendation adds one
line with its code, text, and measured input.
The JSON output has this shape:

```json
{
  "version": "0.5.0",
  "transport": "stdio",
  "readonly": true,
  "services_count": 2,
  "complete": true,
  "sources": [
    {
      "name": "gatus",
      "kind": "gatus",
      "status": "ok",
      "complete": true,
      "capabilities": ["service_status", "incident_context", "historical_results"],
      "bindings": [
        {
          "service_id": "media",
          "status": "ok",
          "complete": true,
          "item_count": 1
        }
      ],
      "upstream_version": {
        "status": "ok",
        "version": "5.38.0"
      }
    }
  ]
}
```

A `warnings` list follows `sources` when the report has a warning.

A source row adds an `upstream_version` object only when the source sets
`version_route`. See [Upstream version check](#upstream-version-check).

The report contains logical source names and sanitized errors. It does not
contain base URLs, tokens, selectors, UUIDs, or notification bodies.

## Limit recommendations

The report can carry a `recommendations` list. Each recommendation is
non-blocking: it never changes the configuration and never affects the exit
code. Each entry has a stable `code`, a `text` explanation, and a `measured`
field that names the measured input.

| Code | When it fires | Measured input |
| --- | --- | --- |
| `raise_max_concurrent_sources` | Services waited for a slot | `queue_waits` |
| `raise_per_source_timeout` | A read reached its deadline | `timeouts` |
| `raise_source_limits` | A source used its budget | `budget_rejections` |
| `raise_tool_budget` | The tool budget refused a call | `budget_rejections` |
| `review_retry_policy` | A retry repeated a request | `retries` |

The queue-wait recommendation fires when the average measured wait reaches
50 ms and the service count exceeds `limits.max_concurrent_sources`. The doctor
measures the wait of each service from the run start to its pickup by a worker.
The named target never exceeds 64, the largest accepted value.

The timeout counter counts every read that a deadline ended. The cause can be
the per-source timeout, the total timeout, or a wait behind a source in-flight
ceiling. The recommendation names the limit that each cause needs.

The budget counter counts source refusals and tool call budget refusals. A
source refusal produces one recommendation per source. A tool budget refusal
produces the tool budget recommendation.

The recommendations use the process-local runtime counters of the doctor run.
They use logical source names only.

## Status and reasons

A source status is `ok`, `partial`, `timeout`, `canceled`, `error`, or `unbound`.
A binding uses the source outcome status from the
[evidence model](evidence-model.md#outcome-and-coverage).

- `unbound` means the source has no service binding. No binding request is
  made. A source that sets `version_route` still sends its version request.
- `partial` means that the worst binding is incomplete, but no binding failed.
  A source with one failed binding and one successful binding is `error`.
- A responsive HTTP server is not enough. A binding that selects no object is
  `partial` or `error` with `unmatched_binding`.

A source row summarizes its bindings. The worst binding status ranks the source:
`error` above `timeout`, `timeout` above `canceled`, `canceled` above `partial`,
and `partial` above `ok`. When two bindings share the worst status, the row
takes the lowest reason code and then the lowest service ID. The row `reason`
and `error` therefore come from one binding and do not change with the worker
completion order. Each binding keeps its own status, reason, completeness, item
count, and sanitized error.

## Diagnostic completeness

Diagnostic completeness is not historical evidence completeness. A source is
diagnostically complete when the doctor reached it, its authorization was
accepted, its response decoded, and the configured binding matched.

The ntfy replay buffer is a short-lived cache. It cannot prove that a window
holds no earlier notification. `incident_context` reports that limit with
`retention_limited: true` and `complete: false`. The doctor keeps a healthy
ntfy binding `ok` and complete, because a bounded replay is not a diagnostic
fault. The doctor still fails an ntfy source for a reachability,
authorization, decoding, or binding fault: a wrong topic, a malformed replay,
HTTP 401 or 403, and a timeout remain failures.

The same rule applies to Loki, Grafana, and Gotify. The doctor reads one Loki
line and one Grafana annotation, so more available records are not a fault. The
history coverage of Gotify is not a fault. A discarded record and a response that
the body limit cuts remain faults. Grafana gives an empty list for a dashboard
that the token cannot read, so an empty Grafana result also remains incomplete.

The doctor reads Gotify messages and metrics samples with the limits of the
evidence tools. A read with more records than `limits.max_evidence_items` remains
incomplete with `truncated`.

## Upstream version check

A source can set `version_route` to one fixed GET path. A loki source can use
`/loki/api/v1/status/buildinfo`, which [the Loki page](sources/loki.md) names.
The route is opt-in. A source without it sends no version request. Set it only
where the adapter documentation names a safe GET endpoint.

When the route is set, `--doctor` sends a GET request for that source. The
source retry policy applies, so one run sends up to `retry.max_attempts`
requests to the route. Each attempt spends the rate and concurrency limits of
the source. The request uses the same locked HTTP client, the same registered
destination, and the same credential headers as the adapter reads of the
source. It cannot change the destination, the method, or the credential scope.
The per-source rate limit, the concurrency limit, and
`limits.per_source_timeout` bound it. The route must be a relative path. It
cannot hold a query string, a fragment, or a dot segment.

The route must answer with one of these shapes:

- A JSON object with a top-level `version` or `Version` string field.
- A plain text body that holds only the version string.

The version string must start with a letter or a digit. It can use only
letters, digits, `.`, `_`, `+`, and `-`, with at most 64 characters. Any other
body is malformed.

The source row adds an `upstream_version` object with `status`, `reason`,
`error`, and `version` fields. The human output adds one `upstream version:`
line for that source. The status and the reason use the source outcome
vocabulary of the [evidence model](evidence-model.md#outcome-and-coverage).
Errors are redacted like every other doctor error. The doctor redacts the
version string before it reports it.

The version check is additional information. It does not change the source
status, the report completeness, or the exit code. It runs for a bound and an
unbound source, because the operator enabled it on the source itself.

A reported version string comes from one opt-in read. The read bypasses the
source cache, so each doctor run reads the route again. It is not a live
verification of the adapter. Only a sanitized verification record can support
a live claim. See [verification records](verification-records.md) and
[upstream fixtures](upstream-fixtures.md).

## Deadlines

`--doctor` uses the configured `limits.per_source_timeout` for each adapter call
and the configured per-source limits. The total doctor deadline is
`limits.total_timeout`, with a 30-second minimum. A source that reaches its
deadline reports `timeout`.

The doctor sends one request for each different Loki selector and ntfy topic. A
source with more of them than its `max_requests_per_minute` reports
`request_budget_exceeded`. Increase the limit of that source to check every
binding in one run.

## Exit codes

- `0`: every configured source is reachable and every binding is
  diagnostically complete. Unbound sources produce a warning and do not fail
  the command.
- `1`: a source failed or a binding is incomplete. The report still lists all
  sources that answered. A failed version check does not produce this exit
  code. It stays visible in the report.
- `2`: usage or configuration error, including a bad flag combination, a
  configuration load failure, or a startup prerequisite failure. The doctor
  performed no source diagnostics in this case.

Under `--doctor --json`, an early configuration or startup failure writes one
JSON object to stdout, with `error` and `reason` fields, and no report. The
message is sanitized: it does not contain a local path or a secret. Human mode
writes the sanitized message to stderr and keeps stdout empty.
`--validate` also returns `2` for a configuration or prerequisite failure.

The command exits before an MCP session starts. It needs no daemon.

## Limits

The doctor runs at most `limits.max_concurrent_sources` service bindings at
once. The default is 8. It reports at most 100 bindings per source and sets
`omitted_bindings` with a warning above that limit. The source status still
summarizes every checked binding. The version check sends at most
`retry.max_attempts` requests per source. Without a retry block, it sends one
request. Each attempt counts toward the rate and concurrency limits of the
source.

`--doctor` converts snapshots and logs like the MCP tools. It does not prove that
a credential is read-only at the upstream service. A successful ntfy check does
not prove unbounded historical retention, because the doctor publishes
diagnostic completeness only. It does not replace the
versioned fixture matrix or a live integration lane. See
[upstream fixtures](upstream-fixtures.md).
