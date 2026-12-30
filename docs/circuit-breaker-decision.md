# Circuit breaker decision record

This record answers issue #292. It states whether a per-source circuit
breaker adds value, and it gives the measurements behind the decision.

- Date: 2026-12-30
- Issue: #292, `feat(httpx): evaluate an explicit per-source circuit breaker`
- Decision: do not implement a per-source circuit breaker now.

## Decision

The existing bounds already limit the measured cost of a failing source.
A circuit breaker would add a second delay before a recovery becomes
visible. It would also add new state, a new configuration surface, and a
new outcome reason to the read path. The measurements below do not justify
these costs now.

## Question

Issue #292 asks whether a temporary per-source circuit breaker reduces the
load on an unavailable source. The issue also warns that a breaker can hide
a recovery or make missing evidence look healthy.

## Method

The measurements use the real server binary over stdio. Local HTTP fixtures
act as the sources. Each scenario starts a fresh server process, calls
`service_status` a fixed number of times, and then reads the process-local
runtime metrics through `evidence_capabilities`. A counter in the fixture
counts the real upstream requests. No live homelab service took part.

These measurements come from one run at revision `352dd4c`. The platform is
macOS arm64 with Go 1.26.12. The binary reports version 0.4.0.

One counter needs care. The runtime metric `upstream_requests` counts
source reads, including cache hits. The fixture counter and the cache
counters give the real upstream request count. The table uses the real
request count.

## Measurements

All scenarios use one Gatus source with `per_source_timeout: 2s`. The
retry policy, where present, is `max_attempts: 3`, `base_delay: 50ms`,
`max_delay: 100ms`, `total_timeout: 1s`.

| Scenario | Calls | Req. | Retries | Timeouts | Reject. | Wall |
| --- | --- | --- | --- | --- | --- | --- |
| A. Healthy, cache 15s | 10 | 1 | 0 | 0 | 0 | 10 ms |
| B. Status 503, no retry | 10 | 10 | 0 | 0 | 0 | 7 ms |
| C. Status 503, retry | 10 | 30 | 20 | 0 | 0 | 1.2 s |
| D. Transport error, no retry | 10 | 20 | 0 | 0 | 0 | 17 ms |
| E. Transport error, retry | 10 | 30 | 20 | 0 | 0 | 1.2 s |
| F. Hang, timeout 2s | 5 | 5 | 0 | 5 | 0 | 10.0 s |
| G. Status 503, rate 5/min | 10 | 5 | 0 | 0 | 5 | 12 ms |
| H. Healthy then 503, no cache | 6 | 6 | 0 | 0 | 0 | 6 ms |
| I. Healthy then 503, cache 15s | 6 | 1 | 0 | 0 | 0 | 5 ms |

The wall times are indicative. They vary by a few milliseconds between
machines and runs. The counts are exact. `Req.` counts the real upstream
requests, from the fixture counter. `Reject.` counts the budget rejections
of the source in the runtime metrics. The global counter also counts tool
budget refusals. No scenario here reaches the tool budget. The outcomes per
scenario:

- A reports `ok`. Calls 2 to 10 hit the cache.
- B and D report `error` with reason `upstream_error` on every call.
- C and E report `error` with reason `retry_exhausted` on every call.
- F reports `timeout` with reason `timeout` on every call.
- G reports `upstream_error` on calls 1 to 5. Calls 6 to 10 report
  `request_budget_exceeded` and send no request.
- H reports `ok` on calls 1 to 3 and `error` with reason `upstream_error`
  from call 4.
- I reports `ok` on every call. All reads after the first hit the cache.

In scenarios D and E the fixture accepts the connection and closes it
without a response. The client sees a transport error, not an HTTP status.
Scenario D sends two requests per call. The Gatus adapter tries a second
fallback path after a transport error. Scenario E sends three requests per
call on the first path only. A retry exhaustion stops the adapter fallback.

## Reading of the measurements

- Reads are client-driven. No polling loop exists, so a failing source
  receives load only while a client calls a tool.
- A healthy source costs one request per cache TTL window. Scenario A sent
  one request for ten reads.
- A fast failure costs one request per read without retries (B), two with
  an adapter fallback path (D), and three with an opt-in retry policy
  (C, E). The retry policy also adds its backoff wait to each read.
- A hanging source costs the full per-source timeout on each read
  (F: 2 s per read). This cost is caller wait time. `per_source_timeout`
  bounds it (default 3 s, maximum 30 s).
- The sliding-minute rate limit already caps the aggregate request rate of
  a source. In scenario G the limit of 5 per minute stopped calls 6 to 10.
  They sent no request and reported `request_budget_exceeded`. The default
  limit is 100 per minute. The tool budget defaults to 120 calls per
  minute.
- A failure becomes visible on the next read when the cache is disabled
  (H). With the cache enabled, a failure stays hidden for up to one cache
  TTL (I). A cache hit keeps the original `observed_at`, and the server
  recomputes freshness against `retrieved_at`, so cached data does not look
  fresh.

## Tradeoff

A circuit breaker would send fewer requests to a fast-failing source. The
rate limit and the tool budget already cap that request rate, and the
measured absolute cost is small: tens of requests over ten reads.

A circuit breaker would fail fast on a hanging source. It would return an
error instead of waiting for the per-source timeout on each read. But while
the circuit is open, a recovered source still reports a failure until a
half-open probe succeeds. The breaker would add a second visibility delay
on top of the cache TTL delay that scenario I measures. The issue names
this risk itself.

The project invariants keep missing data missing and keep an empty result
from looking healthy. A suppression mechanism in the read path works
against these invariants, so it needs a clear measured benefit. The
measurements do not show one.

## Revisit conditions

Reopen the evaluation when measurements from a real deployment show one of
these:

- A failing source sustains the request rate at the configured rate limit,
  and the operator cannot lower the limit without harming healthy reads.
- The caller wait time on timeouts exceeds what `per_source_timeout`
  bounds acceptably for the clients in use.

The existing configuration already offers smaller steps: fewer retry
attempts, a lower `per_source_timeout`, a lower `cache_ttl`, or a lower
`max_requests_per_minute` for the affected source.
