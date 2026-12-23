# Tailscale

Read the control-plane state of named Tailscale devices.

These tools read this source: `service_status` and `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  tailscale:
    kind: tailscale
    base_url: https://api.tailscale.com/api/v2
    # Use a bearer credential with the devices:core:read scope.
    auth:
      scheme: bearer
      token_env: TAILSCALE_API_TOKEN

services:
  - id: example
    display_name: Example
    sources:
      tailscale:
        source: tailscale
        # Use - for the default tailnet of the credential.
        tailnet: "-"
        devices: [nmedia0001CNTRL]
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Use a bearer credential with the `devices:core:read` scope. The adapter sends
only `GET /api/v2/tailnet/{tailnet}/devices` with the default fields. It calls
no write route and no local API.

## Behavior

The Tailscale adapter reads device state and key expiry from the control API.
It is unverified against a live tailnet. The API has no version, so the field
names follow `tailscale-client-go-v2` v2.13.0. The adapter has this behavior:

- The source `base_url` ends with `/api/v2`. The adapter sends one
  `GET /tailnet/{tailnet}/devices` request for each read, which is
  `GET /api/v2/tailnet/{tailnet}/devices` on the default host. It sends no
  `fields` query value, so the API returns the default fields. It never sends
  `fields=all` and never sends a write request.
- The `tailnet` key names the tailnet or uses `-` for the default tailnet of
  the credential. The adapter filters the returned list locally to the device
  identifiers in `devices`. A named device that the complete list does not
  hold gives an explicit missing item with `attributes.found: false`,
  severity `unknown`, and `freshness: missing`. The read reports
  `complete: false` with `unmatched_binding`. When the list has an unreadable
  record, the adapter cannot prove that a device is absent. It then gives no
  missing item and reports `partial_invalid_records`.
- The adapter drops every identity and free-text field: name, hostname,
  addresses, user, tags, node key, machine key, serial numbers, endpoints,
  distro, and client version. The item holds the configured device
  identifier, closed state words, closed key-expiry words, parsed timestamps,
  `attributes.os` from a closed set, and `attributes.source_time_known: false`.
  The source id is a keyed opaque identifier of the configured device.
- One binding reads a snapshot. The evidence kind is `resource_state`.
  `observed_at` is the collection time of the response and `retrieved_at` is
  the read time. A past incident window reports `unsupported_history` and
  sends no request. The local Tailscale API is out of scope.
- `connectedToControl: true` gives `state: control_connected`. A false value
  gives `state: control_disconnected` with severity `error`. An absent value
  gives `state: unknown`. A control connection does not prove that another host
  can reach the device. `lastSeen` is the attribute `last_seen` only, and it
  never changes the state. The vendor example shows it on a connected device.
  An invalid value gives `last_seen_invalid: true` instead.
- Key expiry comes only from `expires` and `keyExpiryDisabled`. The adapter
  reports `key_expiry` as `future`, `expired`, `disabled`, or `unknown`.
  `keyExpiryDisabled: true` gives `disabled` and no duration. A future value
  gives `expires_at` and `expires_in_seconds`. A past value gives `expired`
  with severity `warning`. Absent, empty, null, zero, or invalid values give
  `unknown`. An unaccepted `authorized: false` gives severity `warning`;
  `updateAvailable` and `isExternal` are attributes only. An item has the first
  severity that applies: `error`, `warning`, `unknown`, then `info`. An unknown
  key expiry thus gives `unknown` to a connected device.
- The response body holds the personal data of the whole tailnet, so the
  adapter reads each response with the source cache disabled. The adapter
  compares all the device records with the binding, then bounds the items of
  one read by the local budget. A binding above the budget reports
  `local_truncated: true`, `truncated: true`, and
  `complete: false`. An invalid record beside valid records is discarded and
  counted; a null or absent `devices` member is an error, not an empty tailnet.
