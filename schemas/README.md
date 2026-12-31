# Schema bundle

This directory holds the versioned bundle of the public schemas. The
directory `v<N>/` belongs to public schema version N. The public schema
version is independent of the project version.

Each bundle holds:

- `config.schema.json`: the configuration schema, copied from the repository
  root, with its `$id` rewritten to the versioned path of the copy, so a
  client that resolves the copy is not pointed at the mutable root file.
- `tools/base/`: the input and output schema of each tool, as a
  configuration without hosts or groups advertises them.
- `tools/scoped/`: the schemas that differ when a configuration with a host
  or a group advertises them.
- `manifest.json`: the public schema version, the tool files, the SHA-256
  hash of each file, and the deprecation list.
- `released.sha256`: the SHA-256 digest of each schema file, one line per
  file in the form that `shasum -c` reads.

Run `make schema-bundle` to regenerate the bundle of the current public
schema version from the current code. A test in `internal/schemabundle`
fails when the committed bundle differs from the code. The command writes
`released.sha256` only in a version directory that holds no other file. It
refuses a non-empty directory without the file, and it never rewrites or
removes an existing one. It also stops with the version-bump message before
any write when a recorded schema file changed, so it never writes a
directory that disagrees with the recorded digests. A test pins the digest
of `released.sha256` itself, so a deletion and a regeneration cannot move
the recorded digests.

A release tag keeps its own copy of this directory, so the bundle at a tag
never changes. Bump `SchemaVersion` in `internal/version/version.go` when the
public schemas change, and leave the directory of a published schema version
untouched. A test refuses any difference between a schema file and its
recorded digest, so a change of the public schemas needs a new public schema
version. A new version directory adds the SHA-256 of its `released.sha256`
to `releasedDigestsPins` in `internal/schemabundle` in the same change. The
manifest does not record the project version, so a version change alone
leaves the bundle unchanged. A deprecated field keeps its type and its
behavior until its removal version. Each deprecation entry names the schema
file that holds the field, the field, its removal version, and its migration
note. The schema file is part of the identity of the field, because two
schema files can hold properties with the same name. The published schema of a
deprecated field marks its property with `deprecated: true`. A test refuses
an entry without the marker and a marker without an entry. That marker
changes a recorded schema file, and a test refuses a change of a recorded
file under an unchanged version, so a deprecation entry needs a new public
schema version and joins the manifest of the new version directory. See
[API compatibility](../docs/api-compatibility.md#deprecation-policy) for the
policy.
