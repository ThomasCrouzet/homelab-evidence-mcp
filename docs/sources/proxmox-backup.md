# Proxmox Backup Server

Read the state of one datastore and its recent tasks from Proxmox Backup
Server.

These tools read this source: `service_status`, `incident_context`, and
`failed_crons`.

## Configure

Add the source and one binding for each service to your configuration file.
Replace the example names and addresses with your values.

```yaml
sources:
  proxmox-backup:
    kind: proxmox_backup
    base_url: https://pbs.example.internal:8007/api2/json
    # Use a token with the DatastoreAudit role on the configured datastore and
    # the Audit role on /system/tasks for task history of other users.
    auth:
      scheme: pbs_api_token
      token_id: backup-reader@pbs!evidence
      secret_env: PBS_API_TOKEN_SECRET

services:
  - id: example
    display_name: Example
    sources:
      proxmox_backup:
        source: proxmox-backup
        datastore: store-a
        # The node defaults to localhost. Task reads use one bounded window.
        task_limit: 100
        task_window: 168h
```

Then run `--validate` to check the file and `--doctor` to check the source. See
[authentication](../authentication.md) for each `auth` scheme and [the doctor
command](../doctor.md) for its output.

## Access

Use an API token with the `DatastoreAudit` role on the configured datastore and
the `Audit` role on `/system/tasks` for task history of other users. Token
permissions cannot exceed the user permissions. The narrowest scope is a proxy
rule that permits `GET` on `/status/datastore-usage`, `/admin/datastore`, and
`/nodes/{node}/tasks`.

## Behavior

The Proxmox Backup Server adapter has this behavior:

- The source `base_url` ends with `/api2/json`.
- The adapter sends `GET /status/datastore-usage` and `GET /admin/datastore`
  for `service_status`, and `GET /nodes/{node}/tasks` for `incident_context`
  and `failed_crons`. The client rejects a redirect and cannot change the
  method. The adapter never calls `stop_task` or a write route.
- The binding fixes one datastore and one node. The task route sends the fixed
  `store` filter and node path. A tool argument cannot select another datastore
  or node.
- Only the configured datastore row enters the evidence. A datastore absent
  from the ACL-filtered usage list gives `unmatched_binding` and is not an empty
  result.
- A `200` usage row with an `error` string or `avail: -1` is a failed datastore.
  The adapter keeps the `resource_state` item with
  `attributes.datastore_error: true`, `complete: false`, and
  `reason: partial_fetch`. Its severity is `error`, except when the row has an
  `error` string and an active maintenance mode other than `read-only`: that
  mode blocks the usage read, so the severity is `warning`. The `-1` sentinel
  is not a byte count. The source error text stays out of the evidence.
- A removable datastore that is not mounted has severity `warning`. A row
  without a size and without an error has an unknown state, severity `unknown`,
  and `complete: false`. The server sends this row when the token has no audit
  right on the datastore.
- A maintenance entry maps to `read-only`, `offline`, `delete`, `unmount`, or
  `s3-refresh` and sets severity `warning`. The upstream set is open, so an
  unknown value becomes `other` and never raw text. A mode that blocks the usage
  read gives an error row. The severity is then `warning`, and the read is
  partial. The datastore list body
  contains settings, so it stays out of the source cache through
  `httpx.WithoutStore`. The `comment` field stays out of the evidence.
- `estimated-full-date` becomes `attributes.estimated_full_at` when it is a
  usable epoch. It is an estimate, not a deadline. An epoch before the read sets
  `attributes.estimated_full_past: true` and means flat or falling usage. The
  value `0` has no date. An
  out-of-range value sets `attributes.estimated_full_invalid: true` and is not
  written as a date.
- The task reads cover the backup, verification, and prune worker types. Other
  worker types stay out. The task bound is the smaller of the configured
  `task_limit`, the item limit, and the request limit. The request sends the
  bound plus one as a page hint, reads one page, and never sends `limit=0`. The
  newest tasks are kept, a cut sets `local_truncated`, and `Order` stays stable.
