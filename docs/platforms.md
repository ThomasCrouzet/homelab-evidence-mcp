# Platform validation matrix

Project version: 0.5.1

Metadata release: v0.5.0

Release run: 53060303298

The release workflow builds five targets and runs the native smoke suite on
each advertised target. The matrix separates build verification from fixture
verification and live verification. A cell holds the release that proves the
check, or `none`. A live cell also needs a record in
[verification records](verification-records.md).

`Project version` is the source version. `Metadata release` is the release that
the matrix describes. The two differ between a version bump and the end of its
release run, because no run proves the new version yet.

A test in `internal/docscheck` fails when `Project version` differs from
`internal/version/version.txt`. It also fails on each commit after a release tag
until this page names that release. The test does not read the release run. A
maintainer confirms the run with the [release checklist](release-checklist.md).

## Verification matrix

| Target | Runner | Build verified | Fixture verified | Live verified |
| --- | --- | --- | --- | --- |
| `linux_amd64` | `ubuntu-latest` | v0.5.0 | v0.5.0 | none |
| `linux_arm64` | `ubuntu-24.04-arm` | v0.5.0 | v0.5.0 | none |
| `darwin_amd64` | `macos-15-intel` | v0.5.0 | v0.5.0 | none |
| `darwin_arm64` | `macos-15` | v0.5.0 | v0.5.0 | none |
| `windows_amd64` | `windows-latest` | v0.5.0 | v0.5.0 | none |

These definitions apply:

- **Build verification** means the release workflow built the target and the
  candidate executed on a native runner.
- **Fixture verification** means the loopback fixture suite passed on that
  target. It proves the code path, not a live upstream service.
- **Live verification** means a read ran against a real service and a sanitized
  record exists. No target cell holds that level today. An adapter record names
  no target, so it fills no target cell. An adapter row holds the level only for
  the release that its [verification record](verification-records.md) tested.

Release run 53060303298 proves the build and fixture cells. Its `native smoke`
jobs passed for the three unsigned targets, and its `native smoke (signed ...)`
jobs passed for the two signed macOS targets. The `verify and build` job of the
same run passed the executable E2E suite on `linux_amd64`.

## What native smoke executes

The suite runs the actual candidate binary from the verified release artifact.
It does not rebuild a substitute. It covers:

- `--version` with the expected release version.
- A valid and an invalid `--validate`.
- MCP initialization and tool discovery.
- One fixture-backed `service_status` collection.
- Clean MCP shutdown.
- A binary and configuration path that contain spaces.
- stdout JSON-RPC separation from stderr diagnostics.
- On Unix, rejection of a group-accessible configuration file.
- On Windows, `--list-templates` and `--init`, with the refusal of an existing
  file, `--force`, and the user-only access list of the new file.

The suite uses loopback fixtures and synthetic credentials. It needs no live
homelab and no model provider.

## Release gate

The verification job builds and tests the release candidates, and runs the
independent Python MCP client check. It rebuilds the targets with a fresh build
cache and fails on any byte difference. It also writes an SBOM that names the
source revision and the release files. The signing job then signs and notarizes
the two macOS binaries. The checksum job adds the SBOM to the signed set and
writes `SHA256SUMS` over the final set. The native smoke jobs then execute each
candidate: the Linux and Windows legs run the unsigned bytes, and the macOS legs
run the signed bytes. The publication job needs every job above and verifies the
transferred checksums before it creates the release. A failing native smoke job
blocks publication for every target, including targets that passed.

The macOS binaries keep the hardened runtime that the signature adds. Apple
notarizes the set once per release. A macOS runner that cannot reach Apple
fails the signing job, so no unsigned macOS binary reaches a release.

## Compile-only policy

A target can be published as compile-only only when no native runner is
available, and the matrix must say so before the release. A known execution
failure is not relabeled as missing coverage. If a native runner disappears,
update the matrix and the workflow before the next release.

## Evidence location

Native smoke logs stay in the GitHub Actions run. Do not upload test reports or
raw transcripts as artifacts. Release binaries, checksums, licenses, and release
notes remain allowed artifacts.
