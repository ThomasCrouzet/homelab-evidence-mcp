# Source limits and retries

This page describes the per-source request rate, the per-source in-flight
ceiling, and the optional retry policy. The values come from the configuration
file. No tool argument can change them.

## Scope

A source instance is one configuration entry under `sources`. Two entries that
share a `base_url` are two source instances, and each one has its own limits.
The device then receives the sum of both limits. A source instance has one
budget for all its requests, whatever headers they carry.

These limits apply to every source kind: gatus, healthchecks, docker, loki,
beszel, ntfy, prometheus, alertmanager, metrics, kubernetes, proxmox,
proxmox_backup, opnsense, adguard_home, home_assistant, tailscale, unifi,
opensearch, uptime_kuma, scrutiny, grafana, and gotify.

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
source outcome with status `error` and reason `request_budget_exceeded`. The
request does not wait, because a slot can take a full minute to become free.

A Healthchecks read with `history_mode: transitions` sends one request for each
check. When the limit stops only some of these requests, the read keeps the
received transitions. It then reports status `ok`, reason
`request_budget_exceeded`, and `complete: false`.

Before this limit applied to every source kind, only Healthchecks used it. A
source with more than 100 different requests in one minute now needs a higher
`max_requests_per_minute`. An example is a doctor run on more than 100 Loki
selectors of one source.

## Concurrency

`limits.max_concurrent_source_requests` bounds the concurrent upstream GET
requests of one source instance.

| Value | Result |
| --- | --- |
| missing or `0` | effective limit 8 |
| 1 to 64 | that limit |
| negative or above 64 | validation fails |

A source can set `max_concurrent_requests` to override the global value.

A caller that finds every slot busy waits for a slot. The wait is part of
`limits.per_source_timeout`. A low limit on a slow source can thus cause
timeouts when many reads run at the same time. A caller that runs out of time reports
status `timeout` and reason `source_concurrency_limited`. The rejected request
sent nothing upstream. A read that gets a slot late and then runs out of time
reports reason `timeout`.

A `failed_crons` call without a service can start 32 Healthchecks history
requests on one source. If the source is slow, the last requests wait in the
queue and can report a timeout. Increase `max_concurrent_requests` for this
source, or increase `limits.per_source_timeout`.

Each source instance owns its own queue. A saturated source does not hold a slot
that another source needs.

## Cache hits and coalesced waits

A warm source response cache hit sends no request. A caller that waits for the
same in-flight request of another caller also sends no request. Neither case
spends a rate slot or an in-flight slot.

## Per-source cache TTL

`limits.source_cache_ttl` sets the global source response cache TTL. The
default is `15s` and the maximum is `5m`. A value of `0` disables the cache.
This value is the default for every source. It is not a cap on a per-source
`cache_ttl`.

A source can set `cache_ttl` to override the global TTL for that source only.
The accepted range is `0s` through `5m`, independent of the global value. An
absent value inherits the global TTL. A value of `0s` disables the source
response cache for that source. A present value that is empty, null, or not a
string is rejected. `--lint` warns `long_source_cache_ttl` for a global or
per-source TTL above 1m.

```yaml
sources:
  gatus:
    kind: gatus
    base_url: https://gatus.example.internal
    cache_ttl: 30s
```

On a cache hit, `observed_at` keeps the initial collection time. The server
recomputes the time-based freshness categories against `retrieved_at`, so a
cache hit never marks an old observation as `live`. Only `get_evidence` sets
`freshness` to `cached`. `source_freshness` keeps the source-derived category.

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

`total_timeout` starts with the first attempt. It bounds the waits and the
repeated attempts. The first attempt can use the full source deadline.
`limits.per_source_timeout` always bounds the complete read.

The client repeats a GET request only in these cases:

- a transient network failure: a connection timeout, a failed connection, a
  reset connection, or an early end of the response
- status 408, 429, 500, 502, 503, or 504

The client does not repeat status 400, 401, 403, 404, 405, 422, or any other
permanent response. It does not repeat a certificate failure, a redirect, or an
address that `allowed_cidrs` rejects. It does not repeat a canceled read or a
read that reached the source deadline.

The wait before attempt N+1 doubles from `base_delay` and stops at `max_delay`.
The client applies jitter in the range from half the step to the whole step. A
`Retry-After` header, in seconds or as an HTTP date, raises the wait up to
`max_delay`. The client ignores a negative or malformed value. A wait that
would pass `total_timeout` ends the retries.

Every attempt counts toward the source rate and in-flight limits. A retry
therefore cannot exceed the source budget. A rate rejection during a retry
reports reason `request_budget_exceeded`. An adapter that can use more than one
route does not try the next route after the policy ends.

A policy that uses every attempt or the whole time budget with no usable
response reports status `error` and reason `retry_exhausted`. Items collected
by other requests of the same read stay in the output. A Healthchecks history
read that keeps some items reports status `ok`, reason `retry_exhausted`, and
`complete: false`. The reason does not state a cause.

## Reasons

| Reason | Meaning |
| --- | --- |
| `request_budget_exceeded` | the source used its request budget |
| `source_concurrency_limited` | no slot freed before the deadline |
| `retry_exhausted` | every attempt or the budget ended |

## Circuit breaker

The server has no per-source circuit breaker. Issue #292 evaluated one.
The [decision record](circuit-breaker-decision.md) states the measurements
and the decision not to implement it now.

The bounds on this page apply instead: the request rate, the concurrency
ceiling, the per-source timeout, the opt-in retry policy, and the source
response cache. A read that reaches a failing source reports its own
outcome. It keeps status `error` or `timeout` with a stable reason, such as
`upstream_error`, `retry_exhausted`, `timeout`, or `request_budget_exceeded`.
The server never converts that failure into a healthy result, and it never
hides a recovery behind an open circuit.

## Reported values

`evidence_capabilities` reports the effective global limits, not the configured
sentinel:

- `max_source_requests_per_minute`
- `max_concurrent_source_requests`

Each value is the global default that a source inherits. A per-source override
applies to that source only and does not change the reported value.

`max_concurrent_sources` bounds the collection goroutines of one tool call or
doctor run. It is not a per-source limit and it is not a limit for the complete
server. Each source enforces its own rate and in-flight ceiling in httpx.

| Value | Result |
| --- | --- |
| missing or `0` | effective limit 8 |
| 1 to 64 | that limit |
| negative or above 64 | validation fails |

The default of 8 keeps the historical fixed value. Raise the limit when reads
wait for a collection slot, or lower it for a small homelab. The
`runtime_metrics` field of `evidence_capabilities` reports the queue wait that
this limit causes, and `--doctor` recommends a change when the measured wait
crosses a threshold.

The queue wait counter sees only the wait for a collection slot. A read that
waits behind the in-flight ceiling of its source waits inside the HTTP client.
It runs under its own deadline there, and the counter does not see this wait.
Raising `max_concurrent_sources` above `max_concurrent_source_requests` moves
the wait to that place. Check `timeouts` and `budget_rejections` for that case.
