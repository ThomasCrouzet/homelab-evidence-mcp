# Scrutiny

Read the health snapshot of named disks from Scrutiny.

These tools read this source: `service_status` and `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  scrutiny:
    kind: scrutiny
    base_url: http://scrutiny.example.internal:8080
    # Scrutiny has no authentication. Use a loopback address, or put an
    # authenticating read-only proxy in front of the server.
    # Put no write route behind this base_url.

services:
  - id: example
    display_name: Example
    sources:
      scrutiny:
        source: scrutiny
        # Collector dates older than this value give a warning.
        stale_after: 24h
        disks:
          - scrutiny_uuid: "00000000-0000-4000-8000-000000000001"
            label: "pool-a"
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Scrutiny has no authentication. Use a loopback address, or put an
authenticating read-only proxy in front of the server. Put no write route
behind the `base_url`.

## Behavior

The Scrutiny adapter reads the current disk summary and the database health
state. The live record VR-0009 checked release v0.4.0 against a real server. The
behavior follows Scrutiny v0.11.0. The adapter has this behavior:

- The source `base_url` is the server root, or the value of
  `web.listen.basepath`. The adapter sends `GET /api/summary` and
  `GET /api/health` for each read. It sends no query value, no history route,
  no device detail route, and no write request.
- The binding names each disk by `scrutiny_uuid`, the key of the summary map.
  The collector derives it as UUIDv5 over the namespace, model name, serial
  number, and WWN (`collector/pkg/detect/scrutiny_uuid.go`). It is the only
  non-empty map key, and it separates disks that share a WWN. A binding by WWN
  would need a scan of all records, and an empty or differently formatted WWN
  would lose the disk. A label gives a readable `source_id`; without a label
  the source id is a keyed opaque identifier. The adapter never emits the
  upstream map key, serial number, WWN, device path, host identifier, model,
  or label of the device. It emits only configured labels, closed state words,
  true or false flags, bounded numbers, and parsed timestamps.
- The adapter matches all records of the map, sorts the map keys to count
  discards stably, and keeps the disks with the highest severity when the
  binding exceeds the local item budget. It then emits the configured disks in
  binding order. A disk in the binding that the summary does not hold gives an
  explicit missing item with
  `attributes.state: missing`, `attributes.found: false`, severity `unknown`,
  and `freshness: missing`. The read reports `complete: false` with
  `unmatched_binding`. Each invalid record of the summary is discarded and
  counted, also for a disk outside the binding; the read reports
  `complete: false` with `partial_invalid_records`. A disk in the binding with
  an invalid record gives an item with `state: unknown`. A binding above
  the local item budget reports `truncated: true` and `complete: false`.
- `device_status` is a bit mask. Bit 1 gives `failed_smart: true` and bit 2
  gives `failed_scrutiny: true`; either bit gives `state: failed` with
  severity `error`, also without a sample. Bit 8 is the passed override; alone
  it gives `state: override` with severity `warning`. Any other bit sets
  `unknown_status_bits: true`. Without a failure bit, it gives `state:
  unknown` with severity `unknown`. An archived disk gives `state: archived`
  with severity `info`, also with a failure bit. `failed_smart` and
  `failed_scrutiny` then still show the failure.
- An item is `resource_state` with `attributes.temperature_c` and
  `attributes.power_on_hours` when the sample holds positive values. The
  server omits a zero value. When no failure bit is set, a missing `smart`
  member or a missing or zero collector date gives `state: unknown`, not
  healthy. `observed_at` is `collector_date` when it is a valid sample time,
  with `source_time_known: true`. Otherwise `observed_at` is the collection
  time with `source_time_known: false`.
- `stale_after` sets the collector-date threshold from `1m` through `720h`.
  The default is `24h`. An older sample gives `state: stale` with severity
  `warning`, `collector_stale: true`, and `collector_age_seconds`. A future
  collector date gives `state: unknown` with severity `warning` and
  `collector_date_future: true`. Neither case looks healthy. An archived,
  failed, unknown, or override state stays, and only the attributes then show
  the old or future date.
- The summary response holds serial numbers, device paths, and host
  identifiers, so the adapter reads each response with the source cache
  disabled. The health route has no version or error object. A health 500
  holds raw driver text in `error`; the adapter never reports that text. A
  failed health route keeps the valid disk items and marks the read
  `complete: false` with `partial_fetch`. A summary HTTP 500 or `success:
  false` is an error whose message holds no response body. Scrutiny has no
  authentication, so bind it to loopback or an authenticating read-only proxy.
- One binding reads a snapshot for `service_status` and for
  `incident_context`. The evidence kind is `resource_state`.
- Scrutiny collects a disk state once a day. A window that contains the current
  time is the usual incident read. It returns one item for each configured
  disk, whatever the collection date. `observed_at` stays the collector date,
  also when that date is before the window start, and the attributes give the
  collector date and its age. A sample older than `stale_after` stays `stale`.
- A window that ends in the past returns only the disks whose collector date
  lies in the window. It reports `unsupported_history` and `complete` false,
  because the summary holds the last sample only. A disk without a collector
  date is no evidence for a past window. A window that starts after the current
  time returns no item.
- A host or dependency-group timeline includes the disk items of each member,
  also when a sample is older than the window start. The temperature history
  route and the device detail route are out of scope. The `failed_crons` API is
  not offered.
