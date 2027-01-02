# Release status

The default branch and the latest public release can differ by documentation
commits.

Project version: 0.5.0

Latest release: v0.5.0

The project version comes from `internal/version/version.txt`. The latest
release is the release that [platform validation](platforms.md) describes. A test
in `internal/docscheck` fails when a value here differs from its origin. The two
values can differ from each other between a version change and its release.

## Latest public release

The latest public release is `v0.5.0`, published 2027-01-01. This release is
mutable. Its assets have build-provenance attestations and include an SBOM.

The earlier `v0.2.0` tag has no GitHub release. Its release gate stopped on a
stale native-smoke exit-code check. Use `v0.2.1`, which corrects that check and
publishes the same feature set.

Use the release when you need a tagged, published version:

```bash
go install github.com/ThomasCrouzet/homelab-evidence-mcp/cmd/homelab-evidence-mcp@v0.5.0
```

`@latest` resolves to the newest published module tag. It does not install the
default branch.

## Default branch

`main` contains the release and later changes. The source version reports
`0.5.0`.

A development build of `main` is available from a clone:

```bash
git clone https://github.com/ThomasCrouzet/homelab-evidence-mcp.git
cd homelab-evidence-mcp
make build
./bin/homelab-evidence-mcp --version
```

A development build is not a release candidate and is not covered by release
checksums or provenance attestations.

## Schema bundle

Each release tag since v0.5.0 contains a schema bundle at `schemas/v2/` and the
matching documentation at `docs/`. A tag never changes, so the bundle and the
documentation at a tag stay immutable and match their source revision. The
bundle holds the configuration schema and every tool input and output schema.
Its manifest records the public schema version, the SHA-256 hash of each file,
and the deprecation list. The file `released.sha256` records the digest of each
bundle file, and a test refuses a change of a recorded file. A second test pins
the digest of `released.sha256` itself, so a deletion and a regeneration cannot
move the recorded digests. The public schema version is independent of the
project version.

- Current development bundle: [schemas/v2/](../schemas/v2/)
- Bundle and documentation of a release: the same paths at its tag, for
  example `https://github.com/ThomasCrouzet/homelab-evidence-mcp/tree/v0.5.0/schemas/v2`

The v0.4.0 release and the earlier releases predate the schema bundle. Since
v0.5.0, the release notes link to the bundle and the documentation at their own
tag. The [release checklist](release-checklist.md) lists the step.

## Feature availability

| Capability | v0.1.3 | v0.3.0 | v0.4.0 | v0.5.0 |
| --- | --- | --- | --- | --- |
| Seven MCP tools over stdio | Yes | Yes | Yes | Yes |
| Apple-signed and notarized macOS binaries | No | Yes | Yes | Yes |
| `--doctor` and `--doctor --json` | No | Yes | Yes | Yes |
| Typed output schemas | No | Yes | Yes | Yes |
| Compact `incident_context` | No | Yes | Yes | Yes |
| Healthchecks `history_mode: transitions` | No | Yes | Yes | Yes |
| Source coverage and omission fields | Partial | Yes | Yes | Yes |
| Evidence cache byte budget | No | Yes | Yes | Yes |
| Docker `api_version` | No | Yes | Yes | Yes |
| Healthchecks `status_filter` distinction | No | Yes | Yes | Yes |
| Explicit Beszel metric units and pagination coverage | No | Yes | Yes | Yes |
| Upstream cache-directive handling | No | Yes | Yes | Yes |
| Fuzz targets, benchmarks, and opt-in live lane | Partial | Yes | Yes | Yes |
| Sixteen more read-only source kinds | No | No | Yes | Yes |
| Host and dependency-group scopes | No | No | Yes | Yes |
| `--init` and `--list-templates` | No | No | Yes | Yes |
| `--redact-test` | No | No | Yes | Yes |
| `auth` block for each source | No | No | Yes | Yes |
| Request limits and optional retries for each source | No | No | Yes | Yes |
| Timestamp quality and order confidence | No | No | Yes | Yes |
| Signed cursors for truncated results | No | No | No | Yes |
| Proven coverage window for each source outcome | No | No | No | Yes |
| Optional in-memory transition journal | No | No | No | Yes |
| Offline `--lint` and `--migrate` | No | No | No | Yes |
| Freshness profiles and `cache_ttl` for each source | No | No | No | Yes |
| mTLS client certificate for each source | No | No | No | Yes |
| Three static investigation prompts | No | No | No | Yes |
| Runtime metrics in `evidence_capabilities` | No | No | No | Yes |
| Opt-in `version_route` for `--doctor` | No | No | No | Yes |
| Configurable `limits.max_concurrent_sources` | No | No | No | Yes |
| `uncertain_order_refs` in the timeline | No | No | No | Yes |
| Loki `retention` field | No | No | No | Yes |
| NUT UPS and ZFS storage metric profiles | No | No | No | Yes |
| Public schema version and schema bundle | No | No | No | Yes |
| SBOM in the release files | No | No | No | Yes |

Check the installed binary instead of assuming:

```bash
homelab-evidence-mcp --version
homelab-evidence-mcp --config /path/config.yaml --validate
```

The MCP `evidence_capabilities` tool reports the tool list, limits, and
features of the running binary.

## Release gate

A release requires a matching tag, `Makefile` version, source version, and
changelog section. It also requires a passing independent Python MCP client
interoperability check. The release workflow runs these checks in its
verification job before it builds the release artifacts. A failed check stops
the verification job, so the native smoke jobs and the publication job do not
run.

A version tag starts only the release workflow. It does not start the CI
workflow. Pull requests and pushes to `main` still run the full CI workflow,
including the interoperability check. Do not describe an unreleased capability
as part of the latest tag.
