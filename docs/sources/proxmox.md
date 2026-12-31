# Proxmox VE

Read the state of named nodes, guests, and storages, and the recent tasks, from
Proxmox VE.

These tools read this source: `service_status` and `incident_context`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  proxmox:
    kind: proxmox
    base_url: https://pve.example.internal:8006/api2/json
    # Use a read-only PVEAPIToken with the PVEAuditor role. The API filters
    # every list by the token ACL and returns no marker for a hidden row.
    # auth:
    #   scheme: pve_api_token
    #   token_id: monitoring@pve!readonly
    #   secret_env: PROXMOX_TOKEN_SECRET

services:
  - id: example
    display_name: Example
    sources:
      proxmox:
        source: proxmox
        # Name the expected nodes, guests, and storages. A listed object that
        # the response omits is an explicit missing item, and the read stays
        # incomplete. Without a guests or storages key, the adapter reads no
        # guest or no storage. Without a nodes key, it reads each cluster node.
        # Task history has a retention limit.
        nodes: [example-a]
        # guests: [101, 102]
        # storages: [local, coldstore]
        # max_guests: 100
        # max_storages: 32
        # task_limit: 50
        # task_retention: 168h
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Use a `PVEAPIToken` with the `PVEAuditor` role on `/`. The API filters every
list by the token ACL and returns no marker for a hidden row. For a narrower
scope, assign the role only on `/nodes/{node}`, `/vms/{vmid}`, and
`/storage/{storage}` of the configured objects.

## Behavior

The Proxmox VE adapter has this behavior:

- The source `base_url` ends with `/api2/json`.
- One binding names one cluster endpoint. The node, guest, and storage
  allowlists stay in the configuration. A guest or a storage that the binding
  does not name is never evidence, so a binding without a `guests` or `storages`
  key reads none. Only the node allowlist is optional: without it, the adapter
  reads each node of the cluster, and an opaque identifier replaces the name.
- The source id of a storage is `storage/<node>/<name>`, because one storage
  name has one state on each node. With a node allowlist, a storage on another
  node is not read.
- The adapter sends `GET /cluster/resources` for each state read. It sends
  `GET /nodes/{node}/status` for each configured online node and
  `GET /nodes/{node}/storage` for each online node with a selected storage.
  The client rejects a redirect and cannot change the method.
- The token ACL filters each list on the server. An empty list means that the
  token sees no object; it never proves that the cluster has no object. Every
  item carries `attributes.acl_filtered: true`.
- A configured node, guest, or storage that the list does not hold is an
  explicit missing item with `attributes.found: false`, severity `unknown`, and
  `freshness: missing`. The read reports `complete: false` with
  `unmatched_binding`.
- A state item maps its state to a closed word: a node is `online`, `offline`,
  or `unknown`. A guest is `running`, `stopped`, `paused`, `suspended`,
  `io-error`, `internal-error`, `guest-panicked`, or `unknown`. A storage is
  `active`, `inactive`, `disabled`, `available`, or `unknown`. A stopped or
  paused guest is `info`. An offline node, an inactive storage, and a guest error
  state are `warning`. A second route that fails marks the read partial and
  keeps the other items.
- Current state is computed at read time. The adapter sets `observed_at` to the
  collection time of the response and `attributes.source_time_known: false`.
  The evidence kind is `resource_state`.
- The adapter sends `GET /nodes/{node}/tasks` for the task window with fixed
  `since`, `until`, `limit`, and `source=all` query values. A tool argument
  cannot add a query value. A task maps to `event` with `observed_at` equal to
  its `starttime`. The window keeps a task whose run meets it: the run starts at
  `starttime` and ends at `endtime`, and stays open while the task runs. The API
  filters on the start time only, so `since` is 24 hours before the window start,
  bounded by the task retention, and the local filter drops a task that ended
  before the window. A task that starts before the window carries
  `started_before_window: true`. The 24 hours are a bound of this read, not a
  value of the source, so the read cannot see a task that started before that
  span.
- A task with an empty `id` is a task of the node. Another task is evidence only
  when its `id` names a guest or a storage of the binding. The other tasks are
  not reported. They use the page limit, so a full page always reports
  `truncated`.
- A node whose task route fails makes the read partial and keeps the tasks of
  the other nodes. The read fails when no node answers.
- The task evidence holds the task type text, the state, and
  `attributes.current` when the state is known. It never holds the UPID, the
  user, the node free text, or the status message. A task identifier becomes a
  keyed opaque identifier. The type text is redacted and bounded.
- A task with status `RUNNING` is `running`, `OK` is `ok`, and
  `WARNINGS: <count>` is `warning`. No status and `unexpected status` are
  `unknown`. Any other status is `failed`. The states `warning` and `failed` have
  severity `warning`; the adapter does not claim a cause. A record without a
  usable `starttime` is counted in `unknown_time_records`.
- The task list has a server retention limit that the API does not publish.
  The binding sets `task_retention`, and a window that starts before it reports
  `retention_limited`. Every task window reports `complete: false` with
  `retention_limited`. Task history is not a backup history.
- The adapter bounds the nodes of one read, the guests, the storages, the
  tasks, the task type text, and the total items. Each cut is visible in
  `omitted` or `truncated`. A null or absent data list is an error.
- Proxmox VE delays the answer to a wrong credential by about 3 seconds.
  The default `limits.per_source_timeout` is `3s`, so a wrong token can report
  `timeout`. Check the token first, or set a longer timeout to see
  `authentication_failed`.

## Verification

Live record VR-0019 in [verification records](../verification-records.md)
states the check of release v0.4.0 against a real Proxmox VE server. The
check ran on 2026-12-31 in a disposable virtual machine that booted the
official 9.3-1 ISO. The server ran pve-manager 9.3.1. The fixture corpus
targets the 9.x API.

The check used a `PVEAPIToken` with the `PVEAuditor` role on `/`. It ran the
read routes of the Behavior section, each with HTTP GET, and compared each
evidence item with the raw response. One node item, one guest item, two
storage items, and four task events matched the raw rows field by field. A
wrong credential returned authentication_failed after the server
authentication delay. A stopped service returned upstream_error. The product
API access log lists every request as a GET.

The sanitized transcript VR-0019-proxmox.txt stays outside the repository.
