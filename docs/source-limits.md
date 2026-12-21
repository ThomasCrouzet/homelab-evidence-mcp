# Source limits and retries

This page describes the per-source request rate and the per-source in-flight
ceiling. The values come from the configuration file. No tool argument can
change them.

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

## Reasons

| Reason | Meaning |
| --- | --- |
| `request_budget_exceeded` | the source used its request budget |
| `source_concurrency_limited` | no slot freed before the deadline |

## Reported values

`evidence_capabilities` reports the effective global limits, not the configured
sentinel:

- `max_source_requests_per_minute`
- `max_concurrent_sources`

Each value is the global default that a source inherits. A per-source override
applies to that source only and does not change the reported value.

## Test seams

The client accepts an injected clock. Tests supply a manual clock, so no test
depends on host timing.