- A task `starttime` becomes `observed_at` with `source_time_known: true` and
  `source_zone_known: true`. The window keeps a task whose run meets it: the
  run starts at `starttime` and ends at `endtime`, or has no end while the task
  runs. A task that starts before the window and fails in it is in the result,
  with `attributes.started_before_window: true`. The tasks route filters on
  `starttime`, so the read asks for a lookback of 24 hours before the window
  start and filters on overlap before the item cut. The 24 hours are a bound of
  this read, not a value of the source, and the read cannot see a task that
  started before that span. A page that is full because of the lookback keeps
  `truncated`, because a long task can sit behind the cut. An `endtime` before
  its `starttime` is not a usable end, so the run stays open and the item takes
  its state from the status text.
- The task list has one `status` field and no `exitstatus` field. A running task
  has no `status`. `OK` is `ok`, `WARNINGS: <count>` is `warning`, and `unknown`
  is `unknown`. Each other text is the raw error message and gives `error`. The
  text, the `upid`, the user, and the worker id stay out. The source id is a
  keyed opaque id. The server answers `localhost` in the `node` field of each
  task, so the adapter does not compare it with the configured node.
- A backup, verification, or prune task is an `event` item. A failed task is a
  `cron_check` item. A malformed task row is counted in `discarded` and gives
  `partial_invalid_records`. An empty or absent task array stays explicit and
  never proves complete coverage.
- The task log rotates and the API does not expose its retention. Every task
  read reports `complete: false` with `retention_limited`. The configured
  `task_window` caps the span of one read and sets `attributes.window_clamped`
  when it shortens the requested window. A clamped window is a cut of the read,
  so it also sets `truncated` in the source outcome, also when no task is in the
  window.
- There is no upstream field for the last good backup. When a successful backup
  task is in the returned window, the adapter reports
  `attributes.last_successful_backup: observed`, its time, and its age against
  the read time. Otherwise it reports `missing_in_read_window`. A truncated read
  or a read with a discarded record reports `unknown_incomplete_read` instead,
  because it cannot deny a backup. The value covers the full datastore, not one
  guest. A failed-cron
  read sends `errors=1`, so it reports `not_read_for_failed_crons` and does not
  claim that no backup succeeded. Every task item states the effective window.
  The adapter never reports a backup task as healthy.
- The minimum is the `DatastoreAudit` role on `/datastore/{store}` for the usage
  and datastore list routes. To see tasks of other users, also assign the
  `Audit` role on `/system/tasks`: it holds the `Sys.Audit` privilege. Token
  permissions cannot exceed the user permissions.
- Proxmox Backup Server delays the answer to a wrong credential by about 3 seconds.
  The default `limits.per_source_timeout` is `3s`, so a wrong token can report
  `timeout`. Check the token first, or set a longer timeout to see
  `authentication_failed`.

## Verification

Live record VR-0018 in [verification records](../verification-records.md)
states the check of release v0.4.0 against a real Proxmox Backup Server. The
check ran on 2026-12-31 in a disposable virtual machine that booted the
official 4.2-1 ISO. The server ran version 4.2.0-1, the version that ISO
installs. The fixture corpus stays at 4.2.15-1, because the disposable
machine cannot reach the Proxmox package repositories.

The check used an API token with the `DatastoreAudit` role on the configured
datastore and the `Audit` role on `/system/tasks`. It ran the read routes of
the Behavior section, each with HTTP GET, and compared each evidence item
with the raw response. One datastore state item and one backup task event
matched the raw rows field by field. A wrong credential returned
authentication_failed after the server authentication delay. A stopped
service returned upstream_error. The product API access log lists every
request of the binary as a GET.

The sanitized transcript VR-0018-proxmoxbackup.txt stays outside the
repository.
