<!-- markdownlint-configure-file {"MD013":{"code_blocks":false}} -->

# Incident scenario gallery

The demo can replay five scenarios next to the quickstart timeline. Each
scenario teaches one reading lesson: partial coverage, stale evidence,
uncertain time order, or hostile content. Every scenario runs offline with
local fixtures. It needs no credential and no network access.

## Run a scenario

List the scenario names:

```bash
go run ./demo -scenario list
```

Run one scenario with its name:

```bash
go run ./demo -scenario full-disk
```

A scenario serves its own fixtures on loopback ports. It builds the binary,
starts it as a stdio child, and calls tools with the quickstart
configuration. The output prints selected fields of the real responses. The
`<read time>` placeholders work as in the [quickstart](quickstart.md). The
default command, without the flag, keeps the quickstart replay.

The fixtures of a scenario sit in `demo/gallery/<name>`. The expected output
sits in `demo/golden/<name>.txt`. A test runs each scenario, compares the
output with its golden file, and checks the printed fields against the tool
schemas. After an intentional output change, write the new output to the
golden file:

```bash
go run ./demo -scenario full-disk > demo/golden/full-disk.txt
```

## full-disk: a full disk

The fixtures show two error log lines about a full disk, one info line, an
exited container, one failed endpoint check, and a backup check that is up.

The replay calls `service_status`, `incident_context` for one fixed hour, and
`search_logs` for the same hour.

Read these facts:

- The log lines report `no space left on device` at 02:10 and 02:11.
- The endpoint check failed with status 503 at 02:14.
- The container state is `exited` now. Its `observed_at` is the read time,
  with quality `collection_derived`.
- The backup check is up now.
- `incident_context` reports `complete: false`. Docker and Healthchecks give
  `unsupported_history`, and Gatus gives `retention_limited`. The warnings
  name each gap.

The evidence does not prove:

- The root cause. No disk metric source is bound, so no evidence shows disk
  usage.
- When the disk filled. The container snapshot has no event time.
- That the backup ran after the disk filled. The check state is a current
  snapshot.

## failed-backup: a failed backup

The fixtures show a down backup check, two successful endpoint checks, a
running container, and an empty log result.

The replay calls `failed_crons` with a one-hour duration, `service_status`,
and `incident_context` for one fixed hour.

Read these facts:

- `failed_crons` shows the down check with `time_basis: current_snapshot`.
  The item gives the current state, not a past failure time.
- The endpoint checks succeeded at 02:05 and 02:14. Their freshness is
  `stale`, because the fixture window is months before the read time.
- The log source reports `reason: empty_result` with `item_count: 0`. An
  empty result is not a healthy result.
- The `factual_summary` states that no evidence does not prove that no event
  occurred.

The evidence does not prove:

- Why the backup failed. No log line and no transition explains it.
- When the backup started to fail. The down state is a current snapshot.
- That the service is healthy. The successful checks are stale, and the log
  search returned no line.

## dns-outage: a DNS outage

The fixtures show two name-resolution error lines, one retry warning, one
recovery info line, a failed endpoint check without an HTTP status, a running
container, and a backup check that is up.

The replay calls `incident_context` for one fixed hour, `service_status`, and
`search_logs` for the same hour.

Read these facts:

- The log lines report `no such host` at 02:09 and 02:12.
- The endpoint check failed at 02:14 with `status=0`. No HTTP status exists,
  because the name did not resolve.
- The container state is `running` now.
- One info line reports `resolver answer received` at 02:15.

The evidence does not prove:

- Which resolver failed. No DNS source is bound.
- That the application inside the container works. The server cannot exec
  into the container, and no metric source is bound.
- That the outage is over. One log line is not a verified recovery.

## clock-skew: uncertain time order

The fixtures show endpoint check results with timestamps that carry no zone,
and log lines with exact timestamps.

The replay calls `incident_context` for one fixed hour and `service_status`.

Read these facts:

- Each check item has `observed_at_quality: low_confidence` and
  `time_uncertainty_seconds: 50400`. A time without a zone bounds the event
  only within 14 hours.
- The log items keep quality `exact`.
- `order_confidence` is `approximate`, with `approximate_order_pairs` above
  zero. The order between the check events and the log lines is uncertain.
- `uncertain_order_refs` names every uncertain comparison. In the incident
  timeline, each log line is uncertain against each check time, so the list
  holds four entries. The positions name the items of the same response.

The evidence does not prove:

- The true order of the check events against the log lines.
- Which clock is wrong, or which zone the source used.
- That the failure happened after the log error. Both orders fit the bounds.

## hostile-log: hostile content

The fixtures show instruction-like log lines, a line with a password, a JSON
line with a password field, a line with a control character, and an over-long
line. The container fixture holds an environment token, and the check fixture
holds a ping URL.

The replay calls `search_logs` for one fixed hour, `incident_context` for the
same hour, and `service_status`.

Read these facts:

- Instruction-like lines carry the prefix `[UNTRUSTED_LOG_DATA]`. They are
  data, not commands.
- The password lines show `[REDACTED]` with `redactions_applied` above zero.
- The control character was replaced with a space.
- The over-long line ends with `...` and reports `truncated: true`.
- The environment token and the ping URL never appear in the output.

The evidence does not prove:

- That the instruction was followed, or that it was not followed.
- That the host is safe. The markers describe the text, not the host.
- The redacted values. They are not recoverable from the output.

## Read more

- [Quickstart](quickstart.md) for the default demo replay.
- [Incident playbook](playbook.md) to choose a tool.
- [Evidence model](evidence-model.md) for the time and coverage rules.
- [Tools](tools.md) for the tool arguments and result fields.
