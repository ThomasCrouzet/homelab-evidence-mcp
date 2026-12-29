# Development

Run these commands from the repository root:

```bash
make test          # Race tests, then executable stdio E2E tests
make test-e2e      # Real binary against local HTTP fixtures
make test-quick    # Tests without race detection or executable E2E
make test-live     # Opt-in live read-only check with an operator config
make lint-docs     # Markdown checks
make lint-private  # Private address scan
make lint          # gofmt check, go vet, and golangci-lint
make fuzz          # Short fuzz runs for config, redaction, and six adapter decoders
make bench         # Repeatable evidence, redaction, compact, and decoder benchmarks
make coverage
make build
```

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
