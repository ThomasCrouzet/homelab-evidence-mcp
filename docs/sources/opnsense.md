# OPNsense

Read the firmware, gateway, interface, and service state of an OPNsense
firewall.

These tools read this source: `service_status` and `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  opnsense:
    kind: opnsense
    base_url: https://opnsense.example.internal
    # The API key is the basic-auth user name. The secret is the password.
    # The key cannot be limited to read operations. Use a separate user with
    # only the read privileges of the four routes.
    # auth:
    #   scheme: basic
    #   username: evidence-reader-key
    #   password_env: OPNSENSE_API_SECRET

services:
  - id: example
    display_name: Example
    sources:
      opnsense:
        source: opnsense
        # Name the objects that the binding reads. A listed object that the
        # response omits is an explicit missing item. Without a list, the
        # adapter reads no object of that kind.
        gateways: [WAN_GW]
        interfaces: [wan]
        services: [openssh, unbound]
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

An API key inherits the privileges of its user. The server cannot limit the key
to read operations. Use a separate user with only the Web GUI privileges that
grant read access to the Firmware Status, Interfaces Overview, Gateway Status,
and Services pages. Do not use the root or an administrator user. The narrowest
scope is a proxy rule that permits `GET` on `/api/core/firmware/status`,
`/api/routes/gateway/status`, `/api/interfaces/overview/interfacesInfo`, and
`/api/core/service/search`.

## Behavior

The adapter reads four fixed GET routes of OPNsense 26.7.11:

- `GET /api/core/firmware/status` returns the stored firmware status. A GET
  never runs the probe. The adapter reads `status`, `status_reboot`,
  `needs_reboot`, `product.product_version`, and `product.product_check`.
- `GET /api/routes/gateway/status` returns the gateway list with `status`,
  `delay`, `loss`, and `stddev`.
- `GET /api/interfaces/overview/interfacesInfo` returns the recordset of
  interfaces with `identifier`, `status`, and `enabled`.
- `GET /api/core/service/search` returns the recordset of services with `id`,
  `running`, and `locked`.

The binding names the gateways, interfaces, and services to read. An empty list
reads no object of that kind. A listed object that the response omits is an
explicit missing item with `attributes.found: false` and
`freshness: missing`. The read reports `complete: false` with
`unmatched_binding`.

The firmware `status` word is `none`, `error`, `update`, or `upgrade`. The word
`none` has two meanings. With `product.product_check` null, the adapter reports
`state: no_check` and severity `unknown`, because no version check has run.
An empty `product.product_check` list has the same result. With another value,
it reports `state: none` and severity `info`. An `update` or `upgrade` state, and
an `error` state, have severity `warning`. Another word gives `state: unknown`
and severity `unknown`. The firmware state comes from the last stored check. The
adapter cannot read the age of that check, so
`attributes.firmware_check_age_unknown` is `true`.

A gateway state is `none`, `force_down`, `down`, `delay`, `loss`, `delay+loss`,
or `unknown`. `down` and `force_down` have severity `error`. `delay`, `loss`,
and `delay+loss` have severity `warning`. The adapter reads `delay_ms`,
`loss_percent`, and `stddev_ms` only from a value with a known unit. A `~`
value is unknown. OPNsense also sends `none` for a gateway that it does not
monitor. A `none` state without a measurement thus has severity `unknown`.
With a delay or loss measurement, it has severity `info`.

An interface state is `up`, `not_up`, or `unknown`. A `not_up` interface has
severity `warning`, or `info` if the configuration disables it. A service with
`running` equal to 1 is `running` with severity `info`. A service with `running`
equal to 0 is `not_reported_running` with severity `unknown` and
`attributes.reported_running: false`; a zero does not prove that the service is
stopped.

The adapter drops addresses, MAC addresses, descriptions, routes, gateway
monitor, firmware mirror, and licence data. It emits closed state words,
configured object names, and bounded numeric values. A gateway, interface, or
service identifier becomes a keyed opaque `source_id`. Each response holds
configuration data, so the adapter stores no response in the source cache.
Current state uses `observed_at` equal to the collection time, with the
collection-derived time quality. A past window answers `unsupported_history`.

The adapter never calls `/api/core/system/status`, a log route, or a route that
needs `POST`. A route that fails marks the read partial and keeps the items of
the other routes. This rule includes HTTP 403, because OPNsense grants a
privilege for each page. If no route answers, the read fails. HTTP 401, a
local request limit, and the end of the time budget stop the later routes. The
adapter compares all the rows with the binding, then bounds the items of one
read. Each cut reports `truncated`. A list with fewer rows than its `total`, or
with a row that does not decode, never reports a missing object. The adapter
drops a version text above 64 characters. The API key is the basic-auth user
name and the secret is the password. Neither appears in an output, an error, or
a log.

## Verification

No live record exists for this adapter. The fixtures are documented replays
with synthetic values. No read has run against a real OPNsense firewall, so
this page makes no claim about a deployed version. No record exists yet,
because no disposable OPNsense firewall was available for the check. The
record stays open in #243.

A sanitized live record needs these facts:

- The OPNsense version of the tested firewall. The fixture corpus targets
  26.7.11.
- An API key of a dedicated user with only the read privileges of the four
  routes.
- The four read routes of the Behavior section, each with HTTP GET.

Add the record in [verification records](../verification-records.md). Keep
the transcript outside the repository.
