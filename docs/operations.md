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

## Memory and GOMEMLIMIT

The configuration limits bound payloads and request counts. They do not bound
the exact memory of the server process. Map overhead, active requests,
decoding, redaction, and response compaction also consume memory.

`GOMEMLIMIT` is an environment variable of the server process. It sets a soft
memory target for the Go runtime. `GOMEMLIMIT` is a Go runtime target, not a
hard RSS ceiling. The resident set size (RSS) can stay above the target. The
Go runtime holds heap spans, stacks, and runtime structures outside the heap
goal. The operating system also reclaims freed memory lazily.

When the heap grows past the target, the garbage collector runs more often.
The CPU cost of collection rises. A low target can therefore slow the server
before it limits the RSS.

Set `GOMEMLIMIT` in the environment that starts the server process. For
example, set `GOMEMLIMIT=2GiB` in the service manager or the MCP host
configuration. See [mcp-hosts.md](mcp-hosts.md). The value accepts a byte
count with an optional unit, such as `512MiB` or `2GiB`.

Read the `runtime_metrics` field of `evidence_capabilities` to interpret the
memory behavior. These numbers are Go heap and GC statistics at the snapshot
time, not the process RSS. `num_gc` and `pause_total_ms` count since the
process start. Compare the heap numbers with the target. Watch `num_gc` and
`gc_cpu_fraction` when you lower the target.

Run `make test-load` to measure the memory behavior under load. The command
runs offline load tests with local fixtures. It writes one report per scenario
to the directory in `HEM_LOAD_REPORT_DIR`. The report records the peak heap,
the peak RSS, the GC activity, and the peak goroutine count. The sampler reads
the heap and the goroutine count every 10 ms and the RSS every 100 ms. The
field `rss_source` names the RSS read method. It records `none` when the
platform has no RSS read method. It records `failed` when the method exists
but its read failed. A peak
is the highest of the baseline read and every sample. The peak fields cover
the whole test process during the scenario window. They include memory that
earlier scenarios and earlier tests of the same binary retain. Compare
scenarios through the delta fields, not through the peak fields. The report
records the baseline values that the sampler read before the scenario window:
heap alloc, heap sys, RSS, and goroutine count. The fields
`heap_alloc_delta_bytes`, `heap_sys_delta_bytes`, `rss_delta_bytes`, and
`goroutines_delta` subtract the baseline from the peak. A delta is attributable
to the scenario. The goroutine fields exclude the sampler goroutine itself.
The report fields `num_gc_delta` and `gc_pause_total_delta_ms` count one
scenario only. The field
`gc_cpu_fraction_since_start` counts since the process start. The outcome
block records the omission state of the bundle as `selection_truncated`,
`byte_budget_truncated`, `delivery_complete`, and `omitted_items`. The field
`result` records `pass`, `fail`, or `no_readings`. A reading that is not ok
gives `fail`. A bundle with no reading gives `no_readings`. The report
records the Go version, the platform, the configuration, the fixture shape,
the source revision, and the working tree identity hashes. It records whether
the race detector was on. It records the soft memory limit in force as
`gomemlimit_bytes` and the GC parallelism as `gomaxprocs`. It records the
journal bounds as `journal_max_entries` and `journal_max_bytes`. The maximum
int64 value of `gomemlimit_bytes` means that no limit was set. The report
stays outside the repository and holds no raw evidence. The tests assert
deterministic correctness only. They assert no memory threshold, because
memory peaks depend on the host. See
[development.md](development.md).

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
