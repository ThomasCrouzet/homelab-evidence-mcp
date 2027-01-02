# Release verification

## Current release

The latest public release `v0.4.0` is mutable because repository immutability
is disabled. Its assets have build-provenance attestations from the release
workflow. A `SHA256SUMS` file from the same mutable release does not
independently authenticate the assets.

Verify an asset against its attestation:

```bash
sha256sum -c SHA256SUMS
gh attestation verify homelab-evidence-mcp_linux_amd64 \
  --repo ThomasCrouzet/homelab-evidence-mcp
```

## Candidate release process

The release workflow:

1. Validates the tag, version, changelog, source version, static checks, race
   tests, executable E2E suite, and independent Python MCP client
   interoperability.
2. Builds the five targets. It rebuilds them with a fresh build cache and fails
   when any byte differs. It writes an SBOM over the release set. It uploads
   the unsigned set with an internal transfer checksum. This job writes no
   `SHA256SUMS`.
3. Signs and notarizes the two macOS binaries on a GitHub-hosted macOS runner.
4. Writes `SHA256SUMS` over the final set: the signed macOS binaries, the other
   three binaries, `LICENSE.txt`, `THIRD_PARTY_LICENSES.txt`, and
   `sbom.spdx.json`.
5. Runs the native smoke suite on each target. The macOS legs execute the
   signed binaries and verify their `SHA256SUMS` line first.
6. Creates a draft release. The notes name the schema bundle and the
   documentation of the tag.
7. Uploads every asset and verifies that the draft asset list equals `dist/`.
8. Refuses to publish when the body of the draft does not name both links.
9. Publishes only after the full set exists.

The `verify` job runs the interoperability check before it uploads the unsigned
release artifact. A failure stops `verify`, so the signing job and `publish` do
not run. The reproducible build check and the SBOM generation run in the same
job. A binary difference or an unnameable candidate stops the release there,
before signing. Only `sign-macos` holds the Apple secrets, and only `publish`
has write and attestation permissions. The signing job runs no checkout, no Go
command, no make target, and no script from this repository. It downloads an
artifact, signs, notarizes, verifies, and uploads an artifact.

The checksum job reads the signed set and the SBOM artifact, writes
`SHA256SUMS`, verifies it, and uploads the final set as one artifact. The macOS
smoke legs and `publish` read that artifact, so they handle the same bytes. The
signing job never handles the SBOM: the verify job writes it outside `dist/`
and uploads it as its own artifact.

A version tag starts only the release workflow. The `CI` workflow runs on pull
requests and branch pushes, not on tags.

Attestations use the pinned GitHub build-provenance action, with `id-token`
and `attestations` permissions scoped to the publish job.

The platform metadata needs an update for each release. A live verification
claim keeps the release that its record tested. The steps are in the
[release checklist](release-checklist.md).

## SBOM

Each release candidate carries `sbom.spdx.json`, an SPDX 2.3 JSON document. The
verify job generates it with `go run ./cmd/sbom` from the built binaries. The
dist directory must hold the complete release set, including `LICENSE.txt` and
`THIRD_PARTY_LICENSES.txt`. The first release that carries the document is the
first release after this change. Release `v0.4.0` predates it.

The document names:

- The exact source revision, as a `vcs` external reference on the source
  package, and the project version as a `purl`.
- The five release binaries, each with its target and its toolchain version.
- `LICENSE.txt` and `THIRD_PARTY_LICENSES.txt`.
- Every Go module of the build, with its version and a `pkg:golang` purl, read
  from the build information inside the binaries.

The document holds no content hash. The signing job signs the two macOS
binaries after the verify job generates the document, so their published bytes
differ from the candidate bytes. `SHA256SUMS` is the hash manifest of the
release, and it covers `sbom.spdx.json` too.

The generator refuses a candidate it cannot name exactly. It stops on a dist
directory with a missing or extra file. It stops on a release file that names
no SPDX identifier. It stops on a binary whose embedded target disagrees with
its file name. It stops on binaries that disagree on their module list or
toolchain. It stops on a build stamped from a dirty tree or from another
revision.

