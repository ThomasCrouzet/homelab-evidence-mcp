# homelab-evidence-mcp

Read /srv/dev/projects/AGENTS.md first; its rules apply here.

## Commands

Run these from the repository root. Check `go version`, `golangci-lint
--version`, and `node --version` before you compare results.

```bash
make build
make build-matrix
make print-version
make schema-bundle
./scripts/check-version.sh "v$(make -s print-version)"
./scripts/check-reproducible-build.sh
make test
make test-quick
make test-e2e
make test-adapter KIND=gatus
make test-load
make lint
make lint-docs
make lint-private
make demo
make coverage
GOMAXPROCS=2 GOFLAGS=-p=1 make test
hem_artifact_dir=/var/tmp/hem-e2e
HEM_E2E_ARTIFACT_DIR="$hem_artifact_dir" make test-e2e
HEM_E2E_BINARY="$PWD/bin/homelab-evidence-mcp" make test-e2e
go test ./internal/mcpserver -run TestToolsViaMCPSession -count=1
```

The binary flags `--lint` and `--migrate` run offline configuration checks.
They send no upstream request and resolve no credential.

`./scripts/check-reproducible-build.sh` rebuilds the release targets with a
fresh build cache and fails when a target differs from `dist/`. Run it after
`make build-matrix`. `go run ./cmd/sbom` writes the SPDX document of a release
candidate and refuses a dist directory that does not hold the exact release
set. See `docs/release-verification.md`.

`make build` writes `bin/homelab-evidence-mcp` with the source version. `make
build-matrix` writes five release targets in `dist/`. `make schema-bundle`
regenerates the versioned schema bundle under `schemas/` from the current
code. A test fails when the committed bundle differs from the code. The
command writes `released.sha256` only in a version directory that holds no
other file. It refuses a non-empty directory without the file, and it never
rewrites an existing file. It stops with the version-bump message before any
write when a recorded schema file changed, so it never writes a directory
that disagrees with `released.sha256`. A test refuses a change of a recorded
schema file under an unchanged `SchemaVersion`. A second test pins the
digest of `released.sha256` itself. The command finds the repository root
from the working directory, so a run under `GOFLAGS=-trimpath` works too.
`make test` runs the race-enabled package tests with `-skip '^TestStdio'`,
then runs `scripts/test-e2e.sh` against the real executable. `make test-quick`
skips only the stdio E2E suite. It runs without race detection.
`make coverage` skips the stdio E2E suite. `make test-e2e` uses a local
httptest fixture for each source. `make test-adapter KIND=<kind>` runs the
tests, conformance cases, and stdio tests of one kind. It does not replace
`make test`. `make test-load` runs the offline memory load tests with race
detection. It writes one JSON report per scenario to `HEM_LOAD_REPORT_DIR`.
The default directory is `/var/tmp/hem-load`. The directory must stay outside
the repository.
`make lint` runs go vet, gofmt check, and golangci-lint
2.15.0. `make lint-docs` runs npx markdownlint-cli2 0.23.2. `make lint-private`
rejects Tailscale addresses and `*.ts.net`. `make demo` is `go run ./demo`: it
builds the binary and calls it over stdio with local fixtures. `go test ./demo`
runs each command of `docs/quickstart.md` and compares the output. After an
output change, update the page and run `go run ./demo -cast demo/quickstart.cast`.

No command needs a secret. All commands use local fixtures, so no live homelab
is necessary. `make lint-docs` downloads markdownlint-cli2 on first use. The E2E
runner writes its log and metadata outside the repository.

Rebuild the binary for the current platform before you execute it:

```bash
make build
./bin/homelab-evidence-mcp --version
```

## Invariants

- Write evidence artifacts outside the repository. `scripts/test-e2e.sh` exits 2
  for an in-tree path, because an artifact in the tree can be committed.
- Record `source_revision`, `tracked_diff_sha256`,
  `working_tree_identity_sha256`, environment, fixtures, and result in each
  artifact. A result without revision identity cannot be tied to code.
- Keep `observed_at` as the source time and `retrieved_at` as the read time.
  Freshness is their difference, so a filled `observed_at` hides the age.
- Keep the initial `observed_at` on a source cache hit; only a refresh reports a
  new snapshot time.
- Use HTTP `GET` only, to destinations fixed at startup. An MCP call cannot
  supply a URL, selector, container, or topic, so a caller cannot retarget the
  server.
- Keep adapter HTTP inside `internal/httpx`. It refuses redirects and ignores
  `HTTP_PROXY` and `HTTPS_PROXY`, so a proxy cannot divert a read.
- Treat log lines, notification bodies, and upstream identifiers as hostile
  data. Redact and size-limit them, because they reach the client as text.
