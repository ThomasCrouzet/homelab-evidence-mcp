# Verification records

This page defines how the project records a verification result. It separates
three levels. A weaker level never stands for a stronger one.

## Levels

- **Build verification**: the release workflow built the target and the
  candidate executed on a native runner for that target.
- **Fixture verification**: offline replay tests or the native smoke suite
  passed. The input is a local fixture with synthetic values.
- **Live verification**: a read ran against a real service, and a sanitized
  record on this page documents it.

Fixture verification says nothing about a deployed upstream version. A fixture
result covers one adapter code path and one documented response shape. A
fixture result is never presented as live verification.

## Declared level

The `Verification:` line of each adapter in
[upstream fixtures](upstream-fixtures.md) declares its level. The platform matrix
in [platform validation](platforms.md) declares the level of each target.

A test in `internal/docscheck` reads both pages. It fails when an adapter or a
target claims live verification and this page has no record for it. An adapter
record must name the adapter and the current metadata release, and must have
every line of the format below. The test cannot confirm that the read happened.
A maintainer confirms it in review.

## Record format

A record is a level-two section with an identifier of the form `VR-0001`. It has
these lines:

```text
## VR-0001

Release: v0.3.0
Source: gatus
Date: 2026-11-30
Method: GET /api/v1/endpoints/statuses against a disposable instance
Evidence: redacted transcript, stored outside the repository
Result: status parsed, endpoint selected, freshness equal to the source time
```

These rules apply to a record:

- The release must equal `Metadata release` in `platforms.md`. A record for an
  old release cannot support a current claim.
- The source must equal the adapter directory name in `internal/adapters`.
- The method must name the read path. It must not contain a credential.
- The evidence must name a sanitized artifact outside the repository. Do not
  commit a transcript.
- The record must state a result. A failed or partial run is a result and must
  not be presented as a pass.

Do not create a record from a fixture. Do not create a record from a replay.
Do not create a record for a source that the server cannot read with HTTP GET.

## Records

No live record exists. The corpus has no live-verified source.

The opt-in live lane in [upstream fixtures](upstream-fixtures.md) can produce
the material for a record. It writes its report outside the repository. A
maintainer reviews the report, removes every address, token, and identifier, and
adds a record by hand in a pull request.
