# Metrics

Read allowlisted metric families from one Prometheus or OpenMetrics text
endpoint, without a Prometheus server.

These tools read this source: `service_status` and `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  metrics:
    kind: metrics
    base_url: https://metrics.example.internal
    # Add a token only when the metrics route needs authorization.
    # auth:
    #   scheme: bearer
    #   token_env: METRICS_TOKEN

services:
  - id: example
    display_name: Example
    sources:
      metrics:
        source: metrics
        # Both allowlists are mandatory. A family or a label outside them never
        # reaches the evidence.
        families: [node_load1, node_memory_MemAvailable_bytes]
        labels: [instance]
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Use a token that can read the metrics route of the exporter.

## Behavior

The metrics adapter has this behavior:

- The adapter sends one `GET /metrics` request to the one configured URL for
  each source. The operator sets the host and any path prefix in `base_url`.
- The request states `Accept` for Prometheus text 0.0.4 and OpenMetrics 1.0.
  The adapter reads the media type and the version of the response.
- The adapter refuses `application/vnd.google.protobuf` and
  `application/openmetrics-protobuf` with an explicit error. It also refuses a
  missing media type, a JSON body, and any stated version other than `0.0.4` or
  `1.0.0`. A media type without a version uses the version of its format.
- The family allowlist is mandatory. The source configuration must name at
  least one family. The label allowlist is mandatory too, and an empty list
  keeps no label.
- The adapter reads only the configured families and keeps only the configured
  labels. A sample of a family outside the allowlist never reaches the
  evidence, a warning, or an error. A label outside the allowlist is dropped
  and is not counted as a discarded record.
- The adapter reads `# HELP`, `# TYPE`, and `# UNIT` lines as descriptors. An
  OpenMetrics exemplar line is not evidence. An OpenMetrics body must end with
  `# EOF`.
- An empty body reads as an empty text 0.0.4 result, because that format ends a
  stream at a line start. The outcome then states `empty_result` and
  `complete: false`, so an empty read does not look like a healthy read with
  every series absent. An empty OpenMetrics body is an error, because the format
  needs the `# EOF` marker, and the error names the empty body.
- A sample line holds one metric name, an optional label set, one value, and an
  optional timestamp. The value is a decimal number, `+Inf`, `-Inf`, or `NaN`.
  A line that breaks this shape is counted in `discarded` and the source reports
  `partial_invalid_records`.
- A sample timestamp follows its format: milliseconds since the Unix epoch in
  Prometheus text 0.0.4, and seconds in OpenMetrics 1.0. The adapter sets
  `observed_at` to the sample time and `attributes.source_time_known` to `true`.
  A sample without a timestamp uses the collection time, and
  `attributes.source_time_known` is `false`.
- The evidence item `kind` is `metric_sample`. The attributes hold `family`,
  `type`, `value`, `value_state`, `value_text`, and the allowed `labels`. JSON has
  no `NaN` and no infinity, so such a sample has no `value`: `value_state` and
  `value_text` carry it.
- The declared type selects the samples of a family. For example,
  `foo_bucket`, `foo_sum`, and `foo_count` belong to the histogram `foo`, but
  `foo_count` next to the gauge `foo` is another family.
- `attributes.labels_dropped` counts the labels outside the allowlist. Add `le`
  or `quantile` to `labels` to separate the samples of a histogram or a summary.
- The adapter bounds the families of one body, the label values, the summary,
  and the source id. A cut value marks the item `truncated`. A sample line above
  64 KiB or with more than 64 labels is a discarded record.
- A repeated type declaration for one family is a discarded record, and the
  adapter does not keep two types for one family. A duplicate sample line with
  the same name and the same label set is a discarded record.
- An exposition states the current value of each sample and no history. The
  adapter reads one snapshot, so `incident_context` reports
  `unsupported_history` for a window that ends in the past, before any request.
- When `limits.max_body_bytes` cuts the response body, the adapter keeps the
  complete lines before the cut, sets `local_truncated: true`, and reports the
  partial result. It does not report a complete body.
