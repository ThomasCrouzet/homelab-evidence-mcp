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

The live record VR-0011 checked the metrics adapter of release v0.4.0 against a
real exporter.
The adapter has this behavior:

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

## Evidence profiles

A profile is a starting allowlist for one exporter. It uses the same source
kind and the same fixed `GET /metrics` read as the example above. Both
allowlists stay mandatory. Replace the example names and addresses with your
values, and run `--validate` on the result.

### ZFS storage profile

This profile follows katbyte/zfs-exporter v0.1.2. That exporter serves the
pool readings at `GET /metrics` on port 9087. It runs on the storage host and
reads the ZFS state of that host with the tools of ZFS itself. It needs no
root access, and its route checks no credential. The exporter serves plain
HTTP and has no TLS setting. Put a proxy that terminates TLS in front of it
when your network needs one.

```yaml
sources:
  zfs:
    kind: metrics
    base_url: http://zfs-exporter.example.internal:9087

services:
  - id: storage
    display_name: Storage
    sources:
      metrics:
        source: zfs
        # Both allowlists are mandatory. A family or a label outside them
        # never reaches the evidence.
        families:
          - zfs_up
          - zfs_pool_state
          - zfs_pool_errors_total
          - zfs_pool_data_errors
          - zfs_pool_size_bytes
          - zfs_pool_allocated_bytes
          - zfs_pool_usable_bytes
          - zfs_pool_scrub_state
          - zfs_pool_scrub_start_timestamp_seconds
          - zfs_pool_scrub_end_timestamp_seconds
          - zfs_pool_scrub_done_ratio
          - zfs_pool_scrub_examined_bytes
          - zfs_pool_scrub_to_examine_bytes
          - zfs_pool_scrub_errors
          - zfs_vdev_state
          - zfs_vdev_errors_total
        labels: [pool, state, error, class, vdev]
```

Put a proxy that asks a token in front of the exporter when your network
needs one. Then set the source `auth` block for that token, as the
[configuration example](#configure) shows. Keep the route on a trusted network
otherwise.

The profile keeps the pool health, the capacity, the scrub state, and the
vdev error samples. It leaves out the disk identity readings, because their
labels name serial numbers and paths. Add a family only when you need it.

A scrape holds the current value of each sample and no history. The exporter
sends no sample timestamp, so each item keeps the collection time and states
`source_time_known` false. The scrub start and end readings are values in
Unix seconds, not sample timestamps. A current snapshot is not historical
proof, and `incident_context` answers a past window with
`unsupported_history`. The adapter sends only the fixed `GET /metrics` read.
It runs no shell command and no ZFS ioctl, and it adds no destination type.

### NUT UPS profile

This profile follows DRuggeri/nut_exporter v3.3.0. That exporter serves the
UPS readings at its telemetry path, `/ups_metrics` by default. Set
`--web.telemetry-path=/metrics`, so that the fixed read finds them. Give the
exporter self-metrics another path with `--web.exporter-telemetry-path`. Set
`--nut.server` to your NUT server at startup. The exporter refuses a scrape
that sees several UPS devices without a query argument, and the fixed read
sends no query argument. Run one exporter instance per UPS.

Set `--nut.vars_enable` to name every variable behind the profile families,
for example
`--nut.vars_enable=battery.charge,battery.charge.low,battery.runtime,battery.runtime.low,ups.load,ups.status`.
The default list of the exporter omits `battery.charge.low`, `battery.runtime`,
and `battery.runtime.low`, so the default setup never exports the
corresponding families. A family that the exporter does not export stays
absent from the evidence with no warning, because the adapter cannot tell it
from a missing reading. Use `--nut.vars_enable=` to export every numeric
variable. The exporter serves plain HTTP. It can terminate TLS and check a
basic auth credential only through `--web.config.file`.

```yaml
sources:
  nut:
    kind: metrics
    base_url: http://nut-exporter.example.internal:9199

services:
  - id: ups
    display_name: UPS
    sources:
      metrics:
        source: nut
        # Both allowlists are mandatory. A family or a label outside them
        # never reaches the evidence.
        families:
          - network_ups_tools_ups_status
          - network_ups_tools_battery_charge
          - network_ups_tools_battery_charge_low
          - network_ups_tools_battery_runtime
          - network_ups_tools_battery_runtime_low
          - network_ups_tools_ups_load
        labels: [flag]
```

The exporter route checks no credential of its own by default. The NUT
username and password stay in the exporter configuration, and they never
enter this file. Put a proxy that asks a token in front of the exporter when
your network needs one, and set the source `auth` block for that token.

The status family holds one sample per flag. A value of 1 means that the UPS
reports the flag, and 0 means that it does not. The charge and the load are
percents from 0 to 100, and the runtime readings are seconds. The profile
leaves out the device information family, because its labels name a serial
number, a location, and a contact.

A scrape holds the current state and no history. The exporter sends no sample
timestamp, so each item keeps the collection time and states
`source_time_known` false. A low battery flag is a current state, not a
measured discharge curve. Missing history never appears as a complete
timeline, and `incident_context` answers a past window with
`unsupported_history`.

A native NUT adapter stays unnecessary while an exporter serves the readings
that you need over one fixed HTTP GET. The allowlists bound the evidence.
This server adds no NUT protocol connection, no shell command, and no
destination type.
