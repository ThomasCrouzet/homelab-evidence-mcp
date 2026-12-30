# Development

Run these commands from the repository root:

```bash
make test          # Race tests, then executable stdio E2E tests
make test-e2e      # Real binary against local HTTP fixtures
make test-quick    # Tests without race detection or executable E2E
make test-adapter KIND=gatus  # One kind: package, conformance, stdio tests
make test-load     # Offline memory load tests, external report
make test-live     # Opt-in live read-only check with an operator config
make lint-docs     # Markdown checks
make lint-private  # Private address scan
make lint          # gofmt check, go vet, and golangci-lint
make fuzz          # Short fuzz runs for config, redaction, and six adapter decoders
make bench         # Repeatable evidence, redaction, budget, decoder benchmarks
make coverage
make build
```

`make test-adapter` runs the package tests of one adapter, its conformance
cases, and the stdio tests that configure a source of the kind. It uses local
fixtures and needs no credential. It does not replace `make test`: the fast
command selects tests by kind name in the test source files, so it can miss a
test that reads the kind without a `kind:` line in its file. The full target
remains the gate before a commit. The conformance case of each kind names its
executable test. A rule refuses the kind when the file of that test holds no
`kind:` line for it. Every kind therefore keeps at least its declared test in
a fast run. Set `HEM_E2E_KIND` to filter the executable E2E runner to one
kind without the other phases. An unknown kind exits 2 with the list of valid
kinds, before the runner builds.

`make lint-docs` needs Node.js 22 or later and `npx`.
It downloads markdownlint-cli2 on first use.
`make lint` needs golangci-lint 2.15.0 and defaults to Go toolchain 1.26.12.
Tests use local fixtures without live homelab credentials.
The executable E2E suite covers all seven tools, the three prompts, and
every adapter.
Versioned upstream fixtures and their verification levels are in
[upstream fixtures](upstream-fixtures.md).
It saves logs and revision, working-tree, fixture, environment, and result
metadata outside the repository.
Set `HEM_E2E_ARTIFACT_DIR` to select an external artifact directory.
Set `HEM_E2E_BINARY` to an absolute binary path to test a release build.
`make test-live` requires `HEM_LIVE_INTEGRATION=1`, a private
`HEM_LIVE_CONFIG`, and read-only upstream credentials. It is never part of CI
and writes its report outside the repository.

`make test-load` runs the offline memory load tests with race detection. The
tests use local fixtures and synthetic data. The scenarios cover many source
instances, a host scope at the configured member limit, and a response at the
maximum byte budget. The suite covers the source-cache-enabled and the
source-cache-disabled path. Set
`HEM_LOAD_REPORT_DIR` to an external directory to write one JSON report per
scenario. The default directory is `/var/tmp/hem-load`. The command refuses a
report directory inside the repository before it creates anything. The refusal
compares file identity with the repository root, not path text. The report
records the Go version, the platform, the configuration, and the fixture
shape. It records the source revision, the tracked diff hash, the working tree
identity hash, and the race build flag. It records the soft memory limit in
force as `gomemlimit_bytes` and the GC parallelism as `gomaxprocs`. It records
the journal bounds as `journal_max_entries` and `journal_max_bytes`. It
records the peak heap, the peak RSS, the GC activity, and the peak goroutine
count.
The sampler reads the heap and the goroutine count every 10 ms and the RSS
every 100 ms. On macOS the RSS read starts a `ps` process for each sample, so
the read adds host load during the measurement. The field `rss_source` names
the RSS read method. It is `none` when the platform has no method and `failed`
when the read failed. The report also records the baseline values that the
sampler read before the scenario window: heap alloc, heap sys, RSS, and
goroutine count. The fields `heap_alloc_delta_bytes`, `heap_sys_delta_bytes`,
`rss_delta_bytes`, and `goroutines_delta` subtract the baseline from the peak.
The peak fields cover the whole test process during the scenario window. They
include memory that earlier tests retain. Only a delta from the baseline is
attributable to the scenario. The goroutine fields exclude the sampler
goroutine itself. The fields `num_gc_delta` and `gc_pause_total_delta_ms`
count one scenario only. The field
`gc_cpu_fraction_since_start` counts since the process start. The
`runtime_metrics` fields of `evidence_capabilities` hold heap and GC
statistics at the snapshot time. Their `num_gc` and `pause_total_ms` fields
count since the process start. The outcome block records the omission fields
`selection_truncated` and `delivery_complete` from the bundle. The field
`result` records `pass`, `fail`, or `no_readings`. The report
holds no raw evidence. The tests assert deterministic correctness and no
memory threshold. The load tests run in `make test`, `make test-quick`,
`make coverage`, `make test-load`, and CI. See
[operations.md](operations.md#memory-and-gomemlimit) for the
interpretation. See [Contributing](../CONTRIBUTING.md) for the development and
test rules.
