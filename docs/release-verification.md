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
2. Builds the five targets and uploads the unsigned set with an internal
   transfer checksum. This job writes no `SHA256SUMS`.
3. Signs and notarizes the two macOS binaries on a GitHub-hosted macOS runner.
4. Writes `SHA256SUMS` over the final set: the signed macOS binaries, the other
   three binaries, `LICENSE.txt`, and `THIRD_PARTY_LICENSES.txt`.
5. Runs the native smoke suite on each target. The macOS legs execute the
   signed binaries and verify their `SHA256SUMS` line first.
6. Creates a draft release.
7. Uploads every asset and verifies that the draft asset list equals `dist/`.
8. Publishes only after the full set exists.

The `verify` job runs the interoperability check before it uploads the unsigned
release artifact. A failure stops `verify`, so the signing job and `publish` do
not run. Only `sign-macos` holds the Apple secrets, and only `publish` has write
and attestation permissions. The signing job runs no checkout, no Go command, no
make target, and no script from this repository. It downloads an artifact,
signs, notarizes, verifies, and uploads an artifact.

The checksum job reads the signed set, writes `SHA256SUMS`, verifies it, and
uploads the final set as one artifact. The macOS smoke legs and `publish` read
that artifact, so they handle the same bytes.

A version tag starts only the release workflow. The `CI` workflow runs on pull
requests and branch pushes, not on tags.

Attestations use the pinned GitHub build-provenance action, with `id-token`
and `attestations` permissions scoped to the publish job.

The platform metadata and the live verification claims need an update for each
release. The steps are in the [release checklist](release-checklist.md).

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

For a future immutable release:

```bash
gh release verify vX.Y.Z
gh release verify-asset vX.Y.Z homelab-evidence-mcp_linux_amd64
```

Immutability applies only to releases published after a maintainer enables
**Settings > Code security > Immutable releases**. It is not retroactive.
