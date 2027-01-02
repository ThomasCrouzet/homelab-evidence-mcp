# UniFi Network

Read the state of named UniFi devices from a local console, with an optional
client count.

These tools read this source: `service_status` and `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  unifi:
    kind: unifi
    # Use a local console only. Never use the cloud connector host.
    base_url: https://console.example.internal/proxy/network/integration
    # The key has full controller authority. It has no read-only role.
    auth:
      scheme: header
      header: X-API-KEY
      token_env: UNIFI_API_KEY

services:
  - id: example
    display_name: Example
    sources:
      unifi:
        source: unifi
        site: default
        devices: [media-switch]
        client_count: false
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

The API key has full controller authority. The console offers no read-only role
for the integration API. The live check created the key in the product through
its own Users API, and the key inherits the local administrator account; the
product names an API and a site scope for each key, but no read-only role.
Accept that risk or put a read-only reverse proxy in
front. The proxy permits `GET` on `/v1/info`, `/v1/sites`,
`/v1/sites/{siteId}/devices`,
`/v1/sites/{siteId}/devices/{deviceId}/statistics/latest`, and
`/v1/sites/{siteId}/clients` only. The adapter reads a local console only and
refuses the cloud connector host.

## Behavior

The UniFi Network adapter reads the current device state of one local console
through the official Network integration API. The fixture corpus targets the
integration API 11.1.61, and live record VR-0021 checked release v0.4.0
against UniFi OS Server 6.0.27 with the Network Application 10.6.109. The upstream
document lists two servers. The cloud connector host
is refused. The adapter reads a local console only and has this behavior:

- The source `base_url` is the local console address with the
  `/proxy/network/integration` prefix and no API version suffix. The source
  uses `scheme: header` with `X-API-KEY` and reads the value from `token_env`
  or `token_file`. The key has full controller authority and has no read-only
  role. The documentation states that limit.
- Each read resolves the site name or internal reference against `GET /v1/sites`
  on every call. The site id never stays in configuration, because a console
  re-provision changes it. A configured site that a complete site list does not
  hold gives an explicit missing item with `attributes.found: false`, severity
  `unknown`, and `freshness: missing`.
- An internal reference and a device id are unique, so they win over a name. A
  name of two sites or of two devices gives one item with `state: ambiguous`,
  severity `unknown`, and a partial read. Configure the internal reference or the
  device id then. When the site list is incomplete, a site that a name selects
  gives no missing item for a device, because another site can have that name.
- The adapter walks every page of `GET /v1/sites/{siteId}/devices` with
  `limit=200`, compares every record with the binding device names or ids, and
  then bounds the items of the read by the local budget. A configured device
  that a complete device list does not hold gives an explicit missing item. A
  lost later page or an inconsistent page makes the read partial and never
  produces a missing item.
- The adapter maps the device `state` enum to closed words: `online`,
  `offline`, `pending_adoption`, `updating`, `getting_ready`, `adopting`,
  `deleting`, `connection_interrupted`, `isolated`, and
  `u5g_incorrect_topology`. Unknown text gives `unknown` with severity
  `unknown`. `ONLINE` is the last state that the controller knows.
- The adapter reads `GET /v1/sites/{siteId}/devices/{deviceId}/statistics/latest`
  for each named device only. `attributes.last_heartbeat` contains
  `lastHeartbeatAt`. The adapter compares the heartbeat age with the interval from
  `lastHeartbeatAt` to `nextHeartbeatAt`. A status `online` and a heartbeat
  older than twice that interval is contradictory data and gives severity
  `unknown`. A failed statistics read keeps the device item, sets
  `heartbeat_status: unknown`, and makes the read partial with reason
  `partial_fetch`. HTTP 403 on one route keeps the evidence of the others.
- The connected client count is opt-in with `client_count: true`. The adapter
  reads `GET /v1/sites/{siteId}/clients` with `limit=0` and `offset=0`, checks
  that the page holds no client record and echoes `limit=0`, and emits the
  `totalCount` as one aggregate item with `attributes.client_count`. No client
  record or client field reaches the evidence.
- The adapter drops MAC address, IP address, model serial, device id, site id,
  device name, and site name from the item. The item holds the configured
  selector through a keyed opaque source id, closed state words, firmware and
  application version text under the redaction engine and a 64-rune bound, and
  numeric statistics. It sends every read with the source cache disabled,
  because the response holds network identifiers.
- One binding reads a snapshot. The evidence kind is `resource_state`. A past
  incident window reports `unsupported_history` and sends no request. The
  adapter never sends a write request and never calls the cloud connector host.

## Verification

Live record VR-0021 covers this adapter for release v0.4.0. The check ran
UniFi OS Server 6.0.27 with the Network Application 10.6.109 in a disposable
virtual machine, with a local administrator, an API key created in the
product, and no Ubiquiti account. The info, sites, devices, and clients routes
answered with HTTP GET, a wrong key returned authentication_failed with
HTTP 401, and a stopped service returned upstream_error. The product access
log lists every request of the check as a GET. No device was adopted: the
devices and clients routes answered with empty lists, so no device state was
read. The device mapping, the statistics route, a nonzero client count, and
pagination stay unproven live. The fixtures stay documented replays with
synthetic values, and the fixture corpus targets the integration API 11.1.61.
The adapter sends GET only. The key itself is not read-only, so the access
section names the routes that a reverse proxy permits.

The record is in [verification records](../verification-records.md). The
transcript stays outside the repository.