- Never emit tokens, ping URLs, unique keys, or `Config.Env`. Emit
  `redactions_applied` instead, because evidence is copied into tickets and
  chat.
- Keep `severity` as presentation, not diagnosis. Keep it and `factual_summary`
  causal-free.
- Keep missing data missing. Report `ok`, `absent`, `skipped`, `error`,
  `timeout`, or `canceled` per source, because an empty list must not look
  healthy.
- Do not add start, stop, restart, exec, write, or delete operations. The tool
  must stay unable to change the homelab.
- Keep config and token files owner-only (mode `0600`, user ACL on Windows) and
  take secrets from an `_env` or `_file` field, such as `token_env` or
  `auth.password_file`. A `base_url` cannot hold a query, fragment, or userinfo.
- Keep the tag, the Makefile `VERSION` default, `internal/version/version.txt`,
  and the `CHANGELOG.md` section equal. The release workflow rejects a mismatch.
- Do not use U+2014 in new content.
- Keep audit and review reports outside the repository. Do not commit them.
- `bin/`, `dist/`, `coverage.out`, and `./homelab-evidence-mcp` are generated
  and ignored. Do not edit them.

## Pitfalls

- A binary in `bin/` can target another operating system. If
  `./bin/homelab-evidence-mcp --version` reports `cannot execute binary file:
  Exec format error`, run `make build` again for the current platform.
- `make test-e2e` exits 2 with `HEM_E2E_ARTIFACT_DIR must be outside the
  repository.` The runner refuses in-tree paths. Point the variable at a
  directory such as `/var/tmp/hem-e2e`.
- `make lint` stops with `Install golangci-lint 2.15.0`. The binary is absent
  from `PATH`. Install that version. The target pins `GOTOOLCHAIN=go1.26.12`.
  Override `LINT_GOTOOLCHAIN` only if a compatible toolchain is necessary.
- `--validate` rejects unknown YAML keys and a `base_url` with a query or
  fragment. The parser is strict. Correct the config. Do not relax the check.
- `TestToolsViaMCPSession` can pass while the stdio transport stays broken. It
  uses in-memory MCP and local fixtures. Run `make test-e2e` to cover the
  executable, its flags, and the stdout/stderr split.
- A cached response can look newer than it is. Only `get_evidence` returns
  `freshness=cached`. `observed_at` keeps the first collection time. Read
  `retrieved_at` for the current read.
- The secret scan reads the added lines of each commit in its range, not
  only the current files. A fixture value that tripped the scan in an
  earlier commit stays flagged in later scans. `.gitleaks.toml` allowlists
  the known synthetic fixture values for this reason. When a new fixture
  trips the scan, lower its entropy or add a narrow allowlist entry.

## Conventions

- Branch from `main`. Use short, imperative commits with a prefix (`feat:`,
  `fix:`, `ci:`, `docs:`, or `chore:`). Do not rewrite history. Do not add
  attribution lines.
- One pull request has one purpose and includes its tests. Update the docs when
  a tool, the config, or the security model changes. Give the reason for each
  new dependency.
- Write documentation, comments, and commit messages in English. Use ASD-STE100
  Issue 9 as a descriptive style guide. Write one instruction per sentence, use
  active voice, and limit a procedure sentence to 20 words or a descriptive
  sentence to 25 words. Do not claim certified conformance.
- Read `CONTRIBUTING.md` first. Keep its code, test, security, and pull request
  rules.
- Follow the testing rules in `/srv/dev/projects/AGENTS.md`. Document failure
  checks for decoding, freshness, truncation, budgets, cache isolation, config,
  redaction, and destinations. Keep isolated modes before an isolated test, and
  use one only for a failure E2E cannot detect.
- CI (`.github/workflows/ci.yml`) runs on push and pull request to `main`. The
  E2E artifact directory is under `$RUNNER_TEMP`. Do not upload CI reports or
  scan results as artifacts.
- Release on a tag `v*.*.*` that satisfies the invariant above. The release
  workflow checks and signs the release. It fails when a clean rebuild differs
  from the built targets. It publishes an SBOM that names the source revision
  and the release files. It refuses to publish a release whose notes do not
  name the schema bundle and the documentation of the tag. A
  `workflow_dispatch` run on `main` does not publish. See
  `docs/release-verification.md`.
- Dependabot raises routine updates. The auto-merge workflow merges patch
  updates and stable minor updates. Merge manually a major update, a 0.x minor,
  a pre-release, a `dependabot/fetch-metadata` update, and each group that
  contains one of them.
- `internal/releaseworkflow` tests `.github/workflows/`. It rejects a `secrets.`
  reference in a shell line or a job-level `env`, and it asserts the signing job
  design. It also runs the auto-merge classify script, which needs `bash` and
  `jq`. Run `go test ./internal/releaseworkflow` after a workflow change.
