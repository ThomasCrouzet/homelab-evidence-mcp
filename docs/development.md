# Development

Run these commands from the repository root:

```bash
make test          # Race tests, then executable stdio E2E tests
make test-e2e      # Real binary against local HTTP fixtures
make test-quick    # Tests without race detection or executable E2E
make test-adapter KIND=gatus  # One kind: package, conformance, stdio tests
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
See [Contributing](../CONTRIBUTING.md) for the development and test rules.
