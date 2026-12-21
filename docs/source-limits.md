# Source limits and retries

This page describes the per-source request rate, the per-source in-flight
ceiling, and the optional retry policy. The values come from the configuration
file. No tool argument can change them.

## Scope

A source instance is one configuration entry under `sources`. Two entries that
share a `base_url` are two source instances. One instance with two sets of
credentials keeps one independent window and one independent in-flight counter
for each credential set.

These limits apply to every source kind: gatus, healthchecks, docker, loki,
beszel, and ntfy.

## Request rate

`limits.max_source_requests_per_minute` bounds one source instance to this many
real upstream GET requests in a sliding minute.

| Value | Result |
| --- | --- |
| missing or `0` | effective limit 100 |
| 1 to 1000 | that limit |
| negative or above 1000 | validation fails |

A rejected value fails `--validate` with the field name.

A source can set `max_requests_per_minute` to override the global value. A
missing value and `0` inherit the global value.

A request that reaches the limit sends nothing upstream. The read reports the
source outcome with status `error` and reason `request_budget_exceeded`.

## Concurrency

`limits.max_concurrent_source_requests` bounds the concurrent upstream GET
requests of one source instance.

| Value | Result |
| --- | --- |
| missing or `0` | effective limit 4 |
| 1 to 64 | that limit |
| negative or above 64 | validation fails |

A source can set `max_concurrent_requests` to override the global value.

A caller that finds every slot busy waits for a slot. The wait ends when a slot
frees or when the caller deadline ends. A caller that runs out of time reports
status `timeout` and reason `source_concurrency_limited`. The request sent
nothing upstream.

Each source instance owns its own queue. A saturated source does not hold a slot
that another source needs.

## Cache hits and coalesced waits

A warm source response cache hit sends no request. A caller that waits for the
same in-flight request of another caller also sends no request. Neither case
spends a rate slot or an in-flight slot.

## Retries

Retries are disabled by default. A source `retry` block enables them.

```yaml
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    retry:
      max_attempts: 3
      base_delay: 200ms
      max_delay: 1500ms
      total_timeout: 2s
```

| Field | Default | Accepted range |
| --- | --- | --- |
| `max_delay` | `1500ms` | `10ms` to `30s` |
| `base_delay` | `200ms` | `10ms` to `5s` |
| `total_timeout` | `2s` | `100ms` to `30s` |
| `max_attempts` | required | `2` to `5` |

`max_delay` must be at least `base_delay`, and `total_timeout` must be at least
`base_delay`.

The client repeats a GET request only in these cases:

- a transient network failure, such as a timeout, a reset connection, or an
  early end of the response
- status 408, 429, 500, 502, 503, or 504

The client does not repeat status 400, 401, 403, 404, 405, 422, or any other
permanent response. The client does not repeat a canceled context or a caller
deadline.

The wait before attempt N+1 doubles from `base_delay` and stops at `max_delay`.
The client applies jitter in the range from half the step to the whole step. A
`Retry-After` header raises the wait up to `max_delay`. A wait that would pass
`total_timeout` ends the retries.

Every attempt counts toward the source rate and in-flight limits. A retry
therefore cannot exceed the source budget. A rate rejection during a retry
reports reason `request_budget_exceeded`.

A policy that uses every attempt or the whole time budget with no usable
response reports status `error` and reason `retry_exhausted`. Items collected
before the failure stay in the output. The reason states the fact of the
exhausted policy and does not state a cause.

## Reasons

| Reason | Meaning |
| --- | --- |
| `request_budget_exceeded` | the source used its request budget |
| `source_concurrency_limited` | no slot freed before the deadline |
| `retry_exhausted` | every attempt or the budget ended |

## Reported values

`evidence_capabilities` reports the effective global limits, not the configured
sentinel:

- `max_source_requests_per_minute`
- `max_concurrent_sources`

Each value is the global default that a source inherits. A per-source override
applies to that source only and does not change the reported value.

## Test seams

The HTTP client takes an injectable clock, a jitter source, and a wait function.
The test suite supplies fixed values, so no test sleeps and no test depends on
host load.
