# Prometheus

Read fixed PromQL queries, named rules, and their alerts from Prometheus.

These tools read this source: `service_status` and `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  prometheus:
    kind: prometheus
    base_url: https://prometheus.example.internal
    # Prometheus has basic authentication only. A bearer token needs a reverse
    # proxy. Prometheus has no roles: each user can read every series.
    # auth:
    #   scheme: basic
    #   username: evidence-reader
    #   password_file: /run/secrets/prometheus_reader_password

services:
  - id: example
    display_name: Example
    sources:
      prometheus:
        source: prometheus
        queries:
          - name: proxy_up
            query: 'up{job="proxy"}'
            warning_below: 1
        metrics: [up]
        labels: [job, instance]
        # Name the rules of this service. Without this list, the adapter reads
        # no rule state and no alert.
        rules: [ProxyDown]
        step: 1m
        retention: 720h
        series_limit: 50
        sample_limit: 200
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Use a basic authentication user. Prometheus has no roles, so this user can read
every series, rule, and alert. A bearer token needs a reverse proxy. The
narrowest scope is a proxy rule that permits `GET` on the four routes of the
adapter.

## Behavior

The Prometheus adapter reads the query API of a Prometheus server. The live
record VR-0005 checked release v0.4.0 against a real server. The project claims
no compatible product:

| Read | Endpoint |
| --- | --- |
| Instant query | `GET /api/v1/query` |
| Range query | `GET /api/v1/query_range` |
| Rules | `GET /api/v1/rules` with `exclude_alerts` and `rule_name[]` |
| Current alerts | `GET /api/v1/alerts` |

The operator names every PromQL query in the configuration. A tool argument
cannot carry a query, a matcher, a step, or a URL.

- `service_status` reads the instant queries, the rules, and the alerts.
  `incident_context` reads the range queries only, so it does not show a rule or
  an alert.
- `rules` names the alerting and recording rules of the service. The adapter
  shows the state and the alerts of these rules only. Without the list, it reads
  no rule and no alert. A named rule that the server does not have makes the read
  incomplete with `unmatched_binding`.
- Only metrics named in `metrics` produce items. A series whose `__name__` is
  not allowlisted is discarded and counted.
- Only labels named in `labels` reach the item attributes. `attributes.labels_dropped`
  counts the other labels of the series, so two series that differ only outside
  the bound do not read the same.
- An expression that returns a value without `__name__`, such as `sum(up)`,
  keeps its item with no `attributes.metric`. The expression is the operator's
  own request, and the result carries no family to allowlist.
- `observed_at` of a sample is the evaluation time that Prometheus returns, and
  `attributes.time_basis` is `evaluation`. The scraped sample can be older by the
  lookback delta of the server, so the freshness is `unknown`.
- `observed_at` of an alert is its active time. A rule has no source time, so its
  `observed_at` is the read time and its freshness is `unknown`.
- `NaN`, `+Inf`, and `-Inf` keep their state in `attributes.value_state`. The
  adapter never turns them into zero. A string result is text with state
  `string`. A stale marker also reads `NaN`, so `NaN` is not evidence of zero.
- `series_limit` bounds the series of each query and the whole item set. When
  the bound cuts the item set, it keeps the firing alerts and the rules in error
  first, then the pending alerts, then the other rule states, and then the
  samples. Within one class the newest item wins, and the kept items keep their
  time order. `sample_limit` bounds the samples of one range series. A cut sets
  `truncated` and makes the read incomplete.
- Upstream `warnings` or `infos` make the read partial with reason
  `partial_fetch`. A cut sample list uses `truncated`.
- A rule whose health is `ok` is not evidence. A rule whose health is `err` or
  `unknown` produces an `alert_state` item.
- Alert labels and rule names pass redaction and truncation before they reach
  the item attributes. Annotations never reach the evidence.
- A native histogram sample is discarded and counted.
- A window that starts before the configured `retention` sets
  `retention_limited`. The server gives no error for such a window.
