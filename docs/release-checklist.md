# Release checklist

Use this checklist for each release. Complete the steps in order. The release
run needs the tag, so the pages cannot name the new run before the tag exists.

## Before the tag

1. Set the version in `internal/version/version.txt`. The Makefile reads it.
2. Add the `CHANGELOG.md` section for the version.
3. Set `Project version` in `platforms.md` and in `release-status.md`. Update
   the source version in the `Default branch` text of `release-status.md`.
4. Keep `Metadata release`, `Release run`, `Latest release`, and the matrix
   cells at the previous release. No run proves the new version yet.
5. Run `make lint && make lint-docs && make lint-private && make test`.
6. Run `./scripts/check-version.sh v<version>`.
7. Merge the change, then push the tag.

## After the release run

Complete these steps in one commit. `internal/docscheck` fails on each commit
after the tag until the pages name the new release.

1. Read the run. Confirm that the `verify and build` job and every native smoke
   job passed.
2. Set `Metadata release` and `Release run` in `platforms.md`. Update the run
   identifier in the text below the matrix.
3. Set the build and fixture cells to the new tag. Use `none` for a target that
   the run does not prove.
4. Set `Latest release`, the release date, and the `go install` example in
   `release-status.md`.
5. Examine each live claim. Add a record for the new release to
   `verification-records.md`, or set the claim back to its fixture level.
6. Run `go test ./internal/docscheck`.

If the release run fails, do not name its tag on these pages. Correct the
defect and start this checklist again with a new version.

## Fields that the test compares

| File | Field | Value |
| --- | --- | --- |
| `platforms.md` | `Project version` | the source version |
| `platforms.md` | `Metadata release` | an existing release tag |
| `platforms.md` | build and fixture cells | `Metadata release` or `none` |
| `platforms.md` | live cells | `none` or a record identifier |
| `release-status.md` | `Project version` | the source version |
| `release-status.md` | `Latest release` | `Metadata release` |
| `release-status.md` | `go install` example | `Metadata release` |
| `upstream-fixtures.md` | `Compatibility:` lines | one for each adapter |

The test compares text and local tags. It does not read GitHub, so it cannot
confirm that `Release run` proves a cell. Step 1 is the proof. A checkout
without tags skips the tag rules. The CI checkout fetches all tags.

## Claims that a release must not make

- Do not call a source live verified without a record.
- Do not call a fixture replay a live check.
- Do not cite a failed release run as proof.
- Do not change a verification cell before the matching run passes.