The published metadata holds no credential, no local path, and no build server
identity. The generator copies only module paths, versions, targets, and the
toolchain version. The `created` time is the commit time of the named revision,
not the build time. The document namespace derives from the public repository
URL, the version, and the revision.

## Reproducible builds

The verify job runs `scripts/check-reproducible-build.sh` after it builds the
targets. The script rebuilds all five targets with a fresh build cache in a
temporary directory. It compares every target with the shipped build, byte for
byte. It exits 1 on any difference, and the job fails. Run the same check
locally after `make build-matrix`:

```bash
./scripts/check-reproducible-build.sh dist
```

No nondeterministic input is known today. The build uses `-trimpath` and
`CGO_ENABLED=0`. It embeds no build time and no host name. The VCS stamp records
the commit revision and the commit time, and a tag fixes both. The SBOM step
refuses a build stamped from a dirty tree.

A documented exception is possible, but none exists. Document any unavoidable
difference here and in the script before you change the comparison. Do not hide
a difference by weakening the check.

## macOS signing

The two macOS binaries carry a Developer ID signature with the hardened
runtime and the identifier
`io.github.thomascrouzet.homelab-evidence-mcp`. The notarization submission
reports `Accepted` before the workflow continues. A rejected submission prints
the notary log and stops the job.

The signing job gates on these checks:

- `codesign --verify --strict` on each binary.
- `codesign -dv --verbose=4` shows `TeamIdentifier=7LJSG2GM3X` and a
  `CodeDirectory` flag set that contains `runtime`.
- `lipo -archs` matches the target architecture.
- `spctl -a -vvv -t install` reports `source=Notarized Developer ID`. The
  `exec` type rejects every bare command line binary because it is not an app.

The signing job does not run the binaries, because its keychain holds the
signing keys. The `native smoke (signed ...)` jobs run the signed bytes on Intel
and Apple Silicon runners without secrets.

A bare Mach-O file cannot hold a stapled ticket, so the workflow does not
staple. Gatekeeper fetches the notarization ticket from Apple when the binary
first runs. A browser download to macOS therefore needs a network connection on
the first launch. An installation with `curl`, `tar`, or `go install` adds no
quarantine attribute and is unaffected.

## Manual signing run

A `workflow_dispatch` run, on `main`, executes validation, the build, signing,
notarization, and the checksums job. It never publishes, because publication
requires a tag push. Use it to prove a signing change before the next release.
The run needs the `dry_run` input set to `true`, which is the default. A run
with `dry_run` set to `false` stops in the validation job with a clear message.

The `release` environment has a required reviewer, so the signing job waits for
an approval. A waiting job is the gate, not a failure.

## Consumer commands

Verify the SBOM, the checksums, and the attestations together. Download the
release assets into one directory first.

**Check the bytes.** `SHA256SUMS` covers the five binaries, `LICENSE.txt`,
`THIRD_PARTY_LICENSES.txt`, and `sbom.spdx.json`. It does not cover itself.

```bash
sha256sum -c SHA256SUMS
```

**Check the provenance.** The attestation ties each asset to the workflow run
that built the tag.

```bash
gh attestation verify homelab-evidence-mcp_linux_amd64 \
  --repo ThomasCrouzet/homelab-evidence-mcp
gh attestation verify sbom.spdx.json \
  --repo ThomasCrouzet/homelab-evidence-mcp
```

**Check the revision.** The `vcs` external reference of the source package ends
with the commit hash of the tag.

```bash
git rev-parse "vX.Y.Z^{commit}"
```

**Check the modules.** The `dep` lines of a verified binary name the same
modules as the SBOM packages after replacement. A replaced module prints its
original path on the `dep` line and its replacement on the `=>` line. The
SBOM names the replacement.

```bash
go version -m homelab-evidence-mcp_linux_amd64
```

The file list of the SBOM equals the `SHA256SUMS` list without
`sbom.spdx.json`.

For a future immutable release:

```bash
gh release verify vX.Y.Z
gh release verify-asset vX.Y.Z homelab-evidence-mcp_linux_amd64
```

Immutability applies only to releases published after a maintainer enables
**Settings > Code security > Immutable releases**. It is not retroactive.
