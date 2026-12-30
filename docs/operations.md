# Operations

The client owns the stdio process. Configuration changes require a new process.
During MCP operation, stdout carries JSON-RPC only.
Logs and audit events go to stderr; `--log-level` defaults to `info`.
An optional `audit.file` adds a rotating JSONL file.
Audit write failures produce a bounded stderr diagnostic while tool calls
continue. Audit storage can be incomplete after a failure.

The server has no database. Both caches are process-local and disappear on exit.
The optional transition journal (`limits.journal_max_entries`) is also
process-local. It starts empty at process start, records only observed state
changes of snapshot sources, and disappears on exit. It is not persistent
history and it does not identify a cause. A window before the journal start
time is unknown. An entry can span a window in which a read failed, timed out,
or was skipped. The journal keys each object on the binding that the read
covers, so an observed absence closes the open entry of that binding.
Source cache keys use process-local HMAC fingerprints for authentication,
paths, and query strings.
A source cache hit keeps the initial `observed_at`; `retrieved_at` records the
current collection read. Freshness continues to reflect observation age.
Only `get_evidence` returns `freshness=cached`; it rereads stored evidence
without refreshing the source.

## Known limits

- **Snapshots:** Docker, Healthchecks, and Beszel provide current state by
  default. Historical windows exclude current snapshots outside their time
  window. Healthchecks `history_mode: transitions` reads dated up/down events,
  but upstream retention is unknown, so coverage remains incomplete.
- **Collection limits:** Responses can be truncated. Inspect source outcomes,
  `truncated`, and warnings before drawing conclusions.
- **Hostile content:** Log and notification text remains untrusted after
  redaction.
- **Clock skew:** It can affect timeline order. See
  [order across sources](evidence-model.md#order-across-sources).
